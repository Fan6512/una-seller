package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type wb06D34BFixture struct {
	db              *pgxpool.Pool
	owner           string
	store           string
	merchant        string
	batch           string
	coordinator     string
	keepCoordinator bool
}

func newWB06D34BFixture(t *testing.T) (*wb06D34BFixture, context.Context) {
	t.Helper()
	return newWB06D34BFixtureCount(t, 2)
}

func newWB06D34BFixtureCount(t *testing.T, count int) (*wb06D34BFixture, context.Context) {
	t.Helper()
	return newWB06D34BFixtureStores(t, count, 1)
}

func newWB06D34BFixtureStores(t *testing.T, count, stores int) (*wb06D34BFixture, context.Context) {
	t.Helper()
	_, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	var merchant string
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	f := &wb06D34BFixture{db: db, owner: owner, store: store, merchant: merchant}
	if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&f.batch); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batches(id,owner_user_id,request_id,payload_digest)
 VALUES($1::uuid,$2::uuid,$1::uuid,$3)`, f.batch, owner, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	storeIDs := []string{store}
	for i := 1; i < stores; i++ {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
 VALUES($1::uuid,$2,'disconnected') RETURNING id::text`, owner, fmt.Sprintf("%s%03d", merchant, i)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		storeIDs = append(storeIDs, id)
	}
	for ordinal := 1; ordinal <= count; ordinal++ {
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_selections
 (owner_user_id,batch_id,ordinal,store_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,$2::uuid,$3,$4::uuid,'MLB','remote',$5)`,
			owner, f.batch, ordinal, storeIDs[(ordinal-1)%len(storeIDs)], fmt.Sprintf("MLB%d", 900000+ordinal)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote','MLB900001','batch_resolve',$2::uuid)
 RETURNING id::text`, owner, f.batch, store, merchant).Scan(&f.coordinator); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return f, ctx
}

func wb06PartitionJSON(t *testing.T, merchant, state, reason string) []byte {
	t.Helper()
	part := map[string]any{
		"merchant_id":         merchant,
		"ordinals":            []int{1, 2},
		"partition_digest":    strings.Repeat("a", 64),
		"authorization_state": state,
		"blocked_reason":      nil,
		"blocked_at":          nil,
	}
	if state == "blocked" {
		part["blocked_reason"] = reason
		part["blocked_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "partitions": []any{part}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func (f *wb06D34BFixture) releaseGroup(t *testing.T, ctx context.Context) (groupID, childID string) {
	t.Helper()
	if err := f.db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET merchant_id=$3,identity_model='up',identity_key='12345',state='grouped',group_id=$4::uuid
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND (NOT $5 OR ordinal<=2)`, f.owner, f.batch, f.merchant, groupID, f.keepCoordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=jsonb_set($3::jsonb,'{partitions,0,ordinals}',
 (SELECT jsonb_agg(ordinal ORDER BY ordinal) FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND merchant_id=$4)),updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, f.owner, f.batch, wb06PartitionJSON(t, f.merchant, "active", ""), f.merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up','12345',1,1,$5,1,'{"version":1}'::jsonb,'released')`,
		groupID, f.owner, f.batch, f.merchant, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,
  task_kind,batch_id,batch_group_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote','MLB900001',
  'batch_group_copy',$5::uuid,$2::uuid)
 RETURNING id::text`, f.owner, groupID, f.store, f.merchant, f.batch).Scan(&childID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='resolved',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND NOT $2`, f.coordinator, f.keepCoordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET state='copying',updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	return groupID, childID
}

func (f *wb06D34BFixture) completeGroup(t *testing.T, ctx context.Context, groupID, childID string) {
	t.Helper()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_groups
 SET state='completed',planning_evidence_version=NULL,planning_identity_evidence=NULL,
     finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='completed',finished_at=clock_timestamp(),checkpoint=NULL,lease_token=NULL,lease_until=NULL,
     updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_group_evidence
 (owner_user_id,batch_id,group_id,evidence_version,identity_evidence,evidence_digest,
  final_revalidation_digest,candidate_digest,observed_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,1,'{"version":1}'::jsonb,$4,$5,$6,clock_timestamp())`,
		f.owner, f.batch, groupID, strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET state='completed',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND NOT $2`, f.batch, f.keepCoordinator); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func (f *wb06D34BFixture) blockReleasedGroup(t *testing.T, ctx context.Context, groupID, childID string) {
	t.Helper()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	f.settleBlockedGroup(t, ctx, tx, groupID, childID)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func (f *wb06D34BFixture) settleBlockedGroup(t *testing.T, ctx context.Context, tx pgx.Tx, groupID, childID string) {
	t.Helper()
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=$3::jsonb,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, f.owner, f.batch, wb06PartitionJSON(t, f.merchant, "blocked", "identity_conflict")); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_groups
 SET state='needs_review',reason_code='identity_conflict',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='needs_review',error_code='identity_conflict',finished_at=clock_timestamp(),
     checkpoint=NULL,lease_token=NULL,lease_until=NULL,settlement_reason=NULL,identity_recovery_state=NULL,
     updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='needs_review',reason_code='identity_conflict',updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET state='needs_review',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
}

func requireWB06SQLState(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL SQLSTATE %s, got nil", code)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("expected PostgreSQL SQLSTATE %s, got %v", code, err)
	}
}

func TestWB06D34BBatchSchemaReplayAndRLS(t *testing.T) {
	_, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatalf("second migration apply must be idempotent: %v", err)
	}
	for _, table := range []string{
		"app.meli_copy_batches",
		"app.meli_copy_batch_selections",
		"app.meli_copy_batch_groups",
		"app.meli_copy_batch_group_evidence",
	} {
		var enabled bool
		var policies int
		if err := db.QueryRow(ctx, `SELECT c.relrowsecurity,
 (SELECT count(*) FROM pg_policy p WHERE p.polrelid=c.oid)
 FROM pg_class c WHERE c.oid=$1::regclass`, table).Scan(&enabled, &policies); err != nil {
			t.Fatal(err)
		}
		if !enabled || policies != 0 {
			t.Fatalf("%s RLS enabled=%t policies=%d, want enabled with no public policies", table, enabled, policies)
		}
	}
	var count, invalid int
	if err := db.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE NOT convalidated) FROM pg_constraint
 WHERE conrelid='app.meli_copy_tasks'::regclass
   AND conname IN ('meli_copy_tasks_state_v2_check','meli_copy_tasks_finished_at_null_v2_check',
                   'meli_copy_tasks_finished_at_active_v2_check','meli_copy_tasks_terminal_checkpoint_v2_check',
                   'meli_copy_tasks_kind_state_check','meli_copy_tasks_kind_association_check',
                   'meli_copy_tasks_provider_get_attempts_check','meli_copy_tasks_batch_owner_fk',
                   'meli_copy_tasks_batch_group_owner_fk')
`).Scan(&count, &invalid); err != nil || count != 9 || invalid != 0 {
		t.Fatalf("task schema expected 9 validated constraints: count=%d invalid=%d err=%v", count, invalid, err)
	}

	request := "aa000000-0000-4000-8000-000000000101"
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,'987654','987654','MLB','remote','MLB900101')`, owner, request, store); err != nil {
		t.Fatalf("legacy single_copy insert must remain valid: %v", err)
	}
	var kind string
	var gets int
	var recovery, settlement *string
	if err := db.QueryRow(ctx, `SELECT task_kind,provider_get_attempts_reserved,identity_recovery_state,settlement_reason
 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`, owner, request).
		Scan(&kind, &gets, &recovery, &settlement); err != nil {
		t.Fatal(err)
	}
	if kind != "single_copy" || gets != 0 || recovery != nil || settlement != nil {
		t.Fatalf("single_copy defaults changed: kind=%s gets=%d recovery=%v settlement=%v", kind, gets, recovery, settlement)
	}
}

func TestWB06D34BBatchCoordinatorAndDeferredGroupMatrix(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)

	var state string
	if err := f.db.QueryRow(ctx, `SELECT g.state FROM app.meli_copy_batch_groups g WHERE g.id=$1::uuid`, groupID).Scan(&state); err != nil || state != "released" {
		t.Fatalf("released group not persisted: %s %v", state, err)
	}
	f.completeGroup(t, ctx, groupID, childID)
	if err := f.db.QueryRow(ctx, `SELECT state FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&state); err != nil || state != "completed" {
		t.Fatalf("completed batch not persisted: %s %v", state, err)
	}

	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM app.meli_copy_tasks WHERE id=$1::uuid`, f.coordinator); err == nil {
		t.Fatal("direct coordinator deletion unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	_ = tx.Rollback(ctx)

	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_group_evidence WHERE group_id=$1::uuid`, groupID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("completed group final evidence count=%d err=%v", count, err)
	}
}

func TestWB06D34BIdentityRecoveryMarkerTransitions(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)

	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
     provider_get_attempts_reserved=1,updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err == nil {
		t.Fatal("first GET reservation without durable pending marker unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
     provider_get_attempts_reserved=1,identity_recovery_state='pending',updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET provider_get_attempts_reserved=3,identity_recovery_state='pending',updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err == nil {
		t.Fatal("child GET counter accepted an increment larger than one")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET identity_recovery_state='block_required',updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatalf("pending must escalate to block_required: %v", err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET provider_get_attempts_reserved=2,updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err == nil {
		t.Fatal("block_required child unexpectedly reserved another provider GET")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET identity_recovery_state='pending' WHERE id=$1::uuid`, childID); err == nil {
		t.Fatal("block_required downgrade unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET identity_recovery_state=NULL WHERE id=$1::uuid`, childID); err == nil {
		t.Fatal("nonterminal recovery marker clear unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	for _, state := range []string{"completed", "needs_review"} {
		_, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state=$2,finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,identity_recovery_state=NULL
 WHERE id=$1::uuid`, childID, state)
		requireWB06SQLState(t, err, "23514")
	}

	f.blockReleasedGroup(t, ctx, groupID, childID)
	var marker *string
	var state string
	if err := f.db.QueryRow(ctx, `SELECT identity_recovery_state,state FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID).Scan(&marker, &state); err != nil {
		t.Fatal(err)
	}
	if marker != nil || state != "needs_review" {
		t.Fatalf("terminal settlement did not atomically clear marker: marker=%v state=%s", marker, state)
	}
}

func TestWB06D34BSealedPartitionBlockIsAtomicAndFenced(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)

	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=$3::jsonb WHERE id=$1::uuid AND owner_user_id=$2::uuid`,
		f.batch, f.owner, wb06PartitionJSON(t, f.merchant, "blocked", "identity_conflict")); err != nil {
		t.Fatal(err)
	}
	err = tx.Commit(ctx)
	requireWB06SQLState(t, err, "23514")

	var authState string
	if err := f.db.QueryRow(ctx, `SELECT p->>'authorization_state'
 FROM app.meli_copy_batches b CROSS JOIN LATERAL jsonb_array_elements(b.sealed_merchant_partitions->'partitions') p
 WHERE b.id=$1::uuid`, f.batch).Scan(&authState); err != nil || authState != "active" {
		t.Fatalf("failed block transaction left partition changed: %s %v", authState, err)
	}

	f.blockReleasedGroup(t, ctx, groupID, childID)
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET state='copying',updated_at=clock_timestamp() WHERE id=$1::uuid`, f.batch); err == nil {
		t.Fatal("coordinator release after terminal partition block unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=$3::jsonb WHERE owner_user_id=$1::uuid AND id=$2::uuid`,
		f.owner, f.batch, wb06PartitionJSON(t, f.merchant, "active", "")); err == nil {
		t.Fatal("blocked merchant partition was reactivated")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
     identity_recovery_state='pending',provider_get_attempts_reserved=1
 WHERE id=$1::uuid`, childID); err == nil {
		t.Fatal("blocked child was allowed to resume or reserve a provider GET")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 VALUES($1::uuid,$2::uuid,$3,'up','12346',1,1,$4,1,'{"version":1}'::jsonb,'released')`,
		f.owner, f.batch, f.merchant, strings.Repeat("e", 64)); err == nil {
		t.Fatal("blocked merchant partition accepted a new released Group")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  state,reason_code,finished_at)
 VALUES($1::uuid,$2::uuid,$3,'up','12347',1,1,'completed','',clock_timestamp())`,
		f.owner, f.batch, f.merchant); err == nil {
		t.Fatal("blocked merchant partition accepted a final-completed Group")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
}

func TestWB06D34BLockTimeoutRejectsBlockBeforeWrites(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	_, _ = f.releaseGroup(t, ctx)

	holder, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	var lockedID string
	if err := holder.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&lockedID); err != nil {
		t.Fatal(err)
	}
	waiter, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waiter.Exec(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
		t.Fatal(err)
	}
	err = waiter.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&lockedID)
	requireWB06SQLState(t, err, "55P03")
	_ = waiter.Rollback(ctx)
	_ = holder.Rollback(ctx)

	var authState string
	if err := f.db.QueryRow(ctx, `SELECT p->>'authorization_state'
 FROM app.meli_copy_batches b CROSS JOIN LATERAL jsonb_array_elements(b.sealed_merchant_partitions->'partitions') p
 WHERE b.id=$1::uuid`, f.batch).Scan(&authState); err != nil || authState != "active" {
		t.Fatalf("lock timeout changed sealed partition: %s %v", authState, err)
	}
}

func TestWB06D34BAccountCascadeAndEvidenceRetention(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)
	f.completeGroup(t, ctx, groupID, childID)

	// A later merchant-partition block must not roll back an already completed Group.
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=$3::jsonb,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`,
		f.owner, f.batch, wb06PartitionJSON(t, f.merchant, "blocked", "authorization_changed")); err != nil {
		t.Fatalf("later partition block must preserve completed Group: %v", err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_groups
 SET state='needs_review' WHERE id=$1::uuid`, groupID); err == nil {
		t.Fatal("completed Group was rolled back after partition block")
	} else {
		requireWB06SQLState(t, err, "23514")
	}

	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_group_evidence
 SET observed_at=clock_timestamp() WHERE group_id=$1::uuid`, groupID); err == nil {
		t.Fatal("final evidence update unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `DELETE FROM app.meli_copy_batch_group_evidence WHERE group_id=$1::uuid`, groupID); err == nil {
		t.Fatal("final evidence delete unexpectedly succeeded")
	} else {
		requireWB06SQLState(t, err, "23514")
	}

	// The existing store-to-owner FK is RESTRICT, not CASCADE. Remove the
	// source store first; batch source coordinates must survive that deletion.
	if _, err := f.db.Exec(ctx, `DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid`, f.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `DELETE FROM app.users WHERE id=$1::uuid`, f.owner); err != nil {
		t.Fatalf("owner cascade failed: %v", err)
	}
	for table, column := range map[string]string{
		"app.meli_copy_batches":              "id",
		"app.meli_copy_batch_selections":     "batch_id",
		"app.meli_copy_batch_groups":         "batch_id",
		"app.meli_copy_batch_group_evidence": "batch_id",
		"app.meli_copy_tasks":                "batch_id",
	} {
		query := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s=$1::uuid", table, column)
		var count int
		if err := f.db.QueryRow(ctx, query, f.batch).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s retained %d rows after owner cascade: %v", table, count, err)
		}
	}
}

func TestWB06D34BBatchRequiresCoordinatorAndTaskKindMatrix(t *testing.T) {
	_, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var batch string
	if err := db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&batch); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batches(id,owner_user_id,request_id,payload_digest)
 VALUES($1::uuid,$2::uuid,$1::uuid,$3)`, batch, owner, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	for ordinal := 1; ordinal <= 2; ordinal++ {
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_selections
 (owner_user_id,batch_id,ordinal,store_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,$2::uuid,$3,$4::uuid,'MLB','remote',$5)`,
			owner, batch, ordinal, store, fmt.Sprintf("MLB%d", 910000+ordinal)); err != nil {
			t.Fatal(err)
		}
	}
	err = tx.Commit(ctx)
	requireWB06SQLState(t, err, "23514")

	f, ctx := newWB06D34BFixture(t)
	if _, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id)
 VALUES($1::uuid,'aa000000-0000-4000-8000-000000000202',$2::uuid,$3,'987654','MLB','remote','MLB900202','batch_resolve',$4::uuid)`,
		f.owner, f.store, f.merchant, f.batch); err == nil {
		t.Fatal("coordinator with request_id != batch_id unexpectedly inserted")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id)
 VALUES($1::uuid,'aa000000-0000-4000-8000-000000000203',$2::uuid,$3,'987654','MLB','remote','MLB900203','batch_group_copy',$4::uuid)`,
		f.owner, f.store, f.merchant, f.batch); err == nil {
		t.Fatal("batch child without batch_group_id unexpectedly inserted")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,batch_id)
 VALUES($1::uuid,'aa000000-0000-4000-8000-000000000204',$2::uuid,$3,'987654','MLB','remote','MLB900204',$4::uuid)`,
		f.owner, f.store, f.merchant, f.batch); err == nil {
		t.Fatal("single_copy task with batch_id unexpectedly inserted")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
}

func TestWB06D34BGroupCompletionRequiresFinalEvidence(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_groups
 SET state='completed',planning_evidence_version=NULL,planning_identity_evidence=NULL,
     finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='completed',finished_at=clock_timestamp(),checkpoint=NULL,lease_token=NULL,lease_until=NULL,
     updated_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET state='completed',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	err = tx.Commit(ctx)
	requireWB06SQLState(t, err, "23514")

	var groupState, batchState string
	if err := f.db.QueryRow(ctx, `SELECT g.state,b.state
 FROM app.meli_copy_batch_groups g JOIN app.meli_copy_batches b ON b.id=g.batch_id
 WHERE g.id=$1::uuid`, groupID).Scan(&groupState, &batchState); err != nil {
		t.Fatal(err)
	}
	if groupState != "released" || batchState != "copying" {
		t.Fatalf("failed final-evidence transaction leaked partial state: group=%s batch=%s", groupState, batchState)
	}
}

func TestWB06D34BLegacyIdentityKeyUsesCBTParent(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	var groupID string
	if err := f.db.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET merchant_id=$3,identity_model='legacy',identity_key='CBT12345',state='needs_review',group_id=$4::uuid
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, f.owner, f.batch, f.merchant, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  state,reason_code,finished_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'legacy','CBT12345',1,1,'blocked','identity_conflict',clock_timestamp())`,
		groupID, f.owner, f.batch, f.merchant); err != nil {
		t.Fatalf("verified CBT parent identity key should be valid: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='needs_review',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.coordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET state='needs_review',finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  state,reason_code,finished_at)
 VALUES($1::uuid,$2::uuid,$3,'legacy','12345',1,1,'blocked','identity_conflict',clock_timestamp())`,
		f.owner, f.batch, f.merchant); err == nil {
		t.Fatal("unprefixed CBT identity key unexpectedly accepted")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
}

func TestWB06D34BBatchCoordinatorGETReservationIncrementsExactlyOnce(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET provider_get_attempts_reserved=2,updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err == nil {
		t.Fatal("coordinator GET counter accepted an increment larger than one")
	} else {
		requireWB06SQLState(t, err, "23514")
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET provider_get_attempts_reserved=1,updated_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatalf("single coordinator GET reservation should be allowed: %v", err)
	}
}

func TestWB06D34BPartitionCoverageIsBatchAndOwnerScoped(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	other, otherCtx := newWB06D34BFixtureCount(t, 3)
	// Another owner may have observations for the same merchant. Its third
	// ordinal must not be included in the first batch's sealed partition.
	if _, err := other.db.Exec(otherCtx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$3
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=3`,
		other.owner, other.batch, f.merchant); err != nil {
		t.Fatal(err)
	}
	f.releaseGroup(t, ctx)
	var state string
	var count int
	if err := other.db.QueryRow(otherCtx, `SELECT state FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, other.owner, other.batch).Scan(&state); err != nil || state != "resolving" {
		t.Fatalf("unrelated batch changed: %s %v", state, err)
	}
	if err := other.db.QueryRow(otherCtx, `SELECT count(*) FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=3 AND state='pending_identity'`,
		other.owner, other.batch).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unrelated selection changed: %d %v", count, err)
	}
}

func TestWB06D34BBatchEvidenceBytesBoundedButNotMonotonic(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	for _, n := range []int{16777216, 1024, 0} {
		if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET identity_evidence_bytes=$2 WHERE id=$1::uuid`, f.batch, n); err != nil {
			t.Fatalf("current byte count %d should be allowed: %v", n, err)
		}
	}
	for _, n := range []int{-1, 16777217} {
		_, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET identity_evidence_bytes=$2 WHERE id=$1::uuid`, f.batch, n)
		requireWB06SQLState(t, err, "23514")
	}
	var n int
	if err := f.db.QueryRow(ctx, `SELECT identity_evidence_bytes FROM app.meli_copy_batches
 WHERE id=$1::uuid`, f.batch).Scan(&n); err != nil || n != 0 {
		t.Fatalf("failed byte-budget update leaked: %d %v", n, err)
	}
}

func TestWB06D34BChildReservationRollbackAndExpiredLease(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	_, childID := f.releaseGroup(t, ctx)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
     provider_get_attempts_reserved=1,identity_recovery_state='pending'
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var state string
	var gets int
	var marker *string
	if err := f.db.QueryRow(ctx, `SELECT state,provider_get_attempts_reserved,identity_recovery_state
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID).Scan(&state, &gets, &marker); err != nil || state != "queued" || gets != 0 || marker != nil {
		t.Fatalf("reservation rollback leaked: state=%s gets=%d marker=%v err=%v", state, gets, marker, err)
	}
	_, err = f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second',
     provider_get_attempts_reserved=1,identity_recovery_state='pending'
 WHERE id=$1::uuid`, childID)
	requireWB06SQLState(t, err, "23514")
}

// This is a schema/locking test, not a Worker or provider benchmark.
// Two transactions can hold compatible parent locks;
// a partition lifecycle writer must wait for those shared locks to release.
func TestWB06D34BSharedReservationLocksAndPartitionWriter(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)
	first, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback(ctx)
	second, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Rollback(ctx)
	writer, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)

	var id string
	if err := first.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches
 WHERE id=$1::uuid FOR SHARE`, f.batch).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := first.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batch_groups
 WHERE id=$1::uuid FOR SHARE`, groupID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := first.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_tasks
 WHERE id=$1::uuid FOR UPDATE`, childID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
     provider_get_attempts_reserved=1,identity_recovery_state='pending'
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Exec(ctx, `SET LOCAL lock_timeout='200ms'`); err != nil {
		t.Fatal(err)
	}
	if err := second.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches
 WHERE id=$1::uuid FOR SHARE`, f.batch).Scan(&id); err != nil {
		t.Fatalf("compatible batch share lock was blocked: %v", err)
	}
	if err := second.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batch_groups
 WHERE id=$1::uuid FOR SHARE`, groupID).Scan(&id); err != nil {
		t.Fatalf("compatible group share lock was blocked: %v", err)
	}
	if _, err := writer.Exec(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
		t.Fatal(err)
	}
	err = writer.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches
 WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&id)
	requireWB06SQLState(t, err, "55P03")
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := first.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := second.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.blockReleasedGroup(t, ctx, groupID, childID)
}

// The maximum 100 distinct groups use one merchant and one real store.
// Store locks across distinct merchants are a separate measurement.
func (f *wb06D34BFixture) materializeGroups(t *testing.T, ctx context.Context) {
	t.Helper()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)

	start := time.Now()
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections s
 SET merchant_id=c.seller_id,identity_model='up',identity_key=(10000+s.ordinal)::text
 FROM app.meli_store_connections c WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid
 AND c.owner_user_id=s.owner_user_id AND c.id=s.store_id`, f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET sealed_merchant_partitions=jsonb_build_object('version',1,'partitions',(
 SELECT jsonb_agg(jsonb_build_object('merchant_id',merchant_id,'ordinals',ordinals,
 'partition_digest',$3::text,'authorization_state','active','blocked_reason',NULL,'blocked_at',NULL) ORDER BY merchant_id)
 FROM (SELECT merchant_id,jsonb_agg(ordinal ORDER BY ordinal) AS ordinals
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid GROUP BY merchant_id) p))
 WHERE id=$2::uuid AND owner_user_id=$1::uuid`, f.owner, f.batch, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
  evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 SELECT owner_user_id,batch_id,merchant_id,identity_model,identity_key,ordinal,1,
 $3,1,'{"version":1}'::jsonb,'released'
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`,
		f.owner, f.batch, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections s SET state='grouped',group_id=g.id
 FROM app.meli_copy_batch_groups g WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid
 AND g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.representative_ordinal=s.ordinal`,
		f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id,batch_group_id)
 SELECT s.owner_user_id,s.group_id,s.store_id,s.merchant_id,'987654',s.site_id,s.logistic_type,s.item_id,
 'batch_group_copy',s.batch_id,s.group_id FROM app.meli_copy_batch_selections s
 WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid`, f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='resolved',finished_at=clock_timestamp()
 WHERE id=$1::uuid`, f.coordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET state='copying' WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	beforeCommit := time.Now()
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wb06D34BRecordBudget(t, "schema materialization (precreated selections)", start, beforeCommit, 2500*time.Millisecond)
}

func wb06D34BRecordBudget(t *testing.T, label string, start, beforeCommit time.Time, target time.Duration) {
	t.Helper()
	elapsed := time.Since(start)
	t.Logf("%s: total=%s deferred_commit=%s diagnostic_target=%s", label, elapsed, time.Since(beforeCommit), target)
	if elapsed > 5*time.Second {
		t.Fatalf("%s exceeded 5s transaction budget: %s", label, elapsed)
	}
	if elapsed > target {
		t.Logf("PERFORMANCE_WARNING: %s exceeded diagnostic target %s", label, target)
	}
}

func TestWB06D34BMaximumGroupPartitionSchemaBudget(t *testing.T) {
	const count = 100
	f, ctx := newWB06D34BFixtureCount(t, count)
	f.materializeGroups(t, ctx)

	// Exercise the frozen 5s transaction budget for the database-only block.
	blockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	block, err := f.db.Begin(blockCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback(ctx)
	start := time.Now()
	var locked string
	if err := block.QueryRow(blockCtx, `SELECT id::text FROM app.meli_store_connections
 WHERE id=$1::uuid FOR UPDATE`, f.store).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if err := block.QueryRow(blockCtx, `SELECT id::text FROM app.meli_copy_batches
 WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`SELECT id FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`,
		`SELECT id FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`,
		`SELECT id FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY ordinal FOR UPDATE`,
	} {
		if _, err := block.Exec(blockCtx, query, f.owner, f.batch); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := block.Exec(blockCtx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=
 jsonb_set(jsonb_set(jsonb_set(sealed_merchant_partitions,'{partitions,0,authorization_state}','"blocked"'),
 '{partitions,0,blocked_reason}','"identity_conflict"'),'{partitions,0,blocked_at}',to_jsonb($2::text))
 WHERE id=$1::uuid`, f.batch, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`UPDATE app.meli_copy_batch_groups SET state='needs_review',finished_at=clock_timestamp(),reason_code='identity_conflict'
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND state='released'`,
		`UPDATE app.meli_copy_tasks SET state='needs_review',finished_at=clock_timestamp(),error_code='identity_conflict'
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_group_copy' AND state='queued'`,
		`UPDATE app.meli_copy_batch_selections SET state='needs_review',reason_code='identity_conflict'
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND state='grouped'`,
	} {
		tag, err := block.Exec(blockCtx, query, f.owner, f.batch)
		if err != nil || tag.RowsAffected() != count {
			t.Fatalf("partition settlement: rows=%d err=%v", tag.RowsAffected(), err)
		}
	}
	if _, err := block.Exec(blockCtx, `UPDATE app.meli_copy_batches SET state='needs_review',finished_at=clock_timestamp()
 WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	beforeCommit := time.Now()
	if err := block.Commit(blockCtx); err != nil {
		t.Fatal(err)
	}
	wb06D34BRecordBudget(t, "100-group schema partition block", start, beforeCommit, 2500*time.Millisecond)
	var groups, children, selections int
	if err := f.db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.meli_copy_batch_groups WHERE batch_id=$1::uuid AND state='needs_review'),
 (SELECT count(*) FROM app.meli_copy_tasks WHERE batch_id=$1::uuid AND task_kind='batch_group_copy' AND state='needs_review'),
 (SELECT count(*) FROM app.meli_copy_batch_selections WHERE batch_id=$1::uuid AND state='needs_review')`,
		f.batch).Scan(&groups, &children, &selections); err != nil || groups != count || children != count || selections != count {
		t.Fatalf("incomplete partition settlement: groups=%d children=%d selections=%d err=%v", groups, children, selections, err)
	}
}

// This synthetic fixture spans distinct merchant/store partitions. It
// measures the complete lock order, not provider authorization or latency.
func TestWB06D34BDistinctStoreLockBudget(t *testing.T) {
	for _, count := range []int{1, 3, 10, 100} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			selections := max(2, count)
			f, ctx := newWB06D34BFixtureStores(t, selections, count)
			f.materializeGroups(t, ctx)
			lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			start := time.Now()
			tx, err := f.db.Begin(lockCtx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(lockCtx)
			wb06D34BLockAll(t, lockCtx, tx, f, count, selections)
			beforeCommit := time.Now()
			if err := tx.Commit(lockCtx); err != nil {
				t.Fatal(err)
			}
			wb06D34BRecordBudget(t, fmt.Sprintf("full lock order stores=%d selections=%d", count, selections), start, beforeCommit, 500*time.Millisecond)
		})
	}
}

func wb06D34BLockAll(t *testing.T, ctx context.Context, tx pgx.Tx, f *wb06D34BFixture, stores, selections int) {
	t.Helper()
	for _, q := range []struct {
		sql  string
		args []any
		want int
	}{
		{`SELECT id FROM app.meli_store_connections WHERE owner_user_id=$1::uuid ORDER BY id FOR UPDATE`, []any{f.owner}, stores},
		{`SELECT id FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, []any{f.owner, f.batch}, 1},
		{`SELECT id FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`, []any{f.owner, f.batch}, selections},
		{`SELECT id FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`, []any{f.owner, f.batch}, selections + 1},
		{`SELECT id FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY ordinal FOR UPDATE`, []any{f.owner, f.batch}, selections},
	} {
		tag, err := tx.Exec(ctx, q.sql, q.args...)
		if err != nil || tag.RowsAffected() != int64(q.want) {
			t.Fatalf("lock sequence: locked=%d want=%d err=%v", tag.RowsAffected(), q.want, err)
		}
	}
}

func TestWB06D34BSelectionSetAndCoordinatorTerminalAreImmutable(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	appendSelection := func() error {
		_, err := f.db.Exec(ctx, `INSERT INTO app.meli_copy_batch_selections
 (owner_user_id,batch_id,ordinal,store_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,$2::uuid,3,$3::uuid,'MLB','remote','MLB900003')`, f.owner, f.batch, f.store)
		return err
	}
	requireWB06SQLState(t, appendSelection(), "23514")
	groupID, childID := f.releaseGroup(t, ctx)
	_, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='queued',finished_at=NULL
 WHERE id=$1::uuid`, f.coordinator)
	requireWB06SQLState(t, err, "23514")
	f.blockReleasedGroup(t, ctx, groupID, childID)
	requireWB06SQLState(t, appendSelection(), "23514")
	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_selections
 WHERE batch_id=$1::uuid`, f.batch).Scan(&count); err != nil || count != 2 {
		t.Fatalf("selection set changed: count=%d err=%v", count, err)
	}
}

func TestWB06D34BKnownBlockedGroupAndReleasedGroupCanCoexist(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET merchant_id=$3,identity_model='up',identity_key=(10000+ordinal)::text
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, f.owner, f.batch, f.merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$3::jsonb
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, f.owner, f.batch, wb06PartitionJSON(t, f.merchant, "active", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
 evidence_digest,planning_evidence_version,planning_identity_evidence,state,finished_at)
 SELECT owner_user_id,batch_id,merchant_id,identity_model,identity_key,ordinal,1,
 $3,1,'{"version":1}'::jsonb,CASE WHEN ordinal=1 THEN 'blocked' ELSE 'released' END,
 CASE WHEN ordinal=1 THEN clock_timestamp() ELSE NULL END
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`,
		f.owner, f.batch, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections s SET group_id=g.id,
 state=CASE WHEN g.state='blocked' THEN 'needs_review' ELSE 'grouped' END
 FROM app.meli_copy_batch_groups g WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid
 AND g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.representative_ordinal=s.ordinal`,
		f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id,batch_group_id)
 SELECT s.owner_user_id,s.group_id,s.store_id,s.merchant_id,'987654',s.site_id,s.logistic_type,s.item_id,
 'batch_group_copy',s.batch_id,s.group_id FROM app.meli_copy_batch_selections s
 WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid AND s.state='grouped'`, f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var groups, children int
	if err := f.db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.meli_copy_batch_groups WHERE batch_id=$1::uuid AND state='blocked'),
 (SELECT count(*) FROM app.meli_copy_tasks WHERE batch_id=$1::uuid AND task_kind='batch_group_copy')`,
		f.batch).Scan(&groups, &children); err != nil || groups != 1 || children != 1 {
		t.Fatalf("mixed partition: blocked=%d children=%d err=%v", groups, children, err)
	}
}

func TestWB06D34BLockTimeoutAfterWriteRollsBack(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)
	holder, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	var id string
	if err := holder.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batch_groups WHERE id=$1::uuid FOR UPDATE`, groupID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections WHERE id=$1::uuid FOR UPDATE`, f.store).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// Inject an intermediate write before the next lock, not the production
	// lock-all-before-write protocol. The error must roll back this write too.
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$2::jsonb
 WHERE id=$1::uuid`, f.batch, wb06PartitionJSON(t, f.merchant, "blocked", "identity_conflict")); err != nil {
		t.Fatal(err)
	}
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batch_groups WHERE id=$1::uuid FOR UPDATE`, groupID).Scan(&id)
	requireWB06SQLState(t, err, "55P03")
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var batchState, groupState, childState, auth string
	var selections int
	if err := f.db.QueryRow(ctx, `SELECT b.state,g.state,c.state,b.sealed_merchant_partitions#>>'{partitions,0,authorization_state}',
 (SELECT count(*) FROM app.meli_copy_batch_selections WHERE batch_id=b.id AND state='grouped')
 FROM app.meli_copy_batches b JOIN app.meli_copy_batch_groups g ON g.batch_id=b.id
 JOIN app.meli_copy_tasks c ON c.batch_group_id=g.id WHERE b.id=$1::uuid`, f.batch).
		Scan(&batchState, &groupState, &childState, &auth, &selections); err != nil ||
		batchState != "copying" || groupState != "released" || childState != "queued" || auth != "active" || selections != 2 {
		t.Fatalf("timeout rollback leaked: batch=%s group=%s child=%s auth=%s selections=%d err=%v", batchState, groupState, childState, auth, selections, err)
	}
	f.blockReleasedGroup(t, ctx, groupID, childID)
}

func TestWB06D34BSingleChildCommitAndProductDeleteAt100Groups(t *testing.T) {
	f, ctx := newWB06D34BFixtureCount(t, 100)
	f.materializeGroups(t, ctx)
	var groupID, childID, lease, product string
	if err := f.db.QueryRow(ctx, `SELECT g.id::text,c.id::text
 FROM app.meli_copy_batch_groups g JOIN app.meli_copy_tasks c ON c.batch_group_id=g.id
 WHERE g.batch_id=$1::uuid AND g.representative_ordinal=1`, f.batch).Scan(&groupID, &childID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
 identity_recovery_state='pending',provider_get_attempts_reserved=1
 WHERE id=$1::uuid RETURNING lease_token::text`, childID).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := f.db.Exec(c, `DELETE FROM app.own_products WHERE owner_user_id=$1::uuid`, f.owner); err != nil {
			t.Error(err)
		}
	})
	finalCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	start := time.Now()
	tx, err := f.db.Begin(finalCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(finalCtx)
	wb06D34BLockAll(t, finalCtx, tx, f, 1, 100)
	if err := tx.QueryRow(finalCtx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES($1::uuid,'mercadolibre','MLB','','Synthetic','Synthetic') RETURNING id::text`, f.owner).Scan(&product); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(finalCtx, `INSERT INTO app.meli_copy_batch_group_evidence
 (owner_user_id,batch_id,group_id,evidence_version,identity_evidence,evidence_digest,final_revalidation_digest,candidate_digest,observed_at)
 SELECT owner_user_id,batch_id,id,planning_evidence_version,planning_identity_evidence,evidence_digest,$2,$3,clock_timestamp()
 FROM app.meli_copy_batch_groups WHERE id=$1::uuid`, groupID, strings.Repeat("c", 64), strings.Repeat("d", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(finalCtx, `UPDATE app.meli_copy_batch_groups SET state='completed',
 planning_evidence_version=NULL,planning_identity_evidence=NULL,finished_at=clock_timestamp() WHERE id=$1::uuid`, groupID); err != nil {
		t.Fatal(err)
	}
	tag, err := tx.Exec(finalCtx, `UPDATE app.meli_copy_tasks SET state='completed',product_id=$2::uuid,
 finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,identity_recovery_state=NULL
 WHERE id=$1::uuid AND state='running' AND lease_token=$3::uuid AND lease_until>clock_timestamp()`, childID, product, lease)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("fenced child completion: rows=%d err=%v", tag.RowsAffected(), err)
	}
	if _, err := tx.Exec(finalCtx, `UPDATE app.meli_copy_batches SET updated_at=clock_timestamp() WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	beforeCommit := time.Now()
	if err := tx.Commit(finalCtx); err != nil {
		t.Fatal(err)
	}
	wb06D34BRecordBudget(t, "single child final commit in 100 groups", start, beforeCommit, 500*time.Millisecond)
	// Product-first delete must not acquire a reverse Batch lock through
	// the completed task's FK SET NULL or deferred matrix checks.
	holder, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	var id string
	if err := holder.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&id); err != nil {
		t.Fatal(err)
	}
	deleter, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer deleter.Rollback(ctx)
	if _, err := deleter.Exec(ctx, `SET LOCAL lock_timeout='200ms'`); err != nil {
		t.Fatal(err)
	}
	if _, err := deleter.Exec(ctx, `DELETE FROM app.own_products WHERE id=$1::uuid`, product); err != nil {
		t.Fatal(err)
	}
	if err := deleter.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var state string
	var productID *string
	var evidence int
	if err := f.db.QueryRow(ctx, `SELECT state,product_id::text,
 (SELECT count(*) FROM app.meli_copy_batch_group_evidence WHERE group_id=$2::uuid)
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID, groupID).Scan(&state, &productID, &evidence); err != nil ||
		state != "completed" || productID != nil || evidence != 1 {
		t.Fatalf("product delete erased success: state=%s product=%v evidence=%d err=%v", state, productID, evidence, err)
	}
}

// Test-only canonical payload, not the D3.5 provider proof encoder.
func TestWB06D34BCanonicalCheckpointByteBudgetRollback(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	const limit = 16 << 20
	type proof struct {
		Version int    `json:"version"`
		Payload string `json:"payload"`
	}
	empty, err := json.Marshal(proof{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(proof{Version: 1, Payload: strings.Repeat("x", limit-len(empty))})
	if err != nil || len(raw) != limit {
		t.Fatalf("canonical payload bytes=%d err=%v", len(raw), err)
	}
	digest := sha256.Sum256(raw)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET checkpoint=$2 WHERE id=$1::uuid`, f.coordinator, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$2 WHERE id=$1::uuid`, f.batch, len(raw)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err = f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET checkpoint=NULL WHERE id=$1::uuid`, f.coordinator); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$2 WHERE id=$1::uuid`, f.batch, limit+1)
	requireWB06SQLState(t, err, "23514")
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	var n int
	if err := f.db.QueryRow(ctx, `SELECT c.checkpoint,b.identity_evidence_bytes FROM app.meli_copy_tasks c
 JOIN app.meli_copy_batches b ON b.id=c.batch_id WHERE c.id=$1::uuid`, f.coordinator).Scan(&stored, &n); err != nil ||
		n != limit || sha256.Sum256(stored) != digest {
		t.Fatalf("checkpoint/count rollback mismatch: bytes=%d err=%v", n, err)
	}
}

func TestWB06D34BStaleLeaseAndRecoveryRollback(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)
	var oldLease, newLease string
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
 provider_get_attempts_reserved=1,identity_recovery_state='pending'
 WHERE id=$1::uuid RETURNING lease_token::text`, childID).Scan(&oldLease); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()-interval '1 second'
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks SET lease_token=gen_random_uuid(),
 lease_until=clock_timestamp()+interval '60 seconds',identity_recovery_state='block_required',
 failures=failures+1 WHERE id=$1::uuid AND lease_until<=clock_timestamp()
 RETURNING lease_token::text`, childID).Scan(&newLease); err != nil {
		t.Fatal(err)
	}
	if newLease == oldLease {
		t.Fatal("recovery did not replace expired lease")
	}
	tag, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp()
 WHERE id=$1::uuid AND state='running' AND lease_token=$2::uuid AND lease_until>clock_timestamp()`, childID, oldLease)
	if err != nil || tag.RowsAffected() != 0 {
		t.Fatalf("old lease affected %d rows: %v", tag.RowsAffected(), err)
	}
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$2::jsonb
 WHERE id=$1::uuid`, f.batch, wb06PartitionJSON(t, f.merchant, "blocked", "identity_conflict")); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='needs_review',
 finished_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,identity_recovery_state=NULL
 WHERE id=$1::uuid AND lease_token=$2::uuid`, childID, newLease); err != nil {
		t.Fatal(err)
	}
	// The incomplete partition settlement must fail at COMMIT and preserve
	// the recovery marker, lease and previous reservation.
	requireWB06SQLState(t, tx.Commit(ctx), "23514")
	var marker, token string
	var gets, failures int
	if err := f.db.QueryRow(ctx, `SELECT identity_recovery_state,lease_token::text,provider_get_attempts_reserved,failures
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID).Scan(&marker, &token, &gets, &failures); err != nil ||
		marker != "block_required" || token != newLease || gets != 1 || failures != 1 {
		t.Fatalf("recovery rollback: marker=%s gets=%d failures=%d err=%v", marker, gets, failures, err)
	}
	f.blockReleasedGroup(t, ctx, groupID, childID)
}

func TestWB06D34BNonCompletedFinalEvidenceAndCrossOwnerFK(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, _ := f.releaseGroup(t, ctx)
	other, otherCtx := newWB06D34BFixture(t)
	_, err := other.db.Exec(otherCtx, `INSERT INTO app.meli_copy_batch_group_evidence
 (owner_user_id,batch_id,group_id,evidence_version,identity_evidence,evidence_digest,final_revalidation_digest,candidate_digest,observed_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,1,'{"version":1}'::jsonb,$4,$4,$4,clock_timestamp())`,
		other.owner, f.batch, groupID, strings.Repeat("b", 64))
	requireWB06SQLState(t, err, "23503")
	_, err = f.db.Exec(ctx, `INSERT INTO app.meli_copy_batch_group_evidence
 (owner_user_id,batch_id,group_id,evidence_version,identity_evidence,evidence_digest,final_revalidation_digest,candidate_digest,observed_at)
 VALUES($1::uuid,$2::uuid,$3::uuid,1,'{"version":1}'::jsonb,$4,$4,$4,clock_timestamp())`,
		f.owner, f.batch, groupID, strings.Repeat("b", 64))
	requireWB06SQLState(t, err, "23514")
}

func TestWB06D34BReleasedGroupWithoutChildRejected(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var groupID string
	if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$3,identity_model='up',
 identity_key='12345',state='grouped',group_id=$4::uuid WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`,
		f.owner, f.batch, f.merchant, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$2::jsonb WHERE id=$1::uuid`,
		f.batch, wb06PartitionJSON(t, f.merchant, "active", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
 evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up','12345',1,1,$5,1,'{"version":1}'::jsonb,'released')`,
		groupID, f.owner, f.batch, f.merchant, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	requireWB06SQLState(t, tx.Commit(ctx), "23514")
}

// The fixture encoder is deliberately synthetic; D3.5 owns real Family
// proof decoding and provider evidence. This proves byte-preserving transfer
// and atomic rollback at the PG transaction boundary.
func TestWB06D34BCanonicalProofTransferAndBudget(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	const limit = 16 << 20
	type proof struct {
		Version int    `json:"version"`
		Payload string `json:"payload"`
	}
	empty, err := json.Marshal(proof{Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(proof{Version: 1, Payload: strings.Repeat("x", limit-len(empty)-1024)})
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET checkpoint=$2 WHERE id=$1::uuid`, f.coordinator, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$2 WHERE id=$1::uuid`, f.batch, len(raw)); err != nil {
		t.Fatal(err)
	}
	// Create the released Group and clear its checkpoint in one transaction.
	var groupID, childID string
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$3,identity_model='up',
 identity_key='12345',state='grouped',group_id=$4::uuid WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`,
		f.owner, f.batch, f.merchant, groupID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$2::jsonb WHERE id=$1::uuid`,
		f.batch, wb06PartitionJSON(t, f.merchant, "active", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_groups
 (id,owner_user_id,batch_id,merchant_id,identity_model,identity_key,representative_ordinal,plan_revision,
 evidence_digest,planning_evidence_version,planning_identity_evidence,state)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'up','12345',1,1,$5,1,$6::jsonb,'released')`,
		groupID, f.owner, f.batch, f.merchant, digest, raw); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id,batch_group_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote','MLB900001','batch_group_copy',$5::uuid,$2::uuid)
 RETURNING id::text`, f.owner, groupID, f.store, f.merchant, f.batch).Scan(&childID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='resolved',checkpoint=NULL,
 finished_at=clock_timestamp() WHERE id=$1::uuid`, f.coordinator); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET state='copying' WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// Read JSONB and re-encode its typed canonical representation, never
	// compare the JSONB physical size or serialization order.
	var stored []byte
	var bytes int
	if err := f.db.QueryRow(ctx, `SELECT g.planning_identity_evidence,b.identity_evidence_bytes
 FROM app.meli_copy_batch_groups g JOIN app.meli_copy_batches b ON b.id=g.batch_id WHERE g.id=$1::uuid`, groupID).
		Scan(&stored, &bytes); err != nil {
		t.Fatal(err)
	}
	var decoded proof
	if err := json.Unmarshal(stored, &decoded); err != nil {
		t.Fatal(err)
	}
	canonical, err := json.Marshal(decoded)
	if err != nil || len(canonical) != bytes || fmt.Sprintf("%x", sha256.Sum256(canonical)) != digest {
		t.Fatalf("planning canonical proof mismatch: bytes=%d err=%v", bytes, err)
	}
	for _, overflow := range []bool{true, false} {
		final, err := f.db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer final.Rollback(ctx)
		if _, err := final.Exec(ctx, `INSERT INTO app.meli_copy_batch_group_evidence
 (owner_user_id,batch_id,group_id,evidence_version,identity_evidence,evidence_digest,final_revalidation_digest,candidate_digest,observed_at)
 SELECT owner_user_id,batch_id,id,planning_evidence_version,planning_identity_evidence,evidence_digest,$2,$2,clock_timestamp()
 FROM app.meli_copy_batch_groups WHERE id=$1::uuid`, groupID, digest); err != nil {
			t.Fatal(err)
		}
		if _, err := final.Exec(ctx, `UPDATE app.meli_copy_batch_groups SET state='completed',planning_evidence_version=NULL,
 planning_identity_evidence=NULL,finished_at=clock_timestamp() WHERE id=$1::uuid`, groupID); err != nil {
			t.Fatal(err)
		}
		if _, err := final.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='completed',finished_at=clock_timestamp()
 WHERE id=$1::uuid`, childID); err != nil {
			t.Fatal(err)
		}
		// Synthetic final-only canonical metadata is separately encoded.
		meta, err := json.Marshal(struct {
			Digest string `json:"digest"`
		}{Digest: digest})
		if err != nil {
			t.Fatal(err)
		}
		nextBytes := len(canonical) + len(meta)
		if overflow {
			nextBytes = limit + 1
		}
		_, err = final.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$2,state='completed',
 finished_at=clock_timestamp() WHERE id=$1::uuid`, f.batch, nextBytes)
		if overflow {
			requireWB06SQLState(t, err, "23514")
			if err := final.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			var state string
			var n int
			if err := f.db.QueryRow(ctx, `SELECT state,(SELECT count(*) FROM app.meli_copy_batch_group_evidence WHERE group_id=$1::uuid)
 FROM app.meli_copy_batch_groups WHERE id=$1::uuid`, groupID).Scan(&state, &n); err != nil || state != "released" || n != 0 {
				t.Fatalf("overflow transfer leaked: state=%s evidence=%d err=%v", state, n, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := final.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWB06D34BUnknownMerchantWildcardPreventsSealing(t *testing.T) {
	f, ctx := newWB06D34BFixtureCount(t, 3)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$3,state='rejected'
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal<=2`, f.owner, f.batch, f.merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$2::jsonb
 WHERE id=$1::uuid`, f.batch, wb06PartitionJSON(t, f.merchant, "active", "")); err != nil {
		t.Fatal(err)
	}
	err = tx.Commit(ctx)
	requireWB06SQLState(t, err, "23514")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "meli_copy_batch_no_unresolved_global_wildcard" {
		t.Fatalf("expected wildcard barrier, got %v", err)
	}
}

func TestWB06D34BConcurrentChildDeleteAndLifecycle(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	groupID, childID := f.releaseGroup(t, ctx)
	writer, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	var id string
	for _, q := range []struct {
		sql string
		id  string
	}{
		{`SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE`, f.batch},
		{`SELECT id::text FROM app.meli_copy_batch_groups WHERE id=$1::uuid FOR UPDATE`, groupID},
		{`SELECT id::text FROM app.meli_copy_tasks WHERE id=$1::uuid FOR UPDATE`, childID},
	} {
		if err := writer.QueryRow(ctx, q.sql, q.id).Scan(&id); err != nil {
			t.Fatal(err)
		}
	}
	waiter, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer waiter.Rollback(ctx)
	if _, err := waiter.Exec(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
		t.Fatal(err)
	}
	_, err = waiter.Exec(ctx, `DELETE FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID)
	requireWB06SQLState(t, err, "55P03")
	if err := waiter.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Finish the lifecycle write with the original locks still held.
	f.settleBlockedGroup(t, ctx, writer, groupID, childID)
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = f.db.Exec(ctx, `DELETE FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID)
	requireWB06SQLState(t, err, "23514")
	var state string
	if err := f.db.QueryRow(ctx, `SELECT state FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID).Scan(&state); err != nil || state != "needs_review" {
		t.Fatalf("child lifecycle was lost: state=%s err=%v", state, err)
	}
}

func TestWB06D34BConcurrentSelectionAppendRejected(t *testing.T) {
	f, ctx := newWB06D34BFixture(t)
	holder, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	var id string
	if err := holder.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE id=$1::uuid FOR UPDATE`, f.batch).Scan(&id); err != nil {
		t.Fatal(err)
	}
	waiter, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer waiter.Rollback(ctx)
	if _, err := waiter.Exec(ctx, `SET LOCAL lock_timeout='100ms'`); err != nil {
		t.Fatal(err)
	}
	const appendSQL = `INSERT INTO app.meli_copy_batch_selections
 (owner_user_id,batch_id,ordinal,store_id,site_id,logistic_type,item_id)
 VALUES($1::uuid,$2::uuid,3,$3::uuid,'MLB','remote','MLB900003')`
	_, err = waiter.Exec(ctx, appendSQL, f.owner, f.batch, f.store)
	requireWB06SQLState(t, err, "55P03")
	if err := waiter.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = f.db.Exec(ctx, appendSQL, f.owner, f.batch, f.store)
	requireWB06SQLState(t, err, "23514")
}
