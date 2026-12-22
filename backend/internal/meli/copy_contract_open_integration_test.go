package meli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWB06E1B1InitialContractPublication(t *testing.T) {
	requireWB06E1B1Database(t)
	_, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	config := func(policy string) CopyControlConfig {
		t.Helper()
		cfg, err := ParseCopyControlConfig(func(key string) string {
			return map[string]string{
				CopyControlModeEnv:          "on",
				CopyControlSessionModeEnv:   "direct",
				CopyControlPolicyVersionEnv: "1",
				CopyControlAccessPolicyEnv:  policy,
			}[key]
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	cfg := config(owner + ":" + store)
	initial := func() bool {
		t.Helper()
		var ready bool
		if err := db.QueryRow(ctx, `SELECT maintenance AND contract_version=0 AND epoch=0 AND mode='off'
 AND policy_version=0 AND policy_digest='' AND healthy_until IS NULL AND pending_attempt_id IS NULL
 FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&ready); err != nil {
			t.Fatal(err)
		}
		return ready
	}
	reject := func(c CopyControlConfig, reason string) {
		t.Helper()
		err := PublishInitialCopyContract(ctx, db, c, true)
		if err == nil || !strings.Contains(err.Error(), reason) || !initial() {
			t.Fatalf("initial reject %s changed state or returned wrong error: %v", reason, err)
		}
	}
	reject(CopyControlConfig{}, "explicit ON policy")
	reject(config(owner+":aa000000-0000-4000-8000-000000000777"), "allowlisted store")
	// Neither the check nor a competing activation can open a held domain.
	p, err := db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := p.Hijack()
	defer conn.Close(context.Background())
	if _, err := copycontrol.TryWorkerLock(ctx, conn); err != nil {
		t.Fatal(err)
	}
	reject(cfg, "worker lock unavailable")
	if err := conn.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_worker_epoch DISABLE TRIGGER meli_copy_worker_epoch_guard"); err != nil {
		t.Fatal(err)
	}
	reject(cfg, "required schema")
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_worker_epoch ENABLE TRIGGER meli_copy_worker_epoch_guard"); err != nil {
		t.Fatal(err)
	}
	if err := PublishInitialCopyContract(ctx, db, cfg, false); err != nil || !initial() {
		t.Fatalf("check changed state or failed: %v", err)
	}
	if err := PublishInitialCopyContract(ctx, db, cfg, true); err != nil {
		t.Fatal(err)
	}
	var published bool
	if err := db.QueryRow(ctx, `SELECT NOT maintenance AND contract_version=$1 AND epoch=0 AND mode='off'
 AND policy_version=1 AND policy_digest=$2 AND healthy_until IS NULL AND pending_attempt_id IS NULL
 FROM app.meli_copy_worker_epoch WHERE singleton`, copycontrol.WorkerContractVersion, cfg.PolicyDigest).Scan(&published); err != nil || !published {
		t.Fatalf("publish did not preserve OFF state or bind exact policy: %v", err)
	}
	if err := PublishInitialCopyContract(ctx, db, cfg, true); err == nil {
		t.Fatal("a second initial publication was accepted")
	}
	worker, err := copycontrol.AcquireWorkerSession(ctx, db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	if err := worker.InstallPolicyVersion(ctx, 1, cfg.PolicyDigest); err != nil {
		t.Fatalf("exact configured worker policy was not accepted: %v", err)
	}
	if err := worker.InstallPolicyVersion(ctx, 1, strings.Repeat("a", 64)); err == nil {
		t.Fatal("a different policy silently replaced the approved policy")
	}
}

func TestWB06E1B1InitialContractRefusesExistingCopyRows(t *testing.T) {
	requireWB06E1B1Database(t)
	f, ctx := newWB06D34BFixture(t)
	cfg, err := ParseCopyControlConfig(func(key string) string {
		return map[string]string{
			CopyControlModeEnv:          "on",
			CopyControlSessionModeEnv:   "direct",
			CopyControlPolicyVersionEnv: "1",
			CopyControlAccessPolicyEnv:  f.owner + ":" + f.store,
		}[key]
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	err = PublishInitialCopyContract(ctx, f.db, cfg, true)
	if err == nil || !strings.Contains(err.Error(), "nonempty") {
		t.Fatalf("existing copy rows did not block initial activation: %v", err)
	}
	var closed bool
	if err := f.db.QueryRow(ctx, `SELECT maintenance AND contract_version=0 AND epoch=0 AND mode='off'
 FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&closed); err != nil || !closed {
		t.Fatalf("existing copy row refusal changed runtime: %v", err)
	}
}

func startContractMaintenanceFixture(t *testing.T) (*wb06BatchRun, CopyControlConfig, *copycontrol.WorkerSession, copycontrol.ExecutionPolicy) {
	t.Helper()
	if os.Getenv("CI") != "" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("TEST_DATABASE_URL missing in CI")
	}
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	cfg, err := ParseCopyControlConfig(func(key string) string {
		return map[string]string{
			CopyControlModeEnv:          "on",
			CopyControlSessionModeEnv:   "direct",
			CopyControlPolicyVersionEnv: "1",
			CopyControlAccessPolicyEnv:  f.owner + ":" + f.input.Selections[0].StoreID,
		}[key]
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := PublishInitialCopyContract(ctx, f.s.db, cfg, true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ConfigureCopyControl(cfg); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	policy := copycontrol.ExecutionPolicy{Version: cfg.PolicyVersion, Digest: cfg.PolicyDigest, Mode: "on"}
	if err := session.InstallPolicyVersion(ctx, policy.Version, policy.Digest); err != nil {
		t.Fatal(err)
	}
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	return f, cfg, session, policy
}

// A real committed reservation from the normal single-copy claim path; tests
// settle it with a synthetic known response or deliberately leave it unresolved.
func reserveMaintenanceFixture(t *testing.T, f *wb06BatchRun, fenced context.Context) (CopyTaskStatus, copycontrol.SendAttempt) {
	t.Helper()
	row := f.input.Selections[0]
	single, err := f.s.StartCopyTask(t.Context(), f.owner, CopyTaskInput{
		StoreID: row.StoreID, Site: row.Site, Logistic: row.Logistic, ItemID: row.ItemID,
		RequestID: "aa000000-0000-4000-8000-0000000008c1",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := f.s.claimCopyTask(fenced)
	if err != nil || claimed.ID != single.ID {
		t.Fatalf("single claim did not match: %v", err)
	}
	scope, _, err := f.s.listingScope(t.Context(), f.owner, row.StoreID, claimed.Scope)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := f.s.reserveCopyWorkerSingleSend(fenced, claimed, scope)
	if err != nil {
		t.Fatal(err)
	}
	return single, attempt
}

func copyMaintenanceSnapshot(t *testing.T, db *pgxpool.Pool) string {
	t.Helper()
	var snapshot string
	// Only these three values may change at normal migration maintenance and
	// reopen. Holder, epoch, policy, cooldown, pending fields and every history
	// row must remain exact, including immutable send receipts.
	err := db.QueryRow(t.Context(), `SELECT jsonb_build_array(
 (SELECT to_jsonb(w)-'maintenance'-'mode'-'healthy_until' FROM app.meli_copy_worker_epoch w WHERE singleton),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM app.meli_copy_tasks t),
 (SELECT jsonb_agg(to_jsonb(b) ORDER BY id) FROM app.meli_copy_batches b),
 (SELECT jsonb_agg(to_jsonb(g) ORDER BY id) FROM app.meli_copy_batch_groups g),
 (SELECT jsonb_agg(to_jsonb(s) ORDER BY id) FROM app.meli_copy_batch_selections s),
 (SELECT jsonb_agg(to_jsonb(e) ORDER BY group_id) FROM app.meli_copy_batch_group_evidence e),
 (SELECT jsonb_agg(to_jsonb(r) ORDER BY attempt_id) FROM app.meli_copy_worker_send_receipts r))::text`).Scan(&snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestWB06E1B1DrainedContractMaintenanceReopen(t *testing.T) {
	f, cfg, session, policy := startContractMaintenanceFixture(t)
	ctx := t.Context()
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = cfg.access
	var err error
	run.client, err = newCopyWorkerOneShotClient(f.s.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	defer run.stop(context.Canceled)
	batch, err := f.s.StartCopyBatch(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		worked, e := f.s.runCopyBatchCoordinatorStep(fenced)
		if e != nil {
			t.Fatal(e)
		}
		if !worked {
			break
		}
	}
	var groups int
	if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_batch_groups WHERE batch_id=$1::uuid", batch.ID).Scan(&groups); err != nil || groups == 0 {
		t.Fatalf("expected real resolved group history: %d %v", groups, err)
	}
	if _, err := f.s.CancelCopyBatch(ctx, f.owner, batch.ID); err != nil {
		t.Fatal(err)
	}
	single, attempt := reserveMaintenanceFixture(t, f, fenced)
	if err := copycontrol.AcknowledgeSend(ctx, f.s.db, session.Epoch(), attempt, 429, "3600"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CancelCopyTask(ctx, f.owner, single.ID); err != nil {
		t.Fatal(err)
	}
	prior := copyMaintenanceSnapshot(t, f.s.db)
	run.stop(context.Canceled)
	session.Close()
	if err := migrations.Apply(ctx, f.s.db); err != nil {
		t.Fatalf("real migration replay: %v", err)
	}
	maintenance := func(want bool) {
		t.Helper()
		var matched bool
		err := f.s.db.QueryRow(ctx, `SELECT maintenance=$1 AND contract_version=1 AND epoch=$2
 AND policy_version=$3 AND policy_digest=$4 AND mode='off'
 AND healthy_until IS NULL AND pending_attempt_id IS NULL
 AND cooldown_until>clock_timestamp()
 FROM app.meli_copy_worker_epoch WHERE singleton`, want, session.Epoch().Number, policy.Version, policy.Digest).Scan(&matched)
		if err != nil || !matched || copyMaintenanceSnapshot(t, f.s.db) != prior {
			t.Fatalf("maintenance=%t: history or runtime watermark not preserved: %v", want, err)
		}
	}
	maintenance(true)
	reject := func(c CopyControlConfig, reason string) {
		t.Helper()
		err := ReopenDrainedCopyContract(ctx, f.s.db, c, true)
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("reopen rejection %q: %v", reason, err)
		}
		maintenance(true)
	}
	wrong := cfg
	wrongPolicy, err := newCopyAccessPolicy(2, []copyAccessPair{{f.owner, f.input.Selections[0].StoreID}})
	if err != nil {
		t.Fatal(err)
	}
	wrong.PolicyVersion, wrong.PolicyDigest, wrong.access = wrongPolicy.version, wrongPolicy.digest, wrongPolicy
	reject(wrong, "exact configured policy")
	wrong = cfg
	wrongPolicy, err = newCopyAccessPolicy(1, []copyAccessPair{{f.owner, "aa000000-0000-4000-8000-000000000777"}})
	if err != nil {
		t.Fatal(err)
	}
	wrong.PolicyDigest, wrong.access = wrongPolicy.digest, wrongPolicy
	reject(wrong, "exact configured policy")
	p, err := f.s.db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := p.Hijack()
	defer conn.Close(context.Background())
	if _, err := copycontrol.TryWorkerLock(ctx, conn); err != nil {
		t.Fatal(err)
	}
	reject(cfg, "worker lock unavailable")
	if err := conn.Close(ctx); err != nil {
		t.Fatal(err)
	}
	// A separate writer lock also blocks a check/apply even though the
	// process-level cooperating worker lock is available.
	tx, err := f.s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "LOCK TABLE app.meli_copy_tasks IN ROW EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	reject(cfg, "copy-domain lock unavailable")
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	// An actual separate synthetic login has table grants but no RLS bypass.
	// It must not pass by treating filtered-out rows as empty history.
	roleName := fmt.Sprintf("wb06_reopen_%d", time.Now().UnixNano())
	role := pgx.Identifier{roleName}.Sanitize()
	password := roleName + "_test"
	if _, err := f.s.db.Exec(ctx, "CREATE ROLE "+role+" LOGIN NOBYPASSRLS PASSWORD '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := f.s.db.Exec(cleanup, "DROP OWNED BY "+role); err != nil {
			t.Error(err)
		}
		if _, err := f.s.db.Exec(cleanup, "DROP ROLE "+role); err != nil {
			t.Error(err)
		}
	})
	if _, err := f.s.db.Exec(ctx, "GRANT USAGE ON SCHEMA app TO "+role+
		"; GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA app TO "+role); err != nil {
		t.Fatal(err)
	}
	login, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	login.ConnConfig.User, login.ConnConfig.Password = roleName, password
	restricted, err := pgxpool.NewWithConfig(ctx, login)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restricted.Close)
	var actualRestricted bool
	if err := restricted.QueryRow(ctx, `SELECT current_user=$1 AND session_user=$1
 AND NOT rolbypassrls AND NOT rolsuper FROM pg_roles WHERE rolname=current_user`, roleName).Scan(&actualRestricted); err != nil || !actualRestricted {
		t.Fatalf("actual RLS-restricted test login not established: %v", err)
	}
	if err := ReopenDrainedCopyContract(ctx, restricted, cfg, true); err == nil {
		t.Fatal("RLS-filtered role reopened contract")
	}
	maintenance(true)
	if err := ReopenDrainedCopyContract(ctx, f.s.db, cfg, false); err != nil {
		t.Fatal(err)
	}
	maintenance(true)
	if err := ReopenDrainedCopyContract(ctx, f.s.db, cfg, true); err != nil {
		t.Fatal(err)
	}
	maintenance(false)
	if err := ReopenDrainedCopyContract(ctx, f.s.db, cfg, true); err == nil {
		t.Fatal("reopen without maintenance was accepted")
	}
	maintenance(false)
}

func TestWB06E1B1MaintenanceReopenRejectsUnresolvedWork(t *testing.T) {
	for _, pending := range []bool{false, true} {
		name := "active"
		if pending {
			name = "pending"
		}
		t.Run(name, func(t *testing.T) {
			f, cfg, session, policy := startContractMaintenanceFixture(t)
			ctx := t.Context()
			run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
			run.access = cfg.access
			defer run.stop(context.Canceled)
			want := "nonterminal work"
			if pending {
				single, _ := reserveMaintenanceFixture(t, f, fenced)
				// An ordinary cancel can settle the task but does not resolve
				// the ambiguous send slot; maintenance must preserve both.
				if _, err := f.s.CancelCopyTask(ctx, f.owner, single.ID); err != nil {
					t.Fatal(err)
				}
				want = "no pending attempt"
			} else {
				if _, err := f.s.StartCopyBatch(ctx, f.owner, f.input); err != nil {
					t.Fatal(err)
				}
				r := f.input.Selections[0]
				single, err := f.s.StartCopyTask(ctx, f.owner, CopyTaskInput{
					StoreID: r.StoreID, Site: r.Site, Logistic: r.Logistic, ItemID: r.ItemID,
					RequestID: "aa000000-0000-4000-8000-0000000008c1",
				})
				if err != nil {
					t.Fatal(err)
				}
				claimed, err := f.s.claimCopyTask(fenced)
				if err != nil || claimed.ID != single.ID || claimed.Lease == "" {
					t.Fatalf("expected live single lease: %v", err)
				}
			}
			run.stop(context.Canceled)
			session.Close()
			if err := migrations.Apply(ctx, f.s.db); err != nil {
				t.Fatal(err)
			}
			before := copyMaintenanceSnapshot(t, f.s.db)
			if err := ReopenDrainedCopyContract(ctx, f.s.db, cfg, true); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("unresolved work reopened or wrong rejection: %v", err)
			}
			var closed bool
			if err := f.s.db.QueryRow(ctx, `SELECT maintenance AND mode='off' AND healthy_until IS NULL
 FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&closed); err != nil || !closed || copyMaintenanceSnapshot(t, f.s.db) != before {
				t.Fatalf("blocked reopen mutated runtime or history: %v", err)
			}
		})
	}
}
