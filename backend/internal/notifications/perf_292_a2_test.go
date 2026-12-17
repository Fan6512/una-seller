package notifications

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A2 is a synthetic rank-5 topology fixture, not a second production ledger.
// The application counter remains exact on every actual active delta.
type a2Event struct{ app, bucket, resource, event int }

const a2Hold = 80 * time.Millisecond

func a2One(ctx context.Context, tx pgx.Tx, q string, args ...any) error {
	tag, err := tx.Exec(ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrCapacity
	}
	return nil
}

func a2Prepare(ctx context.Context, tx pgx.Tx, global bool, e a2Event) error {
	if global {
		if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+e.app, e.resource); err != nil {
		return err
	}
	var bucket int
	var terminal bool
	err := tx.QueryRow(ctx, `SELECT bucket,terminal FROM public.perf_a2_job WHERE app=$1 AND resource=$2 FOR UPDATE`, e.app, e.resource).Scan(&bucket, &terminal)
	isNew := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !isNew {
		return err
	}
	if !isNew && bucket != e.bucket {
		return errors.New("A2 immutable bucket mismatch")
	}
	var duplicate bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.perf_a2_receipt WHERE app=$1 AND resource=$2 AND event=$3)`, e.app, e.resource, e.event).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate {
		if isNew {
			return errors.New("A2 orphan receipt")
		}
		return nil
	}
	if terminal {
		return errors.New("A2 terminal new lifecycle outside fixture")
	}
	if isNew {
		if err := a2One(ctx, tx, `INSERT INTO public.perf_a2_job(app,resource,bucket,generation) VALUES($1,$2,$3,1)`, e.app, e.resource, e.bucket); err != nil {
			return err
		}
	} else if err := a2One(ctx, tx, `UPDATE public.perf_a2_job SET generation=generation+1 WHERE app=$1 AND resource=$2`, e.app, e.resource); err != nil {
		return err
	}
	if err := a2One(ctx, tx, `INSERT INTO public.perf_a2_receipt VALUES($1,$2,$3,$4)`, e.app, e.resource, e.event, e.bucket); err != nil {
		return err
	}
	// All resource/receipt work precedes rank-5 updates. Existing-resource
	// merges have no active delta; new jobs must update the app guard.
	delta := 0
	if isNew {
		delta = 1
		if err := a2One(ctx, tx, "UPDATE public.perf_a2_app SET active=active+1 WHERE app=$1", e.app); err != nil {
			return err
		}
	}
	return a2One(ctx, tx, `UPDATE public.perf_a2_budget SET receipts=receipts+1,active=active+$2,proof_reserved=proof_reserved+$2
		WHERE bucket=$1 AND receipts<allocated AND active+dead+$2<=allocated AND proof_reserved+proof_used+$2<=allocated`, e.bucket, delta)
}

func a2Admit(ctx context.Context, db *pgxpool.Pool, e a2Event) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return a2Prepare(ctx, tx, false, e) })
}

// One synthetic terminal proof uses the existing reserve; this is not the
// full R02 multi-operation proof/recovery state machine.
func a2Terminal(ctx context.Context, db *pgxpool.Pool, e a2Event) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+e.app, e.resource); err != nil {
			return err
		}
		if err := a2One(ctx, tx, "UPDATE public.perf_a2_job SET terminal=true WHERE app=$1 AND resource=$2 AND bucket=$3 AND NOT terminal", e.app, e.resource, e.bucket); err != nil {
			return err
		}
		if err := a2One(ctx, tx, "INSERT INTO public.perf_a2_proof VALUES($1,$2,$3)", e.app, e.resource, e.bucket); err != nil {
			return err
		}
		if err := a2One(ctx, tx, "UPDATE public.perf_a2_app SET active=active-1 WHERE app=$1 AND active>0", e.app); err != nil {
			return err
		}
		return a2One(ctx, tx, `UPDATE public.perf_a2_budget SET active=active-1,dead=dead+1,proof_reserved=proof_reserved-1,proof_used=proof_used+1
			WHERE bucket=$1 AND active>0 AND proof_reserved>0`, e.bucket)
	})
}

func a2Setup(t *testing.T, ctx context.Context, p PostgresInbox) {
	t.Helper()
	for _, q := range []string{
		`CREATE TABLE public.perf_a2_app(app integer PRIMARY KEY,active integer NOT NULL CHECK(active>=0))`,
		`CREATE TABLE public.perf_a2_budget(bucket integer PRIMARY KEY,allocated integer NOT NULL CHECK(allocated=8),
			receipts integer NOT NULL DEFAULT 0,active integer NOT NULL DEFAULT 0,dead integer NOT NULL DEFAULT 0,
			proof_reserved integer NOT NULL DEFAULT 0,proof_used integer NOT NULL DEFAULT 0,
			CHECK(receipts BETWEEN 0 AND allocated),CHECK(active>=0 AND dead>=0 AND active+dead<=allocated),
			CHECK(proof_reserved>=0 AND proof_used>=0 AND proof_reserved+proof_used<=allocated))`,
		`CREATE TABLE public.perf_a2_job(app integer NOT NULL,resource integer NOT NULL,bucket integer NOT NULL,
			generation integer NOT NULL CHECK(generation>0),terminal boolean NOT NULL DEFAULT false,PRIMARY KEY(app,resource))`,
		`CREATE TABLE public.perf_a2_receipt(app integer NOT NULL,resource integer NOT NULL,event integer NOT NULL,bucket integer NOT NULL,PRIMARY KEY(app,resource,event))`,
		`CREATE TABLE public.perf_a2_proof(app integer NOT NULL,resource integer NOT NULL,bucket integer NOT NULL,PRIMARY KEY(app,resource))`,
		`INSERT INTO public.perf_a2_app VALUES(1,0),(2,0)`,
		`INSERT INTO public.perf_a2_budget(bucket,allocated) VALUES(1,8),(2,8)`,
	} {
		mustExec(t, ctx, p, q)
	}
	for _, e := range []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}} {
		if err := a2Admit(ctx, p.DB, e); err != nil {
			t.Fatal(err)
		}
	}
}

func a2Check(t *testing.T, ctx context.Context, p PostgresInbox, receipts int) {
	t.Helper()
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM public.perf_a2_budget")
	assertCount(t, ctx, p, 16, "SELECT sum(allocated)::int FROM public.perf_a2_budget")
	assertCount(t, ctx, p, receipts, "SELECT count(*) FROM public.perf_a2_receipt")
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_budget b WHERE
		b.receipts<>(SELECT count(*) FROM public.perf_a2_receipt r WHERE r.bucket=b.bucket) OR
		b.active<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND NOT j.terminal) OR
		b.dead<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND j.terminal) OR
		b.proof_reserved<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND NOT j.terminal) OR
		b.proof_used<>(SELECT count(*) FROM public.perf_a2_proof o WHERE o.bucket=b.bucket) OR b.proof_used<>b.dead`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_app a WHERE a.active<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.app=a.app AND NOT j.terminal)`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_receipt r LEFT JOIN public.perf_a2_job j USING(app,resource) WHERE j.resource IS NULL OR j.bucket<>r.bucket`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_proof o LEFT JOIN public.perf_a2_job j USING(app,resource) WHERE j.resource IS NULL OR NOT j.terminal OR j.bucket<>o.bucket`)
}

type a2Result struct {
	err     error
	elapsed time.Duration
}

// nil is returned only after COMMIT succeeds. No HTTP receiver is wired.
func a2Start(ctx context.Context, db *pgxpool.Pool, global bool, e a2Event, wg *sync.WaitGroup) (<-chan int32, <-chan a2Result) {
	pids := make(chan int32, 1)
	done := make(chan a2Result, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		started := time.Now()
		ctx, cancel := context.WithTimeout(ctx, ackBudget)
		defer cancel()
		conn, err := db.Acquire(ctx)
		if err != nil {
			pids <- 0
			done <- a2Result{err, time.Since(started)}
			return
		}
		defer conn.Release()
		pids <- int32(conn.Conn().PgConn().PID())
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return a2Prepare(ctx, tx, global, e) })
		done <- a2Result{err, time.Since(started)}
	}()
	return pids, done
}

func a2PID(t *testing.T, ctx context.Context, pids <-chan int32) int32 {
	t.Helper()
	select {
	case pid := <-pids:
		if pid <= 0 {
			t.Fatal("A2 workload connection not acquired")
		}
		return pid
	case <-ctx.Done():
		t.Fatal("A2 missing workload PID")
		return 0
	}
}

func a2ResultOK(t *testing.T, ctx context.Context, done <-chan a2Result) a2Result {
	t.Helper()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("A2 transaction did not confirm COMMIT: %v", r.err)
		}
		return r
	case <-ctx.Done():
		t.Fatal("A2 transaction result not received")
		return a2Result{}
	}
}

func a2WaitChain(t *testing.T, ctx context.Context, observer *pgx.Conn, waiter, holder int32) {
	t.Helper()
	for {
		var blocked bool
		err := observer.QueryRow(ctx, `WITH RECURSIVE chain(pid) AS (
			SELECT unnest(pg_blocking_pids($1::int)) UNION SELECT unnest(pg_blocking_pids(pid)) FROM chain)
			SELECT EXISTS(SELECT 1 FROM chain WHERE pid=$2::int)`, waiter, holder).Scan(&blocked)
		if err != nil {
			t.Fatalf("A2 blocker evidence missing: %v", err)
		}
		if blocked {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("A2 expected real PG blocking chain was not observed")
		case <-time.After(time.Millisecond):
		}
	}
}

func a2Visible(t *testing.T, ctx context.Context, observer *pgx.Conn, e a2Event, expected bool) {
	t.Helper()
	var visible bool
	err := observer.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.perf_a2_receipt WHERE app=$1 AND resource=$2 AND event=$3)`, e.app, e.resource, e.event).Scan(&visible)
	if err != nil || visible != expected {
		t.Fatalf("A2 visibility event=%+v got=%t want=%t err=%v", e, visible, expected, err)
	}
}

func TestPERFB1A292A2SlowCommitIsolation(t *testing.T) {
	if os.Getenv("WH_PERF_292_A2") != "1" {
		t.Skip("explicit isolated #292-A2 experiment required")
	}
	perfRequireIsolation(t)
	for _, tc := range []struct {
		name                     string
		global, newJob, otherApp bool
		coldBlocked              bool
	}{
		{"global_merge_control", true, false, false, true},
		{"bucket_merge_isolation", false, false, false, false},
		{"bucket_new_same_app_control", false, true, false, true},
		{"bucket_new_cross_app_isolation", false, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			cfg := p.DB.Config()
			cfg.MaxConns = 4
			db, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			p.DB.Close()
			p.DB = db
			var version int
			var fsync, syncCommit, fullPage string
			if err := db.QueryRow(ctx, `SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes')`).Scan(&version, &fsync, &syncCommit, &fullPage); err != nil {
				t.Fatal(err)
			}
			if version/10000 != 17 || fsync != "on" || syncCommit != "on" || fullPage != "on" || ackBudget != 400*time.Millisecond || queueCapacity != 20000 || db.Config().MaxConns != 4 {
				t.Fatal("A2 frozen configuration mismatch")
			}
			t.Logf("A2 config case=%s pg=%d fsync=%s synchronous_commit=%s full_page_writes=%s pool=4 budget=%s hold=%s fixture_capacity=16 original_capacity=%d", tc.name, version, fsync, syncCommit, fullPage, ackBudget, a2Hold, queueCapacity)
			t.Cleanup(func() {
				mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
			})
			a2Setup(t, ctx, p)
			a2Check(t, ctx, p, 4)
			observer, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			leader := a2Event{1, 1, 1, 2}
			w1, w2 := a2Event{1, 1, 2, 2}, a2Event{1, 1, 3, 2}
			cold := a2Event{1, 2, 4, 2}
			if tc.newJob {
				leader.resource, w1.resource, w2.resource, cold.resource = 11, 12, 13, 14
			}
			if tc.otherApp {
				cold.app = 2
			}
			holdCtx, cancel := context.WithTimeout(ctx, ackBudget)
			defer cancel()
			conn, err := db.Acquire(holdCtx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Release()
			tx, err := conn.Begin(holdCtx)
			if err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			defer func() {
				_ = tx.Rollback(context.Background())
				wg.Wait()
			}()
			if err := a2Prepare(holdCtx, tx, tc.global, leader); err != nil {
				t.Fatal(err)
			}
			prepared := time.Now()
			holder := int32(conn.Conn().PgConn().PID())
			a2Visible(t, holdCtx, observer, leader, false)
			pid1, done1 := a2Start(ctx, db, tc.global, w1, &wg)
			pid2, done2 := a2Start(ctx, db, tc.global, w2, &wg)
			id1, id2 := a2PID(t, holdCtx, pid1), a2PID(t, holdCtx, pid2)
			a2WaitChain(t, holdCtx, observer, id1, holder)
			a2WaitChain(t, holdCtx, observer, id2, holder)
			pid3, done3 := a2Start(ctx, db, tc.global, cold, &wg)
			id3 := a2PID(t, holdCtx, pid3)
			var coldResult a2Result
			if tc.coldBlocked {
				a2WaitChain(t, holdCtx, observer, id3, holder)
				if db.Stat().AcquiredConns() != 4 {
					t.Fatal("A2 expected all four workload connections occupied")
				}
				a2Visible(t, holdCtx, observer, cold, false)
				select {
				case r := <-done3:
					t.Fatalf("A2 blocked cold transaction returned before leader release: %v", r.err)
				default:
				}
			} else {
				coldResult = a2ResultOK(t, holdCtx, done3)
				a2Visible(t, holdCtx, observer, cold, true)
				a2Visible(t, holdCtx, observer, leader, false)
			}
			// Artificial pre-COMMIT hold, not a real WalSync fault.
			if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
				time.Sleep(wait)
			}
			held := time.Since(prepared)
			if err := tx.Commit(holdCtx); err != nil {
				t.Fatal(err)
			}
			if tc.coldBlocked {
				coldResult = a2ResultOK(t, ctx, done3)
			}
			r1, r2 := a2ResultOK(t, ctx, done1), a2ResultOK(t, ctx, done2)
			wg.Wait()
			a2Visible(t, ctx, observer, leader, true)
			a2Visible(t, ctx, observer, cold, true)
			a2Check(t, ctx, p, 8)
			t.Logf("A2 topology case=%s holder=%d hot_waiters=%d,%d cold=%d cold_blocked=%t cold_committed_before_release=%t hold=%s cold_elapsed=%s hot_elapsed=%s,%s confirmed=4 unknown=0", tc.name, holder, id1, id2, id3, tc.coldBlocked, !tc.coldBlocked, held, coldResult.elapsed, r1.elapsed, r2.elapsed)
			for _, event := range []int{3, 4} {
				if err := a2Admit(ctx, db, a2Event{1, 1, 1, event}); err != nil {
					t.Fatal(err)
				}
			}
			a2Check(t, ctx, p, 10)
			if err := a2Admit(ctx, db, a2Event{1, 1, 1, 4}); err != nil {
				t.Fatalf("A2 duplicate at capacity: %v", err)
			}
			full := a2Event{1, 1, 99, 1}
			if err := a2Admit(ctx, db, full); !errors.Is(err, ErrCapacity) {
				t.Fatalf("A2 full bucket expected capacity rejection: %v", err)
			}
			a2Visible(t, ctx, observer, full, false)
			assertCount(t, ctx, p, 0, "SELECT count(*) FROM public.perf_a2_job WHERE app=1 AND resource=99")
			a2Check(t, ctx, p, 10)
			if err := a2Terminal(ctx, db, a2Event{1, 1, 1, 1}); err != nil {
				t.Fatal(err)
			}
			a2Check(t, ctx, p, 10)
			t.Logf("A2 safety case=%s exact_ledger=PASS app_counter=PASS receipt_job_atomic=PASS duplicate_at_full=PASS full_rollback=PASS terminal_reserved=PASS", tc.name)
		})
	}
}
