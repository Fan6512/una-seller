package notifications

import (
	"context"
	"fmt"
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

// Candidate RLS negative control. The view has a fixed predicate, exposes
// only a boolean and uses its owner's visibility for global cardinality.
func perfC2GlobalCandidates(t *testing.T) {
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
	a := fmt.Sprintf("perf_c2_a_%d", pid)
	b := fmt.Sprintf("perf_c2_b_%d", pid)
	for _, name := range []string{a, b} {
		role := pgx.Identifier{name}.Sanitize()
		exec("CREATE ROLE " + role + " NOLOGIN NOSUPERUSER NOBYPASSRLS")
		exec("GRANT USAGE ON SCHEMA public TO " + role)
	}
	exec(`CREATE TABLE public.perf_c2_candidates (
		alias text, store_id int, tenant name, ready boolean)`)
	if _, err := tx.Exec(ctx, `INSERT INTO public.perf_c2_candidates VALUES
		('shared',1,$1::name,true),('shared',2,$2::name,false),
		('unique',1,$1::name,true),('unique',1,$1::name,true)`, a, b); err != nil {
		t.Fatal(err)
	}
	exec("ALTER TABLE public.perf_c2_candidates ENABLE ROW LEVEL SECURITY")
	exec(`CREATE POLICY local_only ON public.perf_c2_candidates
		FOR SELECT USING (tenant=current_user)`)
	exec(`CREATE VIEW public.perf_c2_resolution WITH (security_barrier=true) AS
		SELECT count(DISTINCT store_id) FILTER (WHERE alias='shared')=1 AND
			bool_or(tenant=current_user AND ready) FILTER (WHERE alias='shared') AS shared_ok,
			count(DISTINCT store_id) FILTER (WHERE alias='unique')=1 AND
			bool_or(tenant=current_user AND ready) FILTER (WHERE alias='unique') AS unique_ok
		FROM public.perf_c2_candidates`)
	for _, name := range []string{a, b} {
		role := pgx.Identifier{name}.Sanitize()
		exec("GRANT SELECT ON public.perf_c2_candidates, public.perf_c2_resolution TO " + role)
		exec("SET LOCAL ROLE " + role)
		var visible int
		var shared, unique bool
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM public.perf_c2_candidates
			WHERE alias='shared'`).Scan(&visible); err != nil || visible != 1 {
			t.Fatalf("tenant candidate count=%d err=%v", visible, err)
		}
		if err := tx.QueryRow(ctx, "SELECT shared_ok, unique_ok FROM public.perf_c2_resolution").Scan(&shared, &unique); err != nil || shared || unique != (name == a) {
			t.Fatalf("shared=%t unique=%t role=%s err=%v", shared, unique, name, err)
		}
		exec("RESET ROLE")
	}
	t.Log("C2 V131 S01 global ambiguity and tenant visibility PASS")
}

// Reuse the parent fixture's actual store and revision trigger. No GET,
// real checkpoint update or persistent change. A page with zero novel
// events still needs its own source authorization.
func perfC2PageRevision(t *testing.T, ctx context.Context, p PostgresInbox) {
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var initial int64
	if err := tx.QueryRow(ctx, "SELECT revision FROM public.perf_c2_db_revision WHERE store_id=$1", testStoreA).Scan(&initial); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"disconnected", "connected"} {
		if _, err := tx.Exec(ctx, "UPDATE app.meli_store_connections SET status=$2 WHERE id=$1", testStoreA, status); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(ctx, "CREATE TEMP TABLE perf_c2_page (rev bigint, next_offset int) ON COMMIT DROP"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO perf_c2_page VALUES (7,20)"); err != nil {
		t.Fatal(err)
	}
	check := func(label string, generation, expected int64) {
		t.Helper()
		tag, err := tx.Exec(ctx, `UPDATE perf_c2_page SET rev=rev+1 WHERE rev=7 AND next_offset=20
			AND EXISTS (SELECT 1 FROM app.meli_store_connections c JOIN public.perf_c2_db_revision r
			ON c.id=r.store_id WHERE c.id=$1 AND c.status='connected' AND r.revision=$2)`, testStoreA, generation)
		if err != nil || tag.RowsAffected() != expected {
			t.Fatalf("%s rows=%d err=%v", label, tag.RowsAffected(), err)
		}
	}
	check("stale source, no novel events", initial, 0)
	check("current source", initial+2, 1)
	check("old checkpoint", initial+2, 0)
	t.Log("C2 V131 S02 same store reconnect checkpoint CAS PASS")
}

// Inject T1 rollback and T2 success. Event presence alone would falsely
// confirm T1. No transport fault is claimed by this transaction fixture.
func perfC2AttemptEvidence(t *testing.T) {
	ctx, p := testDatabase(t)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, q := range []string{
		"CREATE TEMP TABLE perf_c2_proof (event_id int PRIMARY KEY, attempt int UNIQUE) ON COMMIT DROP",
		"SAVEPOINT original",
		"INSERT INTO perf_c2_proof VALUES (10,1)",
		"ROLLBACK TO SAVEPOINT original",
		"INSERT INTO perf_c2_proof VALUES (10,2)",
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for _, attempt := range []int{1, 2} {
		var present, confirmed bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM perf_c2_proof WHERE event_id=10),
			EXISTS (SELECT 1 FROM perf_c2_proof WHERE event_id=10 AND attempt=$1)`, attempt).Scan(&present, &confirmed); err != nil || !present || confirmed != (attempt == 2) {
			t.Fatalf("attempt=%d present=%t confirmed=%t err=%v", attempt, present, confirmed, err)
		}
	}
	t.Log("C2 V131 S03 event present but original attempt unconfirmed PASS")
}

// Read the migrated test catalog, including composite FKs. The cascade
// assertions describe the legacy baseline; no deletes are executed here.
func perfC2Catalog(t *testing.T, ctx context.Context, p PostgresInbox) {
	rows, err := p.DB.Query(ctx, `SELECT c.relname::text, f.conname::text, f.confdeltype::text,
		pg_get_constraintdef(f.oid), f.convalidated
		FROM pg_catalog.pg_constraint f JOIN pg_catalog.pg_class c ON c.oid=f.conrelid
		JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
		WHERE f.contype='f' AND f.confrelid='app.meli_store_connections'::regclass AND n.nspname='app'
		ORDER BY c.relname,f.conname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := make(map[string]bool)
	count := 0
	for rows.Next() {
		var table, name, action, definition string
		var valid bool
		if err := rows.Scan(&table, &name, &action, &definition, &valid); err != nil {
			t.Fatal(err)
		}
		count++
		t.Logf("C2 V131 FK %s %s valid=%t %s", table, name, valid, definition)
		if action == "c" && valid {
			seen[table] = true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"meli_notification_inbox", "meli_notification_jobs", "meli_notification_cooldowns"} {
		if !seen[table] {
			t.Fatalf("legacy FK baseline changed for %s; review deletion fence", table)
		}
	}
	t.Logf("C2 V131 migrated app store FK inventory count=%d", count)
}
