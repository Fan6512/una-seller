package migrations

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Use actual separate logins, not SET ROLE in a superuser connection. This
// models equal copy-runtime DML privileges and BYPASSRLS, not the as-yet
// unverified production login or session affinity.
func TestWB06E1B1EqualRoleDurableSend(t *testing.T) {
	ctx, target, admin := newWB06E1B1MigrationDatabase(t)
	if err := Apply(ctx, admin); err != nil {
		t.Fatal(err)
	}
	roleName := fmt.Sprintf("wb06_send_%d", time.Now().UnixNano())
	role := pgx.Identifier{roleName}.Sanitize()
	// Disposable synthetic credential; never a production secret.
	password := roleName + "_test"
	createRoleSQL := "CREATE ROLE " + role + " LOGIN BYPASSRLS PASSWORD '" + password + "'"
	if _, err := admin.Exec(ctx, createRoleSQL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanup, "DROP OWNED BY "+role); err != nil {
			t.Error(err)
		}
		if _, err := admin.Exec(cleanup, "DROP ROLE "+role); err != nil {
			t.Error(err)
		}
	})
	grantSQL := "GRANT USAGE ON SCHEMA app TO " + role +
		"; GRANT SELECT,INSERT,UPDATE,DELETE,TRUNCATE ON app.meli_copy_worker_epoch,app.meli_copy_worker_send_receipts TO " + role +
		"; CREATE TABLE app.wb06_send_test_budget(n integer NOT NULL); INSERT INTO app.wb06_send_test_budget VALUES(0)" +
		"; GRANT SELECT,UPDATE ON app.wb06_send_test_budget TO " + role
	if _, err := admin.Exec(ctx, grantSQL); err != nil {
		t.Fatal(err)
	}
	cfg := target.Copy()
	cfg.ConnConfig.User = roleName
	cfg.ConnConfig.Password = password
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	var sameRole bool
	if err := db.QueryRow(ctx, `SELECT current_user=$1 AND session_user=$1
 AND NOT rolsuper AND rolbypassrls FROM pg_roles WHERE rolname=current_user`, roleName).Scan(&sameRole); err != nil || !sameRole {
		t.Fatalf("actual equal-role login missing: %v", err)
	}
	reject := func(stmt string) {
		t.Helper()
		_, err := db.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Fatalf("expected protected DML rejection for %s: %v", stmt, err)
		}
	}
	const table = "app.meli_copy_worker_epoch"
	reject("DELETE FROM " + table)
	reject("TRUNCATE " + table)
	reject("INSERT INTO " + table + "(singleton) VALUES(true)")
	reject("UPDATE " + table + " SET epoch=2")
	reject("UPDATE " + table + " SET policy_digest=repeat('a',64)")
	// Fixture-only explicit contract and policy publication. The migration
	// itself remains closed and no application route publishes this state.
	if _, err := db.Exec(ctx, "UPDATE "+table+" SET contract_version=1,maintenance=false"); err != nil {
		t.Fatal(err)
	}
	first, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if second, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect); !errors.Is(err, copycontrol.ErrWorkerLockBusy) {
		if second != nil {
			second.Close()
		}
		t.Fatalf("equal-role contender acquired lock: %v", err)
	}
	policy := copycontrol.ExecutionPolicy{Version: 1, Digest: strings.Repeat("a", 64), Mode: "on"}
	publish := func(s *copycontrol.WorkerSession, p copycontrol.ExecutionPolicy) {
		t.Helper()
		if _, err := db.Exec(ctx, "UPDATE "+table+" SET policy_version=$1,policy_digest=$2,mode=$3", p.Version, p.Digest, p.Mode); err != nil {
			t.Fatal(err)
		}
		if err := s.PublishHealth(ctx, p, 15*time.Second, true); err != nil {
			t.Fatal(err)
		}
		if err := s.PublishHealth(ctx, p, 15*time.Second, false); err != nil {
			t.Fatal(err)
		}
	}
	publish(first, policy)
	newID := func() string {
		t.Helper()
		var id string
		if err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	charge := func(c context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(c, "UPDATE app.wb06_send_test_budget SET n=n+1")
		return err
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT n FROM app.wb06_send_test_budget").Scan(&n); err != nil || n != want {
			t.Fatalf("budget=%d want=%d: %v", n, want, err)
		}
	}
	failedPrepare := errors.New("injected reservation rollback")
	if _, err := copycontrol.ReserveSend(ctx, db, first.Epoch(), policy, "single", newID(), func(c context.Context, tx pgx.Tx) error {
		if err := charge(c, tx); err != nil {
			return err
		}
		return failedPrepare
	}); !errors.Is(err, failedPrepare) {
		t.Fatalf("failed prepare: %v", err)
	}
	count(0)
	wrong := policy
	wrong.Digest = strings.Repeat("b", 64)
	if _, err := copycontrol.ReserveSend(ctx, db, first.Epoch(), wrong, "single", newID(), charge); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("wrong policy: %v", err)
	}
	count(0)
	for i, lane := range []string{"single", "child"} {
		a, err := copycontrol.ReserveSend(ctx, db, first.Epoch(), policy, lane, newID(), charge)
		if err != nil || a.ID == "" {
			t.Fatalf("%s reserve: %v", lane, err)
		}
		count(i + 1)
		if _, err := copycontrol.ReserveSend(ctx, db, first.Epoch(), policy, "coordinator", newID(), charge); !errors.Is(err, copycontrol.ErrSendPending) {
			t.Fatalf("cross-lane pending bypass: %v", err)
		}
		reject("UPDATE " + table + " SET pending_attempt_id=NULL,pending_epoch=NULL,pending_lane=NULL,pending_task_id=NULL,pending_started_at=NULL")
		if err := copycontrol.AcknowledgeSend(ctx, db, first.Epoch(), a, 200, ""); err != nil {
			t.Fatal(err)
		}
		receipt, err := copycontrol.ReadSendReceipt(ctx, db, a)
		if err != nil || receipt.Outcome != "response" || receipt.Status != 200 {
			t.Fatalf("exact response receipt: %+v %v", receipt, err)
		}
	}
	// Simulate a crash after a committed reservation but without a known
	// response. Neither session takeover nor expired task time clears it.
	pending, err := copycontrol.ReserveSend(ctx, db, first.Epoch(), policy, "coordinator", newID(), charge)
	if err != nil {
		t.Fatal(err)
	}
	count(3)
	first.Close()
	second, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	discovered, exists, err := copycontrol.ReadPendingSend(ctx, db)
	if err != nil || !exists || discovered != pending {
		t.Fatalf("takeover lost pending evidence: %+v %t %v", discovered, exists, err)
	}
	if second.Epoch().Number != first.Epoch().Number+1 {
		t.Fatal("takeover did not advance exactly one epoch")
	}
	policy.Version++
	policy.Digest = strings.Repeat("b", 64)
	publish(second, policy)
	for _, lane := range []string{"single", "coordinator", "child"} {
		if _, err := copycontrol.ReserveSend(ctx, db, second.Epoch(), policy, lane, newID(), charge); !errors.Is(err, copycontrol.ErrSendPending) {
			t.Fatalf("%s bypassed unknown on takeover: %v", lane, err)
		}
	}
	count(3)
	if err := copycontrol.AcknowledgeSend(ctx, db, first.Epoch(), pending, 200, ""); !errors.Is(err, copycontrol.ErrWorkerEpochStale) {
		t.Fatalf("stale ack: %v", err)
	}
	if err := second.RecoverVerifiedSend(ctx, pending, 0, "", ""); !errors.Is(err, copycontrol.ErrSendMismatch) {
		t.Fatalf("recovery without evidence: %v", err)
	}
	wrongAttempt := pending
	wrongAttempt.ID = newID()
	evidence := newID()
	if err := second.RecoverVerifiedSend(ctx, wrongAttempt, 429, "60", evidence); !errors.Is(err, copycontrol.ErrSendMismatch) {
		t.Fatalf("recovery of wrong attempt: %v", err)
	}
	// Synthetic external proof is supplied by this test only; production
	// has no recovery command. Record the full known 429 watermark.
	if err := second.RecoverVerifiedSend(ctx, pending, 429, "60", evidence); err != nil {
		t.Fatal(err)
	}
	var cooling bool
	if err := db.QueryRow(ctx, "SELECT pending_attempt_id IS NULL AND cooldown_until>clock_timestamp()+interval '59 seconds' FROM "+table).Scan(&cooling); err != nil || !cooling {
		t.Fatalf("recovered 429 watermark missing: %v", err)
	}
	receipt, err := copycontrol.ReadSendReceipt(ctx, db, pending)
	if err != nil || receipt.Outcome != "verified_response" || receipt.Status != 429 || receipt.EvidenceRef != evidence || receipt.ResolvedEpoch != second.Epoch().Number {
		t.Fatalf("recovered receipt: %+v %v", receipt, err)
	}
	reject("UPDATE " + table + " SET cooldown_until='-infinity'")
	reject("DELETE FROM app.meli_copy_worker_send_receipts")
	reject("TRUNCATE app.meli_copy_worker_send_receipts")
	for _, lane := range []string{"single", "coordinator", "child"} {
		if _, err := copycontrol.ReserveSend(ctx, db, second.Epoch(), policy, lane, newID(), charge); !errors.Is(err, copycontrol.ErrSendCooling) {
			t.Fatalf("%s ignored durable cooldown: %v", lane, err)
		}
	}
	count(3)
	// Explicitly expire the synthetic health deadline; this is not a sleep
	// or an assumption about runner timing.
	if _, err := db.Exec(ctx, "UPDATE "+table+" SET healthy_until=clock_timestamp()-interval '1 second'"); err != nil {
		t.Fatal(err)
	}
	if _, err := copycontrol.ReserveSend(ctx, db, second.Epoch(), policy, "single", newID(), charge); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("expired health allowed reservation: %v", err)
	}
	if err := second.PublishHealth(ctx, policy, 15*time.Second, false); !errors.Is(err, copycontrol.ErrWorkerPolicyStale) {
		t.Fatalf("expired heartbeat resurrected: %v", err)
	}
	count(3)
}
