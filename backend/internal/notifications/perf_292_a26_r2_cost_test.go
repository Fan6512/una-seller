package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func a26R2Quantile(v []int64, q float64) int64 {
	a := slices.Clone(v)
	slices.Sort(a)
	return a[int(math.Ceil(q*float64(len(a))))-1]
}

// Isolated measurement of the actual R1 executor and same instrumented
// gate. Both arms keep the slot until connection release is complete.
// No artificial hold or background contender in this cost experiment.
func TestPERFB1A292A26R2Cost(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26R2") != "1" {
		t.Skip("explicit isolated R2 required")
	}
	perfRequireIsolation(t)
	orders := [][]string{{"reuse", "compact"}, {"compact", "reuse"}, {"compact", "reuse"}, {"reuse", "compact"}}
	all := map[string][]int64{}
	for round, order := range orders {
		for _, mode := range order {
			name := fmt.Sprintf("r%d_%s", round+1, mode)
			t.Run(name, func(t *testing.T) {
				ctx, p, db := a26R1Fixture(t)
				policy, _ := a26F4Policy("reuse", "webhook")
				origin := time.Now()
				g := a26R2NewGate(origin, 1000)
				var raw bytes.Buffer
				raw.WriteString("index,warmup,bucket,resource,original,result,ack,checked,armed,reused,control_calls,read_ns,arm_ns,restore_ns,session_ns,prepare_ns,commit_ns,join_ns,grant_ns,executor_finished_ns,release_ns,slot_ns,grant_to_release_ns,deadline_ns,commit_end_ns,restored,session_clean\n")
				var slots, service, controlCost []int64
				var arms, calls, failures int
				for i := 0; i < 220; i++ {
					id := i + 1
					e := a2Event{1, 1 + i%2, 1000 + i, 1}
					request, cancel := context.WithTimeout(ctx, ackBudget)
					waitCtx, stop := a26R1WaitContext(request, *policy)
					before := len(g.trace.rows)
					w, err := g.joinID(waitCtx, e.bucket, false, id)
					if err != nil {
						stop()
						cancel()
						t.Fatal(err)
					}
					release, err := g.wait(waitCtx, w)
					if err != nil {
						stop()
						cancel()
						t.Fatal(err)
					}
					r := a26F4Record{a26Calibration: a26Calibration{e: e}}
					cost := a26R2Cost{}
					a26R1MeasureMode(request, db, "webhook", &r, origin, []a2Event{e}, mode, &cost)
					release()
					stop()
					cancel()
					rows := g.trace.rows[before:]
					if len(rows) != 3 || rows[0].action != "join" || rows[1].action != "grant" || rows[2].action != "release" ||
						rows[0].id != id || rows[1].id != id || rows[2].id != id {
						t.Fatalf("R2 invalid serial trace %v", rows)
					}
					join, grant, freed := rows[0].atNS, rows[1].atNS, rows[2].atNS
					slot, run := freed-join, freed-grant
					overhead := 4
					if mode == "compact" {
						overhead = 2
					}
					if r.outcome != "COMMITTED" || r.r.kind != "ack" || !r.attempted || !r.restored || !r.clean ||
						r.armed < 1 || r.armed+r.reused != r.checked || cost.calls != r.armed+overhead ||
						grant > r.commitEnd || r.commitEnd > r.finished || r.finished > freed || freed > r.deadlineNS ||
						r.remainingCommit < int64(130*time.Millisecond) || db.Stat().AcquiredConns() != 0 {
						failures++
						t.Errorf("R2 invalid measured transaction mode=%s i=%d result=%+v cost=%+v trace=%v", mode, i, r, cost, rows)
					}
					warmup := i < 20
					fmt.Fprintf(&raw, "%d,%t,%d,%d,%s,%s,%t,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%t,%t\n",
						i, warmup, e.bucket, e.resource, r.outcome, r.r.kind, r.r.kind == "ack", r.checked, r.armed, r.reused, cost.calls, cost.readNS, cost.armNS, cost.restoreNS, cost.sessionNS, r.r.prepare.Nanoseconds(), r.r.commit.Nanoseconds(), join, grant, r.finished, freed, slot, run, r.deadlineNS, r.commitEnd, r.restored, r.clean)
					if !warmup {
						slots = append(slots, slot)
						service = append(service, run)
						controlCost = append(controlCost, cost.readNS+cost.armNS+cost.restoreNS+cost.sessionNS)
						calls += cost.calls
						arms += r.armed
					}
				}
				a26R1GateState(t, g, 0, 0, false, false)
				a26R2TraceCheck(t, g)
				a26R2TraceSave(t, name, g.trace)
				dir := os.Getenv("A25_RAW_DIR")
				data := raw.Bytes()
				if err := os.WriteFile(filepath.Join(dir, name+".csv"), data, 0600); err != nil {
					t.Fatal(err)
				}
				t.Logf("A26R2 cost_case=%s measured=200 warmup=20 failures=%d calls=%d arms=%d slot=(%s) service=(%s) control_sql=(%s) sha256=%x",
					name, failures, calls, arms, a24Latency(t, slots), a24Latency(t, service), a24Latency(t, controlCost), sha256.Sum256(data))
				all[mode] = append(all[mode], slots...)
				a25ECheck(t, ctx, p, 224, 224, 20000)
			})
		}
	}
	if len(all["reuse"]) != 800 || len(all["compact"]) != 800 {
		t.Fatal("R2 incomplete cost cohort")
	}
	base50, next50 := a26R2Quantile(all["reuse"], .5), a26R2Quantile(all["compact"], .5)
	base99, next99 := a26R2Quantile(all["reuse"], .99), a26R2Quantile(all["compact"], .99)
	t.Logf("A26R2 aggregate reuse_p50_ns=%d compact_p50_ns=%d reuse_p99_ns=%d compact_p99_ns=%d", base50, next50, base99, next99)
	if base50-next50 < int64(100*time.Microsecond) || next99 > base99+base99/10+int64(500*time.Microsecond) {
		t.Error("R2 preregistered cost improvement gate failed")
	}
}
