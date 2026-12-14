package meli

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	importSourceRequestInterval = 100 * time.Millisecond
	importSourceDefaultCooldown = 5 * time.Second
)

var ErrImportSourceBudgetExceeded = errors.New("marketplace import source request budget exceeded")

type importSourceLane uint8

const (
	importSourceLaneSingle importSourceLane = iota
	importSourceLaneCoordinator
	importSourceLaneChild
	importSourceLaneCount
)

type importSourceLaneContextKey struct{}

func withImportSourceLane(ctx context.Context, lane importSourceLane) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, importSourceLaneContextKey{}, lane)
}

func importSourceLaneFromContext(ctx context.Context) importSourceLane {
	if ctx != nil {
		if lane, ok := ctx.Value(importSourceLaneContextKey{}).(importSourceLane); ok && lane < importSourceLaneCount {
			return lane
		}
	}
	return importSourceLaneSingle
}

type importSourceGateWaiter struct {
	ctx   context.Context
	lane  importSourceLane
	ready chan struct{}
	cost  time.Duration
}

// importSourceRequestGate serializes source GETs and applies one shared
// Retry-After cooldown. Three worker lanes share a latency-aware weighted
// fair queue; a request already in flight is never preempted.
type importSourceRequestGate struct {
	mu sync.Mutex

	queues [importSourceLaneCount][]*importSourceGateWaiter
	active *importSourceGateWaiter

	next       time.Time
	retryUntil time.Time
	interval   time.Duration // injectable only for deterministic tests

	latencyEWMA      [importSourceLaneCount]time.Duration
	deficit          [importSourceLaneCount]time.Duration
	cursor           importSourceLane
	visitGrants      int
	batchSinceSingle int
}

// acquire preserves the historical single-copy default for callers that do
// not explicitly identify a worker lane.
func (g *importSourceRequestGate) acquire(ctx context.Context) error {
	return g.acquireLane(ctx, importSourceLaneSingle)
}

// acquireLane queues one provider GET. The selected waiter owns the gate until
// releaseMeasured; queue cancellation and pacing/cooldown waits are cancellable.
func (g *importSourceRequestGate) acquireLane(ctx context.Context, lane importSourceLane) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if lane >= importSourceLaneCount {
		lane = importSourceLaneSingle
	}
	w := &importSourceGateWaiter{ctx: ctx, lane: lane, ready: make(chan struct{})}

	g.mu.Lock()
	g.queues[lane] = append(g.queues[lane], w)
	g.dispatchLocked()
	g.mu.Unlock()

	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		g.cancelWaiter(w)
		return ctx.Err()
	}
}

func (g *importSourceRequestGate) cancelWaiter(w *importSourceGateWaiter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active == w {
		g.active = nil
		// Refund an ungranted selection within its still-open visit. A
		// completed visit must not rewind the cursor or restore burst credit.
		if g.cursor == w.lane {
			g.deficit[w.lane] += w.cost
			if g.visitGrants > 0 {
				g.visitGrants--
			}
			if len(g.queues[w.lane]) == 0 {
				g.deficit[w.lane] = 0
				g.advanceVisitLocked(w.lane)
			}
		}
		g.dispatchLocked()
		return
	}
	queue := g.queues[w.lane]
	for i, queued := range queue {
		if queued == w {
			g.queues[w.lane] = append(queue[:i], queue[i+1:]...)
			if len(g.queues[w.lane]) == 0 {
				g.deficit[w.lane] = 0
			}
			return
		}
	}
}

func (g *importSourceRequestGate) estimateLocked(lane importSourceLane) time.Duration {
	estimate := g.latencyEWMA[lane]
	if estimate <= 0 {
		estimate = g.interval
		if estimate <= 0 {
			estimate = importSourceRequestInterval
		}
	}
	// Keep one anomalously slow request from creating unbounded scheduler
	// quanta, while retaining its effect in the EWMA over subsequent samples.
	if estimate < time.Millisecond {
		return time.Millisecond
	}
	if estimate > 30*time.Second {
		return 30 * time.Second
	}
	return estimate
}

// weightsLocked derives all three service weights from observed per-lane GET
// latency. Single receives twice the largest measured lane weight, so it is
// always the highest-weight lane without assigning arbitrary request counts.
func (g *importSourceRequestGate) weightsLocked() [importSourceLaneCount]time.Duration {
	estimates := [importSourceLaneCount]time.Duration{}
	maximum := time.Duration(0)
	for lane := importSourceLane(0); lane < importSourceLaneCount; lane++ {
		estimates[lane] = g.estimateLocked(lane)
		if estimates[lane] > maximum {
			maximum = estimates[lane]
		}
	}
	return [importSourceLaneCount]time.Duration{
		2 * maximum,
		estimates[importSourceLaneCoordinator],
		estimates[importSourceLaneChild],
	}
}

func (g *importSourceRequestGate) weightSnapshot() [importSourceLaneCount]time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.weightsLocked()
}

// advanceVisitLocked closes one scheduling visit, not an HTTP request.
func (g *importSourceRequestGate) advanceVisitLocked(lane importSourceLane) {
	g.cursor = (lane + 1) % importSourceLaneCount
	g.visitGrants = 0
}

// dispatchLocked uses latency-aware weighted deficit round robin, bounded
// to two Single selections or one selection per batch lane per visit.
// A large latency ratio must not turn measured credit into a long burst.
// Empty lanes discard credit. A pending Single is selected no later than
// after two batch grants; cancellation does not count as a Single grant.
func (g *importSourceRequestGate) dispatchLocked() {
	if g.active != nil {
		return
	}
	if g.batchSinceSingle >= 2 && len(g.queues[importSourceLaneSingle]) != 0 && g.cursor != importSourceLaneSingle {
		g.cursor = importSourceLaneSingle
		g.visitGrants = 0
	}
	weights := g.weightsLocked()
	for visited := 0; visited < int(importSourceLaneCount); visited++ {
		lane := g.cursor
		if len(g.queues[lane]) == 0 {
			g.deficit[lane] = 0
			g.advanceVisitLocked(lane)
			continue
		}
		cost := g.estimateLocked(lane)
		if g.deficit[lane] < cost {
			g.deficit[lane] += weights[lane]
		}
		if g.deficit[lane] < cost {
			g.advanceVisitLocked(lane)
			continue
		}
		w := g.queues[lane][0]
		g.queues[lane] = g.queues[lane][1:]
		w.cost = cost
		g.deficit[lane] -= cost
		g.visitGrants++
		visitLimit := 1
		if lane == importSourceLaneSingle {
			visitLimit = 2
		}
		if len(g.queues[lane]) == 0 || g.visitGrants >= visitLimit {
			g.deficit[lane] = 0
			g.advanceVisitLocked(lane)
		} else if g.deficit[lane] < g.estimateLocked(lane) {
			g.advanceVisitLocked(lane)
		}
		g.active = w
		go g.grant(w)
		return
	}
}

func (g *importSourceRequestGate) grant(w *importSourceGateWaiter) {
	g.mu.Lock()
	if g.active != w {
		g.mu.Unlock()
		return
	}
	next := g.next
	if g.retryUntil.After(next) {
		next = g.retryUntil
	}
	g.mu.Unlock()

	if delay := time.Until(next); delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-w.ctx.Done():
			timer.Stop()
			g.cancelWaiter(w)
			return
		case <-timer.C:
		}
	}

	g.mu.Lock()
	if g.active != w {
		g.mu.Unlock()
		return
	}
	if err := w.ctx.Err(); err != nil {
		g.mu.Unlock()
		g.cancelWaiter(w)
		return
	}
	interval := g.interval
	if interval <= 0 {
		interval = importSourceRequestInterval
	}
	g.next = time.Now().Add(interval)
	if w.lane == importSourceLaneSingle {
		g.batchSinceSingle = 0
	} else if g.batchSinceSingle < 2 {
		g.batchSinceSingle++
	}
	close(w.ready)
	g.mu.Unlock()
}

func (g *importSourceRequestGate) release(status int, retryAfter string) {
	g.releaseMeasured(status, retryAfter, 0)
}

// releaseMeasured records only time spent in the actual provider GET, not
// time waiting in the local scheduler. The EWMA continuously recalibrates the
// service weights as upstream latency changes.
func (g *importSourceRequestGate) releaseMeasured(status int, retryAfter string, elapsed time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	w := g.active
	if w == nil {
		return
	}
	if status == http.StatusTooManyRequests {
		until := importSourceRetryDeadline(retryAfter, time.Now())
		if until.After(g.retryUntil) {
			g.retryUntil = until
		}
	}
	if elapsed > 0 {
		if elapsed < time.Microsecond {
			elapsed = time.Microsecond
		}
		previous := g.latencyEWMA[w.lane]
		if previous <= 0 {
			g.latencyEWMA[w.lane] = elapsed
		} else {
			g.latencyEWMA[w.lane] = (7*previous + elapsed) / 8
		}
	}
	if len(g.queues[w.lane]) == 0 {
		g.deficit[w.lane] = 0
	}
	g.active = nil
	g.dispatchLocked()
}

func importSourceRetryDeadline(value string, now time.Time) time.Time {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		maxSeconds := int64((time.Duration(1<<63 - 1)) / time.Second)
		if seconds <= maxSeconds {
			return now.Add(time.Duration(seconds) * time.Second)
		}
	}
	if date, err := http.ParseTime(value); err == nil {
		if date.After(now) {
			return date
		}
		return now
	}
	return now.Add(importSourceDefaultCooldown)
}
