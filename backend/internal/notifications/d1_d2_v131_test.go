package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type pgxTx = pgx.Tx

func d1Page(user string, ids ...int) []byte {
	return d1PageForApp(testApp, user, ids...)
}

func d1PageForApp(appID, user string, ids ...int) []byte {
	raw := `{"messages":[`
	for i, id := range ids {
		if i > 0 {
			raw += ","
		}
		raw += fmt.Sprintf(`{"_id":"p-%d","application_id":%q,"user_id":%q,"topic":"marketplace_items","resource":"/marketplace/resource/items/MLB%d/","received":"2026-11-20T00:00:00Z"}`, id, appID, user, id)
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

type d1TraceSnapshot struct {
	id     string
	stages []string
	proof  string
	state  string
}

type d1TracingSink struct {
	inner *d1WebhookSink
	done  chan d1TraceSnapshot
}

func (s *d1TracingSink) Enqueue(ctx context.Context, ev Event) error {
	err := s.inner.Enqueue(ctx, ev)
	if tr := d1TraceFrom(ctx); tr != nil {
		id, stages, proof, state := tr.snapshot()
		s.done <- d1TraceSnapshot{id: id, stages: stages, proof: proof, state: state}
	}
	return err
}

func d1StageIndex(stages []string, want string) int {
	for i, s := range stages {
		if s == want {
			return i
		}
	}
	return -1
}

func d1HoldOpLock(t *testing.T, ctx context.Context, p PostgresInbox, opID string) pgx.Tx {
	t.Helper()
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int,$2::int)`,
		b1bAdvisoryNamespace+b1bRankOperation, b1bHashKey("op:"+opID)); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	return tx
}

// R5: request-local diagnostics mark attempted stages, not wait durations
// or successful lock acquisitions. Check the durable proof separately.
func TestWHPerfD1D2AttemptStageTraceAndRequestBinding(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 10, 0, 4, 4, 100)
	const token = "isolated-attempt-trace-token-123456"
	sink := &d1TracingSink{inner: &d1WebhookSink{inbox: p}, done: make(chan d1TraceSnapshot, 4)}
	handler, err := newD1Receiver(testApp, token, sink)
	if err != nil {
		t.Fatal(err)
	}
	received := time.Now().UTC().Format(time.RFC3339Nano)
	send := func(id string) (string, d1TraceSnapshot, []byte) {
		t.Helper()
		body := fmt.Sprintf(`{"_id":%q,"application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/100","received":%q}`,
			id, testApp, testChildA, testOrder, received)
		req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
		req.Header.Set(ingressHeader, token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("delivery %s HTTP=%d", id, w.Code)
		}
		attempt := w.Header().Get(d1AttemptResponseHeader)
		if !b1bValidUUID(attempt) {
			t.Fatalf("attempt header=%q", attempt)
		}
		snap := <-sink.done
		if snap.id != attempt {
			t.Fatalf("trace id=%q header=%q", snap.id, attempt)
		}
		return attempt, snap, []byte(body)
	}
	first, snap, body := send("trace-first")
	if snap.state != "commit_ok" || snap.proof != "new" {
		t.Fatalf("first trace=%+v", snap)
	}
	order := []string{"pool_acquire", "pool_wait", "tx_begin", "lock:0", "lock:2", "lock:3", "lock:5", "proof:new"}
	last := -1
	for _, want := range order {
		idx := d1StageIndex(snap.stages, want)
		if idx <= last {
			t.Fatalf("stage %q missing or out of order in %v", want, snap.stages)
		}
		last = idx
	}
	parsed, err := parse(strings.NewReader(string(body)), testApp)
	if err != nil {
		t.Fatal(err)
	}
	var kind, result, resource, eventKey, source string
	if err := p.DB.QueryRow(ctx, `SELECT kind,result,resource_id,event_key,source
		FROM app.wh_b1b_proof WHERE operation_id=$1`, first).Scan(&kind, &result, &resource, &eventKey, &source); err != nil {
		t.Fatal(err)
	}
	if kind != "admission" || result != snap.proof || resource != "100" ||
		eventKey != parsed.Key || source != "webhook" {
		t.Fatalf("proof binding kind=%s result=%s resource=%s source=%s", kind, result, resource, source)
	}
	// A second HTTP request gets a new credential; its own proof records the
	// duplicate outcome and the first attempt proof is unchanged.
	second, snap2, _ := send("trace-first")
	if second == first || snap2.state != "commit_ok" || snap2.proof != "duplicate" {
		t.Fatalf("second attempt=%q trace=%+v", second, snap2)
	}
	var secondResult string
	if err := p.DB.QueryRow(ctx, `SELECT result FROM app.wh_b1b_proof WHERE operation_id=$1`, second).Scan(&secondResult); err != nil {
		t.Fatal(err)
	}
	if secondResult != "duplicate" {
		t.Fatalf("second proof result=%q", secondResult)
	}
	if err := p.DB.QueryRow(ctx, `SELECT result FROM app.wh_b1b_proof WHERE operation_id=$1`, first).Scan(&result); err != nil {
		t.Fatal(err)
	}
	if result != "new" {
		t.Fatalf("first proof changed to %q", result)
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

// R5 timeout: an HTTP attempt that times out waiting for an advisory lock must
// keep its own credential and remain UNKNOWN while a writer is active, then
// verify as not_committed without being retroactively confirmed by retry.
func TestWHPerfD1D2AttemptAdvisoryTimeoutUnknown(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 10, 0, 4, 4, 100)
	const token = "isolated-attempt-timeout-token-1234"
	sink := &d1TracingSink{inner: &d1WebhookSink{inbox: p}, done: make(chan d1TraceSnapshot, 4)}
	handler, err := newD1Receiver(testApp, token, sink)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	body := fmt.Sprintf(`{"_id":"timeout-first","application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/100","received":%q}`,
		testApp, testChildA, testOrder, started.Format(time.RFC3339Nano))
	parsed, err := parse(strings.NewReader(body), testApp)
	if err != nil {
		t.Fatal(err)
	}
	// Hold the writer fence exclusively in another connection so the HTTP
	// attempt blocks at the first advisory lock.
	blocker, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Rollback(ctx) }()
	if _, err := blocker.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int,$2::int)`,
		b1bAdvisoryNamespace+b1bRankWriter, b1bHashKey("wh-perf-v131-writer")); err != nil {
		t.Fatal(err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body)).WithContext(reqCtx)
	req.Header.Set(ingressHeader, token)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	cancel()
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("timeout HTTP=%d", w.Code)
	}
	attempt := w.Header().Get(d1AttemptResponseHeader)
	if !b1bValidUUID(attempt) {
		t.Fatalf("timeout attempt header=%q", attempt)
	}
	snap := <-sink.done
	if snap.id != attempt || snap.state == "commit_ok" || snap.proof != "" ||
		d1StageIndex(snap.stages, "pool_acquire") < 0 || d1StageIndex(snap.stages, "tx_begin") < 0 ||
		d1StageIndex(snap.stages, "lock:0") < 0 {
		t.Fatalf("timeout trace=%+v", snap)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, attempt)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	// While the writer fence is held, absence cannot be proven: UNKNOWN.
	inFlight := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: attempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if inFlight.State != B1BCommitUnknown || inFlight.Status != "writer_active" ||
		!errors.Is(inFlight.Err, ErrB1BRecoveryFenceBusy) {
		t.Fatalf("in-flight verify=%+v", inFlight)
	}
	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	notCommitted := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: attempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if notCommitted.State != B1BCommitted || notCommitted.Status != "not_committed" {
		t.Fatalf("timeout verify=%+v", notCommitted)
	}
	// A separate later attempt succeeds, but the timed-out attempt stays
	// not_committed and never inherits the later proof.
	okReq := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
	okReq.Header.Set(ingressHeader, token)
	okW := httptest.NewRecorder()
	handler.ServeHTTP(okW, okReq)
	if okW.Code != http.StatusOK {
		t.Fatalf("retry HTTP=%d", okW.Code)
	}
	okAttempt := okW.Header().Get(d1AttemptResponseHeader)
	<-sink.done
	if okAttempt == attempt {
		t.Fatal("retry reused attempt identity")
	}
	firstAgain := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: attempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if firstAgain.State != B1BCommitted || firstAgain.Status != "not_committed" {
		t.Fatalf("timed-out attempt changed after later success: %+v", firstAgain)
	}
	okVerify := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: okAttempt, StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: parsed.Key, Source: "webhook", ReceivedAt: started},
	})
	if okVerify.State != B1BCommitted || okVerify.Status != "committed" || okVerify.Proof == nil {
		t.Fatalf("retry verify=%+v", okVerify)
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

// R5 negative controls: missing credential inside the retention window is
// not_committed, outside it is UNKNOWN/expired, and an admission without a
// request-bound credential is rejected by the sink.
func TestWHPerfD1D2AttemptMissingCredential(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	_, _ = b1bAllocate(t, ctx, p, scope, 10, 0, 4, 4, 100)
	started := time.Now().UTC()
	missing := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: d1NewUUID(), StartedAt: started,
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: b1bKey('z'), Source: "webhook", ReceivedAt: started},
	})
	if missing.State != B1BCommitted || missing.Status != "not_committed" {
		t.Fatalf("missing in-window verify=%+v", missing)
	}
	expired := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
		AttemptID: d1NewUUID(), StartedAt: started.Add(-31 * 24 * time.Hour),
		Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: "100",
			EventKey: b1bKey('z'), Source: "webhook", ReceivedAt: started},
	})
	if expired.State != B1BCommitUnknown || expired.Status != "expired" || !errors.Is(expired.Err, ErrB1BProofExpired) {
		t.Fatalf("missing out-of-window verify=%+v", expired)
	}
	// The sink must not self-generate a detached credential.
	sink := &d1WebhookSink{inbox: p}
	ev := Event{ApplicationID: testApp, UserID: testChildA, Topic: testOrder,
		ResourceID: "/marketplace/orders/100", Key: b1bKey('z'), ReceivedAt: started}
	if err := sink.Enqueue(ctx, ev); !errors.Is(err, ErrB1BInvalidInput) {
		t.Fatalf("sink without request credential err=%v", err)
	}
}

// R5 concurrent counterexample: two real HTTP attempts for different events
// must each carry a distinct identity whose durable proof binds only its own
// resource/event and rejects the other request's identity.
func TestWHPerfD1D2ConcurrentAttemptIdentityBoundToEvent(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, _ := b1bAllocate(t, ctx, p, scope, 10, 0, 5, 5, 120)
	const token = "isolated-attempt-concurrent-token-12"
	sink := &d1TracingSink{inner: &d1WebhookSink{inbox: p}, done: make(chan d1TraceSnapshot, 8)}
	handler, err := newD1Receiver(testApp, token, sink)
	if err != nil {
		t.Fatal(err)
	}
	received := time.Now().UTC()
	resources := []string{"600", "601"}
	bodies := make([]string, len(resources))
	events := make([]Event, len(resources))
	for i, res := range resources {
		bodies[i] = fmt.Sprintf(`{"_id":"conc-%s","application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/%s","received":%q}`,
			res, testApp, testChildA, testOrder, res, received.Format(time.RFC3339Nano))
		ev, err := parse(strings.NewReader(bodies[i]), testApp)
		if err != nil {
			t.Fatal(err)
		}
		events[i] = ev
	}
	recs := make([]*httptest.ResponseRecorder, len(resources))
	var wg sync.WaitGroup
	for i := range resources {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(bodies[i]))
			req.Header.Set(ingressHeader, token)
			req.Header.Set(d1AttemptResponseHeader, "client-supplied-ignored")
			recs[i] = httptest.NewRecorder()
			handler.ServeHTTP(recs[i], req)
		}(i)
	}
	wg.Wait()
	snaps := map[string]d1TraceSnapshot{}
	for i := 0; i < len(resources); i++ {
		snap := <-sink.done
		snaps[snap.id] = snap
	}
	seen := map[string]bool{}
	for i, res := range resources {
		if recs[i].Code != http.StatusOK {
			t.Fatalf("request %s HTTP=%d", res, recs[i].Code)
		}
		attempt := recs[i].Header().Get(d1AttemptResponseHeader)
		if !b1bValidUUID(attempt) || seen[attempt] {
			t.Fatalf("attempt %q invalid or reused", attempt)
		}
		seen[attempt] = true
		snap, ok := snaps[attempt]
		if !ok || snap.state != "commit_ok" || snap.proof != "new" {
			t.Fatalf("request %s trace=%+v", res, snap)
		}
		own := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
			AttemptID: attempt, StartedAt: received,
			Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: res,
				EventKey: events[i].Key, Source: "webhook", ReceivedAt: received},
		})
		if own.State != B1BCommitted || own.Status != "committed" || own.Proof == nil ||
			ptrVal(own.Proof.ResourceID) != res || ptrVal(own.Proof.EventKey) != events[i].Key {
			t.Fatalf("own verify %s=%+v", res, own)
		}
		other := p.B1BVerifyAdmissionAttempt(ctx, B1BAdmissionAttemptVerifyRequest{
			AttemptID: attempt, StartedAt: received,
			Admission: &B1BAdmission{Scope: scope, Topic: testOrder, ResourceID: resources[1-i],
				EventKey: events[1-i].Key, Source: "webhook", ReceivedAt: received},
		})
		if other.State != B1BConfirmedRollback || !errors.Is(other.Err, ErrB1BOperationConflict) {
			t.Fatalf("swapped identity verify %s=%+v", res, other)
		}
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

// F-03: Expire and Prune must declare referenced rank-1 operations before
// touching job/proof rows; holding one of those operations in another
// connection blocks the whole maintenance transaction without partial deletes.
func TestWHPerfD1D2MaintenanceDeclaresOperations(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 10, 2, 4, 4, 100)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted || r.Status != "new" {
		t.Fatalf("admit=%+v", r)
	}
	jobID := b1bJobID(t, ctx, p, "100")
	claimOp := b1bTestUUID(4101)
	claim := p.B1BClaim(ctx, B1BClaimRequest{OpID: claimOp, AppID: testApp, Topics: []string{testOrder},
		JobID: jobID, Scope: scope, BucketID: bucket, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if claim.State != B1BCommitted || claim.Status != "claimed" {
		t.Fatalf("claim=%+v", claim)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET attempts=8,lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	holder := d1HoldOpLock(t, ctx, p, claimOp)
	ectx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	exp := p.B1BExpireExhaustedLeases(ectx, B1BExpireRequest{AppID: testApp, Topics: []string{testOrder}, Limit: 10})
	cancel()
	if exp.State == B1BCommitted || exp.Expired != 0 {
		t.Fatalf("expire crossed held operation: %+v", exp)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND dead_at IS NULL AND lease_token IS NOT NULL`, jobID)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1 AND resolved=false`, claimOp)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	exp = p.B1BExpireExhaustedLeases(ctx, B1BExpireRequest{AppID: testApp, Topics: []string{testOrder}, Limit: 10})
	if exp.State != B1BCommitted || exp.Expired != 1 {
		t.Fatalf("expire after release=%+v", exp)
	}
	// Prune: age the dead job/receipt and add an expired resolved proof.
	proofOp := b1bTestUUID(4102)
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()-interval '31 days' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_inbox SET enqueued_at=clock_timestamp()-interval '8 days' WHERE store_id=$1`, testStoreA); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `INSERT INTO app.wh_b1b_proof
		(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,resolved,recorded_at,expires_at)
		VALUES($1,'recovery','old_resolved',$2,$3,$4,$5,true,clock_timestamp()-interval '31 days',clock_timestamp()-interval '30 days')`,
		proofOp, bucket, testStoreA, testOwnerA, testApp); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET proof_used=proof_used+1 WHERE id=$1`, bucket); err != nil {
		t.Fatal(err)
	}
	holder = d1HoldOpLock(t, ctx, p, proofOp)
	ectx, cancel = context.WithTimeout(ctx, 250*time.Millisecond)
	pr := p.B1BPrune(ectx, B1BPruneRequest{Batch: 10})
	cancel()
	if pr.State == B1BCommitted || pr.ProofsDeleted != 0 || pr.DeadDeleted != 0 || pr.ReceiptsDeleted != 0 {
		t.Fatalf("prune crossed held operation: %+v", pr)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, proofOp)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1`, jobID)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	pr = p.B1BPrune(ctx, B1BPruneRequest{Batch: 10})
	if pr.State != B1BCommitted || pr.ProofsDeleted != 1 || pr.DeadDeleted != 1 || pr.ReceiptsDeleted != 1 {
		t.Fatalf("prune after release=%+v", pr)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, proofOp)
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

// F-03: Recovery declares both rank-1 operations in one sorted plan and keeps
// the original operation as a non-blocking fence before lower-rank locks.
func TestWHPerfD1D2RecoverFenceBeforeTargetLock(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 2, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted {
		t.Fatalf("admit=%+v", r)
	}
	jobID := b1bJobID(t, ctx, p, "100")
	claimOp := b1bTestUUID(4201)
	claim := p.B1BClaim(ctx, B1BClaimRequest{OpID: claimOp, AppID: testApp, Topics: []string{testOrder},
		JobID: jobID, Scope: scope, BucketID: bucket, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if claim.State != B1BCommitted || claim.Status != "claimed" {
		t.Fatalf("claim=%+v", claim)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	holder := d1HoldOpLock(t, ctx, p, claimOp)
	recOp := b1bTestUUID(4202)
	req := B1BRecoverRequest{OpID: recOp, OriginalOperationID: claimOp, OriginalStartedAt: time.Now(),
		BucketID: bucket, BucketEpoch: epoch, JobID: jobID, JobGeneration: claim.Generation, LeaseToken: claim.LeaseToken}
	rec := p.B1BRecoverOperation(ctx, req)
	if rec.State != B1BConfirmedRollback || !errors.Is(rec.Err, ErrB1BRecoveryFenceBusy) {
		t.Fatalf("recover crossed held operation: %+v", rec)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, recOp)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1 AND resolved=false`, claimOp)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	rec = p.B1BRecoverOperation(ctx, req)
	if rec.State != B1BCommitted || rec.Status != "expired_requeued" {
		t.Fatalf("recover after release=%+v", rec)
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

func TestWHPerfD1D2RecoverPhysicalKeyCollision(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 2, 40)
	// Distinct fixture UUIDs that share the same physical rank-1 key.
	const original = "7b0c1980-c011-4000-8000-000000000000"
	const recovery = "6d591070-c011-4000-8000-000000000000"
	if original == recovery || b1bHashKey("op:"+original) != b1bHashKey("op:"+recovery) {
		t.Fatal("fixture does not exercise a physical key collision")
	}
	req := B1BRecoverRequest{OpID: recovery, OriginalOperationID: original, OriginalStartedAt: time.Now(),
		BucketID: bucket, BucketEpoch: epoch}
	holder := d1HoldOpLock(t, ctx, p, original)
	defer func() { _ = holder.Rollback(ctx) }()
	before := b1bBucketRow(t, ctx, p, bucket)
	// Keep the original lock held throughout the call. A blocking X would
	// hit the test deadline, not return the required busy sentinel.
	busyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	first := p.B1BRecoverOperation(busyCtx, req)
	cancel()
	if first.State != B1BConfirmedRollback || !errors.Is(first.Err, ErrB1BRecoveryFenceBusy) || first.Proof != nil {
		t.Fatalf("recovery did not fail fast on the original fence: %+v", first)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1 OR operation_id=$2`,
		recovery, original)
	if got := b1bBucketRow(t, ctx, p, bucket); got != before {
		t.Fatalf("busy recovery changed the bucket: before=%+v after=%+v", before, got)
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	done := p.B1BRecoverOperation(ctx, req)
	if done.State != B1BCommitted || done.Status != "not_committed" ||
		done.Proof == nil || ptrVal(done.Proof.OriginalOperationID) != original {
		t.Fatalf("recovery after releasing fence: %+v", done)
	}
	replay := p.B1BRecoverOperation(ctx, req)
	if replay.State != B1BCommitted || replay.Status != "idempotent" || replay.Proof == nil {
		t.Fatalf("idempotent replay after releasing fence: %+v", replay)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1 AND original_operation_id=$2`,
		recovery, original)
	if got := b1bBucketRow(t, ctx, p, bucket); got.ProofUsed != before.ProofUsed+1 {
		t.Fatalf("recovery must charge exactly one proof unit, before=%+v after=%+v", before, got)
	}
}

// R3: every ledger A/D change (Expire and terminal Recover) takes the App S
// fence after lower-rank locks and yields to an active background intent.
func TestWHPerfD1D2ExpireRecoverAppFence(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 10, 2, 4, 4, 100)
	for i, res := range []string{"100", "200"} {
		if r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook")); r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	claimReq := func(n int, job string) B1BClaimRequest {
		return B1BClaimRequest{OpID: b1bTestUUID(n), AppID: testApp, Topics: []string{testOrder},
			JobID: job, Scope: scope, BucketID: bucket, BucketEpoch: epoch, ExpectedAuthRevision: 1}
	}
	job1, job2 := b1bJobID(t, ctx, p, "100"), b1bJobID(t, ctx, p, "200")
	c1 := p.B1BClaim(ctx, claimReq(4301, job1))
	c2 := p.B1BClaim(ctx, claimReq(4302, job2))
	if c1.State != B1BCommitted || c2.State != B1BCommitted {
		t.Fatalf("claims=%+v %+v", c1, c2)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET attempts=8,lease_until=clock_timestamp()-interval '1 second' WHERE id IN ($1,$2)`, job1, job2); err != nil {
		t.Fatal(err)
	}
	intent, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: testApp, Owner: "replay",
		Operation: "ad-fence", PageKey: "ad-fence", Window: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	exp := p.B1BExpireExhaustedLeases(ctx, B1BExpireRequest{AppID: testApp, Topics: []string{testOrder}, Limit: 10})
	if exp.State != B1BConfirmedRollback || !errors.Is(exp.Err, ErrD1IntentYield) {
		t.Fatalf("expire bypassed app fence: %+v", exp)
	}
	recReq := B1BRecoverRequest{OpID: b1bTestUUID(4303), OriginalOperationID: c2.OpID, OriginalStartedAt: time.Now(),
		BucketID: bucket, BucketEpoch: epoch, JobID: job2, JobGeneration: c2.Generation, LeaseToken: c2.LeaseToken}
	rec := p.B1BRecoverOperation(ctx, recReq)
	if rec.State != B1BConfirmedRollback || !errors.Is(rec.Err, ErrD1IntentYield) {
		t.Fatalf("terminal recover bypassed app fence: %+v", rec)
	}
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_jobs WHERE dead_at IS NULL AND lease_token IS NOT NULL`)
	if err := p.D1IntentAbort(ctx, testApp, intent.Token, intent.Epoch); err != nil {
		t.Fatal(err)
	}
	rec = p.B1BRecoverOperation(ctx, recReq)
	if rec.State != B1BCommitted || rec.Status != "expired_terminal" {
		t.Fatalf("recover after abort=%+v", rec)
	}
	row := b1bBucketRow(t, ctx, p, bucket)
	if row.ActiveUsed != 1 || row.DeadUsed != 1 {
		t.Fatalf("after terminal recover=%+v", row)
	}
	exp = p.B1BExpireExhaustedLeases(ctx, B1BExpireRequest{AppID: testApp, Topics: []string{testOrder}, Limit: 10})
	if exp.State != B1BCommitted || exp.Expired != 1 {
		t.Fatalf("expire after abort=%+v", exp)
	}
	row = b1bBucketRow(t, ctx, p, bucket)
	if row.ActiveUsed != 0 || row.DeadUsed != 2 {
		t.Fatalf("after expire=%+v", row)
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}

// R3/read coordination: Claim takes the rank-4 SHARE fence after locking the
// job in both fresh-claim and idempotent replay paths. A concurrent writer on
// the coordination table blocks the claim instead of allowing a lease.
func TestWHPerfD1D2ClaimReadCoordinationFence(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 10, 0, 4, 4, 100)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted {
		t.Fatalf("admit=%+v", r)
	}
	jobID := b1bJobID(t, ctx, p, "100")
	req := B1BClaimRequest{OpID: b1bTestUUID(4401), AppID: testApp, Topics: []string{testOrder},
		JobID: jobID, Scope: scope, BucketID: bucket, BucketEpoch: epoch, ExpectedAuthRevision: 1}
	writer, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `LOCK TABLE app.meli_order_read_coordination IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	blocked := p.B1BClaim(ctx, req)
	if blocked.State != B1BConfirmedRollback || !errors.Is(blocked.Err, ErrCapacity) {
		t.Fatalf("fresh claim crossed coordination writer: %+v", blocked)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, req.OpID)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND lease_token IS NULL AND attempts=0`, jobID)
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	claim := p.B1BClaim(ctx, req)
	if claim.State != B1BCommitted || claim.Status != "claimed" {
		t.Fatalf("claim after release=%+v", claim)
	}
	writer, err = p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Exec(ctx, `LOCK TABLE app.meli_order_read_coordination IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	replayBlocked := p.B1BClaim(ctx, req)
	if replayBlocked.State != B1BConfirmedRollback || !errors.Is(replayBlocked.Err, ErrCapacity) {
		t.Fatalf("replay claim crossed coordination writer: %+v", replayBlocked)
	}
	if err := writer.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	replay := p.B1BClaim(ctx, req)
	if replay.State != B1BCommitted || replay.Status != "idempotent" || replay.LeaseToken != claim.LeaseToken {
		t.Fatalf("replay after release=%+v", replay)
	}
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile=%+v err=%v", report, err)
	}
}
