package meli

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

// Isolated stage-3 D1/D2 integration: the minimal safe worker lifecycle claims
// through B1B, reads the official order through the real notification handler
// and applies the real order projection writer in the same fenced transaction
// as the ledger and outcome proof. Never enabled in production.
func TestWHPerfD1D2IsolatedWorkerRealOrderWriter(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/orders/10001" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, notifiedOrderFixture("10001", "2026-11-21T01:00:00Z", "paid", "801"))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := notifications.D1ApplyIsolatedSchema(ctx, c.db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, q := range []string{
			`DROP TABLE IF EXISTS app.wh_b1b_proof, app.wh_b1b_bucket_version, app.wh_b1b_bucket, app.wh_b1b_global, app.wh_b1b_app_config, app.wh_b1b_intent CASCADE`,
			`DROP TRIGGER IF EXISTS wh_b1b_auth_revision_guard ON app.meli_store_connections`,
			`ALTER TABLE app.meli_notification_inbox DROP COLUMN IF EXISTS wh_b1b_bucket_id`,
			`ALTER TABLE app.meli_notification_jobs DROP COLUMN IF EXISTS wh_b1b_bucket_id`,
			`ALTER TABLE app.meli_notification_jobs DROP COLUMN IF EXISTS wh_b1b_auth_revision`,
			`ALTER TABLE app.meli_store_connections DROP COLUMN IF EXISTS wh_b1b_auth_revision`,
		} {
			if _, err := c.db.Exec(cleanup, q); err != nil {
				t.Errorf("isolated D1/D2 cleanup: %v", err)
			}
		}
	})
	const appID = "2069392825111111"
	scope := notifications.B1BScope{StoreID: c.store, OwnerID: c.owner, ParentID: c.parent,
		ChildID: "987654", ApplicationID: appID}
	alloc, err := (notifications.B1BAllocator{DB: c.db}).Allocate(ctx, notifications.B1BAllocateRequest{
		Scope: scope, OfficialLimit: 5, CompensationLimit: 0, ActiveLimit: 2, Envelope: 2, ProofLimit: 40,
	})
	if err != nil {
		t.Fatal(err)
	}
	admit := (notifications.PostgresInbox{DB: c.db}).B1BAdmit(ctx, notifications.B1BAdmission{
		Scope: scope, Topic: "marketplace_orders", ResourceID: "10001",
		EventKey: fmt.Sprintf("%064d", 1), Source: "webhook",
		ReceivedAt: time.Now().UTC(),
	})
	if admit.State != notifications.B1BCommitted || admit.Status != "new" {
		t.Fatalf("admit=%+v", admit)
	}
	worker := notifications.NewD1Worker(notifications.PostgresInbox{DB: c.db}, appID,
		"isolated-instance", c.service.NotificationHandlers())
	result := worker.RunOnce(ctx, 1)
	if result.Status != "finished" || result.Finish.State != notifications.B1BCommitted {
		t.Fatalf("worker result=%+v finish=%+v err=%v", result, result.Finish, result.Err)
	}
	if got := c.count(t, `SELECT count(*) FROM app.meli_orders WHERE store_id=$1::uuid AND order_id='10001'`, c.store); got != 1 {
		t.Fatalf("real order projection rows=%d", got)
	}
	if got := c.count(t, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1::uuid AND dead_at IS NULL`, c.store); got != 0 {
		t.Fatalf("active jobs after finish=%d", got)
	}
	report, err := (notifications.PostgresInbox{DB: c.db}).B1BReconcile(ctx, alloc.BucketID)
	if err != nil || !report.Consistent() || report.Bucket.OfficialUsed != 1 || report.Bucket.ActiveUsed != 0 {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
	// A second run has no eligible work and must not call the provider again.
	before := len(c.calls())
	if again := worker.RunOnce(ctx, 1); again.Status != "none" {
		t.Fatalf("idle run=%+v", again)
	}
	if len(c.calls()) != before {
		t.Fatal("idle worker issued an upstream request")
	}
}
