package notifications

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// Stage-4 candidate only. The original 8 HTTP slots bound the lifecycle;
// these are execution permits within those slots, not an additional queue.
// The limit is an isolated experiment parameter, not a production budget.
type d1ExecutionGate struct {
	mu      sync.Mutex
	limit   int
	active  map[string]bool
	waiting []*d1ExecutionWaiter
}

type d1ExecutionWaiter struct {
	domain  string
	ready   chan struct{}
	granted bool // guarded by gate.mu
}

func newD1ExecutionGate(limit int) *d1ExecutionGate {
	return &d1ExecutionGate{limit: limit, active: make(map[string]bool)}
}

func (g *d1ExecutionGate) dispatchLocked() {
	for i := 0; i < len(g.waiting) && len(g.active) < g.limit; {
		w := g.waiting[i]
		if g.active[w.domain] {
			i++
			continue
		}
		g.waiting = append(g.waiting[:i], g.waiting[i+1:]...)
		g.active[w.domain] = true
		w.granted = true
		close(w.ready)
	}
}

func (g *d1ExecutionGate) release(domain string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.active, domain)
	g.dispatchLocked()
}

func (g *d1ExecutionGate) acquire(ctx context.Context, domain string) (func(), error) {
	g.mu.Lock()
	if ctx.Err() != nil {
		g.mu.Unlock()
		return nil, ctx.Err()
	}
	if len(g.active)+len(g.waiting) >= 8 {
		g.mu.Unlock()
		return nil, ErrCapacity
	}
	w := &d1ExecutionWaiter{domain: domain, ready: make(chan struct{})}
	g.waiting = append(g.waiting, w)
	g.dispatchLocked()
	g.mu.Unlock()
	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			g.release(domain)
			return nil, err
		}
		return func() { g.release(domain) }, nil
	case <-ctx.Done():
		g.mu.Lock()
		if w.granted {
			delete(g.active, domain)
		} else {
			for i, other := range g.waiting {
				if other == w {
					g.waiting = append(g.waiting[:i], g.waiting[i+1:]...)
					break
				}
			}
		}
		g.dispatchLocked()
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

// A process-local hint cannot observe release by another PostgreSQL writer.
// Reserve time for the sole retry instead of probing twice in rapid succession.
// This is an isolation policy, not a new timeout or a production SLA.
const d1RerouteMaxDelay = 100 * time.Millisecond

type d1Reroute struct{ domain string }

func (d1Reroute) Error() string { return "candidate resource busy: reroute after rollback" }

type d1ScheduledSink struct {
	inner Sink
	gate  *d1ExecutionGate
}

func (s *d1ScheduledSink) Enqueue(ctx context.Context, event Event) error {
	// No mandatory database hint lookup, and no permanent alias cache.
	domain := "alias:" + event.ApplicationID + ":" + event.UserID
	for attempt := 0; attempt < 2; attempt++ {
		d1TraceStage(ctx, "execution_wait")
		release, err := s.gate.acquire(ctx, domain)
		if err != nil {
			return err
		}
		err = func() error {
			defer release()
			d1TraceStage(ctx, "execution_granted")
			return s.inner.Enqueue(ctx, event)
		}()
		var reroute d1Reroute
		// Only the real sink's confirmed rollback can surface this type.
		// UNKNOWN, auth errors and committed results never enter this path.
		if attempt != 0 || !errors.As(err, &reroute) {
			return err
		}
		domain = reroute.domain
		// Release happened above. Leave at least two thirds of the remaining
		// request budget for execution/commit, and never extend the deadline.
		delay := d1RerouteMaxDelay
		if deadline, ok := ctx.Deadline(); ok {
			delay = min(delay, time.Until(deadline)/3)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ErrCapacity
}

// Factory is intentionally absent from API startup. It shares the real
// candidate admission/proof transaction and production receiver's parser.
func newD1ScheduledReceiver(appID, token string, inbox PostgresInbox, executionLimit int) (http.Handler, error) {
	if executionLimit < 1 || executionLimit > 8 {
		return nil, ErrB1BInvalidInput
	}
	sink := &d1ScheduledSink{inner: &d1WebhookSink{inbox: inbox, tryResource: true},
		gate: newD1ExecutionGate(executionLimit)}
	return newD1Receiver(appID, token, sink)
}

// A late confirmed commit is not a successful HTTP decision. Do not change
// the durable proof or label the underlying transaction as rolled back.
type d1DeadlineResponse struct {
	http.ResponseWriter
	ctx context.Context
}

func (w *d1DeadlineResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *d1DeadlineResponse) WriteHeader(code int) {
	deadline, bounded := w.ctx.Deadline()
	if code == http.StatusOK && (w.ctx.Err() != nil || (bounded && !time.Now().Before(deadline))) {
		code = http.StatusServiceUnavailable
		d1TraceStage(w.ctx, "committed_no_ack")
	}
	w.ResponseWriter.WriteHeader(code)
}
