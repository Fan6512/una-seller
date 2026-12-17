package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type a26R15Record struct {
	a26F4Record
	probed      bool
	probeActive int
	probeEndNS  int64
}

// Preserve the original request deadline across probe, local intent,
// execution and release. The probe uses only the existing work pool.
func a26R15Finish(rec *a26R15Record, origin time.Time) {
	rec.finished = time.Since(origin).Nanoseconds()
	rec.r.elapsed = time.Duration(rec.finished - rec.entered)
	rec.r.overBudget = rec.r.elapsed > ackBudget || rec.finished > rec.deadlineNS
	if rec.r.kind == "ack" && rec.r.overBudget {
		rec.r.kind, rec.reason = "confirmed_no_ack", "late_release"
	}
}

func a26R15R1Request(ctx context.Context, db *pgxpool.Pool, gate *a26R1Gate, rec *a26R15Record, origin time.Time, source string, events []a2Event) {
	rec.entered = time.Since(origin).Nanoseconds()
	deadline, _ := ctx.Deadline()
	rec.deadlineNS = deadline.Sub(origin).Nanoseconds()
	rec.outcome, rec.stage = "NOT_COMMITTED", "gate"
	defer a26R15Finish(rec, origin)
	background := source == "replay"
	if background {
		rec.stage = "probe"
		active, err := a26R1Probe(ctx, db, events)
		rec.probed, rec.probeActive = true, active
		rec.probeEndNS = time.Since(origin).Nanoseconds()
		if errors.Is(err, errA26R1SnapshotHigh) {
			rec.r.kind, rec.reason = "snapshot_high", "committed_snapshot"
			return
		}
		if err != nil {
			rec.r.kind, rec.reason = "error", a26Error(ctx, err)
			if rec.reason == "deadline" || rec.reason == "cancelled" {
				rec.r.kind = "deadline"
			}
			return
		}
	}
	rec.stage = "gate"
	p, _ := a26F4Policy("reuse", source)
	waitCtx, stop := a26R1WaitContext(ctx, *p)
	defer stop()
	gateStart := time.Since(origin).Nanoseconds()
	w, err := gate.join(waitCtx, rec.e.bucket, background)
	var release func()
	if err == nil {
		rec.admitted = true
		release, err = gate.wait(waitCtx, w)
	}
	rec.gateEndNS = time.Since(origin).Nanoseconds()
	rec.r.queue = time.Duration(rec.gateEndNS - gateStart)
	if err != nil {
		rec.r.kind, rec.reason = "error", a26Error(ctx, err)
		if errors.Is(err, errA24IngressFull) {
			rec.r.kind, rec.reason = "slot", "full"
		} else if ctx.Err() != nil {
			rec.r.kind = "deadline"
		} else if waitCtx.Err() != nil {
			rec.r.kind, rec.reason = "budget", "gate_reserve"
		}
		return
	}
	rec.granted = rec.gateEndNS
	defer release()
	a26R1Measure(ctx, db, source, &rec.a26F4Record, origin, events)
	if rec.r.kind == "defer" {
		rec.reason = "fence_busy"
	}
}

func a26R15Request(ctx context.Context, db *pgxpool.Pool, gate *a25CGate, r1 *a26R1Gate, rec *a26R15Record, origin time.Time, mode string) {
	if mode == "r1" {
		a26R15R1Request(ctx, db, r1, rec, origin, "webhook", []a2Event{rec.e})
		return
	}
	a26F4Request(ctx, db, gate, &rec.a26F4Record, origin, mode)
}

func a26R15Background(ctx context.Context, db *pgxpool.Pool, gate *a26R1Gate, origin time.Time, mixed bool, mode string, done chan<- []a26R15Record) {
	var records []a26R15Record
	if mixed {
		for i := 0; i < 30; i++ {
			scheduled := origin.Add(500*time.Millisecond + time.Duration(i)*time.Second)
			if wait := time.Until(scheduled); wait > 0 {
				time.Sleep(wait)
			}
			r := a26R15Record{a26F4Record: a26F4Record{a26Calibration: a26Calibration{e: a2Event{1, 1 + i%2, 20000 + i, 1}, entered: time.Since(origin).Nanoseconds(), scheduledNS: scheduled.Sub(origin).Nanoseconds()}}}
			request, cancel := context.WithTimeout(ctx, ackBudget)
			if mode == "r1" {
				a26R15R1Request(request, db, gate, &r, origin, "replay", []a2Event{r.e})
			} else {
				a26F4Measure(request, db, "replay", mode, &r.a26F4Record, origin, []a2Event{r.e}, nil)
				a26R15Finish(&r, origin)
			}
			cancel()
			records = append(records, r)
		}
	}
	done <- records
}

func a26R15SaveProbe(t *testing.T, name, source string, records []a26R15Record) {
	t.Helper()
	if source != "background" {
		return
	}
	var raw bytes.Buffer
	raw.WriteString("index,app,bucket,resource,event,probed,probe_active,probe_end_ns,result\n")
	for i, r := range records {
		fmt.Fprintf(&raw, "%d,%d,%d,%d,%d,%t,%d,%d,%s\n", i, r.e.app, r.e.bucket, r.e.resource, r.e.event, r.probed, r.probeActive, r.probeEndNS, r.r.kind)
	}
	dir := os.Getenv("A25_RAW_DIR")
	data := raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, name+"-probe.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A26R15 probe_case=%s rows=%d sha256=%x", name, len(records), sha256.Sum256(data))
}

func a26R15Save(t *testing.T, ctx context.Context, db *pgxpool.Pool, name, source, mode string, records []a26R15Record) ([]a2Event, a26F4Stats) {
	t.Helper()
	plain := make([]a26Calibration, len(records))
	var raw bytes.Buffer
	raw.WriteString("index,app,bucket,resource,event,checked,armed,reused,began,restored,session_clean,restore_ns\n")
	var stats a26F4Stats
	var lat [2][]time.Duration
	for i, r := range records {
		plain[i] = r.a26Calibration
		if r.r.kind == "snapshot_high" && (source != "background" || mode != "r1" || !r.probed || r.probeActive+1 <= 32 || r.began || r.attempted || r.admitted || r.outcome != "NOT_COMMITTED") {
			t.Errorf("R15 invalid snapshot denial index=%d", i)
		}
		if r.r.kind == "defer" && (source != "background" || mode != "r1" || !r.began || !r.rollbackConfirmed || r.attempted || r.outcome != "NOT_COMMITTED") {
			t.Errorf("R15 invalid fence defer index=%d", i)
		}
		b := r.e.bucket - 1
		stats.offered[b]++
		if r.r.injected {
			stats.injected[b]++
		}
		if r.r.kind == "ack" {
			stats.ack[b]++
			lat[b] = append(lat[b], r.r.elapsed)
		} else {
			stats.rejected[b]++
		}
		if source == "background" && r.r.kind != "ack" && r.r.kind != "waterline" && r.r.kind != "snapshot_high" {
			stats.backgroundBad++
		}
		if r.began && r.outcome == "NOT_COMMITTED" && !r.rollbackConfirmed {
			t.Errorf("F4 unconfirmed rollback index=%d", i)
		}
		if (mode == "reuse" || mode == "r1") && (r.armed+r.reused > r.checked || (r.outcome == "COMMITTED" && (!r.restored || !r.clean || r.armed == 0 || r.armed+r.reused != r.checked)) || (r.rollbackConfirmed && !r.clean)) {
			t.Errorf("F4 server lifecycle evidence index=%d result=%s checked=%d armed=%d reused=%d", i, r.outcome, r.checked, r.armed, r.reused)
		}
		fmt.Fprintf(&raw, "%d,%d,%d,%d,%d,%d,%d,%d,%t,%t,%t,%d\n", i, r.e.app, r.e.bucket, r.e.resource, r.e.event, r.checked, r.armed, r.reused, r.began, r.restored, r.clean, r.restoreNS)
	}
	for b := range lat {
		slices.Sort(lat[b])
		if len(lat[b]) > 0 {
			stats.p99[b] = lat[b][int(math.Ceil(float64(len(lat[b]))*0.99))-1]
		}
	}
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("F4 evidence directory missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, name+"-"+source+"-settings.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A26F4 settings_case=%s source=%s rows=%d sha256=%x", name, source, len(records), sha256.Sum256(data))
	t.Logf("A26F4 stats_case=%s source=%s offered=%v ack=%v rejected=%v injected=%v p99_ns=[%d %d] background_bad=%d", name, source, stats.offered, stats.ack, stats.rejected, stats.injected, stats.p99[0].Nanoseconds(), stats.p99[1].Nanoseconds(), stats.backgroundBad)
	persisted := a26R15CalibrationSave(t, ctx, db, name, source, plain)
	a26R15SaveProbe(t, name, source, records)
	return persisted, stats
}

func a26R15CalibrationSave(t *testing.T, ctx context.Context, db *pgxpool.Pool, name, source string, records []a26Calibration) []a2Event {
	t.Helper()
	var raw bytes.Buffer
	raw.WriteString("index,app,bucket,resource,event,selected,injected,pid,original,result,stage,reason,rollback_confirmed,commit_attempted,entered_ns,granted_ns,acquire_end_ns,begin_end_ns,prepare_end_ns,hold_end_ns,commit_start_ns,commit_end_ns,finished_ns,acquire_ns,begin_ns,prepare_ns,hold_ns,commit_ns,remaining_commit_ns,deadline_ns,scheduled_ns,gate_end_ns,admitted,readback\n")
	var persisted []a2Event
	counts := make(map[string]int)
	var acquire, prep, commit, incomplete, wait []int64
	for i := range records {
		r := &records[i]
		r.readback = "not_required"
		if r.outcome == "UNKNOWN" || r.r.kind == "confirmed_no_ack" || r.r.kind == "snapshot_high" || r.r.kind == "defer" {
			evidence, stop := context.WithTimeout(ctx, time.Second)
			got, err := a26BReadback(evidence, db, r.e)
			stop()
			r.readback = got
			if err != nil || (r.outcome == "COMMITTED" && got != "present_at_fence") || ((r.r.kind == "snapshot_high" || r.r.kind == "defer") && got != "absent_at_fence") {
				t.Errorf("A2.6 calibration readback failure %s/%d: %v", source, i, err)
			}
		}
		if r.outcome == "COMMITTED" || r.readback == "present_at_fence" {
			persisted = append(persisted, r.e)
		}
		counts[r.r.kind]++
		if r.r.kind == "ack" {
			acquire = append(acquire, r.r.acquire.Nanoseconds())
			prep = append(prep, (r.r.begin + r.r.prepare + r.r.hold).Nanoseconds())
			commit = append(commit, r.r.commit.Nanoseconds())
			wait = append(wait, r.r.queue.Nanoseconds())
		} else if r.attempted {
			incomplete = append(incomplete, r.r.commit.Nanoseconds())
		}
		safe := r.r.kind == "ack" || r.r.kind == "deadline" || r.r.kind == "budget" || (source == "foreground" && r.r.kind == "slot") || (source == "background" && (r.r.kind == "waterline" || r.r.kind == "snapshot_high" || r.r.kind == "defer"))
		if !safe || r.outcome == "UNKNOWN" || (r.r.kind != "ack" && r.outcome != "NOT_COMMITTED") || (r.r.kind == "ack" && (r.r.overBudget || r.finished > r.deadlineNS || r.outcome != "COMMITTED" || !r.attempted)) {
			t.Errorf("A2.6 calibration hard gate %s index=%d outcome=%s result=%s readback=%s", source, i, r.outcome, r.r.kind, r.readback)
		}
		fmt.Fprintf(&raw, "%d,%d,%d,%d,%d,%t,%t,%d,%s,%s,%s,%s,%t,%t,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%t,%s\n",
			i, r.e.app, r.e.bucket, r.e.resource, r.e.event, r.selected, r.r.injected, r.pid, r.outcome, r.r.kind, r.stage, r.reason, r.rollbackConfirmed, r.attempted,
			r.entered, r.granted, r.acquired, r.begun, r.prepared, r.held, r.commitStart, r.commitEnd, r.finished, r.r.acquire.Nanoseconds(), r.r.begin.Nanoseconds(), r.r.prepare.Nanoseconds(), r.r.hold.Nanoseconds(), r.r.commit.Nanoseconds(), r.remainingCommit, r.deadlineNS, r.scheduledNS, r.gateEndNS, r.admitted, r.readback)
	}
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("A2.6 calibration raw destination missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, name+"-"+source+".csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A26 calibration_case=%s source=%s offered=%d ack=%d slot=%d deadline=%d budget=%d waterline=%d snapshot_high=%d defer=%d unknown=%d confirmed_no_ack=%d error=%d client_drop=%d persisted=%d confirmed_acquire=(%s) confirmed_prepare_including_hold=(%s) confirmed_commit=(%s) incomplete_commit=(%s) confirmed_wait=(%s) sha256=%x",
		name, source, len(records), counts["ack"], counts["slot"], counts["deadline"], counts["budget"], counts["waterline"], counts["snapshot_high"], counts["defer"], counts["unknown"], counts["confirmed_no_ack"], counts["error"], counts["client_drop"], len(persisted), a24Latency(t, acquire), a24Latency(t, prep), a24Latency(t, commit), a24Latency(t, incomplete), a24Latency(t, wait), sha256.Sum256(data))
	return persisted
}
