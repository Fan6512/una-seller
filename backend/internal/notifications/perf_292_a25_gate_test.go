package notifications

import (
	"context"
	"errors"
	"math/rand"
	"slices"
	"sync"
	"testing"
	"time"
)

// Synthetic, process-local contention gate. Not an authorization mechanism
// or a replacement for any PG lock. Waiting consumes the original ingress
// slot. A grant atomically reserves all known conflicting keys before Acquire.
type a25Waiter struct {
	mask    uint8
	ready   chan struct{}
	granted bool
}

type a25Gate struct {
	mu         sync.Mutex
	used       uint8
	active     int
	activePeak int
	queue      []*a25Waiter
	peak       int
}

func a25Mask(mode, kind string, e a2Event) uint8 {
	if mode == "global" {
		return 1
	}
	// The synthetic resource identity has an immutable bucket. All new
	// jobs also update an exact application guard.
	mask := uint8(1 << (e.bucket - 1))
	if kind != "merge" {
		mask |= uint8(1 << (e.app + 1))
	}
	return mask
}

func (g *a25Gate) dispatch() {
	for g.active < a2HotPool {
		index := -1
		var earlier uint8
		// Do not bypass earlier conflicting waiters. Independent keys may
		// proceed without holding a partial grant or blocking a connection.
		for i, w := range g.queue {
			if w.mask&(g.used|earlier) == 0 {
				index = i
				break
			}
			earlier |= w.mask
		}
		if index == -1 {
			return
		}
		w := g.queue[index]
		g.queue = append(g.queue[:index], g.queue[index+1:]...)
		g.used |= w.mask
		g.active++
		g.activePeak = max(g.activePeak, g.active)
		w.granted = true
		close(w.ready)
	}
}

func (g *a25Gate) release(mask uint8) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.used &^= mask
	g.active--
	g.dispatch()
}

func (g *a25Gate) acquire(ctx context.Context, mask uint8) (func(), error) {
	if mask == 0 {
		return nil, errors.New("A2.5 empty contention key")
	}
	g.mu.Lock()
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
		return nil, err
	}
	if g.active+len(g.queue) >= a2HotSlots {
		g.mu.Unlock()
		return nil, errA2PoolGate
	}
	w := &a25Waiter{mask: mask, ready: make(chan struct{})}
	g.queue = append(g.queue, w)
	g.dispatch()
	g.peak = max(g.peak, len(g.queue))
	g.mu.Unlock()
	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			g.release(mask)
			return nil, err
		}
		var once sync.Once
		return func() { once.Do(func() { g.release(mask) }) }, nil
	case <-ctx.Done():
		g.mu.Lock()
		if w.granted {
			g.used &^= mask
			g.active--
		} else {
			for i, queued := range g.queue {
				if queued == w {
					g.queue = append(g.queue[:i], g.queue[i+1:]...)
					break
				}
			}
		}
		g.dispatch()
		g.mu.Unlock()
		return nil, ctx.Err()
	}
}

// Exact PG wait-event names, not case-sensitive WAL% prefix matching.
func a25Class(kind, event string) string {
	switch {
	case kind == "IO" && event == "WalSync":
		return "wal_sync"
	case kind == "IO" && event == "WalWrite":
		return "wal_write"
	case kind == "IO":
		return "other_io"
	case kind == "Lock":
		return "lock"
	case kind == "LWLock":
		return "lwlock"
	default:
		return "other"
	}
}

// Preserve exact quotas per 20 arrivals while varying positions by seed.
// Each complete 20-hot-event group selects one slow event independently.
func a25Requests(seed int64, percent int, kind string) ([]a2Event, []bool) {
	rng := rand.New(rand.NewSource(seed + int64(percent)*1000))
	events := make([]a2Event, a2HotN)
	slow := make([]bool, a2HotN)
	var hot []int
	for start := 0; start < len(events); start += 20 {
		buckets := make([]int, 20)
		for i := range buckets {
			buckets[i] = 1
			if i < (100-percent)/5 {
				buckets[i] = 2
			}
		}
		rng.Shuffle(len(buckets), func(i, j int) { buckets[i], buckets[j] = buckets[j], buckets[i] })
		for j, b := range buckets {
			i := start + j
			app, resource := 1, 100*b+i%31
			if kind != "merge" {
				resource = 10000 + i
			}
			if kind == "cross" {
				app = b
			}
			events[i] = a2Event{app, b, resource, 1000 + i}
			if b == 1 {
				hot = append(hot, i)
			}
		}
	}
	for i := 0; i+20 <= len(hot); i += 20 {
		slow[hot[i+rng.Intn(20)]] = true
	}
	return events, slow
}

func TestPERFB1A292A25Contracts(t *testing.T) {
	for _, c := range []struct {
		kind, event, want string
	}{
		{"IO", "WalSync", "wal_sync"},
		{"IO", "WalWrite", "wal_write"},
		{"IO", "DataFileRead", "other_io"},
		{"Lock", "advisory", "lock"},
		{"LWLock", "WALWrite", "lwlock"},
		{"", "", "other"},
	} {
		if got := a25Class(c.kind, c.event); got != c.want {
			t.Fatalf("A2.5 wait classifier %q/%q: %s", c.kind, c.event, got)
		}
	}
	for _, percent := range []int{80, 95} {
		a, sa := a25Requests(29251, percent, "merge")
		b, sb := a25Requests(29251, percent, "merge")
		c, sc := a25Requests(29252, percent, "merge")
		if !slices.Equal(a, b) || !slices.Equal(sa, sb) || slices.Equal(a, c) || slices.Equal(sa, sc) {
			t.Fatal("A2.5 seed reproducibility or variation failed")
		}
		for _, seed := range []int64{29251, 29252} {
			events, slow := a25Requests(seed, percent, "cross")
			var hot, injected int
			for i, e := range events {
				if e.bucket == 1 {
					hot++
				}
				if slow[i] {
					if e.bucket != 1 {
						t.Fatal("A2.5 injected cold event")
					}
					injected++
				}
				if e.app != e.bucket {
					t.Fatal("A2.5 cross-app identity wrong")
				}
			}
			if hot != a2HotN*percent/100 || injected != hot/20 {
				t.Fatal("A2.5 exact load quota mismatch")
			}
		}
	}
	for _, tc := range []struct {
		name, mode, kind string
		cold             a2Event
		independent      bool
	}{
		{"global", "global", "merge", a2Event{1, 2, 4, 2}, false},
		{"merge", "domain", "merge", a2Event{1, 2, 4, 2}, true},
		{"same_app", "domain", "new", a2Event{1, 2, 100, 2}, false},
		{"cross_app", "domain", "cross", a2Event{2, 2, 100, 2}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &a25Gate{}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			hotMask := a25Mask(tc.mode, tc.kind, a2Event{1, 1, 1, 2})
			coldMask := a25Mask(tc.mode, tc.kind, tc.cold)
			leader, err := g.acquire(ctx, hotMask)
			if err != nil {
				t.Fatal(err)
			}
			defer leader()
			type result struct {
				release func()
				err     error
			}
			start := func(ctx context.Context, mask uint8) <-chan result {
				ch := make(chan result, 1)
				go func() {
					release, err := g.acquire(ctx, mask)
					ch <- result{release, err}
				}()
				return ch
			}
			waitState := func(active, queued int) {
				t.Helper()
				for {
					g.mu.Lock()
					ok := g.active == active && len(g.queue) == queued
					g.mu.Unlock()
					if ok {
						return
					}
					select {
					case <-ctx.Done():
						t.Fatalf("A2.5 missing state active=%d queued=%d", active, queued)
					case <-time.After(time.Millisecond):
					}
				}
			}
			get := func(ch <-chan result) result {
				t.Helper()
				select {
				case r := <-ch:
					return r
				case <-ctx.Done():
					t.Fatal("A2.5 missing gate result")
					return result{}
				}
			}
			waitCtx, stop := context.WithCancel(ctx)
			defer stop()
			hot := start(waitCtx, hotMask)
			waitState(1, 1)
			cold := start(ctx, coldMask)
			if tc.independent {
				waitState(2, 1)
				r := get(cold)
				if r.err != nil || r.release == nil {
					t.Fatalf("A2.5 independent key not granted: %v", r.err)
				}
				r.release()
				r.release()
			} else {
				waitState(1, 2)
			}
			stop()
			if r := get(hot); !errors.Is(r.err, context.Canceled) || r.release != nil {
				t.Fatalf("A2.5 canceled waiter result: %v", r.err)
			}
			leader()
			if !tc.independent {
				r := get(cold)
				if r.err != nil || r.release == nil {
					t.Fatalf("A2.5 blocked domain failed after release: %v", r.err)
				}
				r.release()
			}
			waitState(0, 0)
			if g.used != 0 {
				t.Fatal("A2.5 leaked key")
			}
			t.Logf("A25 contract_case=%s independent=%t cancellation=PASS release=PASS", tc.name, tc.independent)
		})
	}
	t.Log("A25 contracts classification=PASS seeded_quotas=PASS atomic_keys=PASS cancellation=PASS independent_progress=PASS")
}
