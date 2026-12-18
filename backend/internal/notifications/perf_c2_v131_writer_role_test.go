package notifications

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Candidate privilege contract only. The real migrated application tables,
// production roles, old binary and cutover/drain sequence remain unchanged.
func perfC2WriterRoleFence(t *testing.T) {
	ctx, p := testDatabase(t)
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
	var pid int
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	ident := func(s string) string {
		return pgx.Identifier{fmt.Sprintf("perf_c2_%s_%d", s, pid)}.Sanitize()
	}
	schema, legacy, group, next, owner := ident("fence"), ident("legacy"), ident("group"), ident("next"), ident("fn")
	for _, r := range []string{legacy, group, next, owner} {
		exec("CREATE ROLE " + r + " NOLOGIN NOSUPERUSER NOBYPASSRLS INHERIT")
	}
	exec("GRANT " + group + " TO " + legacy)
	exec("CREATE SCHEMA " + schema)
	exec("REVOKE ALL ON SCHEMA " + schema + " FROM PUBLIC")
	for _, r := range []string{legacy, group, next, owner} {
		exec("GRANT USAGE ON SCHEMA " + schema + " TO " + r)
	}
	state := schema + ".state"
	old := schema + ".legacy_write()"
	write := schema + ".versioned_write(bigint)"
	exec("CREATE TABLE " + state + " (id int PRIMARY KEY, epoch bigint NOT NULL, writes int NOT NULL)")
	exec("INSERT INTO " + state + " VALUES(1,2,0)")
	exec("ALTER TABLE " + state + " ENABLE ROW LEVEL SECURITY")
	exec("ALTER TABLE " + state + " FORCE ROW LEVEL SECURITY")
	exec("CREATE POLICY writer_state ON " + state + " TO " + owner + "," + group + " USING (id=1) WITH CHECK (id=1)")
	exec("GRANT SELECT, UPDATE ON " + state + " TO " + owner + "," + group)

	// The no-login function owner is not the table owner and cannot bypass RLS.
	// Restrict the function's search path and qualify every relation.
	exec("GRANT CREATE ON SCHEMA " + schema + " TO " + owner)
	exec("CREATE FUNCTION " + old + " RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog AS $$ UPDATE " + state + " SET writes=writes+1 WHERE id=1 $$")
	exec("ALTER FUNCTION " + old + " OWNER TO " + owner)
	exec("REVOKE ALL ON FUNCTION " + old + " FROM PUBLIC")
	exec("GRANT EXECUTE ON FUNCTION " + old + " TO " + group)
	exec("CREATE FUNCTION " + schema + ".versioned_write(expected bigint) RETURNS boolean LANGUAGE sql SECURITY DEFINER SET search_path=pg_catalog AS $$ WITH changed AS (UPDATE " + state + " SET writes=writes+1 WHERE id=1 AND epoch=expected RETURNING id) SELECT EXISTS (SELECT 1 FROM changed) $$")
	exec("ALTER FUNCTION " + write + " OWNER TO " + owner)
	exec("REVOKE ALL ON FUNCTION " + write + " FROM PUBLIC")
	exec("GRANT EXECUTE ON FUNCTION " + write + " TO " + next)
	exec("REVOKE CREATE ON SCHEMA " + schema + " FROM " + owner)

	// Prove the legacy indirect path was genuinely usable before revocation.
	exec("SET LOCAL ROLE " + legacy)
	exec("SELECT " + old)
	exec("UPDATE " + state + " SET writes=writes+1 WHERE id=1")
	exec("RESET ROLE")
	var count int
	if err := tx.QueryRow(ctx, "SELECT writes FROM "+state).Scan(&count); err != nil || count != 2 {
		t.Fatalf("legacy positive control writes=%d err=%v", count, err)
	}
	// Simulate the privilege boundary; this is not a production cutover.
	exec("REVOKE SELECT, UPDATE ON " + state + " FROM " + group)
	exec("REVOKE EXECUTE ON FUNCTION " + old + " FROM " + group)
	deny := func(role, q string) {
		t.Helper()
		exec("SAVEPOINT denied")
		exec("SET LOCAL ROLE " + role)
		_, err := tx.Exec(ctx, q)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("wanted insufficient_privilege, got %v", err)
		}
		exec("ROLLBACK TO SAVEPOINT denied")
		exec("RELEASE SAVEPOINT denied")
	}
	deny(legacy, "UPDATE "+state+" SET writes=writes+1 WHERE id=1")
	deny(legacy, "SELECT "+old)
	deny(legacy, "SELECT "+schema+".versioned_write(2)")
	deny(next, "UPDATE "+state+" SET writes=writes+1 WHERE id=1")
	deny(next, "SELECT "+old)

	exec("SET LOCAL ROLE " + next)
	for _, tc := range []struct {
		epoch int64
		want  bool
	}{{1, false}, {2, true}} {
		var got bool
		if err := tx.QueryRow(ctx, "SELECT "+schema+".versioned_write($1)", tc.epoch).Scan(&got); err != nil || got != tc.want {
			t.Fatalf("epoch=%d got=%t want=%t err=%v", tc.epoch, got, tc.want, err)
		}
	}
	exec("RESET ROLE")
	if err := tx.QueryRow(ctx, "SELECT writes FROM "+state).Scan(&count); err != nil || count != 3 {
		t.Fatalf("unexpected writes after fence=%d err=%v", count, err)
	}
	t.Log("C2 V131 writer role fence: legacy direct/inherited/indirect denied, new direct denied, stale epoch rejected, current epoch accepted PASS")
}
