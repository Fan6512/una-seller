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

// Exercise the actual three claimed tasks and original Batch/Child budgets,
// not three independent counters. No HTTP transport is enabled.
func TestWB06E1B1ThreeLaneDurableReservation(t *testing.T) {
	requireWB06E1B1Database(t)
	f, ctx := newWB06D34BFixture(t)
	_, childID := f.releaseGroup(t, ctx)
	g, _ := newWB06D34BFixture(t)
	s := &Service{db: f.db}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_store_connections
 SET access_token_expires_at=clock_timestamp()+interval '1 hour' WHERE id IN($1::uuid,$2::uuid)`, f.store, g.store); err != nil {
		t.Fatal(err)
	}
	var singleID string
	if err := f.db.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind)
 VALUES($1::uuid,gen_random_uuid(),$2::uuid,$3,'987654','MLB','remote','MLB900004','single_copy')
 RETURNING id::text`, f.owner, f.store, f.merchant).Scan(&singleID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, "UPDATE app.meli_copy_worker_epoch SET contract_version=1,maintenance=false WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	policy := copycontrol.ExecutionPolicy{Version: 1, Digest: strings.Repeat("a", 64), Mode: "on"}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET policy_version=$1,policy_digest=$2,mode=$3 WHERE singleton`, policy.Version, policy.Digest, policy.Mode); err != nil {
		t.Fatal(err)
	}
	if err := session.PublishHealth(ctx, policy, 15*time.Second, true); err != nil {
		t.Fatal(err)
	}
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	defer run.stop(context.Canceled)
	single, err := s.claimCopyTask(fenced)
	if err != nil || single.ID != singleID {
		t.Fatalf("single claim: %v", err)
	}
	coordinator, err := s.claimCopyBatchCoordinatorTask(fenced)
	if err != nil || coordinator.ID != g.coordinator {
		t.Fatalf("coordinator claim: %v", err)
	}
	child, err := s.claimCopyBatchChild(fenced)
	if err != nil || child.ID != childID {
		t.Fatalf("child claim: %v", err)
	}
	// All actual claims retain the original 120-second database lease.
	// The application cleanup ceiling must leave a safety margin before it.
	var leases int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks
 WHERE id IN($1::uuid,$2::uuid,$3::uuid)
 AND state='running' AND lease_until>clock_timestamp()+interval '110 seconds'
 AND lease_until<=clock_timestamp()+interval '120 seconds'`,
		single.ID, coordinator.ID, child.ID).Scan(&leases); err != nil || leases != 3 {
		t.Fatalf("120-second claim lease boundary: count=%d err=%v", leases, err)
	}
	row, _, err := s.listingScope(ctx, f.owner, f.store, single.Scope)
	if err != nil {
		t.Fatal(err)
	}
	selection := copyBatchSelection{g.store, "MLB", "remote", "MLB900001"}
	coordinatorRow, _, err := s.listingScope(ctx, g.owner, g.store, ListingScope{Site: "MLB", Logistic: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	budget := func(wantCoordinator, wantChild int) {
		t.Helper()
		var coordinatorGETs, childGETs int
		if err := f.db.QueryRow(ctx, `SELECT b.provider_get_attempts_reserved,t.provider_get_attempts_reserved
 FROM app.meli_copy_batches b,app.meli_copy_tasks t WHERE b.id=$1::uuid AND t.id=$2::uuid`,
			coordinator.BatchID, child.ID).Scan(&coordinatorGETs, &childGETs); err != nil || coordinatorGETs != wantCoordinator || childGETs != wantChild {
			t.Fatalf("budget: coordinator=%d child=%d want=%d,%d err=%v", coordinatorGETs, childGETs, wantCoordinator, wantChild, err)
		}
	}
	badRow := coordinatorRow
	badRow.sellerID = "wrong"
	if _, err := s.reserveCopyWorkerCoordinatorSend(fenced, coordinator, selection, badRow); !errors.Is(err, ErrListingAuthorizationChanged) {
		t.Fatalf("drift allowed reservation: %v", err)
	}
	budget(0, 0)
	singleAttempt, err := s.reserveCopyWorkerSingleSend(fenced, single, row)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserveCopyWorkerCoordinatorSend(fenced, coordinator, selection, coordinatorRow); !errors.Is(err, copycontrol.ErrSendPending) {
		t.Fatalf("coordinator bypassed single slot: %v", err)
	}
	budget(0, 0)
	if err := copycontrol.AcknowledgeSend(ctx, f.db, session.Epoch(), singleAttempt, 200, ""); err != nil {
		t.Fatal(err)
	}
	coordinatorAttempt, err := s.reserveCopyWorkerCoordinatorSend(fenced, coordinator, selection, coordinatorRow)
	if err != nil {
		t.Fatal(err)
	}
	budget(1, 0)
	if _, err := s.reserveCopyWorkerChildSend(fenced, &child, row); !errors.Is(err, copycontrol.ErrSendPending) {
		t.Fatalf("child bypassed coordinator slot: %v", err)
	}
	budget(1, 0)
	if err := copycontrol.AcknowledgeSend(ctx, f.db, session.Epoch(), coordinatorAttempt, 200, ""); err != nil {
		t.Fatal(err)
	}
	childAttempt, err := s.reserveCopyWorkerChildSend(fenced, &child, row)
	if err != nil {
		t.Fatal(err)
	}
	budget(1, 1)
	if _, err := s.reserveCopyWorkerSingleSend(fenced, single, row); !errors.Is(err, copycontrol.ErrSendPending) {
		t.Fatalf("single bypassed child slot: %v", err)
	}
	if err := copycontrol.AcknowledgeSend(ctx, f.db, session.Epoch(), childAttempt, 429, "60"); err != nil {
		t.Fatal(err)
	}
	for _, reserve := range []func() (copycontrol.SendAttempt, error){
		func() (copycontrol.SendAttempt, error) {
			return s.reserveCopyWorkerSingleSend(fenced, single, row)
		},
		func() (copycontrol.SendAttempt, error) {
			return s.reserveCopyWorkerCoordinatorSend(fenced, coordinator, selection, coordinatorRow)
		},
		func() (copycontrol.SendAttempt, error) {
			return s.reserveCopyWorkerChildSend(fenced, &child, row)
		},
	} {
		if _, err := reserve(); !errors.Is(err, copycontrol.ErrSendCooling) {
			t.Fatalf("cross-lane cooldown bypass: %v", err)
		}
	}
	budget(1, 1)
	// Policy revocation fences existing worker business mutations as well
	// as send permits in the policy-bound isolation mode.
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET policy_version=policy_version+1,policy_digest=repeat('b',64) WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.beginCopyWorkerTx(fenced); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("old policy allowed business transaction: %v", err)
	}
}

// Hold the first of two Store rows on another connection, prove the claim is
// waiting for Store rather than holding Batch, then pause under the Batch
// lock before releasing Store. Revalidation must prevent the stale claim.
func TestWB06E1B1BatchClaimStoreBeforeBatch(t *testing.T) {
	requireWB06E1B1Database(t)
	f, ctx := newWB06D34BFixtureStores(t, 2, 2)
	if _, err := f.db.Exec(ctx, "UPDATE app.meli_copy_worker_epoch SET contract_version=1,maintenance=false WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	s := &Service{db: f.db}
	storeTx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer storeTx.Rollback(ctx)
	var store string
	if err := storeTx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid ORDER BY id LIMIT 1 FOR UPDATE`, f.owner).Scan(&store); err != nil {
		t.Fatal(err)
	}
	run, fenced := newCopyWorkerEpochRun(ctx, session)
	defer run.stop(context.Canceled)
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, err := s.claimCopyBatchCoordinatorTask(fenced)
		done <- err
	}()
	defer func() {
		run.stop(context.Canceled)
		_ = storeTx.Rollback(ctx)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		if err := f.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
 WHERE datname=current_database() AND pid<>pg_backend_pid()
 AND wait_event_type='Lock' AND query LIKE '%ORDER BY id FOR UPDATE%')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("controlled claim did not wait for Store lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	batchTx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer batchTx.Rollback(ctx)
	var batch string
	if err := batchTx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE NOWAIT`, f.batch).Scan(&batch); err != nil {
		t.Fatalf("claim held Batch before Store: %v", err)
	}
	if _, err := batchTx.Exec(ctx, `UPDATE app.meli_copy_batches SET paused_at=clock_timestamp(),control_version=control_version+1 WHERE id=$1::uuid`, batch); err != nil {
		t.Fatal(err)
	}
	if err := batchTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := storeTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("paused candidate claimed after revalidation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("claim did not finish")
	}
	var queued bool
	if err := f.db.QueryRow(ctx, `SELECT state='queued' AND lease_token IS NULL AND attempts=0 FROM app.meli_copy_tasks WHERE id=$1::uuid`, f.coordinator).Scan(&queued); err != nil || !queued {
		t.Fatalf("paused coordinator was mutated: %v", err)
	}
}
