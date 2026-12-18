package notifications

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Isolated V1.3.1 physical plan. Inputs are already resolved lock IDs,
// never authorization identities. The two-int namespace separates ranks.
type perfC2Physical struct {
	rank, id int32
	write    bool
}

func perfC2Plan(in []perfC2Physical) []perfC2Physical {
	modes := make(map[[2]int32]bool)
	for _, k := range in {
		key := [2]int32{k.rank, k.id}
		modes[key] = modes[key] || k.write
	}
	out := make([]perfC2Physical, 0, len(modes))
	for key, write := range modes {
		out = append(out, perfC2Physical{key[0], key[1], write})
	}
	slices.SortFunc(out, func(a, b perfC2Physical) int {
		if a.rank != b.rank {
			if a.rank < b.rank {
				return -1
			}
			return 1
		}
		if a.id < b.id {
			return -1
		}
		if a.id > b.id {
			return 1
		}
		return 0
	})
	return out
}

// One immutable plan per transaction. Failure requires a full rollback.
func perfC2Take(t *testing.T, ctx context.Context, tx pgx.Tx, in []perfC2Physical) int {
	t.Helper()
	plan := perfC2Plan(in)
	for i, k := range plan {
		q := "SELECT pg_try_advisory_xact_lock_shared($1::int,$2::int)"
		if k.write {
			q = "SELECT pg_try_advisory_xact_lock($1::int,$2::int)"
		}
		var ok bool
		if err := tx.QueryRow(ctx, q, int32(131000)+k.rank, k.id).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		if !ok {
			return i
		}
	}
	return len(plan)
}

func perfC2PhysicalProtocol(t *testing.T) {
	ctx, p := testDatabase(t)
	begin := func() pgx.Tx {
		tx, err := p.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	rollback := func(tx pgx.Tx) {
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	op := perfC2Physical{1, 7, true}
	alias := perfC2Physical{2, -9, false}
	collision := perfC2Physical{2, -9, true}
	other := perfC2Physical{2, 7, false}
	job := perfC2Physical{3, 7, true}
	in := []perfC2Physical{job, other, alias, op, collision, alias}
	want := []perfC2Physical{op, collision, other, job}
	for i := 0; i < 2; i++ {
		if got := perfC2Plan(in); !slices.Equal(got, want) {
			t.Fatalf("physical plan=%v want=%v", got, want)
		}
		slices.Reverse(in)
	}
	// Claim conflicts at job. Recovery must encounter operation first.
	holder := begin()
	defer holder.Rollback(ctx)
	if perfC2Take(t, ctx, holder, []perfC2Physical{job}) != 1 {
		t.Fatal("job fixture unavailable")
	}
	claim := begin()
	defer claim.Rollback(ctx)
	if n := perfC2Take(t, ctx, claim, in); n != 3 {
		t.Fatalf("claim stopped at %d, expected job", n)
	}
	recovery := begin()
	defer recovery.Rollback(ctx)
	if perfC2Take(t, ctx, recovery, []perfC2Physical{job, op}) != 0 {
		t.Fatal("recovery bypassed operation fence")
	}
	rollback(recovery)
	reader := begin()
	defer reader.Rollback(ctx)
	if perfC2Take(t, ctx, reader, []perfC2Physical{alias}) != 0 {
		t.Fatal("colliding physical key did not use strongest mode")
	}
	rollback(reader)
	rollback(claim)
	probe := begin()
	defer probe.Rollback(ctx)
	if perfC2Take(t, ctx, probe, want[:3]) != 3 {
		t.Fatal("partial locks survived rollback")
	}
	rollback(probe)
	rollback(holder)
	final := begin()
	defer final.Rollback(ctx)
	if perfC2Take(t, ctx, final, in) != 4 {
		t.Fatal("recovery failed after holder rollback")
	}
	t.Log("C2 V131 physical order, collision, operation before job and rollback PASS")
}

func perfC2IntentProtocol(t *testing.T) {
	ctx, p := testDatabase(t)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Inject deadline states deterministically, without sleeps or changing
	// server time. This probes the CAS predicate, not slow COMMIT behavior.
	if _, err := tx.Exec(ctx, `CREATE TEMP TABLE perf_c2_intent (
		id int PRIMARY KEY, epoch bigint, ticket text, deadline timestamptz, pending boolean
	) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO perf_c2_intent VALUES
		(1,4,'original',clock_timestamp()+interval '1 hour',true)`); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := tx.QueryRow(ctx, `SELECT id FROM perf_c2_intent WHERE id=1 AND epoch=4
		AND ticket='original' AND deadline>clock_timestamp() FOR UPDATE`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	check := func(epoch int64, ticket string, want int64) {
		t.Helper()
		tag, err := tx.Exec(ctx, `UPDATE perf_c2_intent SET pending=false WHERE id=1
			AND epoch=$1 AND ticket=$2 AND pending AND deadline>clock_timestamp()`, epoch, ticket)
		if err != nil || tag.RowsAffected() != want {
			t.Fatalf("CAS epoch=%d rows=%d want=%d err=%v", epoch, tag.RowsAffected(), want, err)
		}
	}
	check(3, "original", 0)
	check(4, "replaced", 0)
	if _, err := tx.Exec(ctx, "SAVEPOINT before_expiry"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE perf_c2_intent SET deadline=clock_timestamp()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	check(4, "original", 0)
	if _, err := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT before_expiry"); err != nil {
		t.Fatal(err)
	}
	check(4, "original", 1)
	check(4, "original", 0)
	t.Log("C2 V131 intent stale epoch, ticket, expiry and single consume PASS")
}
