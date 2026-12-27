package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5/pgconn"
)

// Exercise the real entry points with an isolated, immutable access policy.
// No worker or real provider is started; the existing worker loopback suite
// separately tests real transport and committed response uncertainty.
func TestWB06E1B1AccessRevocationAndLease(t *testing.T) {
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	ctx := t.Context()
	store := f.input.Selections[0].StoreID
	p, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, store}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, store}, {strings.ToUpper(f.owner), strings.ToUpper(store)}}); err == nil {
		t.Fatal("duplicate allowlist pair accepted")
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
	if _, err := f.s.StartCopyBatch(ctx, f.owner, f.input); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("unhealthy admission: %v", err)
	}
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	const deniedStore = "aa000000-0000-4000-8000-000000000123"
	mixed := f.input
	mixed.Selections = slices.Clone(mixed.Selections)
	mixed.Selections[1].StoreID = deniedStore
	if _, err := f.s.StartCopyBatch(ctx, f.owner, mixed); !errors.Is(err, ErrCopyBatchNotFound) {
		t.Fatalf("mixed scope admitted: %v", err)
	}
	var count int
	if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid", f.owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("mixed create left state: %d %v", count, err)
	}
	batch, err := f.s.StartCopyBatch(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := f.s.StartCopyBatch(ctx, f.owner, f.input); err != nil || replay.ID != batch.ID {
		t.Fatalf("authorized replay: %v", err)
	}
	first := f.input.Selections[0]
	in := CopyTaskInput{RequestID: "aa000000-0000-4000-8000-000000000899", StoreID: store, Site: first.Site, Logistic: first.Logistic, ItemID: first.ItemID}
	bad := in
	bad.StoreID = deniedStore
	if _, err := f.s.StartCopyTask(ctx, f.owner, bad); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatalf("unauthorized single admitted: %v", err)
	}
	single, err := f.s.StartCopyTask(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = p
	run.client, err = newCopyWorkerOneShotClient(f.s.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	defer run.stop(context.Canceled)
	task, err := f.s.claimCopyTask(fenced)
	if err != nil || task.ID != single.ID {
		t.Fatalf("authorized single claim: %v", err)
	}
	coordinator, err := f.s.claimCopyBatchCoordinatorTask(fenced)
	if err != nil || coordinator.BatchID != batch.ID {
		t.Fatalf("authorized coordinator claim: %v", err)
	}
	row, _, err := f.s.listingScope(ctx, f.owner, store, task.Scope)
	if err != nil {
		t.Fatal(err)
	}
	// Inject elapsed time rather than sleeping 90 seconds. The actual GET
	// dispatcher must exit before calling the real reservation function.
	pastRead := context.WithValue(fenced, copyWorkerStepStartKey{}, time.Now().Add(-91*time.Second))
	pastRead = withCopyWorkerSendBinding(pastRead, &copyWorkerSendBinding{
		reserve: func(ctx context.Context) (copycontrol.SendAttempt, error) {
			t.Error("expired read entered reservation")
			return f.s.reserveCopyWorkerSingleSend(ctx, task, row)
		},
		lease: task.Lease,
	})
	var raw json.RawMessage
	if _, err := f.s.dispatchCopyWorkerGET(pastRead, "", "/never", &raw, &listingGETTiming{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("90s cutoff did not close actual dispatcher: %v", err)
	}
	// Separate retirement contexts ensure a simulated deadline cannot
	// revive the actual run or consume its still-current provider budget.
	deadlineRun, deadlineCtx := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	deadlineRun.access = p
	pastStep := context.WithValue(deadlineCtx, copyWorkerStepStartKey{}, time.Now().Add(-101*time.Second))
	if _, err := f.s.runCopyTaskStep(pastStep); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("100s cutoff did not close actual step: %v", err)
	}
	deadlineRun.stop(context.Canceled)
	cleanupRun, cleanupCtx := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	cleanupRun.access = p
	pastCleanup := context.WithValue(cleanupCtx, copyWorkerStepStartKey{}, time.Now().Add(-111*time.Second))
	cleanup, end := copyWorkerCleanupContext(pastCleanup, 5*time.Second)
	_, err = f.s.copyWorkerSingleMutationExec(cleanup, task, "UPDATE app.meli_copy_tasks SET error_code='deadline_probe' WHERE id=$1::uuid", task.ID)
	end()
	cleanupRun.stop(context.Canceled)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("110s cutoff did not close actual cleanup: %v", err)
	}
	attempt, err := f.s.reserveCopyWorkerSingleSend(fenced, task, row)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := f.s.CopyWorkerReadiness(ctx, f.owner, store); err != nil || state != "dispatch_pending" {
		t.Fatalf("pending dispatch falsely ready: %q %v", state, err)
	}
	// Read-only diagnostics must not clear the slot or invalidate the existing permit.
	// A live lease cannot be reclaimed, then the real PG17 lease guard
	// must deny the same previously committed permit at expiry.
	if err := copycontrol.CheckSendPermit(ctx, f.s.db, session.Epoch(), policy, attempt, task.Lease); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(ctx, "UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid", task.ID); err != nil {
		t.Fatal(err)
	}
	if err := copycontrol.CheckSendPermit(ctx, f.s.db, session.Epoch(), policy, attempt, task.Lease); !errors.Is(err, copycontrol.ErrSendMismatch) {
		t.Fatalf("expired permit usable: %v", err)
	}
	// A real competing transaction may not publish a new policy while
	// an access transaction holds the first-order row lock.
	tx, err := f.s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := p.lock(ctx, tx, false, ErrCopyBatchesDisabled); err != nil {
		t.Fatal(err)
	}
	other, err := f.s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(ctx)
	var singleton bool
	err = other.QueryRow(ctx, "SELECT singleton FROM app.meli_copy_worker_epoch WHERE singleton FOR UPDATE NOWAIT").Scan(&singleton)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("policy writer bypassed access lock: %v", err)
	}
	_ = other.Rollback(ctx)
	_ = tx.Rollback(ctx)
	revoked, err := newCopyAccessPolicy(2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET policy_version=$1,policy_digest=$2,mode='off',healthy_until=NULL WHERE singleton`, revoked.version, revoked.digest); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GetCopyBatch(ctx, f.owner, batch.ID); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("stale service read: %v", err)
	}
	if _, err := f.s.GetCopyTask(ctx, f.owner, single.ID); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("stale single read: %v", err)
	}
	if _, err := f.s.beginCopyWorkerTx(fenced); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("old worker wrote after revocation: %v", err)
	}
	if err := copycontrol.CheckSendPermit(ctx, f.s.db, session.Epoch(), policy, attempt, task.Lease); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("old permit escaped revocation: %v", err)
	}
	if _, err := f.s.GetCopyTaskReceipt(ctx, f.owner, in); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("stale policy exposed request receipt: %v", err)
	}
	// New service policy is immutable during service operation. This test
	// replaces it only after all synchronous worker calls retired.
	f.s.copyWorkerAccess = revoked
	if _, err := f.s.GetCopyTaskReceipt(ctx, f.owner, in); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatalf("revoked pair exposed request receipt: %v", err)
	}
	if _, err := f.s.GetCopyBatch(ctx, f.owner, batch.ID); !errors.Is(err, ErrCopyBatchNotFound) {
		t.Fatalf("revoked batch visible: %v", err)
	}
	if _, err := f.s.CancelCopyBatch(ctx, f.owner, batch.ID); !errors.Is(err, ErrCopyBatchNotFound) {
		t.Fatalf("revoked batch cancellable: %v", err)
	}
	if _, err := f.s.GetCopyTask(ctx, f.owner, single.ID); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatalf("revoked single visible: %v", err)
	}
	if _, err := f.s.CancelCopyTask(ctx, f.owner, single.ID); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatalf("revoked single cancellable: %v", err)
	}
	if _, err := f.s.StartCopyBatch(ctx, f.owner, f.input); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("revoked batch replay: %v", err)
	}
	if _, err := f.s.StartCopyTask(ctx, f.owner, in); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("revoked single replay: %v", err)
	}
	pending, exists, err := copycontrol.ReadPendingSend(ctx, f.s.db)
	if err != nil || !exists || pending.ID != attempt.ID || f.calls.Load() != 0 {
		t.Fatalf("unknown permit not preserved: %v %t %v", pending, exists, err)
	}
	var unchanged bool
	if err := f.s.db.QueryRow(ctx, `SELECT count(*)=2 FROM app.meli_copy_tasks
 WHERE id IN ($1::uuid,$2::uuid) AND state='running' AND product_id IS NULL`, single.ID, coordinator.ID).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("revoked execution changed tasks: %t %v", unchanged, err)
	}
}

// Revoke the exact running policy while a real loopback provider request
// has its committed send slot. Response accounting remains permitted,
// but another GET or product commit under the retired policy is forbidden.
func TestWB06E1B1AccessRevokedInFlight(t *testing.T) {
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if f.calls.Load() != 1 {
			t.Error("second GET after policy revoke")
			http.Error(w, "unexpected GET", http.StatusInternalServerError)
			return true
		}
		revoked, err := newCopyAccessPolicy(2, nil)
		if err != nil {
			t.Error(err)
			return true
		}
		if _, err := f.s.db.Exec(r.Context(), `UPDATE app.meli_copy_worker_epoch
 SET policy_version=$1,policy_digest=$2,mode='off',healthy_until=NULL WHERE singleton`, revoked.version, revoked.digest); err != nil {
			t.Error(err)
			http.Error(w, "revoke failed", http.StatusInternalServerError)
			return true
		}
		return false
	})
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
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = p
	run.client, err = newCopyWorkerOneShotClient(f.s.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	defer run.stop(context.Canceled)
	if _, err := f.s.runCopyTaskStep(fenced); err == nil {
		t.Fatal("revoked in-flight step returned success")
	}
	var unchanged bool
	if err := f.s.db.QueryRow(ctx, "SELECT product_id IS NULL AND state='running' FROM app.meli_copy_tasks WHERE id=$1::uuid", task.ID).Scan(&unchanged); err != nil || !unchanged || f.calls.Load() != 1 {
		t.Fatalf("in-flight revoke escaped: task unchanged=%t calls=%d err=%v", unchanged, f.calls.Load(), err)
	}
	var receipts int
	if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_worker_send_receipts WHERE task_id=$1::uuid", task.ID).Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("response accounting after revoke: %d %v", receipts, err)
	}
	if _, exists, err := copycontrol.ReadPendingSend(ctx, f.s.db); err != nil || exists {
		t.Fatalf("known response still pending: %t %v", exists, err)
	}
}

// The 100s cutoff retires admission and sends, but a valid captured lease
// may perform bounded local settlement until 110s. No new claim or send.
func TestWB06E1B1DeadlineLocalCleanup(t *testing.T) {
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	ctx := t.Context()
	task := enqueueWB06E1B1Single(t, f)
	childFixture, childCtx := newWB06D34BFixture(t)
	_, childID := childFixture.releaseGroup(t, childCtx)
	coordinatorFixture, _ := newWB06D34BFixture(t)
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=clock_timestamp()+interval '1 hour'
 WHERE id IN($1::uuid,$2::uuid)`, childFixture.store, coordinatorFixture.store); err != nil {
		t.Fatal(err)
	}
	p, err := newCopyAccessPolicy(1, []copyAccessPair{
		{f.owner, f.input.Selections[0].StoreID}, {childFixture.owner, childFixture.store}, {coordinatorFixture.owner, coordinatorFixture.store},
	})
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
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = p
	defer run.stop(context.Canceled)
	claimed, err := f.s.claimCopyTask(fenced)
	if err != nil || claimed.ID != task.ID {
		t.Fatalf("claim: %v", err)
	}
	coordinator, err := f.s.claimCopyBatchCoordinatorTask(fenced)
	if err != nil || coordinator.ID != coordinatorFixture.coordinator {
		t.Fatalf("coordinator claim: %v", err)
	}
	child, err := f.s.claimCopyBatchChild(fenced)
	if err != nil || child.ID != childID {
		t.Fatalf("child claim: %v", err)
	}
	row, _, err := f.s.listingScope(ctx, f.owner, claimed.Store, claimed.Scope)
	if err != nil {
		t.Fatal(err)
	}
	run.stop(errCopyWorkerStepDeadline)
	if err := session.WithdrawPolicyHealth(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.StartCopyBatch(ctx, f.owner, f.input); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("admission survived readiness withdrawal: %v", err)
	}
	if _, err := f.s.claimCopyTask(fenced); !errors.Is(err, errCopyWorkerStepDeadline) {
		t.Fatalf("claim survived retirement: %v", err)
	}
	if _, err := f.s.reserveCopyWorkerSingleSend(fenced, claimed, row); !errors.Is(err, errCopyWorkerStepDeadline) {
		t.Fatalf("send survived retirement: %v", err)
	}
	inWindow := context.WithValue(fenced, copyWorkerStepStartKey{}, time.Now().Add(-101*time.Second))
	if err := f.s.finishCopyStep(inWindow, claimed, row, nil, context.Canceled); err != nil {
		t.Fatalf("valid lease could not settle in cleanup window: %v", err)
	}
	if err := f.s.retryCopyBatchCoordinatorFailure(inWindow, coordinator, context.DeadlineExceeded, time.Second); err != nil {
		t.Fatalf("coordinator local retry after retire: %v", err)
	}
	if err := f.s.releaseCopyBatchChild(inWindow, &child, "segment_pending", time.Second, nil, false); err != nil {
		t.Fatalf("child local release after retire: %v", err)
	}
	var batchReleased int
	if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_tasks WHERE id IN($1::uuid,$2::uuid) AND state='retry_wait' AND lease_token IS NULL", coordinator.ID, child.ID).Scan(&batchReleased); err != nil || batchReleased != 2 {
		t.Fatalf("batch cleanup not committed: %d %v", batchReleased, err)
	}
	f.s.cfg.CopyTasksEnabled = false
	if _, err := f.s.GetCopyTask(ctx, f.owner, task.ID); err != nil {
		t.Fatalf("local read requires worker feature: %v", err)
	}
	var released bool
	if err := f.s.db.QueryRow(ctx, "SELECT state='retry_wait' AND lease_token IS NULL AND product_id IS NULL FROM app.meli_copy_tasks WHERE id=$1::uuid", task.ID).Scan(&released); err != nil || !released {
		t.Fatalf("local cleanup not committed: %t %v", released, err)
	}
	afterWindow := context.WithValue(fenced, copyWorkerStepStartKey{}, time.Now().Add(-111*time.Second))
	if err := f.s.finishCopyStep(afterWindow, claimed, row, nil, context.Canceled); err == nil {
		t.Fatal("cleanup accepted after 110s")
	}
}
