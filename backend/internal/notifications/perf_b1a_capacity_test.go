package notifications

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// B1A first slice: synthetic ledger only, never called by production writers.
// The transaction owns the actual resource row and then the capacity delta.
func TestPERFB1AExactCapacity(t *testing.T) {
	ctx, p := testDatabase(t)
	var pgVersion int
	if err := p.DB.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&pgVersion); err != nil {
		t.Fatalf("PERF-B1A cannot determine PostgreSQL version: %v", err)
	}
	t.Logf("PERF-B1A PostgreSQL server_version_num=%d", pgVersion)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_b1a_budget (
		bucket integer PRIMARY KEY, allocated integer NOT NULL, active integer NOT NULL DEFAULT 0,
		dead integer NOT NULL DEFAULT 0, CHECK(active>=0 AND dead>=0 AND active+dead<=allocated))`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE IF EXISTS public.perf_b1a_resource,public.perf_b1a_budget`)
	})
	mustExec(t, ctx, p, `CREATE TABLE public.perf_b1a_resource (
		id integer PRIMARY KEY, bucket integer NOT NULL REFERENCES public.perf_b1a_budget(bucket),
		terminal boolean NOT NULL DEFAULT false)`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_b1a_budget(bucket,allocated) VALUES(1,4),(2,4)`)

	wrongBucket := errors.New("synthetic resource belongs to another bucket")
	missingResource := errors.New("synthetic resource missing")
	type outcome struct {
		kind string
		err  error
	}
	admit := func(id, bucket int) outcome {
		kind := ""
		err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `INSERT INTO public.perf_b1a_resource(id,bucket) VALUES($1,$2) ON CONFLICT DO NOTHING`, id, bucket)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				var existing int
				var terminal bool
				if err := tx.QueryRow(ctx, `SELECT bucket,terminal FROM public.perf_b1a_resource WHERE id=$1`, id).Scan(&existing, &terminal); err != nil {
					return err
				}
				if existing != bucket {
					return wrongBucket
				}
				// The synthetic id identifies one immutable lifecycle, not a new
				// legal event after death. Do not reactivate a terminal duplicate.
				kind = "duplicate_active"
				if terminal {
					kind = "duplicate_terminal"
				}
				return nil
			}
			tag, err = tx.Exec(ctx, `/* b1a admit ledger */ UPDATE public.perf_b1a_budget SET active=active+1 WHERE bucket=$1 AND active+dead<allocated`, bucket)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrCapacity
			}
			kind = "new"
			return nil
		})
		return outcome{kind: kind, err: err}
	}
	terminate := func(id, expectedBucket int) outcome {
		kind := ""
		err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			var bucket int
			err := tx.QueryRow(ctx, `/* b1a terminate resource */ UPDATE public.perf_b1a_resource SET terminal=true
				WHERE id=$1 AND bucket=$2 AND NOT terminal RETURNING bucket`, id, expectedBucket).Scan(&bucket)
			if errors.Is(err, pgx.ErrNoRows) {
				var terminal bool
				err = tx.QueryRow(ctx, `SELECT bucket,terminal FROM public.perf_b1a_resource WHERE id=$1`, id).Scan(&bucket, &terminal)
				if errors.Is(err, pgx.ErrNoRows) {
					return missingResource
				}
				if err != nil {
					return err
				}
				if bucket != expectedBucket {
					return wrongBucket
				}
				if !terminal {
					return errors.New("synthetic terminal transition did not affect active resource")
				}
				kind = "terminal_replay"
				return nil
			}
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `/* b1a terminate ledger */ UPDATE public.perf_b1a_budget
				SET active=active-1,dead=dead+1 WHERE bucket=$1 AND active>0`, bucket)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return errors.New("synthetic terminal budget delta did not affect exactly one row")
			}
			kind = "terminated"
			return nil
		})
		return outcome{kind: kind, err: err}
	}
	expect := func(got outcome, kind string, wantErr error) {
		t.Helper()
		if got.kind != kind || !errors.Is(got.err, wantErr) {
			t.Fatalf("outcome=%+v want kind=%q err=%v", got, kind, wantErr)
		}
	}
	assertLedger := func(a1, d1, a2, d2 int) {
		t.Helper()
		for _, b := range []struct{ bucket, active, dead int }{{1, a1, d1}, {2, a2, d2}} {
			var allocated, active, dead, actualActive, actualDead int
			err := p.DB.QueryRow(ctx, `SELECT b.allocated,b.active,b.dead,
				(SELECT count(*) FROM public.perf_b1a_resource r WHERE r.bucket=b.bucket AND NOT r.terminal),
				(SELECT count(*) FROM public.perf_b1a_resource r WHERE r.bucket=b.bucket AND r.terminal)
				FROM public.perf_b1a_budget b WHERE b.bucket=$1`, b.bucket).Scan(&allocated, &active, &dead, &actualActive, &actualDead)
			if err != nil || allocated != 4 || active != b.active || dead != b.dead || actualActive != active || actualDead != dead {
				t.Fatalf("bucket=%d allocated=%d ledger=(%d,%d) actual=(%d,%d) want=(%d,%d) err=%v",
					b.bucket, allocated, active, dead, actualActive, actualDead, b.active, b.dead, err)
			}
		}
		assertCount(t, ctx, p, 2, `SELECT count(*) FROM public.perf_b1a_budget`)
		assertCount(t, ctx, p, a1+d1+a2+d2, `SELECT count(*) FROM public.perf_b1a_resource`)
	}
	assertResource := func(id, bucket int, terminal bool) {
		t.Helper()
		assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_b1a_resource WHERE id=$1 AND bucket=$2 AND terminal=$3`, id, bucket, terminal)
	}

	// Hold a non-key ledger lock (compatible with the resource FK check).
	// Pin the observer before launching workers so a saturated pool cannot
	// prevent observation. Prove actual PG lock contention, not scheduling.
	runContended := func(n int, ledgerMarker, resourceMarker string, operation func(int) outcome) []outcome {
		t.Helper()
		observer, err := p.DB.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer observer.Release()
		blocker, err := p.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback(ctx)
		var blockerPID, lockedBucket int
		if err := blocker.QueryRow(ctx, `SELECT pg_backend_pid(),bucket FROM public.perf_b1a_budget WHERE bucket=1 FOR NO KEY UPDATE`).Scan(&blockerPID, &lockedBucket); err != nil || lockedBucket != 1 {
			t.Fatalf("lock fixture: bucket=%d err=%v", lockedBucket, err)
		}
		var wg sync.WaitGroup
		ready := make(chan struct{}, n)
		start := make(chan struct{})
		results := make(chan outcome, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				ready <- struct{}{}
				<-start
				results <- operation(index)
			}(i)
		}
		for i := 0; i < n; i++ {
			<-ready
		}
		close(start)
		defer func() {
			_ = blocker.Rollback(ctx)
			wg.Wait()
		}()

		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			var ledgerWaiters, resourceWaiters int
			err := observer.QueryRow(ctx, `SELECT
				count(*) FILTER (WHERE strpos(query,$2)>0 AND $1=ANY(pg_blocking_pids(pid))),
				count(*) FILTER (WHERE $3<>'' AND strpos(query,$3)>0)
				FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND pid<>pg_backend_pid()`, blockerPID, ledgerMarker, resourceMarker).Scan(&ledgerWaiters, &resourceWaiters)
			if err != nil {
				t.Fatal(err)
			}
			if ledgerWaiters > 0 && (resourceMarker == "" || resourceWaiters > 0) {
				t.Logf("PERF-B1A observed PG lock contention ledger_waiters=%d resource_waiters=%d", ledgerWaiters, resourceWaiters)
				break
			}
			select {
			case <-deadline.C:
				t.Fatalf("missing actual PG lock contention ledger=%q resource=%q", ledgerMarker, resourceMarker)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-ticker.C:
			}
		}
		if err := blocker.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		close(results)
		out := make([]outcome, 0, n)
		for got := range results {
			out = append(out, got)
		}
		return out
	}

	assertLedger(0, 0, 0, 0)
	accepted, rejected := 0, 0
	for _, got := range runContended(12, "b1a admit ledger", "", func(i int) outcome {
		return admit(i+1, 1)
	}) {
		switch {
		case got.err == nil && got.kind == "new":
			accepted++
		case errors.Is(got.err, ErrCapacity) && got.kind == "":
			rejected++
		default:
			t.Fatalf("unexpected admission: %+v", got)
		}
	}
	if accepted != 4 || rejected != 8 {
		t.Fatalf("accepted=%d rejected=%d want=4/8", accepted, rejected)
	}
	assertLedger(4, 0, 0, 0)
	var id int
	if err := p.DB.QueryRow(ctx, `SELECT min(id) FROM public.perf_b1a_resource WHERE bucket=1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	expect(admit(id, 1), "duplicate_active", nil)
	expect(admit(id, 2), "", wrongBucket)
	assertResource(id, 1, false)
	assertLedger(4, 0, 0, 0)
	expect(admit(101, 1), "", ErrCapacity)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_b1a_resource WHERE id=101`)
	assertLedger(4, 0, 0, 0)
	expect(admit(100, 2), "new", nil)
	assertLedger(4, 0, 1, 0)
	expect(terminate(999, 1), "", missingResource)
	expect(terminate(id, 2), "", wrongBucket)
	expect(terminate(100, 1), "", wrongBucket)
	assertLedger(4, 0, 1, 0)

	converted, replayed := 0, 0
	for _, got := range runContended(2, "b1a terminate ledger", "b1a terminate resource", func(int) outcome {
		return terminate(id, 1)
	}) {
		if got.err != nil {
			t.Fatal(got.err)
		}
		switch got.kind {
		case "terminated":
			converted++
		case "terminal_replay":
			replayed++
		default:
			t.Fatalf("unexpected terminal outcome: %+v", got)
		}
	}
	if converted != 1 || replayed != 1 {
		t.Fatalf("converted=%d replayed=%d want=1/1", converted, replayed)
	}
	assertResource(id, 1, true)
	assertLedger(3, 1, 1, 0)
	expect(terminate(id, 1), "terminal_replay", nil)
	expect(terminate(id, 2), "", wrongBucket)
	expect(admit(id, 1), "duplicate_terminal", nil)
	expect(admit(id, 2), "", wrongBucket)
	expect(admit(102, 1), "", ErrCapacity)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_b1a_resource WHERE id=102`)
	assertLedger(3, 1, 1, 0)

	// Inject a real budget UPDATE constraint failure after the resource UPDATE.
	// The transaction must undo the resource conversion, not just the delta.
	mustExec(t, ctx, p, `ALTER TABLE public.perf_b1a_budget ADD CONSTRAINT b1a_test_reject_dead CHECK(bucket<>2 OR dead=0)`)
	failed := terminate(100, 2)
	var pgErr *pgconn.PgError
	if failed.kind != "" || !errors.As(failed.err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "b1a_test_reject_dead" {
		t.Fatalf("expected injected budget constraint failure, got %+v", failed)
	}
	assertResource(100, 2, false)
	assertLedger(3, 1, 1, 0)
	mustExec(t, ctx, p, `ALTER TABLE public.perf_b1a_budget DROP CONSTRAINT b1a_test_reject_dead`)
	expect(terminate(100, 2), "terminated", nil)
	expect(terminate(100, 2), "terminal_replay", nil)
	assertResource(100, 2, true)
	assertLedger(3, 1, 0, 1)
	t.Log("PERF-B1A synthetic hard envelope, identity, terminal replay and rollback PASS")
}

// R02 first slice: single-transaction arithmetic only. Normal operations
// cannot consume protected recovery reservations. Persistent per-operation
// proofs, multiple transactions, crash/replay and reclamation remain HOLD.
func TestPERFB1AProofReservationArithmetic(t *testing.T) {
	ctx, p := testDatabase(t)
	var pgVersion int
	if err := p.DB.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&pgVersion); err != nil {
		t.Fatalf("PERF-B1A cannot determine PostgreSQL version: %v", err)
	}
	t.Logf("PERF-B1A PostgreSQL server_version_num=%d", pgVersion)
	err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE b1a_proof_budget (
			used integer NOT NULL, normal_reserved integer NOT NULL, recovery_reserved integer NOT NULL, cap integer NOT NULL,
			CHECK(used>=0 AND normal_reserved>=0 AND recovery_reserved>=0 AND used+normal_reserved+recovery_reserved<=cap)) ON COMMIT DROP`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO b1a_proof_budget VALUES(0,0,1,3)`); err != nil {
			return err
		}
		assertBudget := func(wantUsed, wantNormal, wantRecovery int) {
			t.Helper()
			var used, normal, recovery, cap int
			err := tx.QueryRow(ctx, `SELECT used,normal_reserved,recovery_reserved,cap FROM b1a_proof_budget`).Scan(&used, &normal, &recovery, &cap)
			if err != nil || used != wantUsed || normal != wantNormal || recovery != wantRecovery || cap != 3 {
				t.Fatalf("proof used=%d normal=%d recovery=%d cap=%d want=%d/%d/%d/3 err=%v", used, normal, recovery, cap, wantUsed, wantNormal, wantRecovery, err)
			}
		}
		change := func(query string, wantRows int64, used, normal, recovery int) {
			t.Helper()
			tag, err := tx.Exec(ctx, query)
			if err != nil || tag.RowsAffected() != wantRows {
				t.Fatalf("proof transition affected=%d want=%d err=%v", tag.RowsAffected(), wantRows, err)
			}
			assertBudget(used, normal, recovery)
		}
		const reserveNormal = `UPDATE b1a_proof_budget SET normal_reserved=normal_reserved+1 WHERE used+normal_reserved+recovery_reserved<cap`
		const convertNormal = `UPDATE b1a_proof_budget SET normal_reserved=normal_reserved-1,used=used+1 WHERE normal_reserved>0`
		const convertRecovery = `UPDATE b1a_proof_budget SET recovery_reserved=recovery_reserved-1,used=used+1 WHERE recovery_reserved=1 AND normal_reserved=0`
		assertBudget(0, 0, 1)
		change(convertNormal, 0, 0, 0, 1)
		for i := 0; i < 2; i++ {
			change(reserveNormal, 1, i, 1, 1)
			change(convertNormal, 1, i+1, 0, 1)
		}
		change(reserveNormal, 0, 2, 0, 1)
		change(convertNormal, 0, 2, 0, 1)
		t.Log("PERF-B1A ordinary exhaustion leaves protected recovery reservation=1")
		// Separate, explicitly authorized recovery conversion. This is not
		// a normal claim and does not prove durable authorization/replay.
		change(convertRecovery, 1, 3, 0, 0)
		change(convertRecovery, 0, 3, 0, 0)
		change(reserveNormal, 0, 3, 0, 0)
		change(convertNormal, 0, 3, 0, 0)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Log("PERF-B1A R02 single-transaction arithmetic PASS; persistent proof/replay not tested")
}
