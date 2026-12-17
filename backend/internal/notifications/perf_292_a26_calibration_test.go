package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Nil policy is the calibration control: retain the original deadline
// with no new threshold. A non-nil policy is used only by the isolated
// phase-cutoff contracts, not by this calibration cohort.
func a26Phase(parent context.Context, cap, reserve time.Duration) (context.Context, context.CancelFunc) {
	d, ok := parent.Deadline()
	if !ok {
		return context.WithCancel(parent)
	}
	at := time.Now().Add(cap)
	if latest := d.Add(-reserve); latest.Before(at) {
		at = latest
	}
	return context.WithDeadline(parent, at)
}

type a26Calibration struct {
	r                                                                                   a25Result
	e                                                                                   a2Event
	pid                                                                                 int32
	stage, reason, outcome, readback                                                    string
	entered, granted, acquired, begun, prepared, held, commitStart, commitEnd, finished int64
	remainingCommit                                                                     int64
	deadlineNS                                                                          int64
	scheduledNS                                                                         int64
	gateEndNS                                                                           int64
	admitted                                                                            bool
	rollbackConfirmed, attempted                                                        bool
	selected                                                                            bool
}

func a26Error(ctx context.Context, err error) string {
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) {
		return "sqlstate_" + pgerr.Code
	}
	return a26BErrorClass(ctx, err)
}

func a26Measure(ctx context.Context, db *pgxpool.Pool, source string, rec *a26Calibration, origin time.Time, policy *a26BPolicy) {
	ns := func() int64 { return time.Since(origin).Nanoseconds() }
	rec.outcome, rec.stage, rec.reason = "NOT_COMMITTED", "pre_acquire", "budget"
	if d, ok := ctx.Deadline(); ok {
		rec.deadlineNS = d.Sub(origin).Nanoseconds()
	}
	defer func() { rec.finished = ns() }()
	if policy != nil && (!policy.valid() || !a26BEnough(ctx, time.Now(), policy.acquire+policy.prepare+policy.commit+policy.ack)) {
		rec.r.kind = "budget"
		return
	}
	acquireCtx, stopAcquire := context.WithCancel(ctx)
	if policy != nil {
		stopAcquire()
		acquireCtx, stopAcquire = a26Phase(ctx, policy.acquire, policy.prepare+policy.commit+policy.ack)
	}
	rec.stage = "acquire"
	at := time.Now()
	c, err := db.Acquire(acquireCtx)
	rec.r.acquire = time.Since(at)
	rec.acquired = ns()
	rec.reason = a26Error(acquireCtx, err)
	stopAcquire()
	if err != nil {
		rec.r.kind = "error"
		if rec.reason == "deadline" || rec.reason == "cancelled" {
			rec.r.kind = "deadline"
		}
		return
	}
	defer c.Release()
	rec.pid = int32(c.Conn().PgConn().PID())
	if policy != nil && !a26BEnough(ctx, time.Now(), policy.prepare+policy.commit+policy.ack) {
		rec.stage, rec.r.kind, rec.reason = "pre_begin", "budget", "remaining"
		return
	}
	prepareCtx, stopPrepare := context.WithCancel(ctx)
	if policy != nil {
		stopPrepare()
		prepareCtx, stopPrepare = a26Phase(ctx, policy.prepare, policy.commit+policy.ack)
	}
	defer stopPrepare()
	rec.stage = "begin"
	at = time.Now()
	tx, err := c.BeginTx(prepareCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	rec.r.begin = time.Since(at)
	rec.begun = ns()
	if err != nil {
		rec.reason = a26Error(prepareCtx, err)
		rec.r.kind = "error"
		if prepareCtx.Err() != nil {
			rec.r.kind = "deadline"
		}
		return
	}
	closed := false
	defer func() {
		if !closed {
			_ = a25DRollback(tx)
		}
	}()
	abort := func(kind, reason string) {
		rec.r.kind, rec.reason = kind, reason
		rec.rollbackConfirmed = a25DRollback(tx) == nil
		closed = true
		if !rec.rollbackConfirmed {
			rec.outcome, rec.r.kind, rec.reason = "UNKNOWN", "unknown", "rollback_unconfirmed_" + reason
		}
	}
	rec.stage = "prepare"
	at = time.Now()
	err = a25EPrepare(prepareCtx, tx, source, []a2Event{rec.e})
	rec.r.prepare = time.Since(at)
	rec.prepared = ns()
	if err == nil && rec.selected {
		rec.stage = "hold"
		rec.r.injected = true
		at = time.Now()
		timer := time.NewTimer(a2Hold)
		select {
		case <-timer.C:
		case <-prepareCtx.Done():
			err = prepareCtx.Err()
		}
		timer.Stop()
		rec.r.hold = time.Since(at)
		rec.held = ns()
	}
	if err == nil {
		err = prepareCtx.Err()
	}
	if err != nil {
		kind := "error"
		switch {
		case errors.Is(err, errA25EWaterline):
			kind = "waterline"
		case errors.Is(err, ErrCapacity):
			kind = "capacity"
		case prepareCtx.Err() != nil:
			kind = "deadline"
		}
		abort(kind, a26Error(prepareCtx, err))
		return
	}
	stopPrepare()
	rec.stage = "pre_commit"
	deadline, _ := ctx.Deadline()
	rec.remainingCommit = time.Until(deadline).Nanoseconds()
	if ctx.Err() != nil || (policy != nil && !a26BEnough(ctx, time.Now(), policy.commit+policy.ack)) {
		abort("budget", "remaining")
		return
	}
	// Never cancel a running COMMIT at the estimated reserve. The original
	// absolute deadline still governs; any lost result stays UNKNOWN.
	rec.stage, rec.attempted = "commit", true
	rec.commitStart = ns()
	at = time.Now()
	err = tx.Commit(ctx)
	rec.r.commit = time.Since(at)
	rec.commitEnd = ns()
	closed = true
	if err != nil {
		rec.outcome, rec.r.kind, rec.reason = "UNKNOWN", "unknown", a26Error(ctx, err)
		return
	}
	rec.outcome, rec.r.kind, rec.reason = "COMMITTED", "ack", "confirmed"
	if ctx.Err() != nil || (policy != nil && !a26BEnough(ctx, time.Now(), policy.ack)) {
		rec.r.kind, rec.reason = "confirmed_no_ack", "late_confirmation"
	}
}

func a26CalibrationRequest(ctx context.Context, db *pgxpool.Pool, gate *a25CGate, rec *a26Calibration, origin time.Time) {
	rec.entered = time.Since(origin).Nanoseconds()
	if d, ok := ctx.Deadline(); ok {
		rec.deadlineNS = d.Sub(origin).Nanoseconds()
	}
	rec.outcome, rec.stage = "NOT_COMMITTED", "gate"
	w, err := gate.join(ctx, rec.e.bucket, uint8(1<<(rec.e.bucket-1)))
	var release func()
	if err == nil {
		rec.admitted = true
		release, err = gate.wait(ctx, w)
	}
	rec.gateEndNS = time.Since(origin).Nanoseconds()
	rec.r.queue = time.Duration(rec.gateEndNS - rec.entered)
	if err == nil {
		rec.granted = rec.gateEndNS
	}
	if err != nil {
		rec.r.kind, rec.reason = "error", a26Error(ctx, err)
		if errors.Is(err, errA24IngressFull) {
			rec.r.kind, rec.reason = "slot", "full"
		} else if ctx.Err() != nil {
			rec.r.kind = "deadline"
		}
	} else {
		a26Measure(ctx, db, "webhook", rec, origin, nil)
		release()
	}
	rec.finished = time.Since(origin).Nanoseconds()
	rec.r.elapsed = time.Duration(rec.finished - rec.entered)
	rec.r.overBudget = rec.r.elapsed > ackBudget
	if rec.r.kind == "ack" && rec.r.overBudget {
		rec.r.kind, rec.reason = "confirmed_no_ack", "late_release"
	}
}

func a26CalibrationBackground(ctx context.Context, db *pgxpool.Pool, origin time.Time, mixed bool, done chan<- []a26Calibration) {
	var records []a26Calibration
	if mixed {
		for i := 0; i < 30; i++ {
			scheduled := origin.Add(500*time.Millisecond + time.Duration(i)*time.Second)
			if wait := time.Until(scheduled); wait > 0 {
				time.Sleep(wait)
			}
			r := a26Calibration{e: a2Event{1, 1 + i%2, 20000 + i, 1}, entered: time.Since(origin).Nanoseconds(), scheduledNS: scheduled.Sub(origin).Nanoseconds()}
			request, cancel := context.WithTimeout(ctx, ackBudget)
			a26Measure(request, db, "replay", &r, origin, nil)
			cancel()
			r.r.elapsed = time.Duration(r.finished - r.entered)
			r.r.overBudget = r.r.elapsed > ackBudget
			if r.r.kind == "ack" && r.r.overBudget {
				r.r.kind, r.reason = "confirmed_no_ack", "late_release"
			}
			records = append(records, r)
		}
	}
	done <- records
}

func a26CalibrationSave(t *testing.T, ctx context.Context, db *pgxpool.Pool, name, source string, records []a26Calibration) []a2Event {
	t.Helper()
	var raw bytes.Buffer
	raw.WriteString("index,app,bucket,resource,event,selected,injected,pid,original,result,stage,reason,rollback_confirmed,commit_attempted,entered_ns,granted_ns,acquire_end_ns,begin_end_ns,prepare_end_ns,hold_end_ns,commit_start_ns,commit_end_ns,finished_ns,acquire_ns,begin_ns,prepare_ns,hold_ns,commit_ns,remaining_commit_ns,deadline_ns,scheduled_ns,gate_end_ns,admitted,readback\n")
	var persisted []a2Event
	counts := make(map[string]int)
	var acquire, prep, commit, incomplete, wait []int64
	for i := range records {
		r := &records[i]
		r.readback = "not_required"
		if r.outcome == "UNKNOWN" || r.r.kind == "confirmed_no_ack" {
			evidence, stop := context.WithTimeout(ctx, time.Second)
			got, err := a26BReadback(evidence, db, r.e)
			stop()
			r.readback = got
			if err != nil || (r.outcome == "COMMITTED" && got != "present_at_fence") {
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
		safe := r.r.kind == "ack" || r.r.kind == "deadline" || r.r.kind == "budget" || (source == "foreground" && r.r.kind == "slot") || (source == "background" && r.r.kind == "waterline")
		if !safe || r.outcome == "UNKNOWN" || (r.r.kind == "ack" && (r.r.overBudget || r.outcome != "COMMITTED" || !r.attempted)) {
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
	t.Logf("A26 calibration_case=%s source=%s offered=%d ack=%d slot=%d deadline=%d budget=%d waterline=%d unknown=%d confirmed_no_ack=%d error=%d client_drop=%d persisted=%d confirmed_acquire=(%s) confirmed_prepare_including_hold=(%s) confirmed_commit=(%s) incomplete_commit=(%s) confirmed_wait=(%s) sha256=%x",
		name, source, len(records), counts["ack"], counts["slot"], counts["deadline"], counts["budget"], counts["waterline"], counts["unknown"], counts["confirmed_no_ack"], counts["error"], counts["client_drop"], len(persisted), a24Latency(t, acquire), a24Latency(t, prep), a24Latency(t, commit), a24Latency(t, incomplete), a24Latency(t, wait), sha256.Sum256(data))
	return persisted
}

func TestPERFB1A292A26PhaseCutoffs(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26B2A") != "1" {
		t.Skip("explicit isolated A2.6-B2a required")
	}
	perfRequireIsolation(t)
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
		t.Fatal("A2.6 phase fixture configuration mismatch")
	}
	a25ESetup(t, ctx, p, false)
	policy := a26BPolicy{30 * time.Millisecond, 60 * time.Millisecond, 100 * time.Millisecond, 10 * time.Millisecond}
	boundary, stopBoundary := context.WithTimeout(ctx, ackBudget)
	defer stopBoundary()
	parentDeadline, _ := boundary.Deadline()
	child, stopChild := a26Phase(boundary, 350*time.Millisecond, 170*time.Millisecond)
	childDeadline, _ := child.Deadline()
	stopChild()
	if !childDeadline.Equal(parentDeadline.Add(-170 * time.Millisecond)) || boundary.Err() != nil {
		t.Fatal("A2.6 child deadline failed remaining-reserve bound")
	}
	// Exhaust the existing four connections, then confirm the Acquire
	// child deadline fires while the original request is still live.
	func() {
		var held []*pgxpool.Conn
		defer func() {
			for _, c := range held {
				c.Release()
			}
		}()
		for i := 0; i < a2HotPool; i++ {
			c, err := db.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, c)
		}
		origin := time.Now()
		request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
		defer stop()
		r := a26Calibration{e: a2Event{1, 1, 12146, 3146}}
		a26Measure(request, db, "webhook", &r, origin, &policy)
		if request.Err() != nil || r.stage != "acquire" || r.outcome != "NOT_COMMITTED" || r.pid != 0 || r.attempted || r.r.kind != "deadline" {
			t.Fatalf("A2.6 acquire cutoff %+v", r)
		}
		t.Logf("A26 phase_case=acquire original=%s attempted=%t elapsed_ns=%d parent_live=true", r.outcome, r.attempted, r.finished)
	}()
	e := a2Event{1, 1, 12147, 3147}
	var blocked a26Calibration
	func() {
		holder, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer a25DRollback(holder)
		if _, err := holder.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+e.app, e.resource); err != nil {
			t.Fatal(err)
		}
		origin := time.Now()
		request, stop := context.WithDeadline(ctx, origin.Add(ackBudget))
		defer stop()
		blocked = a26Calibration{e: e}
		a26Measure(request, db, "webhook", &blocked, origin, &policy)
		if blocked.stage != "prepare" || blocked.attempted || (blocked.outcome != "NOT_COMMITTED" && blocked.outcome != "UNKNOWN") || blocked.r.prepare < 20*time.Millisecond {
			t.Fatalf("A2.6 blocked prepare cutoff %+v", blocked)
		}
		if blocked.outcome == "NOT_COMMITTED" && !blocked.rollbackConfirmed {
			t.Fatal("A2.6 unconfirmed rollback called NOT_COMMITTED")
		}
	}()
	evidence, stop := context.WithTimeout(ctx, time.Second)
	got, err := a26BReadback(evidence, db, e)
	stop()
	if err != nil || got != "absent_at_fence" {
		t.Fatalf("A2.6 prepare cutoff readback %s %v", got, err)
	}
	a25ECheck(t, ctx, p, 4, 4, 20000)
	t.Logf("A26 phase_case=prepare original=%s attempted=%t rollback_confirmed=%t readback=%s prepare_ns=%d exact_ledger=PASS", blocked.outcome, blocked.attempted, blocked.rollbackConfirmed, got, blocked.r.prepare.Nanoseconds())
}
