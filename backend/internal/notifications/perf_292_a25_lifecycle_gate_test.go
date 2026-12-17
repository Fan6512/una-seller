package notifications

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// One synthetic lifecycle slot is owned from admission through cancellation
// or completion. There is no additional ingress or pending-request queue.
// The gate never preempts a granted transaction; database locks are unchanged.
type a25CWaiter struct {
	bucket  int
	mask    uint8
	ready   chan struct{}
	granted bool
}

type a25CGate struct {
	mu         sync.Mutex
	queues     [2][]*a25CWaiter
	used       uint8
	active     int
	total      int
	next       int
	peak       int
	waitPeak   int
	activePeak int
	counts     [2]int
	domainPeak [2]int
	onGrant    func(*a25CWaiter)
}

func (g *a25CGate) dispatch() {
	for g.active < a2HotPool {
		b := g.next
		eligible := func(i int) bool {
			return len(g.queues[i]) != 0 && g.queues[i][0].mask&g.used == 0
		}
		if !eligible(b) {
			b = 1 - b
		}
		if !eligible(b) {
			return
		}
		w := g.queues[b][0]
		g.queues[b] = g.queues[b][1:]
		g.used |= w.mask
		g.active++
		g.activePeak = max(g.activePeak, g.active)
		g.next = 1 - b
		w.granted = true
		if g.onGrant != nil {
			g.onGrant(w)
		}
		close(w.ready)
	}
}

func (g *a25CGate) join(ctx context.Context, bucket int, mask uint8) (*a25CWaiter, error) {
	if bucket < 1 || bucket > 2 || mask == 0 {
		return nil, errors.New("A2.5-C invalid fixture key")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g.total >= a2HotSlots {
		return nil, errA24IngressFull
	}
	w := &a25CWaiter{bucket: bucket - 1, mask: mask, ready: make(chan struct{})}
	g.total++
	g.counts[w.bucket]++
	g.domainPeak[w.bucket] = max(g.domainPeak[w.bucket], g.counts[w.bucket])
	g.peak = max(g.peak, g.total)
	g.queues[w.bucket] = append(g.queues[w.bucket], w)
	g.dispatch()
	g.waitPeak = max(g.waitPeak, len(g.queues[0])+len(g.queues[1]))
	return w, nil
}

func (g *a25CGate) remove(w *a25CWaiter) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if w.granted {
		g.used &^= w.mask
		g.active--
	} else {
		for i, queued := range g.queues[w.bucket] {
			if queued == w {
				g.queues[w.bucket] = append(g.queues[w.bucket][:i], g.queues[w.bucket][i+1:]...)
				break
			}
		}
	}
	g.total--
	g.counts[w.bucket]--
	g.dispatch()
}

func (g *a25CGate) wait(ctx context.Context, w *a25CWaiter) (func(), error) {
	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			g.remove(w)
			return nil, err
		}
		var once sync.Once
		return func() { once.Do(func() { g.remove(w) }) }, nil
	case <-ctx.Done():
		g.remove(w)
		return nil, ctx.Err()
	}
}

func a25CState(t *testing.T, g *a25CGate, active, total int) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active != active || g.total != total || g.total != g.active+len(g.queues[0])+len(g.queues[1]) || g.total != g.counts[0]+g.counts[1] || g.counts[0] < 0 || g.counts[1] < 0 ||
		g.active > a2HotPool || g.total > a2HotSlots || (g.active == 0 && g.used != 0) {
		t.Fatalf("A2.5-C bad state active=%d total=%d queues=%d/%d keys=%d", g.active, g.total, len(g.queues[0]), len(g.queues[1]), g.used)
	}
}

func TestPERFB1A292A25CLifecycle(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	hot := a25Mask("domain", "new", a2Event{1, 1, 100, 1})
	cold := a25Mask("domain", "new", a2Event{1, 2, 101, 1})
	independent := a25Mask("domain", "cross", a2Event{2, 2, 102, 1})
	join := func(g *a25CGate, bucket int, mask uint8) *a25CWaiter {
		t.Helper()
		w, err := g.join(ctx, bucket, mask)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	wait := func(g *a25CGate, w *a25CWaiter) func() {
		t.Helper()
		release, err := g.wait(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	notGranted := func(w *a25CWaiter) {
		t.Helper()
		select {
		case <-w.ready:
			t.Fatal("A2.5-C conflicting waiter granted early")
		default:
		}
	}
	// Same Application: the cold queue wins the next turn only if it
	// already holds one of the eight slots. It is still serialized by app.
	g := &a25CGate{}
	leader := wait(g, join(g, 1, hot))
	h := join(g, 1, hot)
	c := join(g, 2, cold)
	notGranted(h)
	notGranted(c)
	a25CState(t, g, 1, 3)
	leader()
	coldRelease := wait(g, c)
	notGranted(h)
	a25CState(t, g, 1, 2)
	coldRelease()
	coldRelease()
	wait(g, h)()
	a25CState(t, g, 0, 0)
	// Independent App: work-conserving even while the hot head is blocked.
	g = &a25CGate{}
	leader = wait(g, join(g, 1, hot))
	h = join(g, 1, hot)
	c = join(g, 2, independent)
	coldRelease = wait(g, c)
	a25CState(t, g, 2, 3)
	notGranted(h)
	coldRelease()
	leader()
	wait(g, h)()
	a25CState(t, g, 0, 0)
	// Saturate all eight slots; no new cold request gets a ninth slot.
	g = &a25CGate{}
	leader = wait(g, join(g, 1, hot))
	var pending []*a25CWaiter
	for i := 1; i < a2HotSlots; i++ {
		pending = append(pending, join(g, 1, hot))
	}
	a25CState(t, g, 1, a2HotSlots)
	if _, err := g.join(ctx, 2, independent); !errors.Is(err, errA24IngressFull) {
		t.Fatalf("A2.5-C full gate result: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.wait(cancelled, pending[0]); !errors.Is(err, context.Canceled) {
		t.Fatalf("A2.5-C cancellation result: %v", err)
	}
	a25CState(t, g, 1, a2HotSlots-1)
	c = join(g, 2, independent)
	wait(g, c)()
	for _, w := range pending[1:] {
		if _, err := g.wait(cancelled, w); !errors.Is(err, context.Canceled) {
			t.Fatalf("A2.5-C queued cancellation: %v", err)
		}
	}
	leader()
	a25CState(t, g, 0, 0)
	// Expired after grant but before Acquire must release the full lifecycle.
	c = join(g, 2, independent)
	deadline, expire := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer expire()
	if _, err := g.wait(deadline, c); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("A2.5-C granted deadline: %v", err)
	}
	a25CState(t, g, 0, 0)
	if _, err := g.join(cancelled, 1, hot); !errors.Is(err, context.Canceled) {
		t.Fatalf("A2.5-C canceled ingress: %v", err)
	}
	// Concurrent offers cannot increase the lifecycle capacity. Keep all
	// accepted entries owned until the collection is complete.
	g = &a25CGate{}
	var wg sync.WaitGroup
	accepted := make(chan *a25CWaiter, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w, err := g.join(ctx, 1, hot)
			if err == nil {
				accepted <- w
			} else if !errors.Is(err, errA24IngressFull) {
				t.Errorf("A2.5-C concurrent admission: %v", err)
			}
		}()
	}
	wg.Wait()
	close(accepted)
	a25CState(t, g, 1, a2HotSlots)
	if len(accepted) != a2HotSlots {
		t.Fatal("A2.5-C concurrent accepted count mismatch")
	}
	for w := range accepted {
		if _, err := g.wait(cancelled, w); !errors.Is(err, context.Canceled) {
			t.Fatalf("A2.5-C concurrent cleanup: %v", err)
		}
	}
	a25CState(t, g, 0, 0)
	t.Log("A25C lifecycle total_bound=PASS full_reject=PASS round_robin=PASS independent_progress=PASS cancellation=PASS deadline=PASS idempotent_release=PASS concurrent_bound=PASS")
}
