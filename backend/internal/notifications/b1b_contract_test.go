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
