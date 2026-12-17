package notifications

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// D2 specializes the C lifecycle to the same-app new-task fixture.
// Both buckets share one exact application guard. All accepted members
// own a slot through their terminal result, including running batches.
type a25D2Ticket struct {
	member a25DMember
	index  int
	slow   bool
	joined time.Time
	done   chan a25D2Result
}

type a25D2Result struct {
	result a25Result
	batch  int
	size   int
}

type a25D2Stat struct {
	id        int
	bucket    int
	size      int
	attempted bool
	confirmed bool
	elapsed   time.Duration
}

type a25D2Execute func([]*a25D2Ticket) ([]a25Result, a25DOutcome)

type a25D2Gate struct {
	mu      sync.Mutex
	queues  [2][]*a25D2Ticket
	limit   int
	execute a25D2Execute
	total   int
	running int
	next    int
	peak    int
	waitMax int
	serial  int
	stats   []a25D2Stat
}

func (g *a25D2Gate) prune() {
	for b := range g.queues {
		q := g.queues[b]
		live := q[:0]
		for _, w := range q {
			if w.member.ctx.Err() != nil {
				g.total--
				w.done <- a25D2Result{result: a25Result{a2HotResult: a2HotResult{kind: "deadline", queue: time.Since(w.joined)}}}
			} else {
				live = append(live, w)
			}
		}
		clear(q[len(live):])
		g.queues[b] = live
	}
}

// Called with mu held. Never waits for future arrivals to fill a batch.
// The other ready domain gets the next turn, not a hard reserved slot.
func (g *a25D2Gate) dispatch() {
	g.prune()
	if g.running != 0 {
		return
	}
	b := g.next
	if len(g.queues[b]) == 0 {
		b = 1 - b
	}
	if len(g.queues[b]) == 0 {
		return
	}
	ready := make([]a25DMember, len(g.queues[b]))
	for i, w := range g.queues[b] {
		ready[i] = w.member
	}
	n := a25DSelect(ready, g.limit)
	if n == 0 {
		// Cancellation raced with selection. The caller's cancellation
		// path or the next dispatch removes it; never start a later batch
		// ahead of a live FIFO head.
		return
	}
	batch := append([]*a25D2Ticket(nil), g.queues[b][:n]...)
	clear(g.queues[b][:n])
	g.queues[b] = g.queues[b][n:]
	g.running = n
	g.next = 1 - b
	g.serial++
	id := g.serial
	go g.run(id, b, batch)
}

func (g *a25D2Gate) run(id, bucket int, batch []*a25D2Ticket) {
	start := time.Now()
	results, outcome := g.execute(batch)
	elapsed := time.Since(start)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stats = append(g.stats, a25D2Stat{id: id, bucket: bucket + 1, size: len(batch), attempted: outcome.commitAttempted, confirmed: outcome.confirmed, elapsed: elapsed})
	for i, w := range batch {
		r := results[i]
		r.queue = start.Sub(w.joined)
		w.done <- a25D2Result{result: r, batch: id, size: len(batch)}
	}
	g.total -= len(batch)
	g.running = 0
	g.dispatch()
}

func (g *a25D2Gate) join(w *a25D2Ticket) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if (g.limit != 1 && g.limit != 2 && g.limit != 4) || w.member.event.app != 1 || w.member.event.bucket < 1 || w.member.event.bucket > 2 {
		return errors.New("A2.5-D2 invalid same-app fixture")
	}
	if err := w.member.ctx.Err(); err != nil {
		return err
	}
	g.prune()
	if g.total >= a2HotSlots {
		return errA24IngressFull
	}
	w.joined = time.Now()
	b := w.member.event.bucket - 1
	g.queues[b] = append(g.queues[b], w)
	g.total++
	g.peak = max(g.peak, g.total)
	g.dispatch()
	g.waitMax = max(g.waitMax, len(g.queues[0])+len(g.queues[1]))
	return nil
}

func (g *a25D2Gate) wait(w *a25D2Ticket) a25D2Result {
	select {
	case r := <-w.done:
		return r
	case <-w.member.ctx.Done():
		g.mu.Lock()
		b := w.member.event.bucket - 1
		for i, queued := range g.queues[b] {
			if queued == w {
				g.queues[b] = slicesDeleteTicket(g.queues[b], i)
				g.total--
				g.dispatch()
				g.mu.Unlock()
				return a25D2Result{result: a25Result{a2HotResult: a2HotResult{kind: "deadline", queue: time.Since(w.joined)}}}
			}
		}
		g.mu.Unlock()
		// Already granted or completed: no early release or speculative
		// failure. D1 cancels/rolls back or reports the actual outcome.
		return <-w.done
	}
}

func slicesDeleteTicket(q []*a25D2Ticket, i int) []*a25D2Ticket {
	copy(q[i:], q[i+1:])
	q[len(q)-1] = nil
	return q[:len(q)-1]
}

func a25D2Check(t *testing.T, g *a25D2Gate, total, running int) {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.total != total || g.running != running || g.total != g.running+len(g.queues[0])+len(g.queues[1]) ||
		g.total < 0 || g.total > a2HotSlots || g.running < 0 || g.running > g.limit || g.peak > a2HotSlots {
		t.Fatalf("A2.5-D2 lifecycle total=%d running=%d queued=%d/%d peak=%d", g.total, g.running, len(g.queues[0]), len(g.queues[1]), g.peak)
	}
}

func TestPERFB1A292A25D2Scheduler(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := make(chan []*a25D2Ticket, 8)
	release := make(chan struct{}, 8)
	g := &a25D2Gate{limit: 4, execute: func(batch []*a25D2Ticket) ([]a25Result, a25DOutcome) {
		started <- batch
		select {
		case <-release:
		case <-ctx.Done():
		}
		results := make([]a25Result, len(batch))
		for i := range results {
			results[i].kind = "ack"
		}
		return results, a25DOutcome{commitAttempted: true, confirmed: true}
	}}
	makeTicket := func(c context.Context, bucket, index int) *a25D2Ticket {
		return &a25D2Ticket{member: a25DMember{c, a2Event{1, bucket, 100 + index, 1}}, index: index, done: make(chan a25D2Result, 1)}
	}
	join := func(w *a25D2Ticket) {
		t.Helper()
		if err := g.join(w); err != nil {
			t.Fatal(err)
		}
	}
	next := func(bucket, size int) {
		t.Helper()
		select {
		case batch := <-started:
			if len(batch) != size || batch[0].member.event.bucket != bucket {
				t.Fatalf("A2.5-D2 unexpected batch bucket=%d size=%d", batch[0].member.event.bucket, len(batch))
			}
		case <-ctx.Done():
			t.Fatal("A2.5-D2 scheduler did not dispatch")
		}
	}
	leader := makeTicket(ctx, 1, 0)
	join(leader)
	next(1, 1) // no waiting for future arrivals
	var hot []*a25D2Ticket
	for i := 1; i <= 5; i++ {
		w := makeTicket(ctx, 1, i)
		join(w)
		hot = append(hot, w)
	}
	cold := makeTicket(ctx, 2, 6)
	join(cold)
	cancelCtx, stop := context.WithCancel(ctx)
	defer stop()
	aborted := makeTicket(cancelCtx, 2, 7)
	join(aborted)
	a25D2Check(t, g, 8, 1)
	if err := g.join(makeTicket(ctx, 2, 8)); !errors.Is(err, errA24IngressFull) {
		t.Fatalf("A2.5-D2 ninth slot: %v", err)
	}
	stop()
	if r := g.wait(aborted); r.result.kind != "deadline" || r.batch != 0 {
		t.Fatal("A2.5-D2 canceled queued member not released")
	}
	a25D2Check(t, g, 7, 1)
	release <- struct{}{}
	next(2, 1)
	if r := g.wait(leader); r.size != 1 || r.result.kind != "ack" {
		t.Fatal("A2.5-D2 single result mismatch")
	}
	release <- struct{}{}
	next(1, 4)
	if r := g.wait(cold); r.size != 1 || r.result.kind != "ack" {
		t.Fatal("A2.5-D2 cold turn result mismatch")
	}
	release <- struct{}{}
	next(1, 1)
	for _, w := range hot[:4] {
		if r := g.wait(w); r.size != 4 || r.result.kind != "ack" {
			t.Fatal("A2.5-D2 batch member result mismatch")
		}
	}
	release <- struct{}{}
	if r := g.wait(hot[4]); r.size != 1 || r.result.kind != "ack" {
		t.Fatal("A2.5-D2 tail batch result mismatch")
	}
	a25D2Check(t, g, 0, 0)
	if len(g.stats) != 4 || g.peak != 8 {
		t.Fatal("A2.5-D2 scheduler evidence mismatch")
	}
	t.Log("A25D2 scheduler no_fill_wait=PASS total_bound=PASS cold_turn=PASS prefix_cap=PASS queued_cancel=PASS full_reject=PASS drain=PASS")
}

func TestPERFB1A292A25D2RunningCancel(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	memberCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{})
	finished := make(chan struct{})
	g := &a25D2Gate{limit: 4, execute: func(batch []*a25D2Ticket) ([]a25Result, a25DOutcome) {
		close(started)
		select {
		case <-finished:
		case <-ctx.Done():
		}
		return []a25Result{{a2HotResult: a2HotResult{kind: "deadline"}}}, a25DOutcome{}
	}}
	w := &a25D2Ticket{member: a25DMember{memberCtx, a2Event{1, 1, 100, 1}}, done: make(chan a25D2Result, 1)}
	if err := g.join(w); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("A2.5-D2 running member not dispatched")
	}
	cancel()
	observed := make(chan a25D2Result, 1)
	go func() { observed <- g.wait(w) }()
	// An in-flight cancellation is not an early negative acknowledgement.
	select {
	case <-observed:
		t.Fatal("A2.5-D2 running member released before actual outcome")
	case <-time.After(10 * time.Millisecond):
	}
	a25D2Check(t, g, 1, 1)
	close(finished)
	select {
	case r := <-observed:
		if r.batch != 1 || r.result.kind != "deadline" {
			t.Fatal("A2.5-D2 running cancellation result mismatch")
		}
	case <-ctx.Done():
		t.Fatal("A2.5-D2 running cancellation did not drain")
	}
	a25D2Check(t, g, 0, 0)
	t.Log("A25D2 running_cancel no_early_release=PASS actual_outcome=PASS drain=PASS")
}
