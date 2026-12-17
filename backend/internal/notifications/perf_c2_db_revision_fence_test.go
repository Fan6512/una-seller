package notifications

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Candidate DB-enforced revision for a limited authority-field set on the
// real isolated store table. Not a migration, complete writer inventory,
// alias-lock protocol, RLS/role proof, or runtime reader integration.
func TestPERFC2DBRevisionFence(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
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
	// Missing proof is not silently recreated by an authority change.
	mustExec(t, ctx, p, `DELETE FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreB)
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, testStoreB); err == nil {
		t.Fatal("authority change without revision was accepted")
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_store_connections WHERE id=$1 AND status='disconnected'`, testStoreB)
	mustExec(t, ctx, p, `DELETE FROM app.meli_store_connections WHERE id=$1`, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_c2_db_revision WHERE store_id=$1`, testStoreA)
	t.Log("PERF-C2 DB revision trigger: rollback, no-op, legacy writer, missing proof and FK cascade PASS")
}
