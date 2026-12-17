package notifications

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A2.6-B1 is an isolated contract, not production tuning. Budgets below
// are test inputs only; B2 must measure and pre-register policy values.
type a26BPolicy struct {
	acquire, prepare, commit, ack time.Duration
}

func (p a26BPolicy) valid() bool {
	for _, d := range []time.Duration{p.acquire, p.prepare, p.commit, p.ack} {
		if d <= 0 || d >= ackBudget {
			return false
		}
	}
	return p.acquire+p.prepare+p.commit+p.ack < ackBudget
}

func a26BEnough(ctx context.Context, now time.Time, need time.Duration) bool {
	deadline, ok := ctx.Deadline()
	return ok && ctx.Err() == nil && need > 0 && deadline.Sub(now) >= need
}

// Wait only until the latest safe execution start, not the full request
// deadline. A grant is rechecked against the original absolute deadline.
func a26BGrant(ctx context.Context, gate *a25CGate, bucket int, mask uint8, p a26BPolicy) (func(), error) {
	deadline, ok := ctx.Deadline()
	need := p.acquire + p.prepare + p.commit + p.ack
	if !ok || !p.valid() || !a26BEnough(ctx, time.Now(), need) {
		return nil, errA26BBudget
	}
	wait, cancel := context.WithDeadline(ctx, deadline.Add(-need))
	defer cancel()
	w, err := gate.join(wait, bucket, mask)
	if err != nil {
		return nil, err
	}
	release, err := gate.wait(wait, w)
	if err != nil {
		return nil, err
	}
	if !a26BEnough(ctx, time.Now(), need) {
		release()
		return nil, errA26BBudget
	}
	return release, nil
}

var errA26BBudget = errors.New("A2.6 insufficient remaining execution budget")

type a26BConnection interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

type a26BOpen func(context.Context) (a26BConnection, func(), int32, error)

type a26BResult struct {
	outcome, stage, reason                                               string
	pid                                                                  int32
	ack, commitAttempted                                                 bool
	rollbackConfirmed                                                    bool
	acquire, begin, prepare, commit                                      time.Duration
	startNS, prepareNS, commitNS, endNS                                  int64
	remainingBeforeAcquire, remainingAfterAcquire, remainingBeforeCommit time.Duration
}

func a26BPoolOpen(db *pgxpool.Pool) a26BOpen {
	return func(ctx context.Context) (a26BConnection, func(), int32, error) {
		c, err := db.Acquire(ctx)
		if err != nil {
			return nil, nil, 0, err
		}
		return c, c.Release, int32(c.Conn().PgConn().PID()), nil
	}
}

func a26BErrorClass(ctx context.Context, err error) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "error"
	}
}

// Each phase inherits the SAME request deadline. Cleanup can outlive
// the deadline but never produces an ACK or releases a slot early.
// Hooks are only deterministic fault/hold inputs for this fixture.
func a26BExecute(ctx context.Context, origin time.Time, open a26BOpen, p a26BPolicy, e a2Event, beforeCommit func(context.Context)) (r a26BResult) {
	r.outcome, r.stage, r.reason = "NOT_COMMITTED", "pre_acquire", "budget"
	r.startNS = time.Since(origin).Nanoseconds()
	defer func() { r.endNS = time.Since(origin).Nanoseconds() }()
	deadline, ok := ctx.Deadline()
	if !ok || !p.valid() {
		return
	}
	r.remainingBeforeAcquire = time.Until(deadline)
	if !a26BEnough(ctx, time.Now(), p.acquire+p.prepare+p.commit+p.ack) {
		return
	}
	start := time.Now()
	conn, release, pid, err := open(ctx)
	r.acquire = time.Since(start)
	r.pid = pid
	if err != nil {
		r.stage, r.reason = "acquire", a26BErrorClass(ctx, err)
		return
	}
	defer release()
	r.stage = "pre_begin"
	r.remainingAfterAcquire = time.Until(deadline)
	if !a26BEnough(ctx, time.Now(), p.prepare+p.commit+p.ack) {
		return
	}
	start = time.Now()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	r.begin = time.Since(start)
	if err != nil {
		r.stage, r.reason = "begin", a26BErrorClass(ctx, err)
		return
	}
	closed := false
	defer func() {
		if !closed {
			_ = a25DRollback(tx)
		}
	}()
	abort := func(stage, reason string) {
		r.stage, r.reason = stage, reason
		err := a25DRollback(tx)
		closed = true
		r.rollbackConfirmed = err == nil
		if err != nil {
			r.outcome, r.reason = "UNKNOWN", "rollback_unconfirmed"
		}
	}
	if !a26BEnough(ctx, time.Now(), p.prepare+p.commit+p.ack) {
		abort("pre_prepare", "budget")
		return
	}
	r.prepareNS = time.Since(origin).Nanoseconds()
	start = time.Now()
	err = a25EPrepare(ctx, tx, "webhook", []a2Event{e})
	r.prepare = time.Since(start)
	if err != nil {
		abort("prepare", a26BErrorClass(ctx, err))
		return
	}
	if beforeCommit != nil {
		beforeCommit(ctx)
	}
	r.remainingBeforeCommit = time.Until(deadline)
	if !a26BEnough(ctx, time.Now(), p.commit+p.ack) {
		abort("pre_commit", "budget")
		return
	}
	r.stage = "commit"
	r.commitAttempted = true
	r.commitNS = time.Since(origin).Nanoseconds()
	start = time.Now()
	err = tx.Commit(ctx)
	r.commit = time.Since(start)
	closed = true
	if err != nil {
		r.outcome, r.reason = "UNKNOWN", a26BErrorClass(ctx, err)
		return
	}
	r.outcome, r.reason = "COMMITTED", "confirmed"
	// The actual HTTP write is not part of this fixture. This is only
	// the eligibility decision; no late result is turned into an ACK.
	r.ack = a26BEnough(ctx, time.Now(), p.ack)
	if !r.ack {
		r.reason = "confirmed_no_ack"
	}
	return
}

// Independent non-work-pool connection, fresh snapshot after acquiring
// the exact synthetic identity fence. This evidence cannot change r.
func a26BReadback(ctx context.Context, db *pgxpool.Pool, e a2Event) (string, error) {
	c, err := pgx.ConnectConfig(ctx, db.Config().ConnConfig.Copy())
	if err != nil {
		return "readback_failed", err
	}
	defer c.Close(context.Background())
	found := false
	err = pgx.BeginTxFunc(ctx, c, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+e.app, e.resource); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.perf_a2_receipt r JOIN public.perf_a2_job j USING(app,resource,bucket)
			WHERE r.app=$1 AND r.bucket=$2 AND r.resource=$3 AND r.event=$4 AND j.generation>=1)`, e.app, e.bucket, e.resource, e.event).Scan(&found)
	})
	if err != nil {
		return "readback_failed", err
	}
	if found {
		return "present_at_fence", nil
	}
	return "absent_at_fence", nil
}

func TestPERFB1A292A26BudgetGate(t *testing.T) {
	p := a26BPolicy{10 * time.Millisecond, 20 * time.Millisecond, 100 * time.Millisecond, 10 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), ackBudget)
	defer cancel()
	d, _ := ctx.Deadline()
	if !p.valid() || !a26BEnough(ctx, d.Add(-140*time.Millisecond), 140*time.Millisecond) ||
		a26BEnough(ctx, d.Add(-140*time.Millisecond+time.Nanosecond), 140*time.Millisecond) ||
		a26BEnough(context.Background(), time.Now(), time.Millisecond) || (a26BPolicy{}).valid() {
		t.Fatal("A2.6 budget arithmetic")
	}
	g := &a25CGate{}
	leader, err := a26BGrant(ctx, g, 1, 1, p)
	if err != nil {
		t.Fatal(err)
	}
	defer leader()
	short, stop := context.WithTimeout(context.Background(), 190*time.Millisecond)
	defer stop()
	release, err := a26BGrant(short, g, 1, 1, p)
	if err == nil || release != nil || short.Err() != nil {
		t.Fatalf("A2.6 queue did not exit before full deadline: %v", err)
	}
	a25CState(t, g, 1, 1)
	leader()
	a25CState(t, g, 0, 0)
	t.Log("A26B gate absolute_deadline=PASS early_queue_cutoff=PASS no_early_acquire=PASS slot_release=PASS")
}

func TestPERFB1A292A26BudgetPG(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26B1") != "1" {
		t.Skip("explicit isolated #292-A2.6-B1 required")
	}
	perfRequireIsolation(t)
	for _, name := range []string{"pre_acquire", "pre_begin", "pre_commit", "confirmed", "commit_before", "commit_after"} {
		t.Run(name, func(t *testing.T) {
			ctx, inbox := testDatabase(t)
			cfg := inbox.DB.Config()
			cfg.MaxConns = a2HotPool
			db, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			inbox.DB.Close()
			inbox.DB = db
			t.Cleanup(func() {
				mustExec(t, ctx, inbox, "DROP TABLE IF EXISTS public.perf_a25e_shard,public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
			})
			var version int
			var fsync, commit, pages string
			if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes')").Scan(&version, &fsync, &commit, &pages); err != nil {
				t.Fatal(err)
			}
			if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || db.Config().MaxConns != 4 || ackBudget != 400*time.Millisecond {
				t.Fatal("A2.6 frozen configuration")
			}
			a25ESetup(t, ctx, inbox, false)
			e := a2Event{1, 1, 12146, 3146}
			p := a26BPolicy{10 * time.Millisecond, 20 * time.Millisecond, 100 * time.Millisecond, 10 * time.Millisecond}
			open := a26BPoolOpen(db)
			var hook func(context.Context)
			var fault *b1aCommitFaultConn
			duration := ackBudget
			expected, stage, readback := "NOT_COMMITTED", name, "absent_at_fence"
			attempt, rolled, ack := false, false, false
			waitUntil := func(c context.Context, remaining time.Duration) {
				d, _ := c.Deadline()
				if delay := time.Until(d.Add(-remaining)); delay > 0 {
					time.Sleep(delay)
				}
			}
			switch name {
			case "pre_acquire":
				duration = 30 * time.Millisecond
				open = func(context.Context) (a26BConnection, func(), int32, error) {
					t.Fatal("A2.6 insufficient budget acquired a connection")
					return nil, nil, 0, nil
				}
			case "pre_begin":
				base := open
				open = func(c context.Context) (a26BConnection, func(), int32, error) {
					conn, release, pid, err := base(c)
					if err == nil {
						waitUntil(c, 80*time.Millisecond)
					}
					return conn, release, pid, err
				}
			case "pre_commit":
				hook = func(c context.Context) { waitUntil(c, 80*time.Millisecond) }
				rolled = true
			case "confirmed":
				expected, stage, readback = "COMMITTED", "commit", "present_at_fence"
				attempt, ack = true, true
			case "commit_before", "commit_after":
				mode := "before"
				if name == "commit_after" {
					mode, readback = "after", "present_at_fence"
				}
				c, f := b1aFaultConnection(t, b1aProofFixture{t: t, ctx: ctx, p: inbox}, mode)
				fault = f
				open = func(context.Context) (a26BConnection, func(), int32, error) {
					return c, func() {}, int32(c.PgConn().PID()), nil
				}
				hook = func(context.Context) { fault.armed.Store(true) }
				expected, stage, attempt = "UNKNOWN", "commit", true
			}
			origin := time.Now()
			request, stop := context.WithDeadline(ctx, origin.Add(duration))
			r := a26BExecute(request, origin, open, p, e, hook)
			stop()
			if r.outcome != expected || r.stage != stage || r.commitAttempted != attempt || r.rollbackConfirmed != rolled || r.ack != ack {
				t.Fatalf("A2.6 unexpected outcome %+v", r)
			}
			if fault != nil && (!fault.cut.Load() || !fault.sentCommit.Load() || fault.committed.Load() != (name == "commit_after")) {
				t.Fatal("A2.6 real socket cut not observed")
			}
			evidence, done := context.WithTimeout(ctx, time.Second)
			got, err := a26BReadback(evidence, db, e)
			done()
			if err != nil || got != readback {
				t.Fatalf("A2.6 independent readback=%s expected=%s err=%v", got, readback, err)
			}
			count := 4
			if got == "present_at_fence" {
				count++
			}
			a25ECheck(t, ctx, inbox, count, count, 20000)
			if db.Stat().AcquiredConns() != 0 {
				t.Fatal("A2.6 connection leak")
			}
			t.Logf("A26B pg_case=%s original=%s stage=%s reason=%s pid=%d ack=%t commit_attempted=%t rollback_confirmed=%t readback=%s start_ns=%d prepare_start_ns=%d commit_start_ns=%d end_ns=%d acquire_ns=%d begin_ns=%d prepare_ns=%d commit_ns=%d remaining_before_acquire_ns=%d remaining_after_acquire_ns=%d remaining_before_commit_ns=%d exact_ledger=PASS",
				name, r.outcome, r.stage, r.reason, r.pid, r.ack, r.commitAttempted, r.rollbackConfirmed, got, r.startNS, r.prepareNS, r.commitNS, r.endNS, r.acquire.Nanoseconds(), r.begin.Nanoseconds(), r.prepare.Nanoseconds(), r.commit.Nanoseconds(), r.remainingBeforeAcquire.Nanoseconds(), r.remainingAfterAcquire.Nanoseconds(), r.remainingBeforeCommit.Nanoseconds())
		})
	}
}
