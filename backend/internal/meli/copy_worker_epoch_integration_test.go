package meli

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

func requireWB06E1B1Database(t *testing.T) {
	t.Helper()
	if os.Getenv("CI") != "" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("TEST_DATABASE_URL missing in CI")
	}
	useWB06D35AIsolatedTestDatabase(t)
}

func TestWB06E1B1EpochFencedLaneWrites(t *testing.T) {
	requireWB06E1B1Database(t)
	f, ctx := newWB06D34BFixture(t)
	_, childID := f.releaseGroup(t, ctx)
	g, _ := newWB06D34BFixture(t)
	s := &Service{db: f.db}
	var version int
	if err := f.db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("CI") != "" && version/10000 != 17 {
		t.Fatalf("CI requires PostgreSQL 17, got %d", version)
	}
	var singleID string
	if err := f.db.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind)
 VALUES($1::uuid,gen_random_uuid(),$2::uuid,$3,'987654','MLB','remote','MLB900004','single_copy')
 RETURNING id::text`, f.owner, f.store, f.merchant).Scan(&singleID); err != nil {
		t.Fatal(err)
	}
	if err := s.checkCopyWorkerEpochSchema(ctx); err != nil {
		t.Fatal(err)
	}
	// Test fixture only: no migration or application path may open version 1.
	if _, err := f.db.Exec(ctx, "UPDATE app.meli_copy_worker_epoch SET contract_version=$1,maintenance=false WHERE singleton", copycontrol.WorkerContractVersion); err != nil {
		t.Fatal(err)
	}
	first, err := copycontrol.AcquireWorkerSession(ctx, f.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	run, fenced := newCopyWorkerEpochRun(ctx, first)
	defer run.stop(context.Canceled)

	single, err := s.claimCopyTask(fenced)
	if err != nil || single.ID != singleID {
		t.Fatalf("fenced single claim: %v", err)
	}
	coordinator, err := s.claimCopyBatchCoordinatorTask(fenced)
	if err != nil || coordinator.ID != g.coordinator {
		t.Fatalf("fenced coordinator claim: %v", err)
	}
	child, err := s.claimCopyBatchChild(fenced)
	if err != nil || child.ID != childID {
		t.Fatalf("fenced child claim: %v", err)
	}
	// Exercise the real existing budget SQL with the common epoch lock.
	// The controlled dispatch wrapper separately prohibits an actual send.
	if err := s.reserveCopyBatchCoordinatorGET(fenced, coordinator); err != nil {
		t.Fatal(err)
	}
	if err := s.reserveCopyBatchChildGET(fenced, &child); err != nil {
		t.Fatal(err)
	}
	var coordinatorGETs, childGETs int
	if err := f.db.QueryRow(ctx, `SELECT b.provider_get_attempts_reserved,t.provider_get_attempts_reserved
 FROM app.meli_copy_batches b,app.meli_copy_tasks t WHERE b.id=$1::uuid AND t.id=$2::uuid`,
		coordinator.BatchID, child.ID).Scan(&coordinatorGETs, &childGETs); err != nil || coordinatorGETs != 1 || childGETs != 1 {
		t.Fatalf("fenced reservations were not committed exactly once: %d %d %v", coordinatorGETs, childGETs, err)
	}
	snapshot := func() string {
		t.Helper()
		var value string
		if err := f.db.QueryRow(ctx, `SELECT jsonb_build_array(
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM app.meli_copy_tasks t),
 (SELECT jsonb_agg(to_jsonb(b) ORDER BY id) FROM app.meli_copy_batches b),
 (SELECT jsonb_agg(to_jsonb(g) ORDER BY id) FROM app.meli_copy_batch_groups g),
 (SELECT jsonb_agg(to_jsonb(r) ORDER BY batch_id,ordinal) FROM app.meli_copy_batch_selections r),
 (SELECT count(*) FROM app.meli_copy_batch_group_evidence),
 (SELECT count(*) FROM app.own_products),(SELECT count(*) FROM app.media_refs))::text`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	first.Close()
	second, err := copycontrol.AcquireWorkerSession(ctx, f.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Epoch().Number != first.Epoch().Number+1 {
		t.Fatal("takeover did not advance epoch")
	}
	// Each callback gets a fresh cancellation lifetime but the same captured
	// stale epoch. Otherwise one earlier rejection could mask missing fences.
	for _, tc := range []struct {
		name string
		call func(context.Context) error
	}{
		{"single_claim", func(c context.Context) error { _, err := s.claimCopyTask(c); return err }},
		{"single_finish", func(c context.Context) error {
			return s.finishCopyStep(c, single, tokenSnapshot{}, nil, context.Canceled)
		}},
		{"single_product", func(c context.Context) error {
			_, err := s.completeCopyTask(c, single, tokenSnapshot{}, importProductCandidate{})
			return err
		}},
		{"coordinator_claim", func(c context.Context) error { _, err := s.claimCopyBatchCoordinatorTask(c); return err }},
		{"coordinator_reserve", func(c context.Context) error { return s.reserveCopyBatchCoordinatorGET(c, coordinator) }},
		{"coordinator_retry", func(c context.Context) error {
			return s.retryCopyBatchCoordinatorFailure(c, coordinator, ErrListingTransport, time.Second)
		}},
		{"coordinator_checkpoint", func(c context.Context) error {
			return s.saveCopyBatchWork(c, coordinator, nil, copyBatchWork{}, "", 0)
		}},
		{"child_claim", func(c context.Context) error { _, err := s.claimCopyBatchChild(c); return err }},
		{"child_reserve", func(c context.Context) error { return s.reserveCopyBatchChildGET(c, &child) }},
		{"child_release", func(c context.Context) error {
			return s.releaseCopyBatchChild(c, &child, "segment_pending", time.Second, nil, false)
		}},
		{"child_finish", func(c context.Context) error { return s.finishCopyBatchChild(c, &child, "", false) }},
		{"single_cleanup", func(c context.Context) error {
			_, err := s.copyWorkerMutationExec(c, "UPDATE app.meli_copy_tasks SET updated_at=clock_timestamp() WHERE id=$1::uuid", single.ID)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stale, c := newCopyWorkerEpochRun(ctx, first)
			defer stale.stop(context.Canceled)
			if err := tc.call(c); !errors.Is(err, copycontrol.ErrWorkerEpochStale) {
				t.Fatalf("expected stale epoch before business SQL, got %v", err)
			}
			// WithoutCancel recovery may not revive an already retired run.
			if _, err := s.beginCopyWorkerTx(context.WithoutCancel(c)); !errors.Is(err, copycontrol.ErrWorkerEpochStale) {
				t.Fatalf("stale run revived through cleanup context: %v", err)
			}
			if after := snapshot(); after != before {
				t.Fatal("stale epoch changed business data")
			}
		})
	}
}

func TestWB06E1B1ControlledWorkerLifecycle(t *testing.T) {
	requireWB06E1B1Database(t)
	s, db, _, _ := setupRefreshTest(t)
	s.cfg.CopyTasksEnabled = true
	s.cfg.BatchCopyTasksEnabled = true
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_worker_epoch DISABLE TRIGGER meli_copy_worker_epoch_guard"); err != nil {
		t.Fatal(err)
	}
	if err := s.checkCopyWorkerEpochSchema(ctx); !errors.Is(err, errCopyWorkerEpochSchema) {
		t.Fatalf("disabled guard accepted: %v", err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_worker_epoch ENABLE TRIGGER meli_copy_worker_epoch_guard"); err != nil {
		t.Fatal(err)
	}
	start := func(mode copycontrol.SessionMode) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.RunCopyWorker(context.WithValue(ctx, copyWorkerEpochModeKey{}, mode), nil)
		}()
		t.Cleanup(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(8 * time.Second):
				t.Error("controlled worker did not join during cleanup")
			}
		})
		return done
	}
	waitStop := func(done <-chan struct{}, reason string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			t.Fatalf("worker did not stop: %s", reason)
		}
	}
	waitStop(start(copycontrol.SessionDirect), "inert contract")
	waitStop(start("transaction"), "unsupported session mode")
	if _, err := db.Exec(ctx, "UPDATE app.meli_copy_worker_epoch SET contract_version=$1,maintenance=false WHERE singleton", copycontrol.WorkerContractVersion); err != nil {
		t.Fatal(err)
	}
	done := start(copycontrol.SessionDirect)
	var epoch int64
	var pid int32
	deadline := time.Now().Add(5 * time.Second)
	for epoch == 0 {
		if err := db.QueryRow(ctx, "SELECT epoch,COALESCE(holder_pid,0) FROM app.meli_copy_worker_epoch WHERE singleton").Scan(&epoch, &pid); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("controlled worker did not reserve an epoch")
		}
		if epoch == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if s.CopyBatchAPIsEnabled() {
		t.Fatal("unfinished send contract published legacy batch readiness")
	}
	waitStop(start(copycontrol.SessionDirect), "second worker must not fall back to a legacy lane")
	var heldEpoch int64
	if err := db.QueryRow(ctx, "SELECT epoch FROM app.meli_copy_worker_epoch WHERE singleton").Scan(&heldEpoch); err != nil || heldEpoch != epoch {
		t.Fatalf("contender changed epoch: %d %v", heldEpoch, err)
	}
	var terminated bool
	if err := db.QueryRow(ctx, "SELECT pg_terminate_backend($1)", pid).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("isolated lock loss injection failed: %v", err)
	}
	waitStop(done, "lost dedicated session")
	replacement, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if replacement.Epoch().Number != epoch+1 {
		t.Fatal("old runtime reconnected or repeated ownership")
	}
}

func TestWB06E1B1ControlledSendRemainsClosed(t *testing.T) {
	s := &Service{}
	run, ctx := newCopyWorkerEpochRun(t.Context(), nil)
	defer run.stop(context.Canceled)
	get := s.importSourceGetterWithRetry(ctx, "synthetic", nil)
	if err := get("/must-not-send", new(any)); !errors.Is(err, errCopyWorkerSendClosed) {
		t.Fatalf("single provider send not closed: %v", err)
	}
	if !errors.Is(context.Cause(ctx), errCopyWorkerSendClosed) {
		t.Fatal("closed send did not retire all lanes")
	}
	other, batchCtx := newCopyWorkerEpochRun(t.Context(), nil)
	defer other.stop(context.Canceled)
	budget := &copyBatchCoordinatorGETBudget{
		started: time.Now(),
		reserve: func(context.Context, copyBatchCoordinatorTask) error {
			t.Fatal("unimplemented durable send slot allowed budget reservation")
			return nil
		},
	}
	wrapped := budget.wrap(batchCtx, func(string, any) error {
		t.Fatal("unimplemented durable send slot reached provider")
		return nil
	})
	if err := wrapped("/must-not-send", new(any)); !errors.Is(err, errCopyWorkerSendClosed) {
		t.Fatalf("batch provider send not closed: %v", err)
	}
	if budget.attempts != 0 {
		t.Fatal("blocked dispatch consumed GET budget")
	}
}
