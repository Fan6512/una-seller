//go:build wb06e_wallclock

package meli

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

// The opt-in wall-clock experiment uses the real production-duration
// contexts and disposable PG17; no clock offsets or lease UPDATEs.
// A deliberately blocked PostgreSQL statement exercises each cutoff.
// Keep the session healthy independently of the retired step so the
// 120s permit assertion isolates the actual lease guard, not health.
func TestWB06E1B1WallClockFaultBoundaries(t *testing.T) {
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	ctx := t.Context()
	task := enqueueWB06E1B1Single(t, f)
	p, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, f.input.Selections[0].StoreID}})
	if err != nil {
		t.Fatal(err)
	}
	f.s.copyWorkerAccess = p
	policy := copycontrol.ExecutionPolicy{Version: p.version, Digest: p.digest, Mode: "on"}
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET contract_version=1,maintenance=false,policy_version=$1,policy_digest=$2 WHERE singleton`, p.version, p.digest); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.StartPolicyHealth(ctx, policy, copyWorkerHealthTTL); err != nil {
		t.Fatal(err)
	}
	heartbeat, stopHeartbeat := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeat.Done():
				done <- nil
				return
			case <-ticker.C:
				probe, cancel := context.WithTimeout(context.WithoutCancel(heartbeat), 3*time.Second)
				err := session.PublishHealth(probe, policy, copyWorkerHealthTTL, false)
				cancel()
				if err != nil {
					done <- err
					return
				}
			}
		}
	}()
	defer func() {
		stopHeartbeat()
		if err := <-done; err != nil {
			t.Errorf("independent lease probe heartbeat: %v", err)
		}
	}()
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = p
	run.client, err = newCopyWorkerOneShotClient(f.s.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	defer run.stop(context.Canceled)
	step, cancel := copyWorkerStepContext(fenced)
	defer cancel()
	start := step.Value(copyWorkerStepStartKey{}).(time.Time)
	claimed, err := f.s.claimCopyTask(step)
	if err != nil || claimed.ID != task.ID {
		t.Fatalf("claim: %v", err)
	}
	row, _, err := f.s.listingScope(ctx, f.owner, claimed.Store, claimed.Scope)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := f.s.reserveCopyWorkerSingleSend(step, claimed, row)
	if err != nil {
		t.Fatal(err)
	}
	// Keep a real outstanding permit. The injected read-reservation fault
	// blocks at PG, before any loopback HTTP or second durable reservation.
	blocked := withCopyWorkerSendBinding(step, &copyWorkerSendBinding{
		lease: claimed.Lease,
		reserve: func(ctx context.Context) (copycontrol.SendAttempt, error) {
			_, err := f.s.db.Exec(ctx, "SELECT pg_sleep(125)")
			return copycontrol.SendAttempt{}, err
		},
	})
	assertBoundary := func(label string, want time.Duration, err error) {
		t.Helper()
		elapsed := time.Since(start)
		if err == nil || elapsed < want || elapsed > want+5*time.Second {
			t.Fatalf("%s: elapsed=%s err=%v", label, elapsed, err)
		}
		t.Logf("%s: elapsed=%s err=%v", label, elapsed, err)
	}
	var raw json.RawMessage
	_, err = f.s.dispatchCopyWorkerGET(blocked, "", "/never", &raw, &listingGETTiming{})
	assertBoundary("90s reservation fault", copyWorkerReadLimit, err)
	if step.Err() != nil {
		t.Fatal("read cutoff prematurely retired the step")
	}
	// A second real PostgreSQL wait must share the original 100s clock.
	_, err = f.s.db.Exec(step, "SELECT pg_sleep(125)")
	assertBoundary("100s step fault", copyWorkerStepLimit, err)
	if !errors.Is(step.Err(), context.DeadlineExceeded) {
		t.Fatalf("wrong step error: %v", step.Err())
	}
	run.stop(errCopyWorkerStepDeadline)
	if _, err := f.s.claimCopyTask(fenced); !errors.Is(err, errCopyWorkerStepDeadline) {
		t.Fatalf("new claim survived retirement: %v", err)
	}
	// The independent local cleanup context must end at 110s, not another
	// 110 seconds after the original step or after the injected SQL wait.
	cleanup, stop := copyWorkerLocalCleanupContext(step, 125*time.Second)
	_, err = f.s.db.Exec(cleanup, "SELECT pg_sleep(125)")
	stop()
	assertBoundary("110s cleanup fault", copyWorkerCleanupLimit, err)
	if err := f.s.finishCopyStep(step, claimed, row, nil, context.DeadlineExceeded); err == nil {
		t.Fatal("late settlement accepted")
	}
	// No lease edits. Verify the actual database clock and exact original
	// permit immediately before and after the natural 120s expiration.
	var remaining float64
	if err := f.s.db.QueryRow(ctx, "SELECT extract(epoch FROM (lease_until-clock_timestamp()))::float8 FROM app.meli_copy_tasks WHERE id=$1::uuid", claimed.ID).Scan(&remaining); err != nil || remaining <= 0 || remaining > 15 {
		t.Fatalf("lease remaining after cleanup: %.3fs %v", remaining, err)
	}
	if err := copycontrol.CheckSendPermit(ctx, f.s.db, session.Epoch(), policy, attempt, claimed.Lease); err != nil {
		t.Fatalf("lease guard before expiry: %v", err)
	}
	timer := time.NewTimer(time.Duration(remaining*float64(time.Second)) + 500*time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := copycontrol.CheckSendPermit(ctx, f.s.db, session.Epoch(), policy, attempt, claimed.Lease); !errors.Is(err, copycontrol.ErrSendMismatch) {
		t.Fatalf("lease guard after natural expiry: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 120*time.Second || elapsed > 125*time.Second {
		t.Fatalf("120s lease boundary: %s", elapsed)
	} else {
		t.Logf("120s natural lease expiry: elapsed=%s", elapsed)
	}
	pending, exists, err := copycontrol.ReadPendingSend(ctx, f.s.db)
	if err != nil || !exists || pending.ID != attempt.ID || f.calls.Load() != 0 {
		t.Fatalf("unknown permit not preserved or HTTP escaped: pending=%t calls=%d err=%v", exists, f.calls.Load(), err)
	}
}
