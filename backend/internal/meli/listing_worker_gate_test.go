package meli

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestListingWorkerRequestGateBoundsConcurrencyAndPacesStarts(t *testing.T) {
	gate := newListingWorkerRequestGate(25*time.Millisecond, 2)
	const count = 5
	var active, maxActive atomic.Int32
	starts := make(chan time.Time, count)
	var workers sync.WaitGroup
	for i := 0; i < count; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			release, _, err := gate.acquire(context.Background())
			if err != nil {
				t.Errorf("acquire: %v", err)
				return
			}
			current := active.Add(1)
			for previous := maxActive.Load(); current > previous && !maxActive.CompareAndSwap(previous, current); previous = maxActive.Load() {
			}
			starts <- time.Now()
			time.Sleep(70 * time.Millisecond)
			active.Add(-1)
			release()
		}()
	}
	workers.Wait()
	close(starts)
	if got := maxActive.Load(); got > 2 {
		t.Fatalf("max concurrent requests = %d, want <=2", got)
	}
	ordered := make([]time.Time, 0, count)
	for started := range starts { ordered = append(ordered, started) }
	for i := 1; i < len(ordered); i++ {
		if ordered[i].Sub(ordered[i-1]) < 20*time.Millisecond {
			t.Fatalf("request starts were too close: %s", ordered[i].Sub(ordered[i-1]))
		}
	}
}

func TestListingWorkerRequestGateSharedCooldownAndCancellation(t *testing.T) {
	gate := newListingWorkerRequestGate(10*time.Millisecond, 2)
	gate.cooldown("0.08")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := gate.acquire(ctx); err == nil {
		t.Fatal("request started during shared cooldown despite cancellation")
	}
	gate2 := newListingWorkerRequestGate(10*time.Millisecond, 2)
	gate2.cooldown("0.05")
	started := time.Now()
	release, waited, err := gate2.acquire(context.Background())
	if err != nil { t.Fatal(err) }
	release()
	if waited < 40*time.Millisecond || time.Since(started) < 40*time.Millisecond {
		t.Fatalf("shared cooldown not applied: waited=%s", waited)
	}
}
