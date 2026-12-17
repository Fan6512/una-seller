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

func a26R1Fixture(t *testing.T) (context.Context, PostgresInbox, *pgxpool.Pool) {
	t.Helper()
	ctx, p := testDatabase(t)
	cfg := p.DB.Config()
	cfg.MaxConns = a2HotPool
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	p.DB.Close()
	p.DB = db
	t.Cleanup(func() {
		mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a25e_shard,public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
	})
	var version int
	var fsync, commit, pages string
	if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes')").Scan(&version, &fsync, &commit, &pages); err != nil {
		t.Fatal(err)
	}
	if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || db.Config().MaxConns != 4 || ackBudget != 400*time.Millisecond {
		t.Fatal("R1 frozen configuration mismatch")
	}
	a25ESetup(t, ctx, p, false)
	return ctx, p, db
}

func a26R1Seed(t *testing.T, ctx context.Context, db *pgxpool.Pool, total int) {
	t.Helper()
	for i := 0; i < total-4; i++ {
		if err := a25EAdmit(ctx, db, "webhook", a2Event{1, 1 + i%2, 1000 + i, 1}); err != nil {
			t.Fatal(err)
		}
	}
}

func a26R1Run(ctx context.Context, db *pgxpool.Pool, source string, events []a2Event) a26F4Record {
	origin := time.Now()
	request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
	defer stop()
	r := a26F4Record{a26Calibration: a26Calibration{e: events[0]}}
	a26R1Measure(request, db, source, &r, origin, events)
	r.r.elapsed = time.Duration(r.finished)
	return r
}

func a26R1Confirmed(t *testing.T, r a26F4Record) {
	t.Helper()
	if r.outcome != "COMMITTED" || r.r.kind != "ack" || !r.attempted || !r.restored || !r.clean || r.armed < 1 ||
		r.armed+r.reused != r.checked || r.finished > r.deadlineNS || r.remainingCommit < int64(130*time.Millisecond) {
		t.Fatalf("R1 expected confirmed outcome %+v", r)
	}
}

func a26R1Rejected(t *testing.T, r a26F4Record, kind string) {
	t.Helper()
	if r.outcome != "NOT_COMMITTED" || r.r.kind != kind || !r.rollbackConfirmed || r.attempted || !r.clean {
		t.Fatalf("R1 expected confirmed rollback kind=%s result=%+v", kind, r)
	}
}

func a26R1ReadPage(t *testing.T, ctx context.Context, db *pgxpool.Pool, events []a2Event, want string) {
	t.Helper()
	for _, e := range events {
		read, stop := context.WithTimeout(ctx, time.Second)
		got, err := a26BReadback(read, db, e)
		stop()
		if err != nil || got != want {
			t.Fatalf("R1 fenced readback event=%+v got=%s want=%s err=%v", e, got, want, err)
		}
	}
}

func a26R1NoAppWaiter(t *testing.T, ctx context.Context, db *pgxpool.Pool) {
	t.Helper()
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*)::int FROM pg_locks WHERE locktype='advisory' AND classid=292050::oid AND objid=1::oid AND objsubid=2 AND NOT granted").Scan(&n); err != nil || n != 0 {
		t.Fatalf("R1 unexpected app fence waiter count=%d err=%v", n, err)
	}
}

func a26R1Holder(t *testing.T, ctx context.Context, db *pgxpool.Pool, e a2Event) (pgx.Tx, func()) {
	t.Helper()
	c, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		c.Release()
		t.Fatal(err)
	}
	var once sync.Once
	close := func() {
		once.Do(func() {
			_ = a26ServerCleanup(tx)
			c.Release()
		})
	}
	if err := a25EPrepare(ctx, tx, "webhook", []a2Event{e}); err != nil {
		close()
		t.Fatal(err)
	}
	return tx, close
}

func TestPERFB1A292A26R1PG(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26R1") != "1" {
		t.Skip("explicit isolated A2.6-R1 required")
	}
	perfRequireIsolation(t)
	t.Run("late_grant", func(t *testing.T) {
		ctx, p, db := a26R1Fixture(t)
		g := &a26R1Gate{}
		policy, _ := a26F4Policy("reuse", "webhook")
		holder, err := g.join(ctx, 1, false)
		if err != nil {
			t.Fatal(err)
		}
		releaseHolder, err := g.wait(ctx, holder)
		if err != nil {
			t.Fatal(err)
		}
		defer releaseHolder()
		origin := time.Now()
		request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
		defer stop()
		waitCtx, cancel := a26R1WaitContext(request, *policy)
		defer cancel()
		w, err := g.join(waitCtx, 1, false)
		if err != nil {
			t.Fatal(err)
		}
		if db.Stat().AcquiredConns() != 0 {
			t.Fatal("R1 queued request acquired a work connection")
		}
		time.Sleep(115 * time.Millisecond)
		releaseHolder()
		release, err := g.wait(waitCtx, w)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		granted := time.Since(origin)
		if granted <= 105*time.Millisecond || granted >= 150*time.Millisecond {
			t.Fatalf("R1 late grant outside contract window %s", granted)
		}
		e := a2Event{1, 1, 12000, 1}
		r := a26F4Record{a26Calibration: a26Calibration{e: e, selected: true}}
		a26R1Measure(request, db, "webhook", &r, origin, []a2Event{e})
		a26R1Confirmed(t, r)
		if !r.r.injected {
			t.Fatal("R1 late grant omitted selected precommit hold")
		}
		release()
		a26R1GateState(t, g, 0, 0, false, false)
		a26R1ReadPage(t, ctx, db, []a2Event{e}, "present_at_fence")
		a25ECheck(t, ctx, p, 5, 5, 20000)
		// With insufficient time, the executor may not acquire a connection.
		short, done := context.WithTimeout(ctx, 100*time.Millisecond)
		defer done()
		other := a2Event{1, 1, 12001, 1}
		rejected := a26F4Record{a26Calibration: a26Calibration{e: other}}
		a26R1Measure(short, db, "webhook", &rejected, time.Now(), []a2Event{other})
		if rejected.r.kind != "budget" || rejected.pid != 0 || rejected.began || rejected.attempted || rejected.outcome != "NOT_COMMITTED" {
			t.Fatalf("R1 insufficient estimate acquired or executed %+v", rejected)
		}
		a26R1ReadPage(t, ctx, db, []a2Event{other}, "absent_at_fence")
		t.Logf("A26R1 pg_case=late_grant grant_ns=%d original=%s result=%s injected=true insufficient_no_acquire=PASS exact_ledger=PASS", granted.Nanoseconds(), r.outcome, r.r.kind)
	})
	t.Run("snapshot_high", func(t *testing.T) {
		ctx, p, db := a26R1Fixture(t)
		a26R1Seed(t, ctx, db, 32)
		hot := a2Event{1, 1, 13000, 1}
		cold := a2Event{1, 2, 13001, 1}
		page := a25EPage(2, 13002, 1)
		tx, close := a26R1Holder(t, ctx, db, hot)
		defer close()
		active, err := a26R1Probe(ctx, db, page)
		if !errors.Is(err, errA26R1SnapshotHigh) || active != 32 {
			t.Fatalf("R1 high snapshot active=%d err=%v", active, err)
		}
		if db.Stat().AcquiredConns() != 1 {
			t.Fatal("R1 high probe retained a work connection")
		}
		a26R1NoAppWaiter(t, ctx, db)
		c := a26R1Run(ctx, db, "webhook", []a2Event{cold})
		a26R1Confirmed(t, c)
		// Hot is still uncommitted; independent cold receipt is visible.
		observer, err := pgx.ConnectConfig(ctx, db.Config().ConnConfig.Copy())
		if err != nil {
			t.Fatal(err)
		}
		defer observer.Close(context.Background())
		a2Visible(t, ctx, observer, hot, false)
		a2Visible(t, ctx, observer, cold, true)
		a2Visible(t, ctx, observer, page[0], false)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		a26R1ReadPage(t, ctx, db, page, "absent_at_fence")
		a25ECheck(t, ctx, p, 34, 34, 20000)
		// A prior high observation never caches an admission decision.
		// A later scheduled attempt after terminal deltas must be eligible.
		close()
		for _, e := range []a2Event{hot, cold, {1, 1, 1000, 1}} {
			if err := a25ETerminal(ctx, db, e); err != nil {
				t.Fatal(err)
			}
		}
		a25ECheck(t, ctx, p, 34, 31, 20000)
		if active, err := a26R1Probe(ctx, db, page); err != nil || active != 31 {
			t.Fatalf("R1 later snapshot active=%d err=%v", active, err)
		}
		a26R1Confirmed(t, a26R1Run(ctx, db, "replay", page))
		a26R1ReadPage(t, ctx, db, page, "present_at_fence")
		a25ECheck(t, ctx, p, 35, 32, 20000)
		t.Log("A26R1 pg_case=snapshot_high active=32 early_reject=PASS no_exclusive_waiter=PASS cold_before_hot_commit=PASS fresh_after_terminal=PASS exact_ledger=PASS")
	})
	t.Run("stale_low", func(t *testing.T) {
		ctx, p, db := a26R1Fixture(t)
		a26R1Seed(t, ctx, db, 22)
		page := a25EPage(2, 14010, 10)
		active, err := a26R1Probe(ctx, db, page)
		if err != nil || active != 22 {
			t.Fatalf("R1 low snapshot active=%d err=%v", active, err)
		}
		e := a2Event{1, 1, 14000, 1}
		a26R1Confirmed(t, a26R1Run(ctx, db, "webhook", []a2Event{e}))
		r := a26R1Run(ctx, db, "replay", page)
		a26R1Rejected(t, r, "waterline")
		a26R1ReadPage(t, ctx, db, page, "absent_at_fence")
		a25ECheck(t, ctx, p, 23, 23, 20000)
		t.Log("A26R1 pg_case=stale_low initial=22 final=23 original_length=10 authoritative_reject=PASS rollback=PASS exact_ledger=PASS")
	})
	t.Run("busy_try", func(t *testing.T) {
		ctx, p, db := a26R1Fixture(t)
		a26R1Seed(t, ctx, db, 22)
		hot := a2Event{1, 1, 15000, 1}
		page := a25EPage(2, 15010, 9)
		tx, close := a26R1Holder(t, ctx, db, hot)
		defer close()
		if active, err := a26R1Probe(ctx, db, page); err != nil || active != 22 {
			t.Fatalf("R1 eligible probe active=%d err=%v", active, err)
		}
		r := a26R1Run(ctx, db, "replay", page)
		a26R1Rejected(t, r, "defer")
		a26R1NoAppWaiter(t, ctx, db)
		a26R1ReadPage(t, ctx, db, page, "absent_at_fence")
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		a25ECheck(t, ctx, p, 23, 23, 20000)
		// A separate later scheduled attempt is allowed. This is not an
		// automatic retry in the rejected transaction or request.
		a26R1Confirmed(t, a26R1Run(ctx, db, "replay", page))
		a26R1ReadPage(t, ctx, db, page, "present_at_fence")
		a25ECheck(t, ctx, p, 32, 32, 20000)
		t.Log("A26R1 pg_case=busy_try original=NOT_COMMITTED result=defer no_exclusive_waiter=PASS rollback=PASS later_attempt=PASS exact_ledger=PASS")
	})
	t.Run("eligible_gate", func(t *testing.T) {
		ctx, p, db := a26R1Fixture(t)
		a26R1Seed(t, ctx, db, 22)
		g := &a26R1Gate{}
		w, err := g.join(ctx, 1, false)
		if err != nil {
			t.Fatal(err)
		}
		releaseHot, err := g.wait(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		defer releaseHot()
		hot := a2Event{1, 1, 16000, 1}
		page := a25EPage(2, 16010, 9)
		tx, close := a26R1Holder(t, ctx, db, hot)
		defer close()
		origin := time.Now()
		request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
		defer stop()
		if active, err := a26R1Probe(request, db, page); err != nil || active != 22 {
			t.Fatalf("R1 eligible probe active=%d err=%v", active, err)
		}
		policy, _ := a26F4Policy("reuse", "replay")
		waitCtx, cancel := a26R1WaitContext(request, *policy)
		defer cancel()
		bg, err := g.join(waitCtx, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		a26R1GateState(t, g, 1, 1, true, false)
		if db.Stat().AcquiredConns() != 1 {
			t.Fatal("R1 waiting background occupied a work connection")
		}
		a26R1NoAppWaiter(t, ctx, db)
		time.Sleep(a2Hold)
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		close()
		releaseHot()
		releaseBG, err := g.wait(waitCtx, bg)
		if err != nil {
			t.Fatal(err)
		}
		defer releaseBG()
		if db.Stat().AcquiredConns() != 0 {
			t.Fatal("R1 background started before grant")
		}
		r := a26F4Record{a26Calibration: a26Calibration{e: page[0]}}
		a26R1Measure(request, db, "replay", &r, origin, page)
		a26R1Confirmed(t, r)
		releaseBG()
		a26R1GateState(t, g, 0, 0, false, false)
		a26R1ReadPage(t, ctx, db, page, "present_at_fence")
		a25ECheck(t, ctx, p, 32, 32, 20000)
		for _, e := range append([]a2Event{hot}, page...) {
			if err := a25ETerminal(ctx, db, e); err != nil {
				t.Fatal(err)
			}
		}
		a25ECheck(t, ctx, p, 32, 22, 20000)
		t.Logf("A26R1 pg_case=eligible_gate pool_free_while_waiting=PASS page=9 original=%s result=%s final_active=22 elapsed_ns=%d exact_ledger=PASS", r.outcome, r.r.kind, r.finished)
	})
	t.Run("competing_pages", func(t *testing.T) {
		ctx, p, db := a26R1Fixture(t)
		a26R1Seed(t, ctx, db, 22)
		first := a25EPage(1, 17000, 10)
		second := a25EPage(2, 17010, 10)
		if active, err := a26R1Probe(ctx, db, first); err != nil || active != 22 {
			t.Fatalf("R1 first probe active=%d err=%v", active, err)
		}
		tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err != nil {
			t.Fatal(err)
		}
		defer a26ServerCleanup(tx)
		if err := a26R1PrepareReplay(ctx, tx, first); err != nil {
			t.Fatal(err)
		}
		if active, err := a26R1Probe(ctx, db, second); err != nil || active != 22 {
			t.Fatalf("R1 second committed snapshot active=%d err=%v", active, err)
		}
		r := a26R1Run(ctx, db, "replay", second)
		a26R1Rejected(t, r, "defer")
		a26R1NoAppWaiter(t, ctx, db)
		a26R1ReadPage(t, ctx, db, second, "absent_at_fence")
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		a26R1ReadPage(t, ctx, db, first, "present_at_fence")
		a25ECheck(t, ctx, p, 32, 32, 20000)
		if active, err := a26R1Probe(ctx, db, second); !errors.Is(err, errA26R1SnapshotHigh) || active != 32 {
			t.Fatalf("R1 second after commit active=%d err=%v", active, err)
		}
		t.Log("A26R1 pg_case=competing_pages one_committed=PASS other_deferred=PASS no_exclusive_waiter=PASS active=32 exact_ledger=PASS")
	})
}
