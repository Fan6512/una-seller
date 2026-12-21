package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type pgxTx = pgx.Tx

func d1Page(user string, ids ...int) []byte {
	raw := `{"messages":[`
	for i, id := range ids {
		if i > 0 {
			raw += ","
		}
		raw += fmt.Sprintf(`{"_id":"p-%d","application_id":%q,"user_id":%q,"topic":"marketplace_items","resource":"/marketplace/resource/items/MLB%d/","received":"2026-11-20T00:00:00Z"}`, id, testApp, user, id)
	}
	return []byte(raw + "]}")
}

func TestWHPerfD1D2ReplayPageAtomicApp32AndReconnect(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 100, 0, 32, 32, 300)
	const topic = "marketplace_items"
	ids := make([]int, 10)
	for i := range ids {
		ids[i] = 1000 + i
	}
	page := d1Page(testChildA, ids...)
	fetch := func(_ context.Context, gotTopic string, offset int) ([]byte, error) {
		if gotTopic != topic {
			return nil, ErrB1BInvalidInput
		}
		return page, nil
	}
	first, err := p.D1ReplayMissedFeedPage(ctx, testApp, topic, testStoreA, fetch)
	if err != nil || first.Records != 10 || first.NextOffset != 8 || first.CycleComplete {
		t.Fatalf("first page=%+v err=%v", first, err)
	}
	assertCount(t, ctx, p, 10, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND source='missed_feed'`, testStoreA)
	assertCount(t, ctx, p, 10, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND dead_at IS NULL`, testStoreA)
	assertCount(t, ctx, p, 8, `SELECT next_offset FROM app.meli_missed_feed_replay WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid`, testApp, topic, testStoreA)
	// All-duplicate page still revalidates and advances its checkpoint without
	// adding receipts, jobs, generation or A.
	second, err := p.D1ReplayMissedFeedPage(ctx, testApp, topic, testStoreA, fetch)
	if err != nil || second.Records != 10 || second.NextOffset != 16 {
		t.Fatalf("duplicate page=%+v err=%v", second, err)
	}
	assertCount(t, ctx, p, 10, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT max(generation) FROM app.meli_notification_jobs WHERE store_id=$1`, testStoreA)
	// Empty page is bound and revalidated too.
	empty, err := p.D1ReplayMissedFeedPage(ctx, testApp, topic, testStoreA, func(_ context.Context, _ string, _ int) ([]byte, error) {
		return []byte(`{"messages":[]}`), nil
	})
	if err != nil || !empty.CycleComplete || empty.Records != 0 {
		t.Fatalf("empty page=%+v err=%v", empty, err)
	}
	// Same-store reconnect during fetch advances the authorization generation
	// and must roll back the page without moving the cursor.
	var before int
	if err := p.DB.QueryRow(ctx, `SELECT next_offset FROM app.meli_missed_feed_replay
		WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid`, testApp, topic, testStoreA).Scan(&before); err != nil {
		t.Fatal(err)
	}
	_, err = p.D1ReplayMissedFeedPage(ctx, testApp, topic, testStoreA, func(ctx context.Context, _ string, _ int) ([]byte, error) {
		if _, err := d1AdvanceAuthRevision(ctx, p, testStoreA, "", ""); err != nil {
			return nil, err
		}
		return d1Page(testChildA, 2000, 2001), nil
	})
	if !errors.Is(err, ErrB1BAuthChanged) {
		t.Fatalf("reconnect page err=%v", err)
	}
	assertCount(t, ctx, p, before, `SELECT next_offset FROM app.meli_missed_feed_replay
		WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid`, testApp, topic, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE resource_id IN ('2000','2001')`)

	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

func TestWHPerfD1D2ReplayApp32Water(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 100, 0, 32, 32, 300)
	const topic = "marketplace_items"
	for i := 0; i < 22; i++ {
		r := p.B1BAdmit(ctx, b1bAdmission(scope, fmt.Sprintf("8%03d", i), b1bKey(byte('a'+i%20)), "webhook"))
		if r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("seed active %d=%+v", i, r)
		}
	}
	waterPage := d1Page(testChildA, 3000, 3001, 3002, 3003, 3004, 3005, 3006, 3007, 3008, 3009)
	if _, err := p.D1ReplayMissedFeedPage(ctx, testApp, topic, testStoreA, func(_ context.Context, _ string, _ int) ([]byte, error) {
		return waterPage, nil
	}); err != nil {
		t.Fatalf("22+10 at limit 32 must commit: %v", err)
	}
	var before int
	if err := p.DB.QueryRow(ctx, `SELECT next_offset FROM app.meli_missed_feed_replay
		WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid`, testApp, topic, testStoreA).Scan(&before); err != nil {
		t.Fatal(err)
	}
	// A further single-record page exceeds 32 and must roll back cursor and
	// receipts; raw page length is counted even if the record is a duplicate.
	_, err := p.D1ReplayMissedFeedPage(ctx, testApp, topic, testStoreA, func(_ context.Context, _ string, _ int) ([]byte, error) {
		return d1Page(testChildA, 3000), nil
	})
	if !errors.Is(err, ErrD1Water) {
		t.Fatalf("overflow page err=%v", err)
	}
	assertCount(t, ctx, p, before, `SELECT next_offset FROM app.meli_missed_feed_replay
		WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid`, testApp, topic, testStoreA)
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}
func TestWHPerfD1D2IntentStateMachine(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 10, 0, 2, 2, 40)
	_ = bucket
	first, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: testApp, Owner: "replay",
		Operation: "replay", PageKey: "page-1", Window: 2 * time.Second})
	if err != nil || first.Epoch != 1 || first.State != "PENDING" {
		t.Fatalf("register=%+v err=%v", first, err)
	}
	if _, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: testApp, Owner: "discovery",
		Operation: "discovery", PageKey: "page-2"}); !errors.Is(err, ErrD1IntentBusy) {
		t.Fatalf("second active intent err=%v", err)
	}
	// Config version change invalidates the intent token.
	mustExec(t, ctx, p, `UPDATE app.wh_b1b_app_config SET version=version+1 WHERE application_id=$1`, testApp)
	exec := b1bRun(ctx, p.DB, func(tx pgxTx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		_, err := b1bAcquireAppExclusive(ctx, tx, testApp, first.Token, first.Epoch)
		return err
	})
	if !errors.Is(exec.Err, ErrD1IntentConflict) {
		t.Fatalf("stale config version err=%v", exec.Err)
	}
	// Expiry is decided by the database clock and recovered into EXPIRED.
	mustExec(t, ctx, p, `UPDATE app.wh_b1b_intent SET created_at=clock_timestamp()-interval '10 seconds',deadline=clock_timestamp()-interval '1 second' WHERE application_id=$1`, testApp)
	second, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: testApp, Owner: "replay",
		Operation: "replay", PageKey: "page-3", Window: 2 * time.Second})
	if err != nil || second.Epoch != 2 || second.Token == first.Token {
		t.Fatalf("after expiry=%+v err=%v", second, err)
	}
	// Single consumption: PENDING -> EXECUTING once, replay of the same token
	// fails and an expired deadline fails the post-ledger recheck.
	var consumed bool
	exec = b1bRun(ctx, p.DB, func(tx pgxTx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := b1bAcquireAppExclusive(ctx, tx, testApp, second.Token, second.Epoch); err != nil {
			return err
		}
		consumed = true
		return nil
	})
	if exec.Err != nil || !consumed {
		t.Fatalf("consume err=%v", exec.Err)
	}
	exec = b1bRun(ctx, p.DB, func(tx pgxTx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		_, err := b1bAcquireAppExclusive(ctx, tx, testApp, second.Token, second.Epoch)
		return err
	})
	if !errors.Is(exec.Err, ErrD1IntentConflict) {
		t.Fatalf("double consume err=%v", exec.Err)
	}
	mustExec(t, ctx, p, `UPDATE app.wh_b1b_intent SET created_at=clock_timestamp()-interval '10 seconds',deadline=clock_timestamp()-interval '1 second' WHERE application_id=$1`, testApp)
	exec = b1bRun(ctx, p.DB, func(tx pgxTx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		return b1bRecheckIntentLedger(ctx, tx, testApp, second.Token, second.Epoch)
	})
	if !errors.Is(exec.Err, ErrD1IntentExpired) {
		t.Fatalf("post-ledger expiry err=%v", exec.Err)
	}
	if err := p.D1IntentRecover(ctx, testApp); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_b1b_intent WHERE application_id=$1 AND state='EXPIRED'`, testApp)
	if err := p.D1IntentRecover(ctx, testApp); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_intent WHERE application_id=$1 AND state<>'IDLE'`, testApp)
}

func TestWHPerfD1D2DiscoveryAndCompensationWriters(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 50, 20, 20, 20, 200)
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"99011","site_id":"MLB","logistic_type":"remote"}]'::jsonb WHERE id=$1`, testStoreA)
	mustExec(t, ctx, p, `DELETE FROM app.meli_order_discovery WHERE application_id=$1`, testApp)
	mustExec(t, ctx, p, `INSERT INTO app.meli_order_discovery
		(store_id,owner_user_id,parent_seller_id,application_id,site_id,logistic_type,seller_id,completed_to,next_due_at)
		VALUES($1,$2,$3,$4,'MLB','remote','99011',clock_timestamp()-interval '10 minutes',clock_timestamp()-interval '1 minute')`,
		testStoreA, testOwnerA, testParentA, testApp)
	search := func(_ context.Context, got DiscoveryScope, _, _ time.Time, offset int) (DiscoveryPage, error) {
		if offset != 0 || got.StoreID != testStoreA || got.ChildID != testChildA {
			return DiscoveryPage{}, ErrScope
		}
		return DiscoveryPage{IDs: []string{"91001", "91002"}, Count: 2, Total: 2}, nil
	}
	if err := p.D1DiscoverySweep(ctx, testApp, search); err != nil {
		t.Fatalf("discovery sweep: %v", err)
	}
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id IN ('91001','91002')`, testStoreA)
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND dead_at IS NULL`, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT cardinality(pending_ids) FROM app.meli_order_discovery WHERE application_id=$1 AND store_id=$2`, testApp, testStoreA)
	// Second sweep: all IDs covered by durable jobs, no new receipts, cursor
	// advances without consuming A.
	if err := p.D1DiscoverySweep(ctx, testApp, search); err != nil {
		t.Fatalf("covered discovery sweep: %v", err)
	}
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id IN ('91001','91002')`, testStoreA)

	// Compensation: known paid order with no active job/receipt is admitted as
	// a compensation receipt; a repeated sweep suppresses without a fake receipt.
	mustExec(t, ctx, p, `INSERT INTO app.meli_orders
		(store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated,updated_at)
		VALUES($1,'MLB','remote','99011','92001','paid','USD',10,now()-interval '2 hours',now()-interval '2 hours',now()-interval '2 hours')`, testStoreA)
	if err := p.D1CompensationSweep(ctx, testApp); err != nil {
		t.Fatalf("compensation sweep: %v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id='92001' AND source='compensation'`, testStoreA)
	if err := p.D1CompensationSweep(ctx, testApp); err != nil {
		t.Fatalf("second compensation sweep: %v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id='92001'`, testStoreA)
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

func TestWHPerfD1D2AttemptVerifyIndependentOfLaterSuccess(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 5, 0, 2, 2, 40)
	const token = "isolated-attempt-verify-token-123456"
	_, proxyInbox := b1bStartCutProxy(t, ctx, p, "before_commit")
	firstSink := &d1WebhookSink{inbox: proxyInbox}
	started := time.Now().UTC()
	body := fmt.Sprintf(`{"application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/100","received":%q}`,
		testApp, testChildA, testOrder, started.Format(time.RFC3339Nano))
	parsed, err := parse(strings.NewReader(body), testApp)
	if err != nil {
		t.Fatal(err)
	}
	send := func(sink *d1WebhookSink, want int) string {
		t.Helper()
		handler, err := newD1Receiver(testApp, token, sink)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
		req.Header.Set(ingressHeader, token)
		req.Header.Set(d1AttemptResponseHeader, "untrusted-client-id")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		attempt := w.Header().Get(d1AttemptResponseHeader)
		if w.Code != want || !b1bValidUUID(attempt) {
			t.Fatalf("HTTP=%d want=%d attempt=%q", w.Code, want, attempt)
		}
		return attempt
	}
	firstAttempt := send(firstSink, http.StatusServiceUnavailable)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	secondAttempt := send(&d1WebhookSink{inbox: p}, http.StatusOK)
	if firstAttempt == secondAttempt {
		t.Fatal("HTTP attempts reused identity")
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	verify := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: firstAttempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if verify.State != B1BCommitted || verify.Status != "not_committed" {
		t.Fatalf("first attempt verify=%+v", verify)
	}
	secondVerify := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: secondAttempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if secondVerify.State != B1BCommitted || secondVerify.Status != "committed" || secondVerify.Proof == nil {
		t.Fatalf("second attempt verify=%+v", secondVerify)
	}
	// Wrong event identity on the same attempt must not be reported as proof.
	wrong := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: secondAttempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "200",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if wrong.State != B1BConfirmedRollback || !errors.Is(wrong.Err, ErrB1BOperationConflict) {
		t.Fatalf("wrong identity verify=%+v", wrong)
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

func TestWHPerfD1D2OldGenerationCannotOverwriteNewWork(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 5, 0, 2, 2, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted {
		t.Fatalf("admit=%+v", r)
	}
	jobID := b1bJobID(t, ctx, p, "100")
	claim := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(2101), AppID: testApp,
		Topics: []string{testOrder}, JobID: jobID, Scope: scope, BucketID: bucket,
		BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if claim.State != B1BCommitted || claim.Generation != 1 {
		t.Fatalf("claim=%+v", claim)
	}
	// New receipt arrives while generation 1 is leased: generation advances.
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('b'), "webhook")); r.State != B1BCommitted || r.Generation != 2 {
		t.Fatalf("superseding admit=%+v", r)
	}
	mustExec(t, ctx, p, `CREATE TABLE IF NOT EXISTS app.wh_d1d2_old_gen(id text PRIMARY KEY)`)
	t.Cleanup(func() { _, _ = p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_d1d2_old_gen`) })
	finish := p.B1BFinish(ctx, B1BFinishRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(2102), JobID: jobID,
			LeaseToken: claim.LeaseToken, BucketID: bucket, BucketEpoch: epoch, Scope: scope,
			ClaimedGeneration: 1, ExpectedAuthRevision: 1},
		Apply: func(ctx context.Context, tx pgxTx) error {
			_, err := tx.Exec(ctx, `INSERT INTO app.wh_d1d2_old_gen(id) VALUES($1)`, jobID)
			return err
		},
	})
	if finish.State != B1BCommitted || finish.Status != "superseded" {
		t.Fatalf("old finish=%+v", finish)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_d1d2_old_gen`)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND generation=2 AND dead_at IS NULL`, jobID)
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

func TestWHPerfD1D2ReadCoordinationFence(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 10, 10, 4, 4, 60)
	mustExec(t, ctx, p, `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":"99011","site_id":"MLB","logistic_type":"remote"}]'::jsonb WHERE id=$1`, testStoreA)
	mustExec(t, ctx, p, `DELETE FROM app.meli_order_discovery WHERE application_id=$1`, testApp)
	mustExec(t, ctx, p, `INSERT INTO app.meli_order_discovery
		(store_id,owner_user_id,parent_seller_id,application_id,site_id,logistic_type,seller_id,completed_to,next_due_at)
		VALUES($1,$2,$3,$4,'MLB','remote','99011',clock_timestamp()-interval '10 minutes',clock_timestamp()-interval '1 minute')`,
		testStoreA, testOwnerA, testParentA, testApp)
	var writer pgx.Tx
	defer func() {
		if writer != nil {
			_ = writer.Rollback(ctx)
		}
	}()
	err := p.D1DiscoverySweep(ctx, testApp, func(ctx context.Context, _ DiscoveryScope, _, _ time.Time, _ int) (DiscoveryPage, error) {
		var err error
		writer, err = p.DB.Begin(ctx)
		if err != nil {
			return DiscoveryPage{}, err
		}
		// A concurrent writer may insert a previously absent coordination row.
		if _, err := writer.Exec(ctx, `LOCK TABLE app.meli_order_read_coordination IN ROW EXCLUSIVE MODE`); err != nil {
			return DiscoveryPage{}, err
		}
		return DiscoveryPage{IDs: []string{"91009"}, Count: 1, Total: 1}, nil
	})
	if !errors.Is(err, ErrCapacity) {
		t.Fatalf("discovery crossed coordination writer: %v", err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id='91009'`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT cardinality(pending_ids) FROM app.meli_order_discovery WHERE application_id=$1 AND store_id=$2`, testApp, testStoreA)
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, p, `UPDATE app.meli_order_discovery SET next_due_at=clock_timestamp()-interval '1 second' WHERE application_id=$1 AND store_id=$2`, testApp, testStoreA)
	if err := p.D1DiscoverySweep(ctx, testApp, func(context.Context, DiscoveryScope, time.Time, time.Time, int) (DiscoveryPage, error) {
		return DiscoveryPage{}, errors.New("durably pending suffix must not be fetched again")
	}); err != nil {
		t.Fatalf("after writer release: %v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id='91009'`, testStoreA)
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}
