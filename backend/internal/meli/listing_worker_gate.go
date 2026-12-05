package meli

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const listingWorkerMaxInFlight = 2
const listingWorkerRequestInterval = time.Second
const listingWorkerDefaultCooldown = 5 * time.Second
const listingWorkerMaxSharedCooldown = 15 * time.Minute
const listingWorkerPersistReserve = 5 * time.Second

type listingWorkerDeferred struct {
	delay time.Duration
}

func (e *listingWorkerDeferred) Error() string { return "listing worker request deferred before send" }

type listingWorkerRequestContextKey struct{}

func withListingWorkerRequestGate(ctx context.Context) context.Context {
	return context.WithValue(ctx, listingWorkerRequestContextKey{}, true)
}

func isListingWorkerRequest(ctx context.Context) bool {
	worker, _ := ctx.Value(listingWorkerRequestContextKey{}).(bool)
	return worker
}

// listingWorkerRequestGate is shared by both worker goroutines in one API
// process. It caps in-flight provider requests and admits starts at a single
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

// Wait outside the task lease during known provider cooldowns. Recheck after
// every wakeup because another in-flight request can extend the cooldown.
func (g *listingWorkerRequestGate) waitCooldown(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		wait := time.Until(g.cooldownUntil)
		g.mu.Unlock()
		if wait <= 0 {
			return nil
		}
		if err := waitListingWorkerGate(ctx, wait); err != nil {
			return err
		}
	}
}

func waitListingWorkerGate(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func (g *listingWorkerRequestGate) acquire(ctx context.Context) (func(), time.Duration, error) {
	g.initialize()
	queuedAt := time.Now()
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	select {
	case g.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, time.Since(queuedAt), ctx.Err()
	}
	release := func() { <-g.slots }
	for {
		g.mu.Lock()
		if err := ctx.Err(); err != nil {
			g.mu.Unlock()
			release()
			return nil, time.Since(queuedAt), err
		}
		now := time.Now()
		startAt := g.nextRequest
		if g.cooldownUntil.After(startAt) {
			startAt = g.cooldownUntil
		}
		wait := startAt.Sub(now)
		if isListingWorkerRequest(ctx) {
			deadline, bounded := ctx.Deadline()
			if g.cooldownUntil.After(now) ||
				(bounded && !startAt.Add(listingWorkerPersistReserve).Before(deadline)) {
				g.mu.Unlock()
				release()
				return nil, time.Since(queuedAt), &listingWorkerDeferred{delay: max(wait, time.Second)}
			}
		}
		if wait <= 0 {
			// Admit only now, never reserve future starts: delayed waiters
			// cannot bunch together or leave phantom reservations on cancel.
			g.nextRequest = now.Add(g.interval)
			g.mu.Unlock()
			return release, time.Since(queuedAt), nil
		}
		g.mu.Unlock()
		if err := waitListingWorkerGate(ctx, wait); err != nil {
			release()
			return nil, time.Since(queuedAt), err
		}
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
	if delay > listingWorkerMaxSharedCooldown {
		log.Printf("listing sync worker shared cooldown capped requested_seconds=%d max_seconds=%d",
			int64(delay/time.Second), int64(listingWorkerMaxSharedCooldown/time.Second))
		delay = listingWorkerMaxSharedCooldown
	}
	until := time.Now().Add(delay)
	g.mu.Lock()
	if until.After(g.cooldownUntil) {
		g.cooldownUntil = until
	}
	g.mu.Unlock()
}
