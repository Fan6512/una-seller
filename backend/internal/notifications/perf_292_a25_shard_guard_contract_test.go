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

func a25EPage(bucket, first, n int) []a2Event {
	page := make([]a2Event, n)
	for i := range page {
		page[i] = a2Event{1, bucket, first + n - 1 - i, 1}
	}
	return page
}

func a25EStart(parent context.Context, db *pgxpool.Pool, source string, page []a2Event, wg *sync.WaitGroup) (<-chan int32, <-chan a2Result) {
	pids := make(chan int32, 1)
	done := make(chan a2Result, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		ctx, cancel := context.WithTimeout(parent, ackBudget)
		defer cancel()
		conn, err := db.Acquire(ctx)
		if err != nil {
			pids <- 0
			done <- a2Result{err, time.Since(start)}
			return
		}
		defer conn.Release()
		pids <- int32(conn.Conn().PgConn().PID())
		tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err == nil {
			err = a25EPrepare(ctx, tx, source, page)
			if err == nil {
				err = tx.Commit(ctx)
			} else {
				_ = a25DRollback(tx)
			}
		}
		done <- a2Result{err, time.Since(start)}
	}()
	return pids, done
}

func TestPERFB1A292A25EShardGuard(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25E") != "1" {
		t.Skip("explicit isolated #292-A2.5-E1 required")
	}
	perfRequireIsolation(t)
	for _, name := range []string{"cross_bucket", "competing_pages", "shared_to_exclusive", "exclusive_to_shared", "waterline_sources", "terminal_delta", "capacity_rollback", "cancel_waiter", "snapshot", "reverse_overlap"} {
		t.Run(name, func(t *testing.T) {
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
			if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || db.Config().MaxConns != 4 || ackBudget != 400*time.Millisecond || queueCapacity != 20000 {
				t.Fatal("A2.5-E frozen configuration mismatch")
			}
			small := name == "capacity_rollback"
			capacity := 20000
			if small {
				capacity = 16
			}
			a25ESetup(t, ctx, p, small)
			a25ECheck(t, ctx, p, 4, 4, capacity)
			observer, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			if _, err := observer.Exec(ctx, "SET default_transaction_read_only=on"); err != nil {
				t.Fatal(err)
			}
			want := func(err, expected error) {
				t.Helper()
				if !errors.Is(err, expected) {
					t.Fatalf("A2.5-E result=%v want=%v", err, expected)
				}
			}
			admit := func(source string, events ...a2Event) {
				t.Helper()
				want(a25EAdmit(ctx, db, source, events...), nil)
			}
			seed := func(n int) {
				t.Helper()
				for i := 0; i < n; i++ {
					admit("webhook", a2Event{1, 1 + i%2, 1000 + i, 1})
				}
			}
			absent := func(events ...a2Event) {
				t.Helper()
				for _, e := range events {
					a2Visible(t, ctx, observer, e, false)
				}
			}
			present := func(events ...a2Event) {
				t.Helper()
				for _, e := range events {
					a2Visible(t, ctx, observer, e, true)
				}
			}
			switch name {
			case "waterline_sources":
				seed(28)
				a25ECheck(t, ctx, p, 32, 32, capacity)
				realtime := a2Event{1, 1, 101, 1}
				admit("webhook", realtime)
				a25ECheck(t, ctx, p, 33, 33, capacity)
				// A duplicate page is still conservatively counted for
				// replay. Existing compensation and covered discovery
				// do not create active work in this synthetic fixture.
				want(a25EAdmit(ctx, db, "replay", realtime), errA25EWaterline)
				admit("compensation", a2Event{1, 1, 101, 2})
				admit("discovery", realtime)
				absent(a2Event{1, 1, 101, 2})
				c, d := a2Event{1, 2, 102, 1}, a2Event{1, 2, 103, 1}
				want(a25EAdmit(ctx, db, "compensation", c), errA25EWaterline)
				want(a25EAdmit(ctx, db, "discovery", d), errA25EWaterline)
				absent(c, d)
				a25ECheck(t, ctx, p, 33, 33, capacity)
				want(a25ETerminal(ctx, db, a2Event{1, 1, 1, 1}), nil)
				want(a25ETerminal(ctx, db, a2Event{1, 1, 2, 1}), nil)
				admit("replay", c)
				a25ECheck(t, ctx, p, 34, 32, capacity)
				t.Log("A25E waterline realtime_above32=PASS replay_duplicate_length=PASS covered_suppression=PASS new_background_reject=PASS terminal_readmit=PASS")
			case "terminal_delta":
				e := a2Event{1, 1, 1, 2}
				admit("webhook", e)
				admit("webhook", e)
				a25ECheck(t, ctx, p, 5, 4, capacity)
				want(a25ETerminal(ctx, db, e), nil)
				admit("webhook", e)
				want(a25ETerminal(ctx, db, e), ErrCapacity)
				err := a25EAdmit(ctx, db, "webhook", a2Event{1, 1, 1, 3})
				if err == nil {
					t.Fatal("A2.5-E unsupported terminal reactivation")
				}
				a25ECheck(t, ctx, p, 5, 3, capacity)
			case "capacity_rollback":
				page := append([]a2Event{{1, 1, 101, 1}}, a25EPage(2, 200, 8)...)
				want(a25EAdmit(ctx, db, "replay", page...), ErrCapacity)
				absent(page...)
				a25ECheck(t, ctx, p, 4, 4, capacity)
				for _, e := range a25EPage(1, 300, 5) {
					admit("webhook", e)
				}
				admit("webhook", a2Event{1, 1, 300, 1})
				denied := a2Event{1, 1, 400, 1}
				want(a25EAdmit(ctx, db, "webhook", denied), ErrCapacity)
				want(a25ETerminal(ctx, db, a2Event{1, 1, 300, 1}), nil)
				want(a25EAdmit(ctx, db, "webhook", denied), ErrCapacity)
				absent(denied)
				a25ECheck(t, ctx, p, 9, 8, capacity)
			case "snapshot":
				e := a2Event{1, 1, 101, 1}
				err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
					return a25EPrepare(ctx, tx, "replay", []a2Event{e})
				})
				if err == nil || err.Error() != "A2.5-E requires fresh READ COMMITTED statement snapshot" {
					t.Fatalf("A2.5-E stale snapshot mode accepted: %v", err)
				}
				absent(e)
				a25ECheck(t, ctx, p, 4, 4, capacity)
			default:
				if name == "competing_pages" || name == "shared_to_exclusive" || name == "exclusive_to_shared" {
					seed(18)
				}
				leaderSource := "webhook"
				leader := []a2Event{{1, 1, 101, 1}}
				if name == "competing_pages" || name == "exclusive_to_shared" {
					leaderSource, leader = "replay", a25EPage(1, 200, 10)
				}
				if name == "reverse_overlap" {
					leaderSource, leader = "replay", a25EPage(1, 200, 2)
				}
				holdCtx, cancel := context.WithTimeout(ctx, ackBudget)
				defer cancel()
				conn, err := db.Acquire(holdCtx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Release()
				tx, err := conn.BeginTx(holdCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
				if err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				defer func() {
					_ = a25DRollback(tx)
					wg.Wait()
				}()
				if err := a25EPrepare(holdCtx, tx, leaderSource, leader); err != nil {
					t.Fatal(err)
				}
				prepared := time.Now()
				holder := int32(conn.Conn().PgConn().PID())
				absent(leader...)
				get := func(done <-chan a2Result, expected error) a2Result {
					t.Helper()
					select {
					case r := <-done:
						want(r.err, expected)
						return r
					case <-holdCtx.Done():
						t.Fatal("A2.5-E missing transaction outcome within budget")
						return a2Result{}
					}
				}
				finish := func() {
					t.Helper()
					if err := tx.Commit(holdCtx); err != nil {
						t.Fatal(err)
					}
				}
				if name == "cross_bucket" {
					hot, cold := a2Event{1, 1, 102, 1}, a2Event{1, 2, 103, 1}
					pid, done := a25EStart(ctx, db, "webhook", []a2Event{hot}, &wg)
					hotPID := a2PID(t, holdCtx, pid)
					a2WaitChain(t, holdCtx, observer, hotPID, holder)
					_, coldDone := a25EStart(ctx, db, "webhook", []a2Event{cold}, &wg)
					coldResult := get(coldDone, nil)
					present(cold)
					absent(leader...)
					if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
						time.Sleep(wait)
					}
					held := time.Since(prepared)
					finish()
					_ = get(done, nil)
					present(hot)
					present(leader...)
					a25ECheck(t, ctx, p, 7, 7, capacity)
					t.Logf("A25E topology same_app_cross_bucket_committed_before_release=PASS same_shard_pid_blocked=PASS holder=%d waiter=%d hold=%s cold_elapsed=%s", holder, hotPID, held, coldResult.elapsed)
					break
				}
				source, page := "replay", a25EPage(2, 300, 10)
				expected, receipts := error(errA25EWaterline), 32
				switch name {
				case "shared_to_exclusive":
					receipts = 23
				case "exclusive_to_shared":
					source, page = "webhook", []a2Event{{1, 2, 301, 1}}
					expected, receipts = nil, 33
				case "cancel_waiter":
					page, receipts = []a2Event{{1, 2, 301, 1}}, 5
				case "reverse_overlap":
					page = []a2Event{leader[1], leader[0]}
					expected, receipts = nil, 6
				}
				waitCtx, stop := context.WithCancel(ctx)
				defer stop()
				pid, done := a25EStart(waitCtx, db, source, page, &wg)
				waiter := a2PID(t, holdCtx, pid)
				a2WaitChain(t, holdCtx, observer, waiter, holder)
				absent(page...)
				if name == "cancel_waiter" {
					stop()
					select {
					case r := <-done:
						if r.err == nil {
							t.Fatal("A2.5-E canceled fence waiter confirmed")
						}
					case <-holdCtx.Done():
						t.Fatal("A2.5-E canceled fence waiter did not return")
					}
					finish()
					absent(page...)
				} else {
					finish()
					_ = get(done, expected)
					if expected == nil {
						present(page...)
					} else {
						absent(page...)
					}
				}
				present(leader...)
				a25ECheck(t, ctx, p, receipts, receipts, capacity)
				t.Logf("A25E fence_case=%s holder=%d waiter=%d actual_pid_block=PASS post_release_receipts=%d fresh_snapshot_or_cancel=PASS", name, holder, waiter, receipts)
			}
			t.Logf("A25E pg_case=%s exact_shards=PASS receipt_job_budget=PASS", name)
		})
	}
}
