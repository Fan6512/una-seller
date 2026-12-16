package migrations

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

// Exercise the actual embedded migration and replay on a disposable database.
// This is a schema-foundation test, not proof of runtime worker fencing.
func TestWB06E1B1EpochFoundationReplay(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("requires a disposable _test database")
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(context.Background())
	name := fmt.Sprintf("wb06e1b1_%d_test", time.Now().UnixNano())
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+ident); err != nil {
			t.Error(err)
		}
	}()
	target := cfg.Copy()
	target.ConnConfig.Database = name
	db, err := pgxpool.NewWithConfig(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.ConnectConfig(ctx, target.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	const table = "app.meli_copy_worker_epoch"
	reject := func(stmt string) {
		t.Helper()
		_, err := conn.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Fatalf("expected check violation for %s: %v", stmt, err)
		}
	}
	var initial bool
	if err := conn.QueryRow(ctx, `SELECT singleton AND epoch=0 AND maintenance
 AND contract_version=0 AND mode='off' AND pending_attempt_id IS NULL
 FROM app.meli_copy_worker_epoch`).Scan(&initial); err != nil || !initial {
		t.Fatalf("initial state not inert: %v", err)
	}
	reject("INSERT INTO " + table + "(singleton) VALUES(true)")
	reject("DELETE FROM " + table)
	reject("TRUNCATE " + table)
	reject("UPDATE " + table + " SET epoch=2")
	reject("UPDATE " + table + " SET maintenance=false")
	reject("UPDATE " + table + " SET policy_digest=repeat('a',64)")
	reject("UPDATE " + table + " SET pending_attempt_id=gen_random_uuid()")
	const takeover = `UPDATE app.meli_copy_worker_epoch SET epoch=epoch+1,
 holder_pid=pg_backend_pid(),holder_backend_start=(SELECT backend_start FROM pg_stat_activity WHERE pid=pg_backend_pid())`
	reject(takeover)
	workerSession, err := copycontrol.TryWorkerLock(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	// A different physical connection must not acquire the lock or replay
	// migrations while this session holds it.
	contender, err := pgx.ConnectConfig(ctx, target.ConnConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer contender.Close(context.Background())
	if _, err := copycontrol.TryWorkerLock(ctx, contender); !errors.Is(err, copycontrol.ErrWorkerLockBusy) {
		t.Fatalf("second session did not fail closed: %v", err)
	}
	if err := Apply(ctx, db); !errors.Is(err, copycontrol.ErrWorkerLockBusy) {
		t.Fatalf("migration did not reject live cooperating worker: %v", err)
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, workerSession); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, takeover); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET cooldown_until=clock_timestamp()+interval '1 hour',
 pending_attempt_id=gen_random_uuid(),pending_epoch=epoch,
 pending_lane='single',pending_task_id=gen_random_uuid(),pending_started_at=clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	reject("UPDATE " + table + " SET cooldown_until='-infinity'")
	reject("UPDATE " + table + " SET pending_attempt_id=gen_random_uuid()")
	reject("UPDATE " + table + " SET holder_pid=holder_pid+1")
	snapshot := func() string {
		t.Helper()
		var value string
		if err := conn.QueryRow(ctx, "SELECT to_jsonb(w)::text FROM "+table+" w").Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	var unlocked bool
	if err := conn.QueryRow(ctx, "SELECT pg_advisory_unlock($1::bigint)", copycontrol.WorkerLockKey).Scan(&unlocked); err != nil || !unlocked {
		t.Fatalf("unlock: %v", err)
	}
	if err := copycontrol.VerifyWorkerLock(ctx, conn, workerSession); !errors.Is(err, copycontrol.ErrWorkerLockLost) {
		t.Fatalf("released lock was still considered held: %v", err)
	}
	nextSession, err := copycontrol.TryWorkerLock(ctx, contender)
	if err != nil {
		t.Fatal(err)
	}
	if nextSession == workerSession {
		t.Fatal("independent session unexpectedly has the same identity")
	}
	if err := contender.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
		if after := snapshot(); after != before {
			t.Fatal("migration replay changed epoch, cooldown or pending request evidence")
		}
	}
	var ready bool
	if err := conn.QueryRow(ctx, `SELECT
 (SELECT relrowsecurity FROM pg_class WHERE oid='app.meli_copy_worker_epoch'::regclass)
 AND (SELECT count(*)=2 FROM pg_trigger WHERE tgrelid='app.meli_copy_worker_epoch'::regclass
      AND tgname IN ('meli_copy_worker_epoch_guard','meli_copy_worker_epoch_no_truncate') AND tgenabled='O')
 AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app.meli_copy_batches'::regclass
      AND conname='meli_copy_batches_control_shape' AND convalidated)
 AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='app.meli_copy_batches'::regclass
      AND tgname='meli_copy_batches_control_guard' AND tgenabled='O')`).Scan(&ready); err != nil || !ready {
		t.Fatalf("missing replayed guards: %v", err)
	}
	reject("TRUNCATE " + table)
	reject("UPDATE " + table + " SET epoch=0")

	// The foundation must never start a runtime session on its own.
	if _, err := copycontrol.AcquireWorkerSession(ctx, db, "transaction"); !errors.Is(err, copycontrol.ErrSessionMode) {
		t.Fatalf("transaction mode not rejected: %v", err)
	}
	if _, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatalf("inert migration unexpectedly permitted worker reservation: %v", err)
	}
	// Only this disposable fixture opens the version-one contract. The
	// migration and production code still leave it in maintenance.
	if _, err := conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET contract_version=$1,maintenance=false WHERE singleton`, copycontrol.WorkerContractVersion); err != nil {
		t.Fatal(err)
	}
	first, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.Verify(ctx); err != nil {
		t.Fatal(err)
	}
	oldEpoch := first.Epoch()
	if oldEpoch.Number != 2 {
		t.Fatalf("expected second epoch, got %d", oldEpoch.Number)
	}
	if _, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect); !errors.Is(err, copycontrol.ErrWorkerLockBusy) {
		t.Fatalf("second worker reservation was not rejected: %v", err)
	}
	fence := func(epoch copycontrol.Epoch, want error) {
		t.Helper()
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := copycontrol.LockEpoch(ctx, tx, epoch); !errors.Is(err, want) {
			t.Fatalf("epoch fence got %v, want %v", err, want)
		}
	}
	fence(oldEpoch, nil)
	first.Close()
	if err := first.Verify(ctx); !errors.Is(err, copycontrol.ErrWorkerLockLost) {
		t.Fatalf("closed session revived: %v", err)
	}
	fence(oldEpoch, copycontrol.ErrWorkerLockLost)
	second, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Epoch().Number != oldEpoch.Number+1 {
		t.Fatal("takeover did not advance exactly one epoch")
	}
	fence(oldEpoch, copycontrol.ErrWorkerEpochStale)
	fence(second.Epoch(), nil)
	var preserved bool
	if err := conn.QueryRow(ctx, `SELECT mode='off' AND healthy_until IS NULL
 AND pending_epoch=1 AND pending_attempt_id IS NOT NULL
 AND cooldown_until>clock_timestamp() FROM app.meli_copy_worker_epoch`).Scan(&preserved); err != nil || !preserved {
		t.Fatalf("takeover changed pending/cooldown or enabled execution: %v", err)
	}
	second.Close()
	if err := Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	fence(second.Epoch(), copycontrol.ErrWorkerEpochStale)
}
