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

	"github.com/jackc/pgx/v5/pgxpool"
)

// Reuse only a conservative setting still inside the freshly computed
// remaining phase budget. Never extend or reset the absolute deadline.
func a26F3Reusable(installedLock, installedStmt, lock, stmt int64) bool {
	return installedLock > 0 && installedStmt > installedLock &&
		installedLock <= lock && installedStmt <= stmt
}

func a26F3Quantize(lock, stmt int64) (int64, int64) {
	if stmt >= 10 {
		stmt = stmt / 10 * 10
	}
	return min(lock, stmt/2), stmt
}

func TestPERFB1A292A26F3ReuseArithmetic(t *testing.T) {
	lock, stmt := a26F3Quantize(40, 137)
	if lock != 40 || stmt != 130 || !a26F3Reusable(lock, stmt, 40, 131) ||
		a26F3Reusable(lock, stmt, 40, 129) || a26F3Reusable(lock, stmt, 39, 131) ||
		a26F3Reusable(0, 0, 40, 140) || a26F3Reusable(5, 5, 40, 140) {
		t.Fatal("A2.6 F3 stale or invalid timeout reuse")
	}
	lock, stmt = a26F3Quantize(4, 9)
	if lock != 4 || stmt != 9 {
		t.Fatal("A2.6 F3 rounding near cutoff")
	}
	t.Log("A26F3 reuse_arithmetic conservative=PASS stale_rearm=PASS finite=PASS")
}

func TestPERFB1A292A26F3ReusePG(t *testing.T) {
	a26ServerDeadlinePG(t, "reuse")
}

// Single-client overhead experiment only. The plain control deliberately
// has no server arm; it is not a candidate safety policy. All modes use
// the same E1 SQL, deadline checks, session read/check and four-slot pool.
func TestPERFB1A292A26F3Overhead(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26F3") != "1" {
		t.Skip("explicit isolated A2.6 F3 overhead required")
	}
	perfRequireIsolation(t)
	orders := [][]string{{"plain", "dynamic", "reuse"}, {"dynamic", "reuse", "plain"}, {"reuse", "plain", "dynamic"}}
	for round, order := range orders {
		for _, mode := range order {
			name := fmt.Sprintf("r%d_%s", round+1, mode)
			t.Run(name, func(t *testing.T) {
				ctx, p := testDatabase(t)
				cfg := p.DB.Config()
				cfg.MaxConns = a2HotPool
				if cfg.ConnConfig.RuntimeParams == nil {
					cfg.ConnConfig.RuntimeParams = make(map[string]string)
				}
				cfg.ConnConfig.RuntimeParams["lock_timeout"] = "7s"
				cfg.ConnConfig.RuntimeParams["statement_timeout"] = "9s"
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
					t.Fatal("A2.6 F3 frozen configuration mismatch")
				}
				a25ESetup(t, ctx, p, false)
				policy := a26BPolicy{30 * time.Millisecond, 180 * time.Millisecond, 100 * time.Millisecond, 10 * time.Millisecond}
				var raw bytes.Buffer
				raw.WriteString("index,warmup,bucket,resource,result,stage,ack,attempted,rollback,session_clean,restored,checked,armed,reused,prepare_ns,commit_ns,elapsed_ns\n")
				var elapsed, prepare, commits []int64
				arms, reused, checked, failures := 0, 0, 0, 0
				for i := 0; i < 220; i++ {
					e := a2Event{1, 1 + i%2, 1000 + i, 1}
					request, cancel := context.WithTimeout(ctx, ackBudget)
					r := a26ServerExecuteMode(request, db, policy, e, mode, nil)
					cancel()
					if r.outcome != "COMMITTED" || !r.ack || !r.attempted || !r.sessionClean || r.elapsed > ackBudget ||
						r.restored != (mode != "plain") || r.checked == 0 ||
						(mode == "plain" && (r.armed != 0 || r.reused != 0)) ||
						(mode == "dynamic" && (r.armed != r.checked || r.reused != 0)) ||
						(mode == "reuse" && (r.armed < 1 || r.armed+r.reused != r.checked)) {
						failures++
						t.Errorf("A2.6 F3 invalid transaction i=%d mode=%s result=%+v", i, mode, r)
					}
					warmup := i < 20
					fmt.Fprintf(&raw, "%d,%t,%d,%d,%s,%s,%t,%t,%t,%t,%t,%d,%d,%d,%d,%d,%d\n", i, warmup, e.bucket, e.resource, r.outcome, r.stage, r.ack, r.attempted, r.rollback, r.sessionClean, r.restored, r.checked, r.armed, r.reused, r.prepareElapsed.Nanoseconds(), r.commitElapsed.Nanoseconds(), r.elapsed.Nanoseconds())
					if !warmup {
						elapsed = append(elapsed, r.elapsed.Nanoseconds())
						prepare = append(prepare, r.prepareElapsed.Nanoseconds())
						commits = append(commits, r.commitElapsed.Nanoseconds())
						arms += r.armed
						reused += r.reused
						checked += r.checked
					}
				}
				dir := os.Getenv("A25_RAW_DIR")
				if dir == "" {
					t.Fatal("A2.6 F3 raw destination missing")
				}
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				data := raw.Bytes()
				if err := os.WriteFile(filepath.Join(dir, name+".csv"), data, 0600); err != nil {
					t.Fatal(err)
				}
				t.Logf("A26F3 overhead_case=%s measured=200 warmup=20 failures=%d checks=%d arms=%d reused=%d prepare=(%s) commit=(%s) elapsed=(%s) sha256=%x",
					name, failures, checked, arms, reused, a24Latency(t, prepare), a24Latency(t, commits), a24Latency(t, elapsed), sha256.Sum256(data))
				if db.Stat().AcquiredConns() != 0 {
					t.Fatal("A2.6 F3 work connection leak")
				}
				a25ECheck(t, ctx, p, 224, 224, 20000)
			})
		}
	}
}
