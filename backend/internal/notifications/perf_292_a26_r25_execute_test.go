package notifications

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func a26R25R1Request(ctx context.Context, db *pgxpool.Pool, gate *a26R1Gate, rec *a26R15Record, origin time.Time, source string, events []a2Event, mode string, id int) {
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
	w, err := gate.joinID(waitCtx, rec.e.bucket, background, id)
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
	settingMode := "reuse"
	if mode == "compact" {
		settingMode = "compact"
	}
	a26R1MeasureMode(ctx, db, source, &rec.a26F4Record, origin, events, settingMode, nil)
	if rec.r.kind == "defer" {
		rec.reason = "fence_busy"
	}
}

func a26R25Request(ctx context.Context, db *pgxpool.Pool, gate *a25CGate, r1 *a26R1Gate, rec *a26R15Record, origin time.Time, mode string, id int) {
	if mode == "r1" || mode == "compact" {
		a26R25R1Request(ctx, db, r1, rec, origin, "webhook", []a2Event{rec.e}, mode, id)
		return
	}
	a26F4Request(ctx, db, gate, &rec.a26F4Record, origin, mode)
}

func a26R25Background(ctx context.Context, db *pgxpool.Pool, gate *a26R1Gate, origin time.Time, mixed bool, mode string, done chan<- []a26R15Record) {
	var records []a26R15Record
	if mixed {
		for i := 0; i < 30; i++ {
			scheduled := origin.Add(500*time.Millisecond + time.Duration(i)*time.Second)
			if wait := time.Until(scheduled); wait > 0 {
				time.Sleep(wait)
			}
			r := a26R15Record{a26F4Record: a26F4Record{a26Calibration: a26Calibration{e: a2Event{1, 1 + i%2, 20000 + i, 1}, entered: time.Since(origin).Nanoseconds(), scheduledNS: scheduled.Sub(origin).Nanoseconds()}}}
			request, cancel := context.WithTimeout(ctx, ackBudget)
			if mode == "r1" || mode == "compact" {
				a26R25R1Request(request, db, gate, &r, origin, "replay", []a2Event{r.e}, mode, 3001+i)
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

// Both candidate arms must satisfy the same R1 persistence and fence evidence gates.
func a26R25EvidenceMode(mode string) string {
	if mode == "compact" {
		return "r1"
	}
	return mode
}
