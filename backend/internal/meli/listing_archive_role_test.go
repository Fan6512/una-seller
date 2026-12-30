package meli

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"testing"
)

// A table grant is not an insert policy. Exercise the effective worker identity
// without connecting a real runtime role or modifying its grants.
func TestListingArchiveEffectiveRolePostgres(t *testing.T) {
	_, db, _, _ := setupRefreshTest(t)
	ctx := context.Background()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var canCreate bool
	var txn int64
	if err = tx.QueryRow(ctx, `SELECT rolsuper OR rolcreaterole,txid_current() FROM pg_roles WHERE rolname=current_user`).Scan(&canCreate, &txn); err != nil {
		t.Fatal(err)
	}
	if !canCreate {
		t.Skip("isolated role rehearsal requires fixture CREATEROLE")
	}
	role := pgx.Identifier{fmt.Sprintf("una_mig_fixture_%d", txn)}.Sanitize()
	run := func(sql string) {
		t.Helper()
		if _, e := tx.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	run("CREATE ROLE " + role + " NOLOGIN NOBYPASSRLS")
	run("GRANT " + role + " TO CURRENT_USER")
	run("GRANT USAGE ON SCHEMA app TO " + role)
	run("GRANT SELECT ON app.meli_listing_tasks,app.meli_listing_task_items,app.meli_published_listings,app.meli_order_listing_backfills TO " + role)
	run("GRANT INSERT ON app.meli_listing_variant_archive TO " + role)
	run("SET LOCAL ROLE " + role)
	if err = checkListingTaskSchema(ctx, tx); err == nil {
		t.Fatal("RLS-default-deny worker appeared archive-ready")
	}
	run("RESET ROLE")
	run("CREATE POLICY fixture_insert ON app.meli_listing_variant_archive FOR INSERT TO " + role + " WITH CHECK (seller_id='synthetic')")
	run("SET LOCAL ROLE " + role)
	if err = checkListingTaskSchema(ctx, tx); err != nil {
		t.Fatalf("applicable INSERT policy not seen: %v", err)
	}
}
