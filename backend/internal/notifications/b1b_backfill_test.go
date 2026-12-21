package notifications

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestWHPerfB1B06LegacyBackfill(t *testing.T) {
	ctx, p := b1bSetupWithHistory(t, func(ctx context.Context, p PostgresInbox) {
		// Insert old rows before adding candidate columns, including one
		// historical dead job and a scope without an approved bucket.
		mustExec(t, ctx, p, `INSERT INTO app.meli_notification_inbox
			(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,
			 topic,resource_id,event_key,source_received_at,source)
			VALUES($1,$2,$3,$4,$5,$6,'100',$7,clock_timestamp(),'webhook'),
			      ($1,$2,$3,$4,$5,$6,'101',$8,clock_timestamp(),'compensation')`,
			testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder, b1bKey('a'), b1bKey('b'))
		mustExec(t, ctx, p, `INSERT INTO app.meli_notification_jobs
			(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,
			 topic,resource_id,dead_at)
			VALUES($1,$2,$3,$4,$5,$6,'100',NULL),
			      ($1,$2,$3,$4,$5,$6,'101',clock_timestamp()-interval '1 day'),
			      ($7,$8,$9,$4,$10,$6,'200',NULL)`,
			testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder,
			testStoreB, testOwnerB, testParentB, testChildB)
	})
	a := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	b := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
	bucketA, _ := b1bAllocate(t, ctx, p, a, 1, 1, 1, 2, 4)
	run := func() B1BExecution {
		return b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
			return b1bBackfillCandidateTx(ctx, tx)
		})
	}
	r := run()
	if r.State != B1BConfirmedRollback || !errors.Is(r.Err, ErrB1BReconcileRequired) {
		t.Fatalf("missing allocation must roll back: %+v", r)
	}
	assertCount(t, ctx, p, 3, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE store_id IN ($1,$2) AND wh_b1b_bucket_id IS NULL`, testStoreA, testStoreB)
	if got := b1bBucketRow(t, ctx, p, bucketA); got.ActiveUsed != 0 || got.OfficialUsed != 0 {
		t.Fatalf("failed migration leaked ledger changes: %+v", got)
	}
	bucketB, _ := b1bAllocate(t, ctx, p, b, 0, 0, 3, 3, 3)
	// All three jobs fit the job envelope, but there is not enough Proof
	// space to preserve recovery headroom.
	mustExec(t, ctx, p, `INSERT INTO app.meli_notification_jobs
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id)
		VALUES($1,$2,$3,$4,$5,$6,'201'),($1,$2,$3,$4,$5,$6,'202')`,
		testStoreB, testOwnerB, testParentB, testApp, testChildB, testOrder)
	r = run()
	if r.State != B1BConfirmedRollback || !errors.Is(r.Err, ErrCapacity) {
		t.Fatalf("insufficient F-05 recovery capacity must roll back: %+v", r)
	}
	// Remove only the synthetic negative-control fixture, never migration data.
	mustExec(t, ctx, p, `DELETE FROM app.meli_notification_jobs WHERE store_id=$1
		AND resource_id IN ('201','202')`, testStoreB)
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET lease_token=gen_random_uuid(),
		lease_until=clock_timestamp()-interval '1 second' WHERE store_id=$1 AND resource_id='200'`, testStoreB)
	if r := run(); r.State != B1BConfirmedRollback || !errors.Is(r.Err, ErrB1BReconcileRequired) {
		t.Fatalf("even expired legacy lease must block backfill: %+v", r)
	}
	// Clear the deliberately injected lease (test fixture only).
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET lease_token=NULL,lease_until=NULL
		WHERE store_id=$1 AND resource_id='200'`, testStoreB)
	// A legacy writer need not hold the new advisory writer fence. Its
	// real row lock still prevents maintenance from declaring it drained.
	legacy, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Rollback(ctx)
	var one int
	if err := legacy.QueryRow(ctx, `SELECT 1 FROM app.meli_notification_jobs
		WHERE store_id=$1 AND resource_id='200' FOR UPDATE`, testStoreB).Scan(&one); err != nil {
		t.Fatal(err)
	}
	r = run()
	var pgErr *pgconn.PgError
	if r.State != B1BConfirmedRollback || !errors.As(r.Err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("undrained legacy writer must block migration: %+v", r)
	}
	if err := legacy.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// Independently exercise the two legacy write-only relations. A DELETE
	// with a false predicate acquires ROW EXCLUSIVE without locking any
	// parent or job row, so an unrelated table cannot mask a missing lock.
	for _, table := range []string{"meli_notification_cooldowns", "meli_order_discovery"} {
		func() {
			legacy, err := p.DB.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer legacy.Rollback(ctx)
			if _, err := legacy.Exec(ctx, "DELETE FROM app."+table+" WHERE false"); err != nil {
				t.Fatal(err)
			}
			r := run()
			var pgErr *pgconn.PgError
			if r.State != B1BConfirmedRollback || !errors.As(r.Err, &pgErr) || pgErr.Code != "55P03" {
				t.Fatalf("undrained %s writer must block backfill: %+v", table, r)
			}
			if err := legacy.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
		}()
	}
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := b1bBackfillCandidateTx(ctx, tx); err != nil {
		t.Fatal(err)
	}
	// Simulate interruption before COMMIT, then retry from durable state.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 3, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE store_id IN ($1,$2) AND wh_b1b_bucket_id IS NULL`, testStoreA, testStoreB)
	for i := 0; i < 2; i++ {
		if r := run(); r.State != B1BCommitted || r.Err != nil {
			t.Fatalf("backfill/reentry %d: %+v", i, r)
		}
	}
	for _, id := range []string{bucketA, bucketB} {
		report, err := p.B1BReconcile(ctx, id)
		if err != nil || !report.Consistent() {
			t.Fatalf("reconciliation failed: %+v err=%v", report, err)
		}
	}
	got := b1bBucketRow(t, ctx, p, bucketA)
	if got.OfficialUsed != 1 || got.CompensationUsed != 1 || got.ActiveUsed != 1 ||
		got.DeadUsed != 1 || got.ProofUsed != 0 || got.ProofRecovery != 1 {
		t.Fatalf("unexpected migrated counters: %+v", got)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof`)
	assertCount(t, ctx, p, 3, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE store_id IN ($1,$2) AND wh_b1b_auth_revision IS NULL`, testStoreA, testStoreB)
	// A discrepancy in an attributed bucket is not repaired by recomputing
	// counters. It blocks migration reentry.
	mustExec(t, ctx, p, `UPDATE app.wh_b1b_bucket SET official_used=0 WHERE id=$1`, bucketA)
	if r := run(); r.State != B1BConfirmedRollback || !errors.Is(r.Err, ErrB1BReconcileRequired) {
		t.Fatalf("drift must block reentry: %+v", r)
	}
	if got := b1bBucketRow(t, ctx, p, bucketA); got.OfficialUsed != 0 {
		t.Fatal("backfill silently rewrote corrupted usage")
	}
}

func TestWHPerfB1B06EmptyBackfill(t *testing.T) {
	ctx, p := b1bSetup(t)
	for i := 0; i < 2; i++ {
		if err := b1bApplyCandidate(ctx, p.DB); err != nil {
			t.Fatal(err)
		}
		r := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
			return b1bBackfillCandidateTx(ctx, tx)
		})
		if r.State != B1BCommitted || r.Err != nil {
			t.Fatalf("empty initialization/reentry %d: %+v", i, r)
		}
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_bucket`)
	assertCount(t, ctx, p, 3, `SELECT count(*) FROM app.wh_b1b_global WHERE allocated=0 AND unallocated=global_limit`)
}

func TestWHPerfB1B06MissingZeroGlobalRow(t *testing.T) {
	ctx, p := b1bSetup(t)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Check before commit: a deferred trigger cannot substitute for
	// explicit, fail-closed backfill preflight.
	if _, err := tx.Exec(ctx, "DELETE FROM app.wh_b1b_global WHERE resource_kind='official'"); err != nil {
		t.Fatal(err)
	}
	if err := b1bBackfillCandidateTx(ctx, tx); !errors.Is(err, ErrB1BReconcileRequired) {
		t.Fatalf("missing zero-allocation class must block: %v", err)
	}
}

func TestWHPerfB1B06SealRequiresBudgetAndRevokedRole(t *testing.T) {
	ctx, p := b1bSetupWithHistory(t, func(ctx context.Context, p PostgresInbox) {
		mustExec(t, ctx, p, `INSERT INTO app.meli_notification_jobs
			(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id)
			VALUES($1,$2,$3,$4,$5,$6,'100')`,
			testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder)
	})
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, _ := b1bAllocate(t, ctx, p, scope, 1, 1, 1, 2, 10)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	peak := func(n int) *int { return &n }
	// Synthetic inputs, not approval of the actual production budget.
	budget := b1bConnectionBudget{
		PoolSize:            15,
		MaxClients:          200,
		MaxConnections:      60,
		ReservedConnections: 3,
		DirectPeak:          peak(1),
		PlatformPeak:        peak(6),
		BackendReserve:      peak(4),
	}
	const role = "wh_b1b_seal_legacy"
	const runtimeRole = "wh_b1b_seal_runtime"
	const maintenanceRole = "wh_b1b_seal_maintenance"
	var database string
	if err := tx.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatal(err)
	}
	// Explicitly certify the synthetic NOLOGIN legacy fixture has no pool.
	budget.Pools = []b1bSessionPoolBudget{{User: role, Database: database, Peak: peak(0), BackendPeak: peak(0)}}
	budget, err = b1bSingleHostBudget(budget, runtimeRole, maintenanceRole, database)
	if err != nil {
		t.Fatal(err)
	}
	exec("CREATE ROLE " + runtimeRole + " LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB CONNECTION LIMIT 3")
	exec("CREATE ROLE " + maintenanceRole + " LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB CONNECTION LIMIT 3")
	exec("CREATE ROLE " + role + " NOLOGIN NOSUPERUSER NOBYPASSRLS")
	exec("GRANT USAGE ON SCHEMA app TO " + role)
	exec("GRANT UPDATE ON app.meli_notification_jobs TO " + role)
	roles := []string{role}
	omitted := budget
	omitted.Pools = budget.Pools[1:]
	if err := b1bSealBackfilledCandidateTx(ctx, tx, omitted, runtimeRole, maintenanceRole, roles); !errors.Is(err, ErrB1BInvalidInput) {
		t.Fatalf("missing legacy pool inventory must block seal: %v", err)
	}
	exec("ALTER ROLE " + maintenanceRole + " CONNECTION LIMIT -1")
	if err := b1bSealBackfilledCandidateTx(ctx, tx, budget, runtimeRole, maintenanceRole, roles); !errors.Is(err, ErrB1BReconcileRequired) {
		t.Fatalf("unbounded maintenance login must block seal: %v", err)
	}
	exec("ALTER ROLE " + maintenanceRole + " CONNECTION LIMIT 3")
	incomplete := budget
	incomplete.PlatformPeak = nil
	if err := b1bSealBackfilledCandidateTx(ctx, tx, incomplete, runtimeRole, maintenanceRole, roles); !errors.Is(err, ErrB1BInvalidInput) {
		t.Fatalf("unknown budget must block seal: %v", err)
	}
	if err := b1bSealBackfilledCandidateTx(ctx, tx, budget, runtimeRole, maintenanceRole, nil); !errors.Is(err, ErrB1BInvalidInput) {
		t.Fatalf("unknown legacy identity list must block seal: %v", err)
	}
	if err := b1bSealBackfilledCandidateTx(ctx, tx, budget, runtimeRole, maintenanceRole, roles); !errors.Is(err, ErrB1BReconcileRequired) {
		t.Fatalf("legacy write grant must block seal: %v", err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE wh_b1b_bucket_id IS NULL`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("preflight changed legacy attribution: count=%d err=%v", count, err)
	}
	exec("REVOKE UPDATE ON app.meli_notification_jobs FROM " + role)
	// A revoked old writer must also lose indirect executable write authority.
	exec("CREATE FUNCTION app.wh_b1b_seal_probe() RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog AS 'DELETE FROM app.meli_notification_jobs WHERE false'")
	exec("REVOKE ALL ON FUNCTION app.wh_b1b_seal_probe() FROM PUBLIC")
	exec("GRANT EXECUTE ON FUNCTION app.wh_b1b_seal_probe() TO " + role)
	exec("SET LOCAL ROLE " + role)
	exec("SELECT app.wh_b1b_seal_probe()")
	exec("RESET ROLE")
	if err := b1bSealBackfilledCandidateTx(ctx, tx, budget, runtimeRole, maintenanceRole, roles); !errors.Is(err, ErrB1BReconcileRequired) {
		t.Fatalf("indirect legacy authority must block seal: %v", err)
	}
	exec("REVOKE EXECUTE ON FUNCTION app.wh_b1b_seal_probe() FROM " + role)
	exec("ALTER ROLE " + runtimeRole + " NOLOGIN")
	if err := b1bSealBackfilledCandidateTx(ctx, tx, budget, runtimeRole, maintenanceRole, roles); !errors.Is(err, ErrB1BReconcileRequired) {
		t.Fatalf("non-login runtime must block seal: %v", err)
	}
	exec("ALTER ROLE " + runtimeRole + " LOGIN")
	for i := 0; i < 2; i++ {
		if err := b1bSealBackfilledCandidateTx(ctx, tx, budget, runtimeRole, maintenanceRole, roles); err != nil {
			t.Fatalf("seal/reentry %d: %v", i, err)
		}
	}
	b, err := b1bGetBucket(ctx, tx, bucketID)
	if err != nil || b.ActiveUsed != 1 || b.ProofRecovery != 1 {
		t.Fatalf("seal changed ledger: bucket=%+v err=%v", b, err)
	}
	exec("SAVEPOINT untagged")
	_, err = tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET wh_b1b_bucket_id=NULL WHERE wh_b1b_bucket_id=$1`, bucketID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23502" {
		t.Fatalf("unattributed job must fail even for owner: %v", err)
	}
	exec("ROLLBACK TO SAVEPOINT untagged")
	exec("RELEASE SAVEPOINT untagged")
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id IS NULL`)
}
