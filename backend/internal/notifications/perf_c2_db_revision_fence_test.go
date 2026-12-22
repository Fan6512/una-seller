package notifications

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Candidate DB-enforced revision for a limited authority-field set on the
// real isolated store table. Not a migration, complete writer inventory,
// alias-lock protocol, RLS/role proof, or runtime reader integration.
func TestPERFC2DBRevisionFence(t *testing.T) {
	t.Run("unknown_failfast", TestPERFC2UnknownFailFastAdmission)
	t.Run("unknown_commit_contention", perfC2UnknownCommitContention)
	t.Run("bounded_external_guard", perfC2BoundedExternalGuard)
	t.Run("bounded_receipt_budget", perfC2BoundedReceiptBudget)
	t.Run("server_termination", perfC2ServerTermination)
	t.Run("durable_attempt_proof", perfC2DurableAttemptProof)
	t.Run("u44_combined", perfC2U44Combined)
	t.Run("writer_role_fence", perfC2WriterRoleFence)
	t.Run("physical_protocol", perfC2PhysicalProtocol)
	t.Run("intent_protocol", perfC2IntentProtocol)
	t.Run("global_candidates", perfC2GlobalCandidates)
	t.Run("attempt_evidence", perfC2AttemptEvidence)
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	t.Run("legacy_catalog", func(t *testing.T) {
		perfC2Catalog(t, ctx, p)
	})
	t.Run("store_mode_migrated_privileges", func(t *testing.T) {
		perfC2StoreModeMigratedPrivileges(t, ctx, p)
	})
	mustExec(t, ctx, p, `CREATE TABLE public.perf_c2_db_revision (
		store_id uuid PRIMARY KEY REFERENCES app.meli_store_connections(id) ON DELETE CASCADE,
		revision bigint NOT NULL CHECK (revision>0))`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_c2_db_revision`)
	})
	mustExec(t, ctx, p, `INSERT INTO public.perf_c2_db_revision VALUES($1,1),($2,1)`, testStoreA, testStoreB)
	mustExec(t, ctx, p, `CREATE FUNCTION public.perf_c2_bump_revision() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		IF (OLD.status,OLD.marketplaces_status,OLD.marketplaces,OLD.seller_id,OLD.owner_user_id)
			IS DISTINCT FROM (NEW.status,NEW.marketplaces_status,NEW.marketplaces,NEW.seller_id,NEW.owner_user_id) THEN
			UPDATE public.perf_c2_db_revision SET revision=revision+1 WHERE store_id=NEW.id;
			IF NOT FOUND THEN RAISE EXCEPTION 'missing authorization revision'; END IF;
		END IF;
		RETURN NEW;
	END; $$`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP FUNCTION public.perf_c2_bump_revision()`)
	})
	mustExec(t, ctx, p, `CREATE TRIGGER perf_c2_db_revision_trigger AFTER UPDATE ON app.meli_store_connections
		FOR EACH ROW EXECUTE FUNCTION public.perf_c2_bump_revision()`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TRIGGER perf_c2_db_revision_trigger ON app.meli_store_connections`)
	})
	t.Run("page_revision", func(t *testing.T) {
		perfC2PageRevision(t, ctx, p)
	})
	// A legacy writer which knows nothing about the protocol still bumps
	// the revision for covered authority columns; rollback restores both.
	abort := errors.New("abort authority update")
	err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, testStoreA); err != nil {
			return err
		}
		var revision int
		if err := tx.QueryRow(ctx, `SELECT revision FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreA).Scan(&revision); err != nil {
			return err
		}
		if revision != 2 {
			return errors.New("authority update did not bump revision")
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1 AND revision=1`, testStoreA)
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET status=status WHERE id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1 AND revision=1`, testStoreA)
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1 AND revision=2`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1 AND revision=1`, testStoreB)
	// Two concurrent transactions: readers cannot see the uncommitted
	// authorization transition, and a locking reader cannot use stale proof.
	t.Run("concurrent_disconnect", func(t *testing.T) {
		writer, err := p.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer writer.Rollback(ctx)
		if _, err := writer.Exec(ctx, `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, testStoreB); err != nil {
			t.Fatal(err)
		}
		reader, err := p.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Rollback(ctx)
		var status string
		var revision int
		if err := reader.QueryRow(ctx, `SELECT c.status,r.revision FROM app.meli_store_connections c
			JOIN public.perf_c2_db_revision r ON r.store_id=c.id WHERE c.id=$1`, testStoreB).Scan(&status, &revision); err != nil || status != "connected" || revision != 1 {
			t.Fatalf("uncommitted transition leaked: %s/%d err=%v", status, revision, err)
		}
		err = reader.QueryRow(ctx, `SELECT status FROM app.meli_store_connections WHERE id=$1 FOR SHARE NOWAIT`, testStoreB).Scan(&status)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
			t.Fatalf("expected lock_not_available, got %v", err)
		}
		if err := reader.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if err := writer.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_store_connections c
			JOIN public.perf_c2_db_revision r ON r.store_id=c.id WHERE c.id=$1 AND c.status='disconnected' AND r.revision=2`, testStoreB)
	})
	// Exercise a non-owner, non-bypass role on the candidate revision table.
	// DDL and role creation are inside one rolled-back transaction. This
	// demonstrates a candidate policy, not deployed application role/RLS.
	t.Run("candidate_rls_role", func(t *testing.T) {
		tx, err := p.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		var pid int
		if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatal(err)
		}
		role := pgx.Identifier{fmt.Sprintf("perf_c2_reader_%d", pid)}.Sanitize()
		for _, sql := range []string{
			"CREATE ROLE " + role + " NOLOGIN NOSUPERUSER NOBYPASSRLS",
			"GRANT USAGE ON SCHEMA public TO " + role,
			"GRANT SELECT ON public.perf_c2_db_revision TO " + role,
			"ALTER TABLE public.perf_c2_db_revision ENABLE ROW LEVEL SECURITY",
			"CREATE POLICY perf_c2_reader_policy ON public.perf_c2_db_revision FOR SELECT TO " + role + " USING (store_id='" + testStoreA + "'::uuid)",
			"SET LOCAL ROLE " + role,
		} {
			if _, err := tx.Exec(ctx, sql); err != nil {
				t.Fatal(err)
			}
		}
		var visible int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.perf_c2_db_revision`).Scan(&visible); err != nil || visible != 1 {
			t.Fatalf("RLS visible=%d err=%v", visible, err)
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreB).Scan(&visible); err != nil || visible != 0 {
			t.Fatalf("foreign revision visible=%d err=%v", visible, err)
		}
		_, err = tx.Exec(ctx, `UPDATE public.perf_c2_db_revision SET revision=99 WHERE store_id=$1`, testStoreA)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("expected insufficient_privilege, got %v", err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1 AND revision=2`, testStoreA)
	})
	// Missing proof is not silently recreated by an authority change.
	// Check exact error origin, and both source and proof before/after.
	mustExec(t, ctx, p, `DELETE FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreB)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_store_connections WHERE id=$1 AND status='disconnected'`, testStoreB)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreB)
	_, err = p.DB.Exec(ctx, `UPDATE app.meli_store_connections SET status='connected' WHERE id=$1`, testStoreB)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || pgErr.Message != "missing authorization revision" {
		t.Fatalf("wrong missing-revision error: %v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_store_connections WHERE id=$1 AND status='disconnected'`, testStoreB)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreB)
	t.Log("PERF-C2 missing_revision_sqlstate=P0001 source_unchanged=true proof_absent=true")
	mustExec(t, ctx, p, `DELETE FROM app.meli_store_connections WHERE id=$1`, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreA)
	t.Log("PERF-C2 DB revision trigger: rollback, no-op, legacy writer, missing proof and FK cascade PASS")
}
