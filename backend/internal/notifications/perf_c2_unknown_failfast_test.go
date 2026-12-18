package notifications

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// This is an isolated protocol experiment, not a production implementation.
// It tests whether admission-lock contention can be rejected before receipt
// SQL/COMMIT, leaving the caller a definite retryable result instead of
// consuming the ACK deadline while waiting on a transaction-scoped lock.
func TestPERFC2UnknownFailFastAdmission(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)

	holder, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	if _, err := holder.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(queueAdmissionLock)); err != nil {
		t.Fatal(err)
	}

	// Match the receiver's hard deadline. A non-blocking lock attempt must
	// return a definite busy result without entering receipt SQL or COMMIT.
	requestCtx, cancel := context.WithTimeout(ctx, ackBudget)
	defer cancel()
	started := time.Now()
	contender, err := p.DB.Begin(requestCtx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = contender.Rollback(cleanup)
	}()
	var synchronous string
	var acquired bool
	err = contender.QueryRow(requestCtx, `SELECT
		set_config('synchronous_commit','on',true),
		pg_try_advisory_xact_lock($1)`, int64(queueAdmissionLock)).Scan(&synchronous, &acquired)
	if err != nil {
		t.Fatalf("non-blocking admission probe failed: %v", err)
	}
	elapsed := time.Since(started)
	if synchronous != "on" {
		t.Fatalf("synchronous_commit=%q", synchronous)
	}
	if acquired {
		t.Fatal("contender unexpectedly acquired the held admission lock")
	}
	if elapsed >= ackBudget {
		t.Fatalf("busy admission result consumed ACK budget: %s", elapsed)
	}
	if err := contender.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	const resource = "49999123"
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox
		WHERE store_id=$1 AND resource_id=$2`, testStoreA, resource)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE store_id=$1 AND resource_id=$2`, testStoreA, resource)

	// Once the holder releases the lock, the same event can be retried and
	// durably committed. The test verifies a single receipt/job pair.
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	retry, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer retry.Rollback(ctx)
	var retryAcquired bool
	if err := retry.QueryRow(ctx, `SELECT set_config('synchronous_commit','on',true), pg_try_advisory_xact_lock($1)`,
		int64(queueAdmissionLock)).Scan(&synchronous, &retryAcquired); err != nil {
		t.Fatal(err)
	}
	if !retryAcquired || synchronous != "on" {
		t.Fatal("retry could not acquire released admission lock")
	}
	event := Event{
		ApplicationID: testApp,
		UserID:        testChildA,
		Topic:         testOrder,
		ResourceID:    resource,
		Key:           perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, resource, "perf-c2-unknown-retry").key,
		ReceivedAt:    time.Now().UTC(),
	}
	outcome, err := enqueueReceiptOutcome(ctx, retry, event, "webhook",
		webhookReceiptSQL, pgx.QueryExecModeExec)
	if err != nil || outcome != receiptNew {
		t.Fatalf("retry receipt outcome=%q err=%v", outcome, err)
	}
	if err := retry.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	// Explicit redelivery on the original path must dedupe, not advance again.
	assertACK(t, testReceiver(t, p), 200, testOrder, resource, testChildA, "perf-c2-unknown-retry")
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox
		WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
		AND notification_user_id=$5 AND topic=$6 AND resource_id=$7 AND event_key=$8`,
		testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder, resource, event.Key)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE store_id=$1 AND resource_id=$2 AND generation=1`, testStoreA, resource)

	t.Logf("PERF-C2 unknown fail-fast experiment PASS busy_result=%s retry=committed redelivery_generation=1 receipt_job_pair=1; production wiring NOT TESTED", elapsed)
}
