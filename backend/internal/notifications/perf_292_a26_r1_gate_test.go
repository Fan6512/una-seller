package notifications

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// Experiment estimates are distinct from hard caps. The synthetic
// injection-selection bit is deliberately not a scheduler input.
const a26R1AcquireEstimate = 20 * time.Millisecond
const a26R1PrepareEstimate = 100 * time.Millisecond

func a26R1Reserve(p a26BPolicy, acquire bool) time.Duration {
	need := a26R1PrepareEstimate + p.commit + p.ack
	if acquire {
		need += a26R1AcquireEstimate
	}
	return need
}

func a26R1WaitContext(ctx context.Context, p a26BPolicy) (context.Context, context.CancelFunc) {
	d, ok := ctx.Deadline()
	if !ok || !p.valid() {
		child, cancel := context.WithCancel(ctx)
		cancel()
		return child, cancel
	}
	return context.WithDeadline(ctx, d.Add(-a26R1Reserve(p, true)))
}

var errA26R1BackgroundBusy = errors.New("R1 background intent already registered")

// Local fixed-app prototype. The existing single background actor has
// one intent, not a queue of requests. Foreground still owns eight
// lifecycle slots and retains C's bucket FIFO / round-robin grants.
// A pending eligible background drains existing grants before acquiring
// a work connection. PostgreSQL remains authoritative across processes.
type a26R1Gate struct {
	c     a25CGate
	bg    *a25CWaiter
	trace *a26R2Trace
}

func (g *a26R1Gate) dispatch() {
	if g.bg == nil {
		g.c.dispatch()
		return
	}
	if !g.bg.granted && g.c.active == 0 {
		g.bg.granted = true
		if g.trace != nil {
			g.trace.add(g, "grant", g.trace.live[g.bg])
		}
		close(g.bg.ready)
	}
}

func (g *a26R1Gate) join(ctx context.Context, bucket int, background bool) (*a25CWaiter, error) {
	return g.joinID(ctx, bucket, background, 0)
}

func (g *a26R1Gate) joinID(ctx context.Context, bucket int, background bool, id int) (*a25CWaiter, error) {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		if g.trace != nil {
			g.trace.add(g, "reject_cancelled", id)
		}
		return nil, err
	}
	if background {
		if g.bg != nil {
			if g.trace != nil {
				g.trace.add(g, "reject_background", id)
			}
			return nil, errA26R1BackgroundBusy
		}
		w := &a25CWaiter{bucket: -1, ready: make(chan struct{})}
		g.bg = w
		if g.trace != nil {
			g.trace.live[w] = id
			g.trace.add(g, "join", id)
		}
		g.dispatch()
		return w, nil
	}
	if bucket < 1 || bucket > 2 {
		return nil, errors.New("R1 invalid bucket")
	}
	if g.c.total >= a2HotSlots {
		if g.trace != nil {
			g.trace.add(g, "reject_full", id)
		}
		return nil, errA24IngressFull
	}
	w := &a25CWaiter{bucket: bucket - 1, mask: uint8(1 << (bucket - 1)), ready: make(chan struct{})}
	g.c.total++
	g.c.counts[w.bucket]++
	g.c.domainPeak[w.bucket] = max(g.c.domainPeak[w.bucket], g.c.counts[w.bucket])
	g.c.peak = max(g.c.peak, g.c.total)
	g.c.queues[w.bucket] = append(g.c.queues[w.bucket], w)
	if g.trace != nil {
		g.trace.live[w] = id
		g.trace.add(g, "join", id)
	}
	g.dispatch()
	g.c.waitPeak = max(g.c.waitPeak, len(g.c.queues[0])+len(g.c.queues[1]))
	return w, nil
}

func (g *a26R1Gate) remove(w *a25CWaiter, action string) {
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	if w.bucket == -1 {
		if g.bg != w {
			panic("R1 background ownership lost")
		}
		g.bg = nil
		if g.trace != nil {
			id := g.trace.live[w]
			delete(g.trace.live, w)
			g.trace.add(g, action, id)
		}
		// Give already queued foreground work an opportunity before
		// another background intent can be registered.
		g.dispatch()
		return
	}
	if w.granted {
		g.c.used &^= w.mask
		g.c.active--
	} else {
		for i, pending := range g.c.queues[w.bucket] {
			if pending == w {
				g.c.queues[w.bucket] = append(g.c.queues[w.bucket][:i], g.c.queues[w.bucket][i+1:]...)
				break
			}
		}
	}
	g.c.total--
	g.c.counts[w.bucket]--
	if g.trace != nil {
		id := g.trace.live[w]
		delete(g.trace.live, w)
		g.trace.add(g, action, id)
	}
	g.dispatch()
}

func (g *a26R1Gate) wait(ctx context.Context, w *a25CWaiter) (func(), error) {
	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			g.remove(w, "cancel")
			return nil, err
		}
		var once sync.Once
		return func() { once.Do(func() { g.remove(w, "release") }) }, nil
	case <-ctx.Done():
		g.remove(w, "cancel")
		return nil, ctx.Err()
	}
}

func a26R1GateState(t *testing.T, g *a26R1Gate, active, total int, bg, granted bool) {
	t.Helper()
	a25CState(t, &g.c, active, total)
	g.c.mu.Lock()
	defer g.c.mu.Unlock()
	if (g.bg != nil) != bg || (g.bg != nil && g.bg.granted != granted) || (granted && active != 0) {
		t.Fatal("R1 background lifecycle mismatch")
	}
}

func TestPERFB1A292A26R1Gate(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	g := &a26R1Gate{}
	join := func(bucket int, bg bool) *a25CWaiter {
		t.Helper()
		w, err := g.join(ctx, bucket, bg)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	wait := func(w *a25CWaiter) func() {
		t.Helper()
		release, err := g.wait(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	hot := wait(join(1, false))
	bg := join(0, true)
	if _, err := g.join(ctx, 0, true); !errors.Is(err, errA26R1BackgroundBusy) {
		t.Fatal("R1 second background admitted")
	}
	cold := join(2, false)
	var queued []*a25CWaiter
	for i := 0; i < 6; i++ {
		queued = append(queued, join(1, false))
	}
	a26R1GateState(t, g, 1, 8, true, false)
	if _, err := g.join(ctx, 2, false); !errors.Is(err, errA24IngressFull) {
		t.Fatal("R1 ninth foreground admitted")
	}
	hot()
	bgRelease := wait(bg)
	a26R1GateState(t, g, 0, 7, true, true)
	bgRelease()
	bgRelease()
	coldRelease := wait(cold)
	hotRelease := wait(queued[0])
	a26R1GateState(t, g, 2, 7, false, false)
	// A new background must drain already granted foreground rather
	// than preempt it; cancellation resumes the foreground queue.
	bg = join(0, true)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.wait(cancelled, bg); !errors.Is(err, context.Canceled) {
		t.Fatal("R1 pending background not cancelled")
	}
	coldRelease()
	hotRelease()
	for _, w := range queued[1:] {
		wait(w)()
	}
	a26R1GateState(t, g, 0, 0, false, false)
	bg = join(0, true)
	cold = join(2, false)
	if _, err := g.wait(cancelled, bg); !errors.Is(err, context.Canceled) {
		t.Fatal("R1 granted background not cancelled")
	}
	wait(cold)()
	a26R1GateState(t, g, 0, 0, false, false)
	t.Log("A26R1 gate foreground8=PASS single_background=PASS drain=PASS foreground_resume=PASS cancel_pending_and_granted=PASS")
}

func TestPERFB1A292A26R1Reserve(t *testing.T) {
	p, _ := a26F4Policy("reuse", "webhook")
	ctx, cancel := context.WithTimeout(context.Background(), ackBudget)
	defer cancel()
	d, _ := ctx.Deadline()
	need := a26R1Reserve(*p, true)
	if need != 250*time.Millisecond || a26R1Reserve(*p, false) != 230*time.Millisecond {
		t.Fatal("R1 unexpected estimate")
	}
	child, stop := a26R1WaitContext(ctx, *p)
	got, _ := child.Deadline()
	stop()
	if !got.Equal(d.Add(-need)) || ctx.Err() != nil {
		t.Fatal("R1 absolute grant cutoff")
	}
	if !a26BEnough(ctx, d.Add(-need), need) || a26BEnough(ctx, d.Add(-need+time.Nanosecond), need) ||
		a26BEnough(ctx, d.Add(-120*time.Millisecond), p.commit+p.ack) {
		t.Fatal("R1 reserve boundary")
	}
	phase, done := a26Phase(ctx, p.prepare, p.commit+p.ack)
	got, _ = phase.Deadline()
	done()
	if got.After(d.Add(-(p.commit + p.ack))) || got.After(time.Now().Add(p.prepare)) {
		t.Fatal("R1 hard cap or commit reserve violated")
	}
	t.Log("A26R1 reserve estimate_distinct=PASS latest_grant=150ms hard_caps=PASS absolute_commit_reserve=PASS")
}
