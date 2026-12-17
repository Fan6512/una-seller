package notifications

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// C2 normalized identity/revision candidate. The authority remains the
// existing store row; these tables are test-only and have no runtime writer.
func TestPERFC2NormalizedRevision(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_c2_revision (store_id uuid PRIMARY KEY, revision bigint NOT NULL CHECK(revision>0))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_c2_mapping (
		alias text NOT NULL, store_id uuid NOT NULL, PRIMARY KEY(alias,store_id))`)
	t.Cleanup(func() { mustExec(t, ctx, p, `DROP TABLE public.perf_c2_mapping,public.perf_c2_revision`) })
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces=jsonb_build_array(
		jsonb_build_object('user_id',seller_id),jsonb_build_object('user_id',$2::text),
		jsonb_build_object('user_id',$2::bigint)) WHERE id=$1`, testStoreA, testChildA)
	mustExec(t, ctx, p, `INSERT INTO public.perf_c2_revision VALUES($1,1),($2,1)`, testStoreA, testStoreB)
	mustExec(t, ctx, p, `INSERT INTO public.perf_c2_mapping
		SELECT seller_id,id FROM app.meli_store_connections WHERE id IN ($1,$2)
		UNION SELECT m->>'user_id',c.id FROM app.meli_store_connections c
		CROSS JOIN LATERAL jsonb_array_elements(c.marketplaces) m WHERE c.id IN ($1,$2)`, testStoreA, testStoreB)
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM public.perf_c2_mapping WHERE store_id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_mapping WHERE alias=$1`, testChildA)
	const replacement = "994100"
	injected := errors.New("abort mapping transition")
	rebind := func(abort bool) error {
		return pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			ok, err := perfC2GuardSet(ctx, tx, testParentA, testChildA, replacement)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("alias guard busy")
			}
			if _, err := tx.Exec(ctx, `UPDATE app.meli_store_connections
				SET marketplaces=jsonb_build_array(jsonb_build_object('user_id',$2::text)) WHERE id=$1`, testStoreA, replacement); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM public.perf_c2_mapping WHERE store_id=$1`, testStoreA); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public.perf_c2_mapping VALUES($1,$3),($2,$3)`, testParentA, replacement, testStoreA); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE public.perf_c2_revision SET revision=revision+1 WHERE store_id=$1 AND revision=1`, testStoreA)
			if err != nil || tag.RowsAffected() != 1 {
				return errors.New("revision conflict")
			}
			if abort {
				return injected
			}
			return nil
		})
	}
	if err := rebind(true); !errors.Is(err, injected) {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_mapping WHERE alias=$1 AND store_id=$2`, testChildA, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_revision WHERE store_id=$1 AND revision=1`, testStoreA)
	if err := rebind(false); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_c2_mapping WHERE alias=$1`, testChildA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_mapping m JOIN public.perf_c2_revision r USING(store_id) WHERE m.alias=$1 AND r.revision=2`, replacement)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_c2_revision WHERE store_id=$1 AND revision=1`, testStoreA)
	if err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		scope, err := resolveScope(ctx, tx, replacement)
		if err != nil {
			return err
		}
		if scope != (storeScope{testStoreA, testOwnerA, testParentA}) {
			return errors.New("normalized identity drift")
		}
		_, err = resolveScope(ctx, tx, testChildA)
		if !errors.Is(err, ErrScope) {
			return errors.New("old source alias still resolved")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Negative control: old/uncooperative writer bypasses the test protocol.
	// A revision alone cannot guarantee authorization without a DB fence.
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_c2_revision WHERE store_id=$1 AND revision=2`, testStoreA)
	if err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		_, err := resolveScope(ctx, tx, replacement)
		if !errors.Is(err, ErrScopeUnavailable) {
			return errors.New("source authorization must fail closed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Log("PERF-C2 normalized duplicate aliases, atomic revision rollback/rebind and legacy writer negative control PASS")
}
