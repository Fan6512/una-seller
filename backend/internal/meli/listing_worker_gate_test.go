package meli

import (
	"context"
	"errors"
	"sort"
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
	for started := range starts {
		ordered = append(ordered, started)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Before(ordered[j]) })
	for i := 1; i < len(ordered); i++ {
		if ordered[i].Sub(ordered[i-1]) < 20*time.Millisecond {
			t.Fatalf("request starts were too close: %s", ordered[i].Sub(ordered[i-1]))
		}
	}
}

func TestListingWorkerRequestGateSharedCooldownAndCancellation(t *testing.T) {
	gate := newListingWorkerRequestGate(10*time.Millisecond, 2)
	gate.cooldownFor(80 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := gate.acquire(ctx); err == nil {
		t.Fatal("request started during shared cooldown despite cancellation")
	}
	gate2 := newListingWorkerRequestGate(10*time.Millisecond, 2)
	gate2.cooldownFor(50 * time.Millisecond)
	started := time.Now()
	release, waited, err := gate2.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release()
	if waited < 40*time.Millisecond || time.Since(started) < 40*time.Millisecond {
		t.Fatalf("shared cooldown not applied: waited=%s", waited)
	}
}

func TestListingWorkerGateCancelledWaiterDoesNotReserveFutureSlot(t *testing.T) {
	gate := newListingWorkerRequestGate(50*time.Millisecond, 2)
	release, _, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release()
	gate.mu.Lock()
	next := gate.nextRequest
	gate.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if release, _, err := gate.acquire(ctx); err == nil {
		release()
		t.Fatal("cancelled request was admitted")
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if !gate.nextRequest.Equal(next) {
		t.Fatal("cancelled waiter consumed a pacing slot")
	}
}

func TestListingWorkerGateWaitCooldownCancelsBeforeClaim(t *testing.T) {
	gate := newListingWorkerRequestGate(time.Second, 2)
	gate.cooldownFor(time.Hour)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := gate.waitCooldown(ctx); err == nil {
		t.Fatal("cooldown wait ignored cancellation")
	}
}

func TestListingWorkerGateDefersClaimedRequestDuringCooldown(t *testing.T) {
	gate := newListingWorkerRequestGate(time.Second, 2)
	gate.cooldownFor(10 * time.Minute)
	ctx, cancel := context.WithTimeout(withListingWorkerRequestGate(context.Background()), 45*time.Second)
	defer cancel()
	release, _, err := gate.acquire(ctx)
	if release != nil {
		release()
		t.Fatal("request was admitted during cooldown")
	}
	var deferred *listingWorkerDeferred
	if !errors.As(err, &deferred) || deferred.delay < 9*time.Minute {
		t.Fatalf("expected immediate deferred outcome, got %v", err)
	}
	if len(gate.slots) != 0 {
		t.Fatal("deferred request leaked a gate slot")
	}
}

func TestListingWorkerGateCapsSharedCooldown(t *testing.T) {
	gate := newListingWorkerRequestGate(time.Second, 2)
	gate.cooldownFor(24 * time.Hour)

	gate.mu.Lock()
	until := gate.cooldownUntil
	gate.mu.Unlock()
	remaining := time.Until(until)
	if remaining > listingWorkerMaxSharedCooldown || remaining < listingWorkerMaxSharedCooldown-time.Second {
		t.Fatalf("shared cooldown remaining=%s, want approximately %s", remaining, listingWorkerMaxSharedCooldown)
	}
}
