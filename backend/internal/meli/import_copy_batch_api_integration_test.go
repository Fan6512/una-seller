package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func wb06D35BInput(request string, store string, items ...string) CopyBatchInput {
	in := CopyBatchInput{RequestID: request}
	for _, item := range items {
		in.Selections = append(in.Selections, CopyBatchSelectionInput{
			StoreID: store, Site: "MLB", Logistic: "remote", ItemID: item,
		})
	}
	return in
}

func TestWB06D35BBatchCreateIdempotencyAndPersistedStats(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	in := wb06D35BInput("aa000000-0000-4000-8000-000000000201", store,
		"MLB900201", "MLB900202", "MLB900201")
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatalf("create batch: %v", err)
	}
	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "resolving" || status.CoordinatorState != "queued" ||
		status.Stats.SelectionCount != 2 || status.Stats.ActiveRows != 2 ||
		status.Stats.CompletedRows != 0 || status.Stats.RejectedRows != 0 ||
		len(status.Selections) != 2 {
		t.Fatalf("unexpected initial durable status: %+v", status)
	}

	// A persisted replay is resolved before current store authorization.
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='disconnected'
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, store); err != nil {
		t.Fatal(err)
	}
	replay := wb06D35BInput(in.RequestID, store, "MLB900202", "MLB900201")
	replayedID, err := s.createCopyBatchRecord(ctx, owner, replay)
	if err != nil || replayedID != id {
		t.Fatalf("normalized replay id=%s want=%s err=%v", replayedID, id, err)
	}
	changed := wb06D35BInput(in.RequestID, store, "MLB900201", "MLB900203")
	if _, err := s.createCopyBatchRecord(ctx, owner, changed); !errors.Is(err, ErrCopyBatchRequestConflict) {
		t.Fatalf("same request id with changed payload was accepted: %v", err)
	}

	var batches, selections, coordinators int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`, owner, in.RequestID).Scan(&batches); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, id).Scan(&selections); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`, owner, id).Scan(&coordinators); err != nil {
		t.Fatal(err)
	}
	if batches != 1 || selections != 2 || coordinators != 1 {
		t.Fatalf("idempotent replay duplicated rows: batches=%d selections=%d coordinators=%d", batches, selections, coordinators)
	}
	// The single-only D3.5A claim query must not execute the queued coordinator.
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("batch coordinator became claimable in D3.5B: %v", err)
	}
}

func TestWB06D35BBatchCreateRejectsMissingAnchorAndSingleNormalizedSelection(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	noAnchor := CopyBatchInput{RequestID: "aa000000-0000-4000-8000-000000000202", Selections: []CopyBatchSelectionInput{
		{StoreID: store, Site: "MLA", Logistic: "remote", ItemID: "MLA900201"},
		{StoreID: store, Site: "MLA", Logistic: "remote", ItemID: "MLA900202"},
	}}
	if _, err := s.createCopyBatchRecord(ctx, owner, noAnchor); !errors.Is(err, ErrCopyBatchAnchorUnavailable) {
		t.Fatalf("batch without an authorized site anchor returned %v", err)
	}
	valid := wb06D35BInput("aa000000-0000-4000-8000-000000000203", store, "MLB900203", "MLB900204")
	if _, err := s.createCopyBatchRecord(ctx, owner, valid); err != nil {
		t.Fatalf("create valid batch before replay conflict: %v", err)
	}
	changedToSingleton := wb06D35BInput(valid.RequestID, store, "MLB900203", "MLB900203")
	if _, err := s.createCopyBatchRecord(ctx, owner, changedToSingleton); !errors.Is(err, ErrCopyBatchRequestConflict) {
		t.Fatalf("same request id with a normalized singleton payload did not conflict: %v", err)
	}
	single := wb06D35BInput("aa000000-0000-4000-8000-000000000204", store, "MLB900205", "MLB900205")
	_, err := s.createCopyBatchRecord(ctx, owner, single)
	var tooSmall *CopyBatchSelectionTooSmallError
	if !errors.As(err, &tooSmall) || tooSmall.Selection.ItemID != "MLB900205" {
		t.Fatalf("single normalized row did not return its canonical coordinate: %v", err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rejected requests changed valid batch count: got %d want=1", count)
	}
}

func TestWB06D35BBatchCancelAtomicAndIdempotent(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000204", store, "MLB900204", "MLB900205")
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='unresolved',reason_code='identity_unresolved'
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=1`, owner, id); err != nil {
		t.Fatal(err)
	}
	const cancelers = 4
	var cancelWG sync.WaitGroup
	cancelErrors := make(chan error, cancelers)
	for i := 0; i < cancelers; i++ {
		cancelWG.Add(1)
		go func() {
			defer cancelWG.Done()
			cancelErrors <- s.cancelCopyBatchRecord(ctx, owner, id)
		}()
	}
	cancelWG.Wait()
	close(cancelErrors)
	for err := range cancelErrors {
		if err != nil {
			t.Fatalf("concurrent cancel: %v", err)
		}
	}
	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "cancelled" || status.CancelledAt == nil || status.FinishedAt == nil ||
		status.CoordinatorState != "cancelled" || status.Stats.ActiveRows != 0 ||
		status.Stats.CancelledRows != 1 || status.Stats.NeedsReviewRows != 1 || status.Stats.SelectionCount != 2 {
		t.Fatalf("atomic cancellation result is incomplete: %+v", status)
	}
	if status.Selections[0].State != "unresolved" || status.Selections[1].State != "cancelled" {
		t.Fatalf("cancellation did not preserve settled unresolved outcome: %+v", status.Selections)
	}
	var lease, checkpoint, settlement, recovery *string
	var taskState string
	if err := db.QueryRow(ctx, `SELECT state,lease_token::text,checkpoint::text,settlement_reason,identity_recovery_state
 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`,
		owner, id).Scan(&taskState, &lease, &checkpoint, &settlement, &recovery); err != nil {
		t.Fatal(err)
	}
	if taskState != "cancelled" || lease != nil || checkpoint != nil || settlement != nil || recovery != nil {
		t.Fatalf("coordinator cancellation did not clear execution state: state=%s lease=%v checkpoint=%v settlement=%v recovery=%v",
			taskState, lease, checkpoint, settlement, recovery)
	}
	firstCancelled, firstFinished := *status.CancelledAt, *status.FinishedAt
	if err := s.cancelCopyBatchRecord(ctx, owner, id); err != nil {
		t.Fatalf("idempotent repeat cancel: %v", err)
	}
	again, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if again.State != "cancelled" || again.CancelledAt == nil || again.FinishedAt == nil ||
		!again.CancelledAt.Equal(firstCancelled) || !again.FinishedAt.Equal(firstFinished) {
		t.Fatalf("repeat cancellation rewrote terminal timestamps: %+v", again)
	}
	if _, err := s.getCopyBatch(ctx, "550e8400-e29b-41d4-a716-446655440000", id); !errors.Is(err, ErrCopyBatchNotFound) {
		t.Fatalf("cross-owner batch read was not hidden: %v", err)
	}
	if err := s.cancelCopyBatchRecord(ctx, "550e8400-e29b-41d4-a716-446655440000", id); !errors.Is(err, ErrCopyBatchNotFound) {
		t.Fatalf("cross-owner batch cancel was not hidden: %v", err)
	}
}

func TestWB06D35BBatchCancelPreservesCompletedGroupAndSettlesPartial(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000205", store,
		"MLB900206", "MLB900207", "MLB900208")
	batchID, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	var merchant string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	group1, group2 := "bb000000-0000-4000-8000-000000000201", "bb000000-0000-4000-8000-000000000202"
	evidence1, evidence2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	partition := map[string]any{
		"merchant_id": merchant, "ordinals": []int{1, 2, 3},
		"partition_digest": strings.Repeat("c", 64), "authorization_state": "active",
		"blocked_reason": nil, "blocked_at": nil,
	}
	partitionJSON, err := json.Marshal(map[string]any{"version": 1, "partitions": []any{partition}})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$3::jsonb
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, batchID, string(partitionJSON)); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		id, key string
		ordinal int
		digest  string
	}{{group1, "11111", 1, evidence1}, {group2, "22222", 2, evidence2}} {
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up',$5,$6,1,$7,1,'{"version":1}'::jsonb,'released')`,
			item.id, owner, batchID, merchant, item.key, item.ordinal, item.digest); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='grouped',merchant_id=$3,identity_model='up',identity_key=$4,group_id=$5::uuid
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=$6`,
			owner, batchID, merchant, item.key, item.id, item.ordinal); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='rejected',merchant_id=$3,reason_code='source_rejected'
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=3`, owner, batchID, merchant); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		group, request, source string
	}{
		{group1, group1, "MLB900206"},
		{group2, group2, "MLB900207"},
	} {
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,
  task_kind,batch_id,batch_group_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote',$5,'batch_group_copy',$6::uuid,$2::uuid)`,
			owner, item.request, store, merchant, item.source, batchID); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_groups
 SET state='completed',planning_evidence_version=NULL,planning_identity_evidence=NULL,
     finished_at=$3,updated_at=$3
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND id=$4::uuid`, owner, batchID, now, group1); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='completed',finished_at=$3,checkpoint=NULL,lease_token=NULL,lease_until=NULL,updated_at=$3
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND batch_group_id=$4::uuid AND task_kind='batch_group_copy'`,
		owner, batchID, now, group1); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_group_evidence
 (owner_user_id,batch_id,group_id,evidence_version,identity_evidence,evidence_digest,
  final_revalidation_digest,candidate_digest,observed_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,1,'{"version":1}'::jsonb,$4,$5,$6,$7)`,
		owner, batchID, group1, evidence1, strings.Repeat("d", 64), strings.Repeat("e", 64), now); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='resolved',finished_at=$3,updated_at=$3
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`, owner, batchID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET state='copying',updated_at=$3
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, batchID, now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := s.cancelCopyBatchRecord(ctx, owner, batchID); err != nil {
		t.Fatalf("cancel partially completed batch: %v", err)
	}
	status, err := s.getCopyBatch(ctx, owner, batchID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "partial" || status.CancelledAt == nil ||
		status.Stats.CompletedProducts != 1 || status.Stats.CompletedRows != 1 ||
		status.Stats.CancelledRows != 1 || status.Stats.RejectedRows != 1 ||
		status.Stats.ActiveRows != 0 || status.Stats.SelectionCount != 3 {
		t.Fatalf("partial cancellation statistics incorrect: %+v", status)
	}
	if status.Selections[0].State != "grouped" || status.Selections[1].State != "cancelled" ||
		status.Selections[2].State != "rejected" {
		t.Fatalf("cancellation did not preserve settled row outcomes: %+v", status.Selections)
	}
	var groupState, childState string
	if err := db.QueryRow(ctx, `SELECT g.state,t.state FROM app.meli_copy_batch_groups g
 JOIN app.meli_copy_tasks t ON t.owner_user_id=g.owner_user_id AND t.batch_id=g.batch_id
  AND t.batch_group_id=g.id AND t.task_kind='batch_group_copy'
 WHERE g.owner_user_id=$1::uuid AND g.batch_id=$2::uuid AND g.id=$3::uuid`, owner, batchID, group2).Scan(&groupState, &childState); err != nil {
		t.Fatal(err)
	}
	if groupState != "cancelled" || childState != "cancelled" {
		t.Fatalf("released group/child not atomically cancelled: group=%s child=%s", groupState, childState)
	}
	var completedGroup, completedTask, evidenceCount int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_groups
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND id=$3::uuid AND state='completed'`, owner, batchID, group1).Scan(&completedGroup); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND batch_group_id=$3::uuid
   AND task_kind='batch_group_copy' AND state='completed'`, owner, batchID, group1).Scan(&completedTask); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_group_evidence
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND group_id=$3::uuid`, owner, batchID, group1).Scan(&evidenceCount); err != nil {
		t.Fatal(err)
	}
	if completedGroup != 1 || completedTask != 1 || evidenceCount != 1 {
		t.Fatalf("completed outcome was modified: group=%d task=%d evidence=%d", completedGroup, completedTask, evidenceCount)
	}
}

func TestWB06D35BBatchCancelOnCompletedReturnsOriginalOutcome(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	fixture, ctx := newWB06D34BFixture(t)
	groupID, childID := fixture.releaseGroup(t, ctx)
	fixture.completeGroup(t, ctx, groupID, childID)
	s := &Service{db: fixture.db}

	before, err := s.getCopyBatch(ctx, fixture.owner, fixture.batch)
	if err != nil {
		t.Fatal(err)
	}
	if before.State != "completed" || before.CancelledAt != nil || before.FinishedAt == nil ||
		before.Stats.CompletedProducts != 1 || before.Stats.CompletedRows != 2 ||
		before.Stats.DeduplicatedRows != 1 {
		t.Fatalf("completed fixture has unexpected outcome: %+v", before)
	}
	if err := s.cancelCopyBatchRecord(ctx, fixture.owner, fixture.batch); err != nil {
		t.Fatalf("cancel completed batch must be an idempotent no-op: %v", err)
	}
	after, err := s.getCopyBatch(ctx, fixture.owner, fixture.batch)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != "completed" || after.CancelledAt != nil || after.FinishedAt == nil ||
		!after.FinishedAt.Equal(*before.FinishedAt) ||
		after.Stats.CompletedProducts != before.Stats.CompletedProducts ||
		after.Stats.CompletedRows != before.Stats.CompletedRows {
		t.Fatalf("cancel rewrote completed batch outcome: before=%+v after=%+v", before, after)
	}
}

func TestWB06D35BBatchConcurrentReplayCreatesOneAggregate(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000206", store, "MLB900209", "MLB900210")

	const workers = 8
	var wg sync.WaitGroup
	ids := make(chan string, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := s.createCopyBatchRecord(ctx, owner, in)
			if err != nil {
				errs <- err
				return
			}
			ids <- id
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var id string
	for got := range ids {
		if id == "" {
			id = got
		} else if got != id {
			t.Fatalf("concurrent replay created different batches: %s and %s", id, got)
		}
	}
	if id == "" {
		t.Fatal("concurrent create returned no batch id")
	}
	var batches, selections, coordinators int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`,
		owner, in.RequestID).Scan(&batches); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`,
		owner, id).Scan(&selections); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`,
		owner, id).Scan(&coordinators); err != nil {
		t.Fatal(err)
	}
	if batches != 1 || selections != 2 || coordinators != 1 {
		t.Fatalf("concurrent replay produced duplicate durable rows: batch=%d selections=%d coordinators=%d", batches, selections, coordinators)
	}
}

func TestWB06D35BBatchUUIDCollisionRetriesWithoutAdoptingSingleTask(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const collision = "aa000000-0000-4000-8000-000000000207"
	const nextID = "aa000000-0000-4000-8000-000000000208"
	var merchant string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote','MLB900211','single_copy')`,
		owner, collision, store, merchant); err != nil {
		t.Fatal(err)
	}
	ids := []string{collision, nextID}
	next := 0
	generator := func(context.Context, pgx.Tx) (string, error) {
		if next >= len(ids) {
			return "", fmt.Errorf("unexpected batch id generation %d", next)
		}
		id := ids[next]
		next++
		return id, nil
	}
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000209", store, "MLB900212", "MLB900213")
	id, err := s.createCopyBatchRecordWithID(ctx, owner, in, generator)
	if err != nil || id != nextID || next != 2 {
		t.Fatalf("UUID collision retry id=%s generated=%d err=%v", id, next, err)
	}
	var collisionBatches, nextBatches, originalTasks int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, collision).Scan(&collisionBatches); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, nextID).Scan(&nextBatches); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid AND task_kind='single_copy'`, owner, collision).Scan(&originalTasks); err != nil {
		t.Fatal(err)
	}
	if collisionBatches != 0 || nextBatches != 1 || originalTasks != 1 {
		t.Fatalf("UUID collision damaged/adopted the existing single task: collisionBatch=%d nextBatch=%d originalTask=%d",
			collisionBatches, nextBatches, originalTasks)
	}
}

func TestWB06D35BBatchAPIAndWorkerRemainClosed(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if s.CopyBatchAPIsEnabled() {
		t.Fatal("D3.5B batch API gate unexpectedly enabled")
	}
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000210", store, "MLB900214", "MLB900215")
	if _, err := s.StartCopyBatch(ctx, owner, in); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("public batch create did not remain closed: %v", err)
	}
	if _, err := s.GetCopyBatch(ctx, owner, "aa000000-0000-4000-8000-000000000211"); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("public batch query did not remain closed: %v", err)
	}
	if _, err := s.CancelCopyBatch(ctx, owner, "aa000000-0000-4000-8000-000000000211"); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatalf("public batch cancel did not remain closed: %v", err)
	}
	var batches, tasks int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid`, owner).Scan(&batches); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND task_kind IN ('batch_resolve','batch_group_copy')`, owner).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if batches != 0 || tasks != 0 {
		t.Fatalf("closed public API created rows: batches=%d batchTasks=%d", batches, tasks)
	}
}

func TestWB06D35BBatchCreatePersistsRejectedSelectionAlongsideValidAnchor(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, _, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	in := CopyBatchInput{RequestID: "aa000000-0000-4000-8000-000000000211", Selections: []CopyBatchSelectionInput{
		{StoreID: store, Site: "MLB", Logistic: "remote", ItemID: "MLB900311"},
		{StoreID: store, Site: "MLA", Logistic: "remote", ItemID: "MLA900312"},
	}}
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatalf("create mixed-admission batch: %v", err)
	}
	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if status.Stats.SelectionCount != 2 || status.Stats.ActiveRows != 1 ||
		status.Stats.RejectedRows != 1 || status.State != "resolving" {
		t.Fatalf("mixed-admission statistics are wrong: %+v", status.Stats)
	}
	if status.Selections[0].Site != "MLA" || status.Selections[0].State != "rejected" ||
		status.Selections[0].ReasonCode != "site_not_authorized" ||
		status.Selections[1].Site != "MLB" || status.Selections[1].State != "pending_identity" {
		t.Fatalf("invalid row was not retained independently of the valid anchor: %+v", status.Selections)
	}
}

func TestWB06D35BBatchCancelPreservesNeedsReviewGroup(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	in := wb06D35BInput("aa000000-0000-4000-8000-000000000212", store, "MLB900313", "MLB900314")
	batchID, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	var merchant string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	groupReleased := "bb000000-0000-4000-8000-000000000211"
	groupReview := "bb000000-0000-4000-8000-000000000212"
	partition := map[string]any{
		"merchant_id": merchant, "ordinals": []int{1, 2},
		"partition_digest": strings.Repeat("c", 64), "authorization_state": "active",
		"blocked_reason": nil, "blocked_at": nil,
	}
	partitionJSON, err := json.Marshal(map[string]any{"version": 1, "partitions": []any{partition}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=$3::jsonb,updated_at=$4
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, batchID, string(partitionJSON), now); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='grouped',merchant_id=$3,identity_model='up',identity_key='11111',group_id=$4::uuid
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=1`,
		owner, batchID, merchant, groupReleased); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='needs_review',reason_code='identity_conflict',merchant_id=$3,
     identity_model='up',identity_key='22222',group_id=$4::uuid
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=2`,
		owner, batchID, merchant, groupReview); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up','11111',1,1,$5,1,'{"version":1}'::jsonb,'released')`,
		groupReleased, owner, batchID, merchant, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  state,reason_code,finished_at,updated_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up','22222',2,1,'needs_review','identity_conflict',$5,$5)`,
		groupReview, owner, batchID, merchant, now); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,
  task_kind,batch_id,batch_group_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote','MLB900313',
  'batch_group_copy',$5::uuid,$2::uuid)`,
		owner, groupReleased, store, merchant, batchID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := s.cancelCopyBatchRecord(ctx, owner, batchID); err != nil {
		t.Fatalf("cancel batch with a settled needs-review group: %v", err)
	}
	status, err := s.getCopyBatch(ctx, owner, batchID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "cancelled" || status.CancelledAt == nil ||
		status.Stats.CancelledRows != 1 || status.Stats.NeedsReviewRows != 1 ||
		status.Stats.ActiveRows != 0 || status.Stats.NeedsReviewGroups != 1 {
		t.Fatalf("cancellation aggregate did not preserve settled review group: %+v", status)
	}
	if len(status.Selections) != 2 ||
		status.Selections[0].State != "cancelled" || status.Selections[0].GroupState == nil ||
		*status.Selections[0].GroupState != "cancelled" ||
		status.Selections[1].State != "needs_review" || status.Selections[1].GroupState == nil ||
		*status.Selections[1].GroupState != "needs_review" {
		t.Fatalf("cancellation overwrote a settled needs-review outcome: %+v", status.Selections)
	}
}

func TestWB06D35BBatchCreatePersistsMaximumSelectionSet(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, _, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	items := make([]string, 0, maxCopyBatchSelections)
	for i := 1; i <= maxCopyBatchSelections; i++ {
		items = append(items, fmt.Sprintf("MLB%06d", i))
	}
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000215", store, items...)
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatalf("create maximum-size batch: %v", err)
	}
	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if status.Stats.SelectionCount != maxCopyBatchSelections ||
		status.Stats.ActiveRows != maxCopyBatchSelections ||
		status.Stats.CompletedRows != 0 || status.Stats.RejectedRows != 0 ||
		len(status.Selections) != maxCopyBatchSelections {
		t.Fatalf("maximum-size Batch was not persisted as one complete snapshot: %+v", status.Stats)
	}
}

func TestWB06D35BBatchCancelPreservesBlockedPartitionGroup(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	in := wb06D35BInput("aa000000-0000-4000-8000-000000000217", store, "MLB900317", "MLB900318")
	batchID, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	var merchant string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	groupID := "bb000000-0000-4000-8000-000000000217"
	blockedAt := time.Now().UTC()
	partition := map[string]any{
		"merchant_id": merchant, "ordinals": []int{1, 2},
		"partition_digest": strings.Repeat("d", 64), "authorization_state": "blocked",
		"blocked_reason": "authorization_changed", "blocked_at": blockedAt.Format(time.RFC3339Nano),
	}
	partitionJSON, err := json.Marshal(map[string]any{"version": 1, "partitions": []any{partition}})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=$3::jsonb,updated_at=$4
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, batchID, string(partitionJSON), blockedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='needs_review',reason_code='authorization_changed',merchant_id=$3,
     identity_model='up',identity_key='33333',group_id=$4::uuid
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, batchID, merchant, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,
  plan_revision,state,reason_code,finished_at,updated_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up','33333',1,1,'blocked','authorization_changed',$5,$5)`,
		groupID, owner, batchID, merchant, blockedAt); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if err := s.cancelCopyBatchRecord(ctx, owner, batchID); err != nil {
		t.Fatalf("cancel batch with a blocked merchant partition/group: %v", err)
	}
	status, err := s.getCopyBatch(ctx, owner, batchID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "cancelled" || status.CancelledAt == nil ||
		status.Stats.SelectionCount != 2 || status.Stats.ActiveRows != 0 ||
		status.Stats.NeedsReviewRows != 2 || status.Stats.NeedsReviewGroups != 1 ||
		status.Stats.CancelledRows != 0 || len(status.Selections) != 2 {
		t.Fatalf("blocked partition cancellation aggregate is inconsistent: %+v", status.Stats)
	}
	for _, selection := range status.Selections {
		if selection.State != "needs_review" || selection.ReasonCode != "authorization_changed" ||
			selection.GroupState == nil || *selection.GroupState != "blocked" {
			t.Fatalf("cancellation overwrote blocked partition/group evidence: %+v", selection)
		}
	}
}

func TestWB06D35BBatchCancelMaximumSelectionSet(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	items := make([]string, 0, maxCopyBatchSelections)
	for i := 1; i <= maxCopyBatchSelections; i++ {
		items = append(items, fmt.Sprintf("MLB%06d", i))
	}
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000216", store, items...)
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatalf("create maximum-size batch before cancellation: %v", err)
	}

	started := time.Now()
	if err := s.cancelCopyBatchRecord(ctx, owner, id); err != nil {
		t.Fatalf("cancel maximum-size batch: %v", err)
	}
	elapsed := time.Since(started)
	t.Logf("100-selection cancellation transaction: %s (service deadline: 5s)", elapsed)
	if elapsed >= 5*time.Second {
		t.Fatalf("100-selection cancellation exceeded its 5-second service budget: %s", elapsed)
	}

	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "cancelled" || status.CancelledAt == nil || status.FinishedAt == nil ||
		status.CoordinatorState != "cancelled" || status.Stats.SelectionCount != maxCopyBatchSelections ||
		status.Stats.CancelledRows != maxCopyBatchSelections || status.Stats.ActiveRows != 0 ||
		status.Stats.NeedsReviewRows != 0 || len(status.Selections) != maxCopyBatchSelections {
		t.Fatalf("100-selection cancellation did not settle the entire batch: state=%s stats=%+v selections=%d",
			status.State, status.Stats, len(status.Selections))
	}
	for _, selection := range status.Selections {
		if selection.State != "cancelled" || selection.ReasonCode != "user_cancelled" {
			t.Fatalf("selection ordinal %d was not cancelled: %+v", selection.Ordinal, selection)
		}
	}

	var cancelledRows, activeRows, distinctUpdatedAt int
	if err := db.QueryRow(ctx, `SELECT
 count(*) FILTER (WHERE state='cancelled'),
 count(*) FILTER (WHERE state IN ('pending_identity','resolved','grouped')),
 count(DISTINCT updated_at)
 FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, id).Scan(
		&cancelledRows, &activeRows, &distinctUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if cancelledRows != maxCopyBatchSelections || activeRows != 0 || distinctUpdatedAt != 1 {
		t.Fatalf("100-row cancellation persistence is inconsistent: cancelled=%d active=%d distinct_updated_at=%d",
			cancelledRows, activeRows, distinctUpdatedAt)
	}

	firstCancelled, firstFinished := *status.CancelledAt, *status.FinishedAt
	if err := s.cancelCopyBatchRecord(ctx, owner, id); err != nil {
		t.Fatalf("repeat maximum-size cancellation: %v", err)
	}
	again, err := s.getCopyBatch(ctx, owner, id)
	if err != nil {
		t.Fatal(err)
	}
	if again.CancelledAt == nil || again.FinishedAt == nil ||
		!again.CancelledAt.Equal(firstCancelled) || !again.FinishedAt.Equal(firstFinished) {
		t.Fatalf("repeat 100-selection cancellation rewrote batch timestamps: %+v", again)
	}
	var repeatedDistinctUpdatedAt int
	if err := db.QueryRow(ctx, `SELECT count(DISTINCT updated_at)
 FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, id).Scan(&repeatedDistinctUpdatedAt); err != nil {
		t.Fatal(err)
	}
	if repeatedDistinctUpdatedAt != distinctUpdatedAt {
		t.Fatalf("repeat cancellation rewrote Selection timestamps: distinct updated_at %d -> %d",
			distinctUpdatedAt, repeatedDistinctUpdatedAt)
	}
}

func TestWB06D35BBatchPrimaryKeyCollisionRetriesWithoutAdoptingExistingBatch(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}

	const nextID = "aa000000-0000-4000-8000-000000000213"
	ids := []string{f.batch, nextID}
	next := 0
	generator := func(context.Context, pgx.Tx) (string, error) {
		if next >= len(ids) {
			return "", fmt.Errorf("unexpected batch id generation %d", next)
		}
		id := ids[next]
		next++
		return id, nil
	}
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000214", f.store, "MLB900315", "MLB900316")
	id, err := s.createCopyBatchRecordWithID(ctx, f.owner, in, generator)
	if err != nil || id != nextID || next != 2 {
		t.Fatalf("Batch primary-key collision retry id=%s generated=%d err=%v", id, next, err)
	}
	var originalRequest, originalCoordinators, newBatches, newCoordinators string
	if err := f.db.QueryRow(ctx, `SELECT request_id::text FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid`,
		f.owner, f.batch).Scan(&originalRequest); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `SELECT count(*)::text FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`, f.owner, f.batch).Scan(&originalCoordinators); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `SELECT count(*)::text FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND request_id=$3::uuid`, f.owner, nextID, in.RequestID).Scan(&newBatches); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `SELECT count(*)::text FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`, f.owner, nextID).Scan(&newCoordinators); err != nil {
		t.Fatal(err)
	}
	if originalRequest != f.batch || originalCoordinators != "1" || newBatches != "1" || newCoordinators != "1" {
		t.Fatalf("existing Batch was adopted or rewritten: original_request=%s original_coordinators=%s new_batches=%s new_coordinators=%s",
			originalRequest, originalCoordinators, newBatches, newCoordinators)
	}
}
