package notifications

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errA26R1SnapshotHigh = errors.New("R1 replay snapshot above waterline")
var errA26R1FenceBusy = errors.New("R1 replay exclusive fence busy")

func a26R1ReplayScope(events []a2Event) (int, []int, error) {
	if len(events) < 1 || len(events) > 32 {
		return 0, nil, errors.New("R1 invalid replay page length")
	}
	app := events[0].app
	keys := make([]int, 0, len(events))
	for _, e := range events {
		if e.app != app || app < 1 || app > 2 || e.bucket < 1 || e.bucket > 2 || e.resource <= 0 || e.event <= 0 {
			return 0, nil, errors.New("R1 invalid replay scope")
		}
		keys = append(keys, e.resource)
	}
	slices.Sort(keys)
	return app, slices.Compact(keys), nil
}

// This exact committed snapshot can only reject/defer an attempt. A low
// snapshot does not authorize any write or advance coverage/checkpoints.
// No app advisory lock is requested on this fast-rejection path.
func a26R1Probe(ctx context.Context, db *pgxpool.Pool, events []a2Event) (int, error) {
	app, _, err := a26R1ReplayScope(events)
	if err != nil {
		return 0, err
	}
	probe, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	var active, shards int
	err = db.QueryRow(probe, "SELECT coalesce(sum(active),0)::int,count(*)::int FROM public.perf_a25e_shard WHERE app=$1", app).Scan(&active, &shards)
	if err != nil {
		return 0, err
	}
	if shards != 2 {
		return 0, errors.New("R1 missing exact shard")
	}
	if active+len(events) > 32 {
		return active, errA26R1SnapshotHigh
	}
	return active, nil
}

// Only replay is changed. Resource locks retain their original order.
// The nonblocking exclusive attempt never enters the PG waiter queue.
// Failure must unwind the whole staged page; it is not waterline denial.
func a26R1PrepareReplay(ctx context.Context, tx pgx.Tx, events []a2Event) error {
	app, keys, err := a26R1ReplayScope(events)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+app, key); err != nil {
			return err
		}
	}
	var delta [2]a25EDelta
	for _, e := range events {
		d, _, err := a25EStage(ctx, tx, "replay", e)
		if err != nil {
			return err
		}
		delta[e.bucket-1].receipts += d.receipts
		delta[e.bucket-1].active += d.active
	}
	var isolation string
	if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil {
		return err
	}
	if isolation != "read committed" {
		return errors.New("R1 requires fresh read committed snapshot")
	}
	var held bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(292050,$1::int)", app).Scan(&held); err != nil {
		return err
	}
	if !held {
		return errA26R1FenceBusy
	}
	// The original apply reacquires our own transaction lock (no new
	// conflicting wait), takes a separate fresh exact count and applies
	// the original length and hard ledger conditions. No late low locks.
	return a25EApply(ctx, tx, app, len(events), delta)
}

// R1 keeps F4's caps and server protection, but reserves expected work
// rather than all caps at the gate and the Acquire/Begin boundaries.
// For these isolated small replay pages the same conservative estimate
// is a test input; production page-size estimation is not established.
func a26R1Measure(ctx context.Context, db *pgxpool.Pool, source string, rec *a26F4Record, origin time.Time, events []a2Event) {
	a26R1MeasureMode(ctx, db, source, rec, origin, events, "reuse", nil)
}

func a26R1MeasureMode(ctx context.Context, db *pgxpool.Pool, source string, rec *a26F4Record, origin time.Time, events []a2Event, mode string, cost *a26R2Cost) {
	policy, lockCap := a26F4Policy("reuse", source)
	ns := func() int64 { return time.Since(origin).Nanoseconds() }
	rec.outcome, rec.stage, rec.reason = "NOT_COMMITTED", "pre_acquire", "budget"
	if d, ok := ctx.Deadline(); ok {
		rec.deadlineNS = d.Sub(origin).Nanoseconds()
	}
	defer func() { rec.finished = ns() }()
	if policy != nil && (!policy.valid() || !a26BEnough(ctx, time.Now(), a26R1Reserve(*policy, true))) {
		rec.r.kind = "budget"
		return
	}
	acquireCtx, stopAcquire := context.WithCancel(ctx)
	if policy != nil {
		stopAcquire()
		acquireCtx, stopAcquire = a26Phase(ctx, policy.acquire, a26R1Reserve(*policy, false))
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
	if policy != nil && !a26BEnough(ctx, time.Now(), a26R1Reserve(*policy, false)) {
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
		settings, err = a26ServerNewMode(prepareCtx, tx, mode, lockCap, cost)
		if err == nil {
			writer = settings
			defer func() { rec.checked, rec.armed, rec.reused = settings.checked, settings.armed, settings.reused }()
		}
	}
	if err == nil {
		if source == "replay" {
			err = a26R1PrepareReplay(prepareCtx, writer, events)
		} else {
			err = a25EPrepare(prepareCtx, writer, source, events)
		}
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
		case errors.Is(err, errA26R1FenceBusy):
			kind = "defer"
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
	if ctx.Err() != nil || (policy != nil && !a26BEnough(ctx, time.Now(), policy.ack)) || (mode == "compact" && !rec.clean) {
		rec.r.kind, rec.reason = "confirmed_no_ack", "late_confirmation"
	}
}
