package notifications

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Exercise actual candidate objects, not substitute tables. All fixture role
// grants and proof mutations are scoped to a transaction that rolls back.
func TestWHPerfB1B04ProofIdentityAndCandidatePermissions(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, _ := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 2, 40)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(code, q string, args ...any) {
		t.Helper()
		exec("SAVEPOINT b1b_contract_negative")
		_, err := tx.Exec(ctx, q, args...)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != code {
			t.Fatalf("expected SQLSTATE %s, got %v for %s", code, err, q)
		}
		exec("ROLLBACK TO SAVEPOINT b1b_contract_negative")
		exec("RELEASE SAVEPOINT b1b_contract_negative")
	}
	op := b1bTestUUID(940)
	exec(`INSERT INTO app.wh_b1b_proof
		(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,resolved,expires_at)
		VALUES($1,'recovery','not_committed',$2,$3,$4,$5,false,clock_timestamp()+interval '1 day')`,
		op, bucketID, testStoreA, testOwnerA, testApp)
	exec(`UPDATE app.wh_b1b_bucket SET proof_used=proof_used+1 WHERE id=$1`, bucketID)
	for _, mutation := range []string{
		"original_operation_id=gen_random_uuid()",
		"parent_seller_id='999'",
		"notification_user_id='999'",
		"topic='unknown'",
		"resource_id='999'",
		"lease_until=clock_timestamp()",
	} {
		reject("23514", "UPDATE app.wh_b1b_proof SET resolved=true,"+mutation+" WHERE operation_id=$1", op)
	}
	exec(`UPDATE app.wh_b1b_proof SET resolved=true WHERE operation_id=$1`, op)
	var resolved bool
	if err := tx.QueryRow(ctx, `SELECT resolved FROM app.wh_b1b_proof WHERE operation_id=$1`, op).Scan(&resolved); err != nil || !resolved {
		t.Fatalf("legitimate proof resolution: resolved=%v err=%v", resolved, err)
	}

	exec("CREATE ROLE wh_b1b_contract_client NOLOGIN NOSUPERUSER NOBYPASSRLS")
	exec("GRANT USAGE ON SCHEMA app TO wh_b1b_contract_client")
	exec("SET LOCAL ROLE wh_b1b_contract_client")
	for _, table := range []string{"wh_b1b_global", "wh_b1b_bucket", "wh_b1b_bucket_version", "wh_b1b_proof"} {
		reject("42501", "SELECT 1 FROM app."+table)
		reject("42501", "DELETE FROM app."+table+" WHERE false")
	}
	exec("RESET ROLE")
	// An accidental SELECT grant alone must not expose protected candidate rows.
	exec("GRANT SELECT ON app.wh_b1b_bucket TO wh_b1b_contract_client")
	exec("SET LOCAL ROLE wh_b1b_contract_client")
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM app.wh_b1b_bucket").Scan(&n); err != nil || n != 0 {
		t.Fatalf("RLS must hide bucket rows despite SELECT grant: count=%d err=%v", n, err)
	}
	exec("RESET ROLE")
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Fatal(err)
	}
}

func TestWHPerfB1B04ClaimReplayRequiresLiveIdentity(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 2, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted {
		t.Fatalf("admit=%+v", r)
	}
	req := B1BClaimRequest{OpID: b1bTestUUID(941), AppID: testApp, Topics: []string{testOrder},
		JobID: b1bJobID(t, ctx, p, "100"), Scope: scope, BucketID: bucketID, BucketEpoch: epoch,
		ExpectedAuthRevision: 1}
	claim := p.B1BClaim(ctx, req)
	if claim.State != B1BCommitted || claim.Status != "claimed" {
		t.Fatalf("claim=%+v", claim)
	}
	reject := func(r B1BClaimRequest) {
		t.Helper()
		got := p.B1BClaim(ctx, r)
		if got.State != B1BConfirmedRollback || got.Err == nil ||
			got.JobID != "" || got.LeaseToken != "" || got.StoreID != "" {
			t.Fatalf("unsafe claim replay=%+v", got)
		}
	}
	// Wrong app, topic, scope, bucket, epoch or authorization generation
	// must not reveal an existing lease even when operation ID is correct.
	for _, mutate := range []func(*B1BClaimRequest){
		func(r *B1BClaimRequest) { r.AppID = "123" },
		func(r *B1BClaimRequest) { r.Topics = []string{testShipment} },
		func(r *B1BClaimRequest) { r.Scope = b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp) },
		func(r *B1BClaimRequest) { r.Scope = B1BScope{} },
		func(r *B1BClaimRequest) { r.BucketID = testStoreB },
		func(r *B1BClaimRequest) { r.BucketEpoch = testStoreB },
		func(r *B1BClaimRequest) { r.ExpectedAuthRevision = 2 },
	} {
		bad := req
		mutate(&bad)
		reject(bad)
	}
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET wh_b1b_auth_revision=2 WHERE id=$1`, testStoreA)
	reject(req)
	bad := req
	bad.ExpectedAuthRevision = 2
	reject(bad)
	// The fixture keeps the advanced non-reusable generation and moves the
	// claimed job to it; a real reconnect would have claimed under revision 2.
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET wh_b1b_auth_revision=2 WHERE id=$1`, req.JobID)
	req.ExpectedAuthRevision = 2
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second'
		WHERE id=$1`, req.JobID)
	reject(req)
	mustExec(t, ctx, p, `UPDATE app.meli_notification_jobs SET lease_until=$2 WHERE id=$1`, req.JobID, claim.LeaseUntil)
	mustExec(t, ctx, p, `INSERT INTO app.meli_notification_cooldowns
		(store_id,owner_user_id,parent_seller_id,application_id,available_at)
		VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 minute')`,
		testStoreA, testOwnerA, testParentA, testApp)
	reject(req)
	mustExec(t, ctx, p, `DELETE FROM app.meli_notification_cooldowns WHERE store_id=$1 AND application_id=$2`,
		testStoreA, testApp)
	if replay := p.B1BClaim(ctx, req); replay.State != B1BCommitted || replay.Status != "idempotent" ||
		replay.LeaseToken != claim.LeaseToken || replay.AuthRevision != 2 ||
		replay.Attempts != claim.Attempts {
		t.Fatalf("valid replay=%+v", replay)
	}
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('b'), "webhook")); r.State != B1BCommitted || r.Generation != 2 {
		t.Fatalf("superseding event=%+v", r)
	}
	reject(req)
	finish := B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{
		OpID: b1bTestUUID(942), JobID: req.JobID, LeaseToken: claim.LeaseToken,
		BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: claim.Generation, ExpectedAuthRevision: 2,
	}}
	if r := p.B1BFinish(ctx, finish); r.State != B1BCommitted || r.Status != "superseded" {
		t.Fatalf("retire superseded lease=%+v", r)
	}
	reject(req)
	badFinish := finish
	badFinish.Scope = b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
	if r := p.B1BFinish(ctx, badFinish); r.State != B1BConfirmedRollback || r.Err == nil {
		t.Fatalf("wrong scope outcome replay=%+v", r)
	}
	badFinish = finish
	badFinish.BucketEpoch = testStoreB
	if r := p.B1BFinish(ctx, badFinish); r.State != B1BConfirmedRollback || r.Err == nil {
		t.Fatalf("wrong epoch outcome replay=%+v", r)
	}
	if r := p.B1BFinish(ctx, finish); r.State != B1BCommitted || r.Status != "idempotent" {
		t.Fatalf("valid outcome replay=%+v", r)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() || report.Bucket.ProofUsed != 2 || report.Bucket.ActiveUsed != 1 {
		t.Fatalf("replay drift report=%+v err=%v", report, err)
	}
}
