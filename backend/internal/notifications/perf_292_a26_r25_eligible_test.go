package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Original F4Eligible supplies the six control and six reuse episodes.
// R1 uses the same page/hold/waterline, but waits in the local scheduler.
func TestPERFB1A292A26R25Eligible(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26R25") != "1" {
		t.Skip("explicit isolated R2.5 required")
	}
	perfRequireIsolation(t)
	ctx, p, db := a26R1Fixture(t)
	a26R1Seed(t, ctx, db, 22)
	var raw bytes.Buffer
	raw.WriteString("episode,holder_pid,waiter_pid,pool_pending,no_exclusive_waiter,foreground_resumed,original,result,reason,rollback_confirmed,attempted,armed,reused,restored,session_clean,elapsed_ns,remaining_commit_ns,present_at_fence,probe_active\n")
	receipts, confirmed := 22, 0
	a25ECheck(t, ctx, p, receipts, 22, 20000)
	for episode := 0; episode < 6; episode++ {
		leader := a2Event{1, 1, 3000 + episode*20, 1}
		page := a25EPage(2, 3001+episode*20, 9)
		var result a26R15Record
		var holderPID int32
		pending, noWaiter, resumed := false, false, false
		func() {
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
			tx, closeHolder := a26R1Holder(t, ctx, db, leader)
			defer closeHolder()
			holderPID = int32(tx.Conn().PgConn().PID())
			prepared := time.Now()
			done := make(chan a26R15Record, 1)
			go func() {
				origin := time.Now()
				request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
				defer stop()
				r := a26R15Record{a26F4Record: a26F4Record{a26Calibration: a26Calibration{e: page[0]}}}
				a26R25R1Request(request, db, g, &r, origin, "replay", page, "compact", 1)
				done <- r
			}()
			received := false
			defer func() {
				closeHolder()
				releaseHot()
				if !received {
					<-done
				}
			}()
			for time.Since(prepared) < a2Hold {
				g.c.mu.Lock()
				pending = g.bg != nil && !g.bg.granted
				g.c.mu.Unlock()
				if pending {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if pending {
				if db.Stat().AcquiredConns() != 1 {
					t.Error("R25 background pending occupied a work connection")
					pending = false
				}
				var n int
				err := db.QueryRow(ctx, "SELECT count(*)::int FROM pg_locks WHERE locktype='advisory' AND classid=292050::oid AND objid=1::oid AND objsubid=2 AND NOT granted").Scan(&n)
				noWaiter = err == nil && n == 0
				if !noWaiter {
					t.Errorf("R25 pending app waiter count=%d err=%v", n, err)
				}
			}
			// Queue a foreground opportunity behind the eligible background;
			// no business write is added to the matched nine-event page.
			cold, err := g.join(ctx, 2, false)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-cold.ready:
				t.Error("R25 foreground bypassed pending eligible intent")
			default:
			}
			if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
				time.Sleep(wait)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			closeHolder()
			releaseHot()
			select {
			case result = <-done:
				received = true
			case <-ctx.Done():
				t.Fatal("R25 eligible page did not finish")
			}
			grantCtx, stopGrant := context.WithTimeout(ctx, ackBudget)
			defer stopGrant()
			releaseCold, err := g.wait(grantCtx, cold)
			if err == nil {
				resumed = true
				releaseCold()
			}
			a26R1GateState(t, g, 0, 0, false, false)
		}()
		persisted := []a2Event{leader}
		for _, e := range page {
			read, stop := context.WithTimeout(ctx, time.Second)
			got, err := a26BReadback(read, db, e)
			stop()
			if err != nil {
				t.Fatal(err)
			}
			if got == "present_at_fence" {
				persisted = append(persisted, e)
			}
		}
		n := len(persisted) - 1
		if !pending || !noWaiter || !resumed || !result.probed || result.probeActive != 22 || result.outcome != "COMMITTED" || result.r.kind != "ack" || !result.attempted || n != 9 || result.r.overBudget ||
			!result.restored || !result.clean || result.armed < 1 || result.armed+result.reused != result.checked {
			t.Errorf("R25 eligible page gate episode=%d pending=%t resumed=%t original=%s result=%s persisted=%d", episode, pending, resumed, result.outcome, result.r.kind, n)
		} else {
			confirmed++
		}
		fmt.Fprintf(&raw, "%d,%d,%d,%t,%t,%t,%s,%s,%s,%t,%t,%d,%d,%t,%t,%d,%d,%d,%d\n", episode, holderPID, result.pid, pending, noWaiter, resumed, result.outcome, result.r.kind, result.reason, result.rollbackConfirmed, result.attempted, result.armed, result.reused, result.restored, result.clean, result.r.elapsed.Nanoseconds(), result.remainingCommit, n, result.probeActive)
		t.Logf("A26R25 eligible mode=compact episode=%d pool_pending=%t no_exclusive_waiter=%t foreground_resumed=%t original=%s result=%s persisted=%d elapsed_ns=%d", episode, pending, noWaiter, resumed, result.outcome, result.r.kind, n, result.r.elapsed.Nanoseconds())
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
		t.Fatal("R25 eligible evidence missing directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, "eligible-compact.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A26R25 eligible_summary mode=compact episodes=6 confirmed_pages=%d final_active=22 sha256=%x", confirmed, sha256.Sum256(data))
}
