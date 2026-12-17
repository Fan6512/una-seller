package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Exact eligible page exercise, not a retry or a steady-state background
// service guarantee. The page must wait on an actual app fence and fit
// below the original 400ms budget.
func TestPERFB1A292A26F4Eligible(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26F4") != "1" {
		t.Skip("explicit isolated F4 required")
	}
	perfRequireIsolation(t)
	for _, mode := range []string{"control", "reuse"} {
		t.Run(mode, func(t *testing.T) {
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
			a25ESetup(t, ctx, p, false)
			for i := 0; i < 18; i++ {
				e := a2Event{1, 1 + i%2, 1000 + i, 1}
				if err := a25EAdmit(ctx, db, "webhook", e); err != nil {
					t.Fatal(err)
				}
			}
			observer, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			if _, err := observer.Exec(ctx, "SET default_transaction_read_only=on"); err != nil {
				t.Fatal(err)
			}
			var raw bytes.Buffer
			raw.WriteString("episode,holder_pid,waiter_pid,blocked,original,result,reason,rollback_confirmed,attempted,armed,reused,restored,session_clean,elapsed_ns,remaining_commit_ns,present_at_fence\n")
			receipts, confirmed := 22, 0
			a25ECheck(t, ctx, p, receipts, 22, 20000)
			for episode := 0; episode < 6; episode++ {
				leader := a2Event{1, 1, 3000 + episode*20, 1}
				page := a25EPage(2, 3001+episode*20, 9)
				var result a26F4Record
				var holderPID, waiterPID int32
				blocked := false
				func() {
					holdCtx, cancel := context.WithTimeout(ctx, ackBudget)
					defer cancel()
					conn, err := db.Acquire(holdCtx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Release()
					holderPID = int32(conn.Conn().PgConn().PID())
					tx, err := conn.BeginTx(holdCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
					if err != nil {
						t.Fatal(err)
					}
					var wg sync.WaitGroup
					defer func() {
						_ = a26ServerCleanup(tx)
						wg.Wait()
					}()
					if err := a25EPrepare(holdCtx, tx, "webhook", []a2Event{leader}); err != nil {
						t.Fatal(err)
					}
					prepared := time.Now()
					pids := make(chan int32, 1)
					done := make(chan a26F4Record, 1)
					wg.Add(1)
					go func() {
						defer wg.Done()
						origin := time.Now()
						request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
						defer stop()
						r := a26F4Record{a26Calibration: a26Calibration{e: page[0]}}
						a26F4Measure(request, db, "replay", mode, &r, origin, page, pids)
						r.r.elapsed = time.Duration(r.finished)
						done <- r
					}()
					select {
					case waiterPID = <-pids:
					case <-holdCtx.Done():
						t.Fatal("F4 eligible PID timeout")
					}
					for waiterPID > 0 && time.Since(prepared) < a2Hold {
						err := observer.QueryRow(holdCtx, "SELECT $2::int = ANY(pg_blocking_pids($1::int))", waiterPID, holderPID).Scan(&blocked)
						if err != nil {
							t.Fatal(err)
						}
						if blocked {
							break
						}
						time.Sleep(time.Millisecond)
					}
					if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
						time.Sleep(wait)
					}
					if err := tx.Commit(holdCtx); err != nil {
						t.Fatal(err)
					}
					select {
					case result = <-done:
					case <-holdCtx.Done():
						t.Fatal("F4 eligible page did not complete within leader deadline")
					}
				}()
				persisted := []a2Event{leader}
				for _, e := range page {
					evidence, stop := context.WithTimeout(ctx, time.Second)
					got, err := a26BReadback(evidence, db, e)
					stop()
					if err != nil {
						t.Fatal(err)
					}
					if got == "present_at_fence" {
						persisted = append(persisted, e)
					}
				}
				n := len(persisted) - 1
				if !blocked || result.outcome != "COMMITTED" || result.r.kind != "ack" || !result.attempted || n != 9 || (result.r.elapsed > ackBudget || result.finished > result.deadlineNS) ||
					(mode == "reuse" && (!result.restored || !result.clean || result.armed < 1 || result.armed+result.reused != result.checked)) {
					t.Errorf("F4 eligible page gate mode=%s episode=%d blocked=%t original=%s result=%s persisted=%d", mode, episode, blocked, result.outcome, result.r.kind, n)
				} else {
					confirmed++
				}
				fmt.Fprintf(&raw, "%d,%d,%d,%t,%s,%s,%s,%t,%t,%d,%d,%t,%t,%d,%d,%d\n", episode, holderPID, waiterPID, blocked, result.outcome, result.r.kind, result.reason, result.rollbackConfirmed, result.attempted, result.armed, result.reused, result.restored, result.clean, result.r.elapsed.Nanoseconds(), result.remainingCommit, n)
				t.Logf("A26F4 eligible mode=%s episode=%d actual_pid_block=%t original=%s result=%s reason=%s persisted=%d elapsed_ns=%d", mode, episode, blocked, result.outcome, result.r.kind, result.reason, n, result.r.elapsed.Nanoseconds())
				receipts += len(persisted)
				a25ECheck(t, ctx, p, receipts, 22+len(persisted), 20000)
				for _, e := range persisted {
					if err := a25ETerminal(ctx, db, e); err != nil {
						t.Fatal(err)
					}
				}
				a25ECheck(t, ctx, p, receipts, 22, 20000)
			}
			dir := os.Getenv("A25_RAW_DIR")
			if dir == "" {
				t.Fatal("F4 eligible evidence missing directory")
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			data := raw.Bytes()
			if err := os.WriteFile(filepath.Join(dir, "eligible-"+mode+".csv"), data, 0600); err != nil {
				t.Fatal(err)
			}
			t.Logf("A26F4 eligible_summary mode=%s episodes=6 confirmed_pages=%d final_active=22 sha256=%x", mode, confirmed, sha256.Sum256(data))
		})
	}
}
