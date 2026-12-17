package notifications

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Test-only bounded server settings for the fixed E1 writer. Neither
// values nor the extra setting round trips are production recommendations.
const a26ServerMargin = 20 * time.Millisecond
const a26ServerLockCap = 40 * time.Millisecond

var errA26ServerBudget = errors.New("A2.6 insufficient server statement budget")

type a26ServerErrorRow struct {
	err error
}

func (r a26ServerErrorRow) Scan(...any) error { return r.err }

// E1 uses only Exec and QueryRow. Each call gets a fresh *remaining*
// budget, never a fresh phase deadline. This is not a general pgx.Tx
// adapter for batch, copy, nested transactions or other production writers.
type a26ServerTx struct {
	pgx.Tx
	lockOriginal, stmtOriginal   string
	armed                        int
	mode                         string
	checked, reused              int
	installedLock, installedStmt int64
	lockCap                      time.Duration
	cost                         *a26R2Cost
}

func a26ServerNew(ctx context.Context, tx pgx.Tx) (*a26ServerTx, error) {
	return a26ServerNewMode(ctx, tx, "", 0, nil)
}

func a26ServerNewMode(ctx context.Context, tx pgx.Tx, mode string, lockCap time.Duration, cost *a26R2Cost) (*a26ServerTx, error) {
	s := &a26ServerTx{Tx: tx, mode: mode, lockCap: lockCap, cost: cost}
	if mode == "compact" {
		// Capture the actual original values in the first arm statement.
		return s, nil
	}
	at := time.Now()
	err := tx.QueryRow(ctx, "SELECT current_setting('lock_timeout'), current_setting('statement_timeout')").Scan(&s.lockOriginal, &s.stmtOriginal)
	if cost != nil {
		cost.readNS += time.Since(at).Nanoseconds()
		cost.calls++
	}
	return s, err
}

func a26ServerMillis(ctx context.Context, now time.Time) (int64, int64, error) {
	return a26ServerMillisCap(ctx, now, a26ServerLockCap)
}

func a26ServerMillisCap(ctx context.Context, now time.Time, cap time.Duration) (int64, int64, error) {
	d, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil {
		return 0, 0, errA26ServerBudget
	}
	// Leave one margin for installing settings and one for the server
	// error response. A delayed network/server can still lose the race.
	stmt := (d.Sub(now) - 2*a26ServerMargin).Milliseconds()
	if stmt < 2 {
		return 0, 0, errA26ServerBudget
	}
	lock := min(cap.Milliseconds(), stmt/2)
	if lock < 1 || lock >= stmt {
		return 0, 0, errA26ServerBudget
	}
	return lock, stmt, nil
}

func (s *a26ServerTx) arm(ctx context.Context) error {
	s.checked++
	if s.mode == "plain" {
		return ctx.Err()
	}
	now := time.Now()
	cap := s.lockCap
	if cap == 0 {
		cap = a26ServerLockCap
	}
	lock, stmt, err := a26ServerMillisCap(ctx, now, cap)
	if err != nil {
		return err
	}
	if s.mode == "reuse" || s.mode == "compact" {
		if a26F3Reusable(s.installedLock, s.installedStmt, lock, stmt) && a26BEnough(ctx, time.Now(), time.Duration(s.installedStmt)*time.Millisecond+a26ServerMargin) {
			s.reused++
			return nil
		}
		lock, stmt = a26F3Quantize(lock, stmt)
	}
	at := time.Now()
	if s.mode == "compact" {
		err = a26R2Install(ctx, s, lock, stmt)
	} else {
		_, err = s.Tx.Exec(ctx, "SELECT set_config('lock_timeout',$1,true),set_config('statement_timeout',$2,true)",
			strconv.FormatInt(lock, 10)+"ms", strconv.FormatInt(stmt, 10)+"ms")
	}
	if s.cost != nil {
		s.cost.armNS += time.Since(at).Nanoseconds()
		s.cost.calls++
	}
	if err != nil {
		return err
	}
	s.armed++
	s.installedLock, s.installedStmt = lock, stmt
	if time.Since(now) > a26ServerMargin || !a26BEnough(ctx, time.Now(), time.Duration(stmt)*time.Millisecond+a26ServerMargin) {
		return errA26ServerBudget
	}
	return nil
}

func (s *a26ServerTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if err := s.arm(ctx); err != nil {
		return pgconn.CommandTag{}, err
	}
	return s.Tx.Exec(ctx, sql, args...)
}

func (s *a26ServerTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if err := s.arm(ctx); err != nil {
		return a26ServerErrorRow{err}
	}
	return s.Tx.QueryRow(ctx, sql, args...)
}

func (s *a26ServerTx) restore(ctx context.Context) error {
	at := time.Now()
	if s.cost != nil {
		defer func() { s.cost.restoreNS += time.Since(at).Nanoseconds() }()
	}
	if s.mode == "compact" {
		if s.cost != nil {
			s.cost.calls++
		}
		return a26R2Restore(ctx, s)
	}
	// Remove the short preparation limits before entering COMMIT.
	// Restore the actual previous values, not a hard-coded zero.
	if s.cost != nil {
		s.cost.calls++
	}
	_, err := s.Tx.Exec(ctx, "SELECT set_config('lock_timeout',$1,true),set_config('statement_timeout',$2,true)", s.lockOriginal, s.stmtOriginal)
	if err != nil {
		return err
	}
	var lock, stmt string
	if s.cost != nil {
		s.cost.calls++
	}
	if err := s.Tx.QueryRow(ctx, "SELECT current_setting('lock_timeout'), current_setting('statement_timeout')").Scan(&lock, &stmt); err != nil {
		return err
	}
	if lock != s.lockOriginal || stmt != s.stmtOriginal {
		return errors.New("A2.6 server limits not restored")
	}
	return nil
}

type a26ServerResult struct {
	outcome, stage, reason, state                               string
	pid                                                         uint32
	armed                                                       int
	rollback, attempted, ack, phaseLive, restored, sessionClean bool
	elapsed                                                     time.Duration
	checked, reused                                             int
	prepareElapsed, commitElapsed                               time.Duration
}

func a26ServerState(err error) string {
	var p *pgconn.PgError
	if errors.As(err, &p) {
		return p.Code
	}
	return ""
}

func a26ServerCleanup(tx pgx.Tx) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	return tx.Rollback(ctx) == nil
}

func a26ServerSession(c *pgxpool.Conn, s *a26ServerTx) (clean bool) {
	at := time.Now()
	defer func() {
		if s.cost != nil {
			s.cost.sessionNS += time.Since(at).Nanoseconds()
		}
		if s.mode == "compact" && !clean {
			// Never return an unverified session to the work pool.
			closeCtx, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer stop()
			_ = c.Conn().Close(closeCtx)
		}
	}()
	if c.Conn().PgConn().TxStatus() != 'I' {
		return false
	}
	ctx, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	var lock, stmt string
	if s.cost != nil {
		s.cost.calls++
	}
	return c.QueryRow(ctx, "SELECT current_setting('lock_timeout'), current_setting('statement_timeout')").Scan(&lock, &stmt) == nil &&
		lock == s.lockOriginal && stmt == s.stmtOriginal
}

// Same absolute parent deadline. A separate cleanup context can confirm
// rollback, but never starts business work or sends a late ACK.
func a26ServerExecute(ctx context.Context, db *pgxpool.Pool, p a26BPolicy, e a2Event, after func(context.Context, *a26ServerTx) error) (r a26ServerResult) {
	return a26ServerExecuteMode(ctx, db, p, e, "dynamic", after)
}

func a26ServerExecuteMode(ctx context.Context, db *pgxpool.Pool, p a26BPolicy, e a2Event, mode string, after func(context.Context, *a26ServerTx) error) (r a26ServerResult) {
	start := time.Now()
	defer func() { r.elapsed = time.Since(start) }()
	r.outcome, r.stage, r.reason = "NOT_COMMITTED", "pre_acquire", "budget"
	if (mode != "plain" && mode != "dynamic" && mode != "reuse" && mode != "compact") || !p.valid() || !a26BEnough(ctx, time.Now(), p.acquire+p.prepare+p.commit+p.ack) {
		return
	}
	acquireCtx, stopAcquire := a26Phase(ctx, p.acquire, p.prepare+p.commit+p.ack)
	c, err := db.Acquire(acquireCtx)
	stopAcquire()
	if err != nil {
		r.stage, r.reason = "acquire", a26BErrorClass(ctx, err)
		return
	}
	defer c.Release()
	r.pid = c.Conn().PgConn().PID()
	if !a26BEnough(ctx, time.Now(), p.prepare+p.commit+p.ack) {
		r.stage = "pre_begin"
		return
	}
	phase, stopPhase := a26Phase(ctx, p.prepare, p.commit+p.ack)
	defer stopPhase()
	r.stage = "begin"
	tx, err := c.BeginTx(phase, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		r.reason = a26BErrorClass(phase, err)
		return
	}
	closed := false
	defer func() {
		if !closed {
			_ = a26ServerCleanup(tx)
		}
	}()
	prepareStart := time.Now()
	s, err := a26ServerNewMode(phase, tx, mode, 0, nil)
	defer func() {
		r.checked, r.reused = s.checked, s.reused
	}()
	abort := func(stage string, cause error) {
		r.stage, r.reason, r.state = stage, a26Error(phase, cause), a26ServerState(cause)
		if errors.Is(cause, errA26ServerBudget) {
			r.reason = "budget"
		}
		r.phaseLive = phase.Err() == nil
		r.armed = s.armed
		r.rollback = a26ServerCleanup(tx)
		closed = true
		if !r.rollback {
			r.outcome = "UNKNOWN"
			return
		}
		// Only fixture evidence on the same connection. No business SQL.
		r.sessionClean = a26ServerSession(c, s)
	}
	if err != nil {
		abort("settings", err)
		return
	}
	if err := a25EPrepare(phase, s, "webhook", []a2Event{e}); err != nil {
		abort("prepare", err)
		return
	}
	if after != nil {
		if err := after(phase, s); err != nil {
			abort("after_prepare", err)
			return
		}
	}
	if err := phase.Err(); err != nil {
		abort("pre_commit", err)
		return
	}
	if mode != "plain" {
		if err := s.restore(phase); err != nil {
			abort("restore", err)
			return
		}
		r.restored = true
	}
	r.prepareElapsed = time.Since(prepareStart)
	r.armed = s.armed
	stopPhase()
	if !a26BEnough(ctx, time.Now(), p.commit+p.ack) {
		abort("pre_commit", errA26ServerBudget)
		return
	}
	r.stage, r.attempted = "commit", true
	commitStart := time.Now()
	err = tx.Commit(ctx)
	r.commitElapsed = time.Since(commitStart)
	closed = true
	if err != nil {
		r.outcome, r.reason, r.state = "UNKNOWN", a26Error(ctx, err), a26ServerState(err)
		return
	}
	r.outcome, r.reason = "COMMITTED", "confirmed"
	r.sessionClean = a26ServerSession(c, s)
	r.ack = a26BEnough(ctx, time.Now(), p.ack) && (mode != "compact" || r.sessionClean)
	if !r.ack {
		r.reason = "confirmed_no_ack"
	}
	return
}

func TestPERFB1A292A26ServerBudgetArithmetic(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), ackBudget)
	defer stop()
	d, _ := ctx.Deadline()
	lock, stmt, err := a26ServerMillis(ctx, d.Add(-180*time.Millisecond))
	if err != nil || lock != 40 || stmt != 140 {
		t.Fatalf("A2.6 server arithmetic lock=%d stmt=%d err=%v", lock, stmt, err)
	}
	lock, stmt, err = a26ServerMillis(ctx, d.Add(-50*time.Millisecond))
	if err != nil || lock != 5 || stmt != 10 {
		t.Fatalf("A2.6 remaining server arithmetic lock=%d stmt=%d err=%v", lock, stmt, err)
	}
	if _, _, err := a26ServerMillis(ctx, d.Add(-41*time.Millisecond)); !errors.Is(err, errA26ServerBudget) {
		t.Fatal("A2.6 insufficient server budget accepted")
	}
	if _, _, err := a26ServerMillis(context.Background(), time.Now()); !errors.Is(err, errA26ServerBudget) {
		t.Fatal("A2.6 missing deadline accepted")
	}
	t.Log("A26F12 arithmetic remaining_only=PASS finite_nonzero=PASS lock_before_statement=PASS insufficient_reject=PASS")
}

func TestPERFB1A292A26ServerDeadlinePG(t *testing.T) {
	a26ServerDeadlinePG(t, "dynamic")
}

func a26ServerDeadlinePG(t *testing.T, mode string) {
	if os.Getenv("WH_PERF_292_A26F12") != "1" {
		t.Skip("explicit isolated A2.6-B2b-F1/F2 required")
	}
	perfRequireIsolation(t)
	for _, name := range []string{"resource_lock", "app_fence", "statement_after_write", "remaining_after_write", "caller_cancel_after_write", "disconnect_before_rollback", "confirmed"} {
		t.Run(name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			cfg := p.DB.Config()
			cfg.MaxConns = a2HotPool
			if cfg.ConnConfig.RuntimeParams == nil {
				cfg.ConnConfig.RuntimeParams = make(map[string]string)
			}
			// Nonzero initial limits detect a mistaken unconditional reset.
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
				t.Fatal("A2.6 F1/F2 frozen configuration mismatch")
			}
			a25ESetup(t, ctx, p, false)
			e := a2Event{1, 1, 12146, 3146}
			policy := a26BPolicy{30 * time.Millisecond, 180 * time.Millisecond, 100 * time.Millisecond, 10 * time.Millisecond}
			var holder pgx.Tx
			if name == "resource_lock" || name == "app_fence" {
				holder, err = db.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer a26ServerCleanup(holder)
				if name == "resource_lock" {
					_, err = holder.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+e.app, e.resource)
				} else {
					_, err = holder.Exec(ctx, "SELECT pg_advisory_xact_lock(292050,$1::int)", e.app)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			request, cancel := context.WithTimeout(ctx, ackBudget)
			defer cancel()
			var after func(context.Context, *a26ServerTx) error
			switch name {
			case "statement_after_write":
				after = func(c context.Context, s *a26ServerTx) error {
					_, err := s.Exec(c, "SELECT pg_sleep(1)")
					return err
				}
			case "remaining_after_write":
				after = func(c context.Context, s *a26ServerTx) error {
					d, _ := c.Deadline()
					if wait := time.Until(d.Add(-a26ServerMargin)); wait > 0 {
						time.Sleep(wait)
					}
					before := s.armed
					_, err := s.Exec(c, "SELECT 1/0")
					if s.armed != before || !errors.Is(err, errA26ServerBudget) {
						t.Fatalf("A2.6 executed SQL after budget exhausted: %v", err)
					}
					return err
				}
			case "caller_cancel_after_write":
				after = func(c context.Context, _ *a26ServerTx) error {
					cancel()
					return c.Err()
				}
			case "disconnect_before_rollback":
				after = func(_ context.Context, s *a26ServerTx) error {
					if err := s.Conn().PgConn().Conn().Close(); err != nil {
						t.Fatal(err)
					}
					return errors.New("A2.6 actual socket disconnected before rollback")
				}
			case "confirmed":
				after = func(c context.Context, s *a26ServerTx) error {
					var lock, stmt int
					err := s.QueryRow(c, "SELECT (SELECT setting::int FROM pg_settings WHERE name='lock_timeout'),(SELECT setting::int FROM pg_settings WHERE name='statement_timeout')").Scan(&lock, &stmt)
					if err == nil && (lock < 1 || lock >= stmt || stmt >= 180) {
						t.Fatal("A2.6 server settings were not finite and ordered")
					}
					return err
				}
			}
			r := a26ServerExecuteMode(request, db, policy, e, mode, after)
			if holder != nil && !a26ServerCleanup(holder) {
				t.Fatal("A2.6 holder rollback not confirmed")
			}
			want, readback, count := "NOT_COMMITTED", "absent_at_fence", 4
			if name == "disconnect_before_rollback" {
				want = "UNKNOWN"
			}
			if name == "confirmed" {
				want, readback, count = "COMMITTED", "present_at_fence", 5
			}
			if r.outcome != want || r.ack != (name == "confirmed") || r.attempted != (name == "confirmed") || r.rollback != (want == "NOT_COMMITTED") ||
				r.sessionClean != (want != "UNKNOWN") || r.restored != (want == "COMMITTED") || r.armed == 0 || r.pid == 0 {
				t.Fatalf("A2.6 F1/F2 unexpected result %+v", r)
			}
			switch name {
			case "resource_lock", "app_fence":
				if r.state != "55P03" || !r.phaseLive || r.stage != "prepare" {
					t.Fatalf("A2.6 server lock timeout did not precede client cancel: %+v", r)
				}
			case "statement_after_write":
				if r.state != "57014" || !r.phaseLive || r.stage != "after_prepare" {
					t.Fatalf("A2.6 server statement timeout did not precede client cancel: %+v", r)
				}
			case "remaining_after_write":
				if r.reason != "budget" || r.stage != "after_prepare" || !r.phaseLive {
					t.Fatalf("A2.6 remaining budget failure %+v", r)
				}
			case "caller_cancel_after_write", "disconnect_before_rollback":
				if r.stage != "after_prepare" {
					t.Fatalf("A2.6 expected staged writes before fault: %+v", r)
				}
			}
			if name != "caller_cancel_after_write" && name != "disconnect_before_rollback" && (request.Err() != nil || r.elapsed > ackBudget) {
				t.Fatalf("A2.6 expected result before parent deadline: %+v", r)
			}
			evidence, stop := context.WithTimeout(ctx, time.Second)
			got, err := a26BReadback(evidence, db, e)
			stop()
			if err != nil || got != readback {
				t.Fatalf("A2.6 readback=%s want=%s err=%v", got, readback, err)
			}
			a25ECheck(t, ctx, p, count, count, 20000)
			if db.Stat().AcquiredConns() != 0 {
				t.Fatal("A2.6 work connection leak")
			}
			t.Logf("A26F12 pg_case=%s original=%s stage=%s sqlstate=%q reason=%s pid=%d armed=%d phase_live=%t rollback_confirmed=%t commit_attempted=%t ack=%t restored_before_commit=%t same_session_clean=%t elapsed_ns=%d readback=%s exact_ledger=PASS",
				name, r.outcome, r.stage, r.state, r.reason, r.pid, r.armed, r.phaseLive, r.rollback, r.attempted, r.ack, r.restored, r.sessionClean, r.elapsed.Nanoseconds(), got)
		})
	}
}
