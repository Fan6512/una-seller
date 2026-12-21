package meli

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
)

func armWB06E1B1Policy(t *testing.T, f *wb06BatchRun) copycontrol.ExecutionPolicy {
	t.Helper()
	policy := copycontrol.ExecutionPolicy{Version: 1, Digest: strings.Repeat("a", 64), Mode: "on"}
	if _, err := f.s.db.Exec(t.Context(), `UPDATE app.meli_copy_worker_epoch
 SET contract_version=1,maintenance=false,policy_version=$1,policy_digest=$2 WHERE singleton`,
		policy.Version, policy.Digest); err != nil {
		t.Fatal(err)
	}
	return policy
}

func enqueueWB06E1B1Single(t *testing.T, f *wb06BatchRun) copyTaskResult {
	t.Helper()
	r := f.input.Selections[0]
	task, err := f.s.enqueueCopyTask(t.Context(), f.owner, r.StoreID, "aa000000-0000-4000-8000-000000000899",
		ListingScope{Site: r.Site, Logistic: r.Logistic}, r.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

// Run the actual three worker entry points against the existing complete
// synthetic Family fixtures. Inspect the durable pending row INSIDE every
// HTTP handler; no provider request is allowed without a committed slot.
func TestWB06E1B1ActualThreeLaneGET(t *testing.T) {
	if testing.Short() {
		t.Fatal("the B1 joint acceptance must not be skipped")
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var throttledAt time.Time
	f := wb06PrepareBatchShape(t, 2, 2, 4, 2, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		a, pending, err := copycontrol.ReadPendingSend(r.Context(), f.s.db)
		if err != nil || !pending || a.ID == "" {
			t.Errorf("HTTP without committed permit: pending=%t err=%v", pending, err)
			http.Error(w, "missing permit", http.StatusInternalServerError)
			return true
		}
		mu.Lock()
		defer mu.Unlock()
		seen[a.Lane]++
		if !throttledAt.IsZero() && time.Since(throttledAt) < 5*time.Second {
			t.Error("GET escaped shared durable 429 watermark")
		}
		if a.Lane == "coordinator" && throttledAt.IsZero() {
			throttledAt = time.Now()
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		return false
	})
	ctx := t.Context()
	single := enqueueWB06E1B1Single(t, f)
	f.input.Selections = f.input.Selections[4:]
	// Seed the fixture via the internal record creator while the public
	// batch feature is disabled. No legacy worker or readiness pointer runs.
	f.s.cfg.BatchCopyTasksEnabled = false
	batch, err := f.s.createCopyBatchRecord(ctx, f.owner, f.input)
	f.s.cfg.BatchCopyTasksEnabled = true
	if err != nil {
		t.Fatal(err)
	}
	access, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, f.input.Selections[0].StoreID}})
	if err != nil {
		t.Fatal(err)
	}
	f.s.copyWorkerAccess = access
	policy := copycontrol.ExecutionPolicy{Version: access.version, Digest: access.digest, Mode: "on"}
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET contract_version=1,maintenance=false,policy_version=$1,policy_digest=$2 WHERE singleton`, access.version, access.digest); err != nil {
		t.Fatal(err)
	}
	parent, stop := context.WithCancel(ctx)
	defer stop()
	parent = context.WithValue(parent, copyWorkerEpochModeKey{}, copycontrol.SessionDirect)
	parent = context.WithValue(parent, copyWorkerEpochPolicyKey{}, policy)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.s.RunCopyWorker(parent, nil)
	}()
	defer func() {
		stop()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("controlled lanes failed to join")
		}
	}()
	deadline := time.Now().Add(45 * time.Second)
	for {
		var singleDone bool
		if err := f.s.db.QueryRow(ctx, `SELECT state='completed' AND product_id IS NOT NULL
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, single.ID).Scan(&singleDone); err != nil {
			t.Fatal(err)
		}
		status, err := f.s.getCopyBatch(ctx, f.owner, batch)
		if err != nil {
			t.Fatal(err)
		}
		if singleDone && status.State == "completed" && status.Stats.CompletedProducts == 1 {
			break
		}
		select {
		case <-done:
			t.Fatalf("controlled runtime retired early: batch=%s single=%t GETs=%d", status.State, singleDone, f.calls.Load())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("controlled actual lanes did not complete: batch=%s single=%t GETs=%d", status.State, singleDone, f.calls.Load())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if f.s.batchWorker.Load() != nil {
		t.Fatal("private controlled runtime opened legacy admission")
	}
	var healthy, empty bool
	if err := f.s.db.QueryRow(ctx, `SELECT healthy_until>clock_timestamp(),pending_attempt_id IS NULL
 FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&healthy, &empty); err != nil || !healthy || !empty {
		t.Fatalf("healthy settled runtime: %t %t %v", healthy, empty, err)
	}
	var receipts, singleReceipts, coordinatorReceipts, childReceipts, rateLimited int
	if err := f.s.db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE lane='single'),
 count(*) FILTER(WHERE lane='coordinator'),count(*) FILTER(WHERE lane='child'),
 count(*) FILTER(WHERE http_status=429) FROM app.meli_copy_worker_send_receipts`).Scan(
		&receipts, &singleReceipts, &coordinatorReceipts, &childReceipts, &rateLimited); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if receipts != int(f.calls.Load()) || singleReceipts != seen["single"] || coordinatorReceipts != seen["coordinator"] ||
		childReceipts != seen["child"] || singleReceipts == 0 || coordinatorReceipts == 0 || childReceipts == 0 || rateLimited != 1 {
		t.Fatalf("durable receipt coverage: total=%d calls=%d single=%d coordinator=%d child=%d 429=%d",
			receipts, f.calls.Load(), singleReceipts, coordinatorReceipts, childReceipts, rateLimited)
	}
	var coordinatorBudget, childBudget int
	if err := f.s.db.QueryRow(ctx, `SELECT b.provider_get_attempts_reserved,
 (SELECT COALESCE(sum(t.provider_get_attempts_reserved),0) FROM app.meli_copy_tasks t
 WHERE t.batch_id=b.id AND t.task_kind='batch_group_copy')
 FROM app.meli_copy_batches b WHERE b.id=$1::uuid`, batch).Scan(&coordinatorBudget, &childBudget); err != nil ||
		coordinatorBudget != coordinatorReceipts || childBudget != childReceipts {
		t.Fatalf("budget/receipt mismatch: %d %d %v", coordinatorBudget, childBudget, err)
	}
	t.Logf("real worker GET counts: single=%d coordinator=%d child=%d total=%d 429=%d", singleReceipts, coordinatorReceipts, childReceipts, receipts, rateLimited)
}

func TestWB06E1B1UnknownCommitHTTP(t *testing.T) {
	for _, name := range []string{"reserve_committed_ack_lost", "response_committed_ack_lost", "response_not_committed", "transport_response_lost"} {
		t.Run(name, func(t *testing.T) {
			f := wb06PrepareBatchShape(t, 2, 2, 4, 1, func(_ *wb06BatchRun, w http.ResponseWriter, _ *http.Request) bool {
				if name != "transport_response_lost" {
					return false
				}
				hijacker, ok := w.(http.Hijacker)
				if !ok {
					t.Error("loopback transport did not expose HTTP/1 hijack")
					w.WriteHeader(http.StatusInternalServerError)
					return true
				}
				conn, _, err := hijacker.Hijack()
				if err != nil {
					t.Error(err)
					return true
				}
				_ = conn.Close()
				return true
			})
			task := enqueueWB06E1B1Single(t, f)
			policy := armWB06E1B1Policy(t, f)
			ctx := t.Context()
			session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			if err := session.StartPolicyHealth(ctx, policy, copyWorkerHealthTTL); err != nil {
				t.Fatal(err)
			}
			run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
			defer run.stop(context.Canceled)
			run.client, err = newCopyWorkerOneShotClient(f.s.apiURL)
			if err != nil {
				t.Fatal(err)
			}
			injected := errors.New("synthetic lost commit acknowledgement")
			var injectedOnce bool
			loseAfterCommit := func(ctx context.Context, tx pgx.Tx) error {
				if err := tx.Commit(ctx); err != nil {
					return err
				}
				if !injectedOnce {
					injectedOnce = true
					return injected
				}
				return nil
			}
			switch name {
			case "reserve_committed_ack_lost":
				run.reserveCommit = loseAfterCommit
			case "response_committed_ack_lost":
				run.ackCommit = loseAfterCommit
			case "response_not_committed":
				run.ackCommit = func(context.Context, pgx.Tx) error { return injected }
			}
			worked, stepErr := f.s.runCopyTaskStep(fenced)
			if !worked {
				t.Fatalf("actual single lane did not claim: %v", stepErr)
			}
			var receipts int
			if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_worker_send_receipts").Scan(&receipts); err != nil {
				t.Fatal(err)
			}
			pending, exists, err := copycontrol.ReadPendingSend(ctx, f.s.db)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "reserve_committed_ack_lost":
				if stepErr == nil || !injectedOnce || !exists || pending.TaskID != task.ID || f.calls.Load() != 0 || receipts != 0 {
					t.Fatalf("unknown reservation dispatched or lost evidence: calls=%d receipts=%d pending=%t err=%v", f.calls.Load(), receipts, exists, stepErr)
				}
			case "response_committed_ack_lost":
				if stepErr != nil || !injectedOnce || exists || receipts == 0 || receipts != int(f.calls.Load()) {
					t.Fatalf("confirmed ack readback not exact: calls=%d receipts=%d pending=%t err=%v", f.calls.Load(), receipts, exists, stepErr)
				}
			case "response_not_committed", "transport_response_lost":
				if stepErr == nil || !exists || pending.TaskID != task.ID || f.calls.Load() != 1 || receipts != 0 {
					t.Fatalf("unconfirmed response escaped freeze: calls=%d receipts=%d pending=%t err=%v", f.calls.Load(), receipts, exists, stepErr)
				}
			}
			if exists {
				session.Close()
				next, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
				if err != nil {
					t.Fatal(err)
				}
				defer next.Close()
				if err := next.StartPolicyHealth(ctx, policy, copyWorkerHealthTTL); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
					t.Fatalf("takeover started with unresolved pending: %v", err)
				}
			}
		})
	}
}

// Kill the real dedicated PG17 session while a controlled HTTP request is
// awaiting headers. The shared runtime must cancel the actual HTTP context,
// join all lanes, keep the pending slot and reject takeover readiness.
func TestWB06E1B1PolicyHealthLossStopsInFlight(t *testing.T) {
	started := make(chan struct{}, 1)
	finished := make(chan struct{}, 1)
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, func(_ *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		select {
		case started <- struct{}{}:
		default:
			t.Error("second HTTP after lost health")
		}
		select {
		case <-r.Context().Done():
			select {
			case finished <- struct{}{}:
			default:
				t.Error("multiple HTTP requests cancelled")
			}
		case <-time.After(12 * time.Second):
			t.Error("health failure did not cancel actual HTTP")
			w.WriteHeader(http.StatusInternalServerError)
		}
		return true
	})
	task := enqueueWB06E1B1Single(t, f)
	policy := armWB06E1B1Policy(t, f)
	parent, stop := context.WithCancel(t.Context())
	defer stop()
	parent = context.WithValue(parent, copyWorkerEpochModeKey{}, copycontrol.SessionDirect)
	parent = context.WithValue(parent, copyWorkerEpochPolicyKey{}, policy)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.s.RunCopyWorker(parent, nil)
	}()
	defer func() {
		stop()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Error("controlled runtime failed to join")
		}
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("runtime exited before real HTTP")
	case <-time.After(8 * time.Second):
		t.Fatal("no actual HTTP before health-loss injection")
	}
	ctx := t.Context()
	var pid int32
	var healthy bool
	if err := f.s.db.QueryRow(ctx, "SELECT holder_pid,healthy_until>clock_timestamp() FROM app.meli_copy_worker_epoch WHERE singleton").Scan(&pid, &healthy); err != nil || !healthy {
		t.Fatalf("no healthy owner before injection: %t %v", healthy, err)
	}
	var terminated bool
	if err := f.s.db.QueryRow(ctx, "SELECT pg_terminate_backend($1)", pid).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("dedicated connection loss injection failed: %v", err)
	}
	select {
	case <-finished:
	case <-time.After(9 * time.Second):
		t.Fatal("active GET was not cancelled on loss of owning session")
	}
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("runtime did not retire all lanes")
	}
	pending, exists, err := copycontrol.ReadPendingSend(ctx, f.s.db)
	if err != nil || !exists || pending.TaskID != task.ID || f.calls.Load() != 1 || f.s.CopyBatchAPIsEnabled() {
		t.Fatalf("health-loss evidence not retained: calls=%d pending=%t err=%v", f.calls.Load(), exists, err)
	}
	var receipts, products int
	if err := f.s.db.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.meli_copy_worker_send_receipts),
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid)`, f.owner).Scan(&receipts, &products); err != nil || receipts != 0 || products != 0 {
		t.Fatalf("unknown response produced business or receipt writes: %d %d %v", receipts, products, err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.StartPolicyHealth(ctx, policy, copyWorkerHealthTTL); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("unknown request escaped takeover freeze: %v", err)
	}
}

func TestWB06E1B1LaneHealthBoundaries(t *testing.T) {
	h := &copyWorkerLaneHealth{}
	now := time.Now()
	if h.healthy(now) {
		t.Fatal("uninitialized lanes healthy")
	}
	h.initialize(now)
	if !h.healthy(now.Add(14*time.Second)) || h.healthy(now.Add(15*time.Second)) {
		t.Fatal("idle health deadline not enforced")
	}
	h.initialize(now)
	for i := 0; i < 3; i++ {
		if !h.start(i, now) {
			t.Fatal("initialized lane rejected")
		}
	}
	if !h.healthy(now.Add(99*time.Second)) || h.healthy(now.Add(100*time.Second)) {
		t.Fatal("absolute step deadline not enforced")
	}
	if !errors.Is(h.failure(now.Add(100*time.Second)), errCopyWorkerStepDeadline) {
		t.Fatal("ticker step expiry retired with the wrong cause")
	}
	t.Run("shared_absolute_deadlines", func(t *testing.T) {
		start := time.Now().Add(-108 * time.Second)
		parent := context.WithValue(t.Context(), copyWorkerStepStartKey{}, start)
		step, cancel := copyWorkerStepContext(parent)
		defer cancel()
		if deadline, ok := step.Deadline(); !ok || !deadline.Equal(start.Add(100*time.Second)) || step.Err() == nil {
			t.Fatal("step restarted its clock")
		}
		read, stop := copyWorkerReadContext(parent, time.Now().Add(90*time.Second), ErrCopyBatchCoordinatorStepYield)
		defer stop()
		if deadline, ok := read.Deadline(); !ok || !deadline.Equal(start.Add(90*time.Second)) || read.Err() == nil {
			t.Fatal("read restarted its clock")
		}
		cleanup, release := copyWorkerCleanupContext(step, 5*time.Second)
		defer release()
		want := start.Add(110 * time.Second)
		if deadline, ok := cleanup.Deadline(); !ok || !deadline.Equal(want) {
			t.Fatal("cleanup extended the absolute deadline")
		}
		again, finish := copyWorkerCleanupContext(cleanup, 5*time.Second)
		defer finish()
		if deadline, ok := again.Deadline(); !ok || !deadline.Equal(want) {
			t.Fatal("nested cleanup extended the absolute deadline")
		}
		expired := context.WithValue(t.Context(), copyWorkerStepStartKey{}, time.Now().Add(-111*time.Second))
		late, end := copyWorkerCleanupContext(expired, 5*time.Second)
		defer end()
		if late.Err() == nil {
			t.Fatal("cleanup started after cutoff")
		}
	})
}
