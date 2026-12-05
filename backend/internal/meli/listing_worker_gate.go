package meli

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const listingWorkerMaxInFlight = 2
const listingWorkerRequestInterval = time.Second
const listingWorkerDefaultCooldown = 5 * time.Second

type listingWorkerRequestContextKey struct{}

func withListingWorkerRequestGate(ctx context.Context) context.Context {
	return context.WithValue(ctx, listingWorkerRequestContextKey{}, true)
}

func isListingWorkerRequest(ctx context.Context) bool {
	worker, _ := ctx.Value(listingWorkerRequestContextKey{}).(bool)
	return worker
}

// listingWorkerRequestGate is shared by both worker goroutines in one API
// process. It caps in-flight provider requests and reserves starts at a single
// one-second cadence. A 429 cooldown blocks both scopes, not just the task that
// observed it. It is deliberately not used by interactive desktop reads.
type listingWorkerRequestGate struct {
	once          sync.Once
	slots         chan struct{}
	mu            sync.Mutex
	nextRequest   time.Time
	cooldownUntil time.Time
	interval      time.Duration
	maxInFlight   int
}

func newListingWorkerRequestGate(interval time.Duration, maxInFlight int) listingWorkerRequestGate {
	return listingWorkerRequestGate{interval: interval, maxInFlight: maxInFlight}
}

func (g *listingWorkerRequestGate) initialize() {
	g.once.Do(func() {
		if g.interval <= 0 {
			g.interval = listingWorkerRequestInterval
		}
		if g.maxInFlight <= 0 {
			g.maxInFlight = listingWorkerMaxInFlight
		}
		g.slots = make(chan struct{}, g.maxInFlight)
	})
}

func (g *listingWorkerRequestGate) acquire(ctx context.Context) (func(), time.Duration, error) {
	g.initialize()
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	release := func() { <-g.slots }
	queuedAt := time.Now()
	for {
		g.mu.Lock()
		startAt := time.Now()
		if g.nextRequest.After(startAt) {
			startAt = g.nextRequest
		}
		if g.cooldownUntil.After(startAt) {
			startAt = g.cooldownUntil
		}
		g.nextRequest = startAt.Add(g.interval)
		g.mu.Unlock()

		if wait := time.Until(startAt); wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				release()
				return nil, time.Since(queuedAt), ctx.Err()
			case <-timer.C:
			}
		}
		// A sibling may have observed a 429 while this request was waiting for
		// its reserved slot. Re-check the shared cooldown before starting.
		g.mu.Lock()
		cooling := g.cooldownUntil.After(time.Now())
		g.mu.Unlock()
		if cooling {
			continue
		}
		return release, time.Since(queuedAt), nil
	}
}

func (g *listingWorkerRequestGate) cooldown(retryAfter string) {
	g.initialize()
	delay := listingWorkerDefaultCooldown
	value := strings.TrimSpace(retryAfter)
	if value != "" {
		if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
			switch {
			case seconds <= 0:
				delay = time.Second
			case seconds > int64(maxListingRetryDelay/time.Second):
				delay = maxListingRetryDelay
			default:
				delay = time.Duration(seconds) * time.Second
			}
		} else if at, err := http.ParseTime(value); err == nil {
			if remaining := time.Until(at); remaining > 0 {
				delay = remaining
			} else {
				delay = time.Second
			}
		}
	}
	g.cooldownFor(delay)
}

func (g *listingWorkerRequestGate) cooldownFor(delay time.Duration) {
	g.initialize()
	if delay <= 0 {
		delay = time.Second
	}
	until := time.Now().Add(delay)
	g.mu.Lock()
	if until.After(g.cooldownUntil) {
		g.cooldownUntil = until
	}
	g.mu.Unlock()
}
