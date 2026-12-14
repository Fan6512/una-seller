package meli

import (
	"context"
	"crypto/sha256"
	"net/http"
	"sync"
	"time"
)

const maxPriceAutomationPending = 8

// Comparable authorization identity mirrors the SQL fence. Refresh leases and
// refresh-token ciphertext are not read authorization; access credentials are.
type priceAutomationAuthorizationKey struct {
	merchant      string
	status        string
	marketsStatus string
	token         [32]byte
	markets       [32]byte
	hasExpiry     bool
	expiry        int64
}

func priceAutomationAuthorization(row tokenSnapshot) priceAutomationAuthorizationKey {
	key := priceAutomationAuthorizationKey{
		merchant: row.sellerID, status: row.status, marketsStatus: row.marketsStatus,
		token: sha256.Sum256(row.accessCipher), markets: sha256.Sum256(row.marketsJSON),
	}
	if row.expires != nil {
		key.hasExpiry = true
		key.expiry = row.expires.UnixMicro()
	}
	return key
}

type priceAutomationReadKey struct {
	owner, store, site, logistic, listing, seller string
	authorization                                 priceAutomationAuthorizationKey
}

type priceAutomationFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	result  ListingPriceAutomationResult
	err     error
}

// Only overlapping reads share evidence, never completed results. The bounded
// group cancels the provider context when its final waiter leaves.
type priceAutomationReadGroup struct {
	mu      sync.Mutex
	flights map[priceAutomationReadKey]*priceAutomationFlight
}

func (g *priceAutomationReadGroup) read(ctx context.Context, key priceAutomationReadKey, run func(context.Context) (ListingPriceAutomationResult, error)) (ListingPriceAutomationResult, error) {
	if err := ctx.Err(); err != nil {
		return ListingPriceAutomationResult{}, err
	}
	g.mu.Lock()
	f := g.flights[key]
	if f == nil {
		if len(g.flights) >= maxPriceAutomationPending {
			g.mu.Unlock()
			return ListingPriceAutomationResult{}, ListingPlatformError(http.StatusTooManyRequests)
		}
		if g.flights == nil {
			g.flights = make(map[priceAutomationReadKey]*priceAutomationFlight)
		}
		requestCtx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
		f = &priceAutomationFlight{done: make(chan struct{}), cancel: cancel}
		g.flights[key] = f
		go func() {
			defer cancel()
			result, err := run(requestCtx)
			g.mu.Lock()
			f.result, f.err = result, err
			delete(g.flights, key)
			close(f.done)
			g.mu.Unlock()
		}()
	} else if f.waiters == 0 {
		// Cancellation is in progress. Never join an abandoned observation.
		g.mu.Unlock()
		return ListingPriceAutomationResult{}, ListingPlatformError(http.StatusTooManyRequests)
	}
	f.waiters++
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		f.waiters--
		if f.waiters == 0 {
			f.cancel()
		}
		g.mu.Unlock()
	}()
	select {
	case <-ctx.Done():
		return ListingPriceAutomationResult{}, ctx.Err()
	case <-f.done:
		if err := ctx.Err(); err != nil {
			return ListingPriceAutomationResult{}, err
		}
		return f.result, f.err
	}
}
