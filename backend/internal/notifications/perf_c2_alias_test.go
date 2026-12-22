package notifications

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Test-only candidate key: actual resolveScope searches seller globally, not
// by owner or application. Hash collisions only serialize extra aliases.
func perfC2TryGuard(ctx context.Context, tx pgx.Tx, alias string) (bool, error) {
	var locked bool
	err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('wh-perf-c2-alias:' || $1::text,0))`, alias).Scan(&locked)
	return locked, err
}

func TestPERFC2AliasGuard(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	const alias = "992001"
	reader, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback(ctx)
	if ok, err := perfC2TryGuard(ctx, reader, alias); err != nil || !ok {
		t.Fatalf("reader guard=%t err=%v", ok, err)
	}
	if _, err := resolveScope(ctx, reader, alias); !errors.Is(err, ErrScope) {
		t.Fatalf("absent alias=%v", err)
	}
	writer, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if ok, err := perfC2TryGuard(ctx, writer, alias); err != nil || ok {
		t.Fatalf("writer bypassed absent alias guard=%t err=%v", ok, err)
	}
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := reader.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	bind := func(store string) {
		t.Helper()
		if err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			ok, err := perfC2TryGuard(ctx, tx, alias)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("alias busy")
			}
			_, err = tx.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=jsonb_build_array(jsonb_build_object('user_id',$2::text)) WHERE id=$1`, store, alias)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	resolve := func() (storeScope, error) {
		var scope storeScope
		err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			var err error
			scope, err = resolveScope(ctx, tx, alias)
			return err
		})
		return scope, err
	}
	bind(testStoreA)
	if scope, err := resolve(); err != nil || scope.storeID != testStoreA || scope.ownerID != testOwnerA {
		t.Fatalf("unique mapping=%+v err=%v", scope, err)
	}
	bind(testStoreB)
	if _, err := resolve(); !errors.Is(err, ErrScope) {
		t.Fatalf("cross-owner ambiguity must fail closed: %v", err)
	}
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces=jsonb_build_array(jsonb_build_object('user_id',$2::text)) WHERE id=$1`, testStoreB, testChildB)
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces_status='unverified' WHERE id=$1`, testStoreA)
	if _, err := resolve(); !errors.Is(err, ErrScopeUnavailable) {
		t.Fatalf("known unavailable mapping=%v", err)
	}
	t.Log("PERF-C2 absent-alias guard and real resolver ambiguity/unavailable baseline PASS")
}
