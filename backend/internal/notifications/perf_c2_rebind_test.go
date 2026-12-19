package notifications

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Candidate read/write lock modes; only cooperating test callers participate.
// The actual resolver and OAuth writers are unchanged.
func perfC2SharedGuard(ctx context.Context, tx pgx.Tx, alias string) (bool, error) {
	var locked bool
	err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock_shared(hashtextextended('wh-perf-c2-alias:' || $1::text,0))`, alias).Scan(&locked)
	return locked, err
}

func perfC2GuardSet(ctx context.Context, tx pgx.Tx, aliases ...string) (bool, error) {
	aliases = slices.Clone(aliases)
	slices.Sort(aliases)
	for _, alias := range slices.Compact(aliases) {
		ok, err := perfC2TryGuard(ctx, tx, alias)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// Lock the complete old/new alias set before changing mapping rows. Losing
// any guard aborts the whole transaction, including earlier acquired guards.
func TestPERFC2RebindGuardSet(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	const replacement = "99010"
	reader, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback(ctx)
	if ok, err := perfC2SharedGuard(ctx, reader, testChildA); err != nil || !ok {
		t.Fatalf("old alias read guard=%t err=%v", ok, err)
	}
	if scope, err := resolveScope(ctx, reader, testChildA); err != nil || scope.storeID != testStoreA {
		t.Fatalf("old alias scope=%+v err=%v", scope, err)
	}
	otherReader, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer otherReader.Rollback(ctx)
	if ok, err := perfC2SharedGuard(ctx, otherReader, testChildA); err != nil || !ok {
		t.Fatalf("shared reader guard=%t err=%v", ok, err)
	}
	if err := otherReader.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	writer, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if ok, err := perfC2GuardSet(ctx, writer, testParentA, testChildA, replacement, testChildA); err != nil || ok {
		t.Fatalf("rebind must conflict with old reader: guard=%t err=%v", ok, err)
	}
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	probe, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback(ctx)
	if ok, err := perfC2TryGuard(ctx, probe, replacement); err != nil || !ok {
		t.Fatalf("partial guard acquisition was not rolled back: %t %v", ok, err)
	}
	if err := probe.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := reader.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	writer, err = p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback(ctx)
	if ok, err := perfC2GuardSet(ctx, writer, testChildA, replacement, testParentA); err != nil || !ok {
		t.Fatalf("writer guards=%t err=%v", ok, err)
	}
	probe, err = p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Rollback(ctx)
	if ok, err := perfC2SharedGuard(ctx, probe, replacement); err != nil || ok {
		t.Fatalf("new alias reader bypassed writer guard=%t err=%v", ok, err)
	}
	if err := probe.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=jsonb_build_array(jsonb_build_object('user_id',$2::text)) WHERE id=$1`, testStoreA, replacement); err != nil {
		t.Fatal(err)
	}
	if err := writer.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	resolve := func(alias string) (storeScope, error) {
		var scope storeScope
		err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			ok, err := perfC2SharedGuard(ctx, tx, alias)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("alias guard busy")
			}
			scope, err = resolveScope(ctx, tx, alias)
			return err
		})
		return scope, err
	}
	if _, err := resolve(testChildA); !errors.Is(err, ErrScope) {
		t.Fatalf("old alias still resolved: %v", err)
	}
	for _, alias := range []string{replacement, testParentA} {
		scope, err := resolve(alias)
		if err != nil || scope != (storeScope{testStoreA, testOwnerA, testParentA}) {
			t.Fatalf("alias %s scope=%+v err=%v", alias, scope, err)
		}
	}
	t.Log("PERF-C2 shared readers, old/new guard set, partial rollback and rebind scope PASS")
}
