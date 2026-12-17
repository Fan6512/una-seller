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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Frozen experiment values, not production defaults. Background pages
// may wait for a hot writer; their independent budget retains app32.
func a26F4Policy(mode, source string) (*a26BPolicy, time.Duration) {
	if mode == "control" {
		return nil, 0
	}
	if mode != "reuse" {
		panic("invalid F4 mode")
	}
	if source == "replay" {
		return &a26BPolicy{25 * time.Millisecond, 230 * time.Millisecond, 120 * time.Millisecond, 10 * time.Millisecond}, 100 * time.Millisecond
	}
	return &a26BPolicy{25 * time.Millisecond, 140 * time.Millisecond, 120 * time.Millisecond, 10 * time.Millisecond}, 40 * time.Millisecond
}

type a26F4Record struct {
	a26Calibration
	checked, armed, reused int
	began, restored, clean bool
	restoreNS              int64
}

func a26F4Measure(ctx context.Context, db *pgxpool.Pool, source, mode string, rec *a26F4Record, origin time.Time, events []a2Event, pids chan<- int32) {
	policy, lockCap := a26F4Policy(mode, source)
	if pids != nil {
		defer func() { close(pids) }()
	}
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
	if pids != nil {
		pids <- rec.pid
	}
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
	rec.began = true
	closed := false
	var settings *a26ServerTx
	defer func() {
		if !closed {
			_ = a26ServerCleanup(tx)
		}
	}()
	abort := func(kind, reason string) {
		rec.r.kind, rec.reason = kind, reason
		rec.rollbackConfirmed = a26ServerCleanup(tx)
		if rec.rollbackConfirmed && settings != nil {
			rec.clean = a26ServerSession(c, settings)
		}
		closed = true
		if !rec.rollbackConfirmed {
			rec.outcome, rec.r.kind, rec.reason = "UNKNOWN", "unknown", "rollback_unconfirmed_"+reason
		}
	}
	rec.stage = "prepare"
	at = time.Now()
	var writer pgx.Tx = tx
	if policy != nil {
		settings, err = a26ServerNew(prepareCtx, tx)
		if err == nil {
			settings.mode, settings.lockCap = "reuse", lockCap
			writer = settings
			defer func() { rec.checked, rec.armed, rec.reused = settings.checked, settings.armed, settings.reused }()
		}
	}
	if err == nil {
		err = a25EPrepare(prepareCtx, writer, source, events)
	}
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
		case errors.Is(err, errA26ServerBudget):
			kind = "budget"
		case prepareCtx.Err() != nil || a26ServerState(err) == "55P03" || a26ServerState(err) == "57014":
			kind = "deadline"
		}
		abort(kind, a26Error(prepareCtx, err))
		return
	}
	if settings != nil {
		rec.stage = "restore"
		at := time.Now()
		err := settings.restore(prepareCtx)
		rec.restoreNS = time.Since(at).Nanoseconds()
		rec.r.prepare += time.Duration(rec.restoreNS)
		if err != nil {
			kind := "error"
			if prepareCtx.Err() != nil || a26ServerState(err) == "55P03" || a26ServerState(err) == "57014" {
				kind = "deadline"
			}
			abort(kind, a26Error(prepareCtx, err))
			return
		}
		rec.restored = true
	}
	if err := prepareCtx.Err(); err != nil {
		abort("deadline", a26Error(prepareCtx, err))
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
	if settings != nil {
		rec.clean = a26ServerSession(c, settings)
	}
	if ctx.Err() != nil || (policy != nil && !a26BEnough(ctx, time.Now(), policy.ack)) {
		rec.r.kind, rec.reason = "confirmed_no_ack", "late_confirmation"
	}
}

func a26F4Request(ctx context.Context, db *pgxpool.Pool, gate *a25CGate, rec *a26F4Record, origin time.Time, mode string) {
	rec.entered = time.Since(origin).Nanoseconds()
	if d, ok := ctx.Deadline(); ok {
		rec.deadlineNS = d.Sub(origin).Nanoseconds()
	}
	rec.outcome, rec.stage = "NOT_COMMITTED", "gate"
	waitCtx := ctx
	if p, _ := a26F4Policy(mode, "webhook"); p != nil {
		d, _ := ctx.Deadline()
		child, cancel := context.WithDeadline(ctx, d.Add(-(p.acquire + p.prepare + p.commit + p.ack)))
		defer cancel()
		waitCtx = child
	}
	w, err := gate.join(waitCtx, rec.e.bucket, uint8(1<<(rec.e.bucket-1)))
	var release func()
	if err == nil {
		rec.admitted = true
		release, err = gate.wait(waitCtx, w)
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
		} else if waitCtx.Err() != nil {
			rec.r.kind, rec.reason = "budget", "gate_reserve"
		}
	} else {
		a26F4Measure(ctx, db, "webhook", mode, rec, origin, []a2Event{rec.e}, nil)
		release()
	}
	rec.finished = time.Since(origin).Nanoseconds()
	rec.r.elapsed = time.Duration(rec.finished - rec.entered)
	rec.r.overBudget = rec.r.elapsed > ackBudget || rec.finished > rec.deadlineNS
	if rec.r.kind == "ack" && rec.r.overBudget {
		rec.r.kind, rec.reason = "confirmed_no_ack", "late_release"
	}
}

func a26F4Background(ctx context.Context, db *pgxpool.Pool, origin time.Time, mixed bool, mode string, done chan<- []a26F4Record) {
	var records []a26F4Record
	if mixed {
		for i := 0; i < 30; i++ {
			scheduled := origin.Add(500*time.Millisecond + time.Duration(i)*time.Second)
			if wait := time.Until(scheduled); wait > 0 {
				time.Sleep(wait)
			}
			r := a26F4Record{a26Calibration: a26Calibration{e: a2Event{1, 1 + i%2, 20000 + i, 1}, entered: time.Since(origin).Nanoseconds(), scheduledNS: scheduled.Sub(origin).Nanoseconds()}}
			request, cancel := context.WithTimeout(ctx, ackBudget)
			a26F4Measure(request, db, "replay", mode, &r, origin, []a2Event{r.e}, nil)
			cancel()
			r.r.elapsed = time.Duration(r.finished - r.entered)
			r.r.overBudget = r.r.elapsed > ackBudget || r.finished > r.deadlineNS
			if r.r.kind == "ack" && r.r.overBudget {
				r.r.kind, r.reason = "confirmed_no_ack", "late_release"
			}
			records = append(records, r)
		}
	}
	done <- records
}

type a26F4Stats struct {
	offered, rejected, ack, injected [2]int
	p99                              [2]time.Duration
	backgroundBad                    int
}

func a26F4Save(t *testing.T, ctx context.Context, db *pgxpool.Pool, name, source, mode string, records []a26F4Record) ([]a2Event, a26F4Stats) {
	t.Helper()
	plain := make([]a26Calibration, len(records))
	var raw bytes.Buffer
	raw.WriteString("index,app,bucket,resource,event,checked,armed,reused,began,restored,session_clean,restore_ns\n")
	var stats a26F4Stats
	var lat [2][]time.Duration
	for i, r := range records {
		plain[i] = r.a26Calibration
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
		if source == "background" && r.r.kind != "ack" && r.r.kind != "waterline" {
			stats.backgroundBad++
		}
		if r.began && r.outcome == "NOT_COMMITTED" && !r.rollbackConfirmed {
			t.Errorf("F4 unconfirmed rollback index=%d", i)
		}
		if mode == "reuse" && (r.armed+r.reused > r.checked || (r.outcome == "COMMITTED" && (!r.restored || !r.clean || r.armed == 0 || r.armed+r.reused != r.checked)) || (r.rollbackConfirmed && !r.clean)) {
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
	persisted := a26CalibrationSave(t, ctx, db, name, source, plain)
	return persisted, stats
}
