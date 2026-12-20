package meli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
)

// E1-B2 control slice: pause/resume/cancel CAS, pause blocks new claims,
// resume waits for in-flight leases, DRAIN stops batch intake while keeping
// existing batch replay and single-copy admission under the shared policy.
func TestWB06E1B2PauseResumeCancelDrain(t *testing.T) {
	requireWB06E1B1Database(t)
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	ctx := t.Context()
	store := f.input.Selections[0].StoreID
	p, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, store}})
	if err != nil {
		t.Fatal(err)
	}
	f.s.copyWorkerAccess = p
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET contract_version=1,maintenance=false WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	// Formal entry publishes the exact next policy version under the held
	// session lock and rejects skipped versions or same-version digest edits.
	if err := session.InstallPolicyVersion(ctx, p.version, p.digest); err != nil {
		t.Fatal(err)
	}
	if err := session.InstallPolicyVersion(ctx, p.version, strings.Repeat("b", 64)); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("same-version digest change accepted: %v", err)
	}
	if err := session.InstallPolicyVersion(ctx, p.version+2, p.digest); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("skipped policy version accepted: %v", err)
	}
	if err := session.InstallPolicyVersion(ctx, p.version, p.digest); err != nil {
		t.Fatalf("idempotent policy install: %v", err)
	}
	var installedVersion int64
	var installedDigest string
	if err := f.s.db.QueryRow(ctx, `SELECT policy_version,policy_digest FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&installedVersion, &installedDigest); err != nil || installedVersion != p.version || installedDigest != p.digest {
		t.Fatalf("installed policy mismatch: %d %q %v", installedVersion, installedDigest, err)
	}
	policy := copycontrol.ExecutionPolicy{Version: p.version, Digest: p.digest, Mode: "on"}
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	batch, err := f.s.StartCopyBatch(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	if batch.ControlVersion != 0 || batch.PausedAt != nil {
		t.Fatalf("initial control state: %+v", batch)
	}
	if _, err := f.s.PauseCopyBatch(ctx, f.owner, batch.ID, 9); !errors.Is(err, ErrCopyBatchVersionConflict) {
		t.Fatalf("stale pause accepted: %v", err)
	}
	paused, err := f.s.PauseCopyBatch(ctx, f.owner, batch.ID, 0)
	if err != nil || paused.PausedAt == nil || paused.ControlVersion != 1 {
		t.Fatalf("pause: %+v %v", paused, err)
	}
	if again, err := f.s.PauseCopyBatch(ctx, f.owner, batch.ID, 1); err != nil || again.ControlVersion != 1 {
		t.Fatalf("idempotent pause: %+v %v", again, err)
	}
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = p
	defer run.stop(context.Canceled)
	if _, err := f.s.claimCopyBatchCoordinatorTask(fenced); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("paused batch claimed: %v", err)
	}
	if _, err := f.s.ResumeCopyBatch(ctx, f.owner, batch.ID, 0); !errors.Is(err, ErrCopyBatchVersionConflict) {
		t.Fatalf("stale resume accepted: %v", err)
	}
	resumed, err := f.s.ResumeCopyBatch(ctx, f.owner, batch.ID, 1)
	if err != nil || resumed.PausedAt != nil || resumed.ControlVersion != 2 {
		t.Fatalf("resume: %+v %v", resumed, err)
	}
	claimed, err := f.s.claimCopyBatchCoordinatorTask(fenced)
	if err != nil || claimed.BatchID != batch.ID {
		t.Fatalf("resumed claim: %+v %v", claimed, err)
	}
	pausedAgain, err := f.s.PauseCopyBatch(ctx, f.owner, batch.ID, 2)
	if err != nil || pausedAgain.PausedAt == nil || pausedAgain.ControlVersion != 3 {
		t.Fatalf("second pause: %+v %v", pausedAgain, err)
	}
	if _, err := f.s.ResumeCopyBatch(ctx, f.owner, batch.ID, 3); !errors.Is(err, ErrCopyBatchPausePending) {
		t.Fatalf("resume before convergence accepted: %v", err)
	}
	if _, err := f.s.CancelCopyBatchVersioned(ctx, f.owner, batch.ID, int64Ptr(2)); !errors.Is(err, ErrCopyBatchVersionConflict) {
		t.Fatalf("stale cancel accepted: %v", err)
	}
	cancelled, err := f.s.CancelCopyBatchVersioned(ctx, f.owner, batch.ID, int64Ptr(3))
	if err != nil || cancelled.State != "cancelled" || cancelled.PausedAt != nil || cancelled.ControlVersion != 4 {
		t.Fatalf("versioned cancel: %+v %v", cancelled, err)
	}
	if _, err := f.s.PauseCopyBatch(ctx, f.owner, batch.ID, 4); !errors.Is(err, ErrCopyBatchTerminal) {
		t.Fatalf("terminal pause accepted: %v", err)
	}

	// A second batch created while ON remains claimable after a DRAIN
	// restart; new batch intake is rejected, replay stays readable, and
	// single-copy admission continues under the shared policy.
	second := f.input
	second.RequestID = "aa000000-0000-4000-8000-000000000891"
	batch2, err := f.s.StartCopyBatch(ctx, f.owner, second)
	if err != nil {
		t.Fatal(err)
	}
	run.stop(context.Canceled)
	session.Close()
	drainSession, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer drainSession.Close()
	drainPolicy := copycontrol.ExecutionPolicy{Version: p.version, Digest: p.digest, Mode: "drain"}
	if err := drainSession.StartPolicyHealth(ctx, drainPolicy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	third := f.input
	third.RequestID = "aa000000-0000-4000-8000-000000000892"
	if _, err := f.s.StartCopyBatch(ctx, f.owner, third); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("drain admitted new batch: %v", err)
	}
	replay, err := f.s.StartCopyBatch(ctx, f.owner, second)
	if err != nil || replay.ID != batch2.ID {
		t.Fatalf("drain replay: %+v %v", replay, err)
	}
	singleIn := CopyTaskInput{
		RequestID: "aa000000-0000-4000-8000-000000000893", StoreID: store,
		Site: f.input.Selections[0].Site, Logistic: f.input.Selections[0].Logistic,
		ItemID: f.input.Selections[0].ItemID,
	}
	if _, err := f.s.StartCopyTask(ctx, f.owner, singleIn); err != nil {
		t.Fatalf("drain blocked single copy: %v", err)
	}
	drainRun, drainCtx := newCopyWorkerEpochPolicyRun(ctx, drainSession, drainPolicy)
	drainRun.access = p
	defer drainRun.stop(context.Canceled)
	if _, err := f.s.claimCopyBatchCoordinatorTask(drainCtx); err != nil {
		t.Fatalf("drain failed to claim existing batch: %v", err)
	}
}

func int64Ptr(v int64) *int64 { return &v }
