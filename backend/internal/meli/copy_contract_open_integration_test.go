package meli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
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
