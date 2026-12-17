package notifications

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"
)

type a26R2Cost struct {
	calls                               int
	readNS, armNS, restoreNS, sessionNS int64
}

// MATERIALIZED forces both original values to be captured before the
// outer projection invokes either volatile set_config. No session cache.
// Verify returned installed values as well as the remaining time in arm.
func a26R2Install(ctx context.Context, s *a26ServerTx, lock, stmt int64) error {
	l, q := strconv.FormatInt(lock, 10)+"ms", strconv.FormatInt(stmt, 10)+"ms"
	var gotLock, gotStmt string
	if s.lockOriginal == "" || s.stmtOriginal == "" {
		err := s.Tx.QueryRow(ctx, `WITH original AS MATERIALIZED (
			SELECT current_setting('lock_timeout') AS old_lock, current_setting('statement_timeout') AS old_stmt
		) SELECT old_lock, old_stmt, set_config('lock_timeout',$1,true), set_config('statement_timeout',$2,true)
		FROM original`, l, q).Scan(&s.lockOriginal, &s.stmtOriginal, &gotLock, &gotStmt)
		if err != nil {
			return err
		}
	} else {
		if err := s.Tx.QueryRow(ctx, "SELECT set_config('lock_timeout',$1,true),set_config('statement_timeout',$2,true)", l, q).Scan(&gotLock, &gotStmt); err != nil {
			return err
		}
	}
	if s.lockOriginal == "" || s.stmtOriginal == "" || gotLock != l || gotStmt != q {
		return errors.New("R2 server timeout installation unverified")
	}
	return nil
}

func a26R2Restore(ctx context.Context, s *a26ServerTx) error {
	if s.lockOriginal == "" || s.stmtOriginal == "" {
		return errors.New("R2 original server settings unknown")
	}
	var lock, stmt string
	if err := s.Tx.QueryRow(ctx, "SELECT set_config('lock_timeout',$1,true),set_config('statement_timeout',$2,true)", s.lockOriginal, s.stmtOriginal).Scan(&lock, &stmt); err != nil {
		return err
	}
	if lock != s.lockOriginal || stmt != s.stmtOriginal {
		return errors.New("R2 server timeout restore unverified")
	}
	return nil
}

func TestPERFB1A292A26R2CompactPG(t *testing.T) {
	a26ServerDeadlinePG(t, "compact")
}

func TestPERFB1A292A26R2Settings(t *testing.T) {
	if os.Getenv("WH_PERF_292_A26R2") != "1" {
		t.Skip("explicit isolated R2 required")
	}
	perfRequireIsolation(t)
	ctx, _, db := a26R1Fixture(t)
	c, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Release()
	for _, pair := range [][2]string{{"7s", "9s"}, {"123ms", "2s"}, {"0", "0"}} {
		if _, err := c.Exec(ctx, "SELECT set_config('lock_timeout',$1,false),set_config('statement_timeout',$2,false)", pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
		phase, stop := context.WithTimeout(ctx, 180*time.Millisecond)
		tx, err := c.Begin(phase)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		func() {
			defer stop()
			defer a26ServerCleanup(tx)
			cost := &a26R2Cost{}
			s, err := a26ServerNewMode(phase, tx, "compact", 40*time.Millisecond, cost)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Exec(phase, "SELECT 1"); err != nil {
				t.Fatal(err)
			}
			if s.lockOriginal != pair[0] || s.stmtOriginal != pair[1] || s.armed != 1 {
				t.Fatalf("R2 first capture got %q/%q armed=%d want=%v", s.lockOriginal, s.stmtOriginal, s.armed, pair)
			}
			time.Sleep(20 * time.Millisecond)
			if _, err := s.Exec(phase, "SELECT 1"); err != nil {
				t.Fatal(err)
			}
			if s.armed < 2 || s.lockOriginal != pair[0] || s.stmtOriginal != pair[1] {
				t.Fatal("R2 rearm replaced original settings")
			}
			if err := s.restore(phase); err != nil {
				t.Fatal(err)
			}
			// Independent test observation; not part of optimized restore.
			var lock, stmt string
			if err := tx.QueryRow(phase, "SELECT current_setting('lock_timeout'), current_setting('statement_timeout')").Scan(&lock, &stmt); err != nil || lock != pair[0] || stmt != pair[1] {
				t.Fatalf("R2 actual precommit settings %q/%q err=%v", lock, stmt, err)
			}
			if err := tx.Commit(phase); err != nil {
				t.Fatal(err)
			}
			if !a26ServerSession(c, s) || cost.calls != s.armed+2 {
				t.Fatalf("R2 settings session check or call accounting %+v", cost)
			}
		}()
	}
	// A confirmed outcome does not excuse returning a dirty session.
	if _, err := c.Exec(ctx, "SELECT set_config('lock_timeout','11ms',false)"); err != nil {
		t.Fatal(err)
	}
	if a26ServerSession(c, &a26ServerTx{mode: "compact", lockOriginal: "0", stmtOriginal: "0"}) || !c.Conn().IsClosed() {
		t.Fatal("R2 unverified connection was not closed")
	}
	t.Log("A26R2 settings original_capture=PASS rearm_preserves_original=PASS actual_restore=PASS same_connection=PASS dirty_connection_closed=PASS")
}
