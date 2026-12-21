package notifications

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWHPerfD1D2IsolatedReceiverLedgerLifecycle(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucket, epoch := b1bAllocate(t, ctx, p, scope, 1, 0, 1, 1, 20)
	const token = "isolated-webhook-test-token-1234567890"
	handler, err := newD1Receiver(testApp, token, &d1WebhookSink{inbox: p})
	if err != nil {
		t.Fatal(err)
	}
	send := func(id, resource string, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"_id":%q,"application_id":%q,"user_id":%q,"topic":%q,"resource":%q,"received":"2026-01-01T01:00:00Z"}`,
			id, testApp, testChildA, testOrder, "/marketplace/orders/"+resource)
		req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
		req.Header.Set(ingressHeader, token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("delivery %s HTTP=%d want=%d", id, w.Code, want)
		}
	}
	send("d1-first", "100", http.StatusOK)
	send("d1-first", "100", http.StatusOK)
	send("d1-overflow", "200", http.StatusServiceUnavailable)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND generation=1`, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE resource_id='200'`)

	// A duplicate child mapping in another store must not become authorized
	// merely because the first store already has a receipt.
	var originalMarketplaces string
	if err := p.DB.QueryRow(ctx, `SELECT marketplaces::text FROM app.meli_store_connections WHERE id=$1`, testStoreB).Scan(&originalMarketplaces); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces=(SELECT marketplaces FROM app.meli_store_connections WHERE id=$1)
		WHERE id=$2`, testStoreA, testStoreB); err != nil {
		t.Fatal(err)
	}
	send("d1-first", "100", http.StatusForbidden)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	report, err := p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("after receiver: report=%+v err=%v", report, err)
	}

	// Restore the exact second-store mapping before the isolated claim.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=$2::jsonb WHERE id=$1`, testStoreB, originalMarketplaces); err != nil {
		t.Fatal(err)
	}
	jobID := b1bJobID(t, ctx, p, "100")
	claim := p.B1BClaim(ctx, B1BClaimRequest{
		OpID: b1bTestUUID(1101), AppID: testApp, Topics: []string{testOrder},
		JobID: jobID, Scope: scope, BucketID: bucket, BucketEpoch: epoch, ExpectedAuthRevision: 1,
	})
	if claim.State != B1BCommitted || claim.Status != "claimed" || claim.Generation != 1 {
		t.Fatalf("claim=%+v", claim)
	}
	// A fixture-only projection is written in exactly the same transaction as
	// terminal accounting and the outcome proof. No live handler is invoked.
	if _, err := p.DB.Exec(ctx, `CREATE TABLE app.wh_d1d2_fixture(id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_d1d2_fixture`); err != nil {
			t.Errorf("fixture cleanup: %v", err)
		}
	})
	finish := p.B1BFinish(ctx, B1BFinishRequest{
		B1BLeaseRequest: B1BLeaseRequest{
			OpID: b1bTestUUID(1102), JobID: jobID, LeaseToken: claim.LeaseToken,
			BucketID: bucket, BucketEpoch: epoch, Scope: scope,
			ClaimedGeneration: claim.Generation, ExpectedAuthRevision: claim.AuthRevision,
		},
		Apply: func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO app.wh_d1d2_fixture(id) VALUES($1)`, jobID)
			return err
		},
	})
	if finish.State != B1BCommitted || finish.Status != "finished" {
		t.Fatalf("finish=%+v", finish)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_d1d2_fixture WHERE id=$1`, jobID)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1`, jobID)
	b := b1bBucketRow(t, ctx, p, bucket)
	if b.OfficialUsed != 1 || b.ActiveUsed != 0 || b.ProofUsed != 4 || b.ProofNormal != 0 || b.ProofRecovery != 0 {
		t.Fatalf("terminal ledger=%+v", b)
	}
	report, err = p.B1BReconcile(ctx, bucket)
	if err != nil || !report.Consistent() {
		t.Fatalf("after finish: report=%+v err=%v", report, err)
	}
}

type d1AttemptCaptureSink struct {
	entered chan string
	release chan struct{}
}

func (s d1AttemptCaptureSink) Enqueue(ctx context.Context, _ Event) error {
	id, _ := ctx.Value(d1AttemptContextKey{}).(string)
	select {
	case s.entered <- id:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWHPerfD1D2ConcurrentHTTPAttemptIdentity(t *testing.T) {
	const token = "isolated-http-attempt-token-12345678"
	sink := d1AttemptCaptureSink{entered: make(chan string, 2), release: make(chan struct{})}
	handler, err := newD1Receiver(testApp, token, sink)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/100","received":"2026-01-01T01:00:00Z"}`,
		testApp, testChildA, testOrder)
	done := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() {
			req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
			req.Header.Set(ingressHeader, token)
			req.Header.Set(d1AttemptResponseHeader, "untrusted")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			done <- w
		}()
	}
	first, second := "", ""
	select {
	case first = <-sink.entered:
	case <-time.After(time.Second):
		t.Fatal("first HTTP attempt never reached sink")
	}
	select {
	case second = <-sink.entered:
	case <-time.After(time.Second):
		t.Fatal("second HTTP attempt never reached sink")
	}
	close(sink.release)
	if !b1bValidUUID(first) || !b1bValidUUID(second) || first == second {
		t.Fatalf("non-unique request context IDs: %q %q", first, second)
	}
	seen := map[string]bool{first: true, second: true}
	for i := 0; i < 2; i++ {
		w := <-done
		id := w.Header().Get(d1AttemptResponseHeader)
		if w.Code != http.StatusOK || !seen[id] {
			t.Fatalf("HTTP=%d attempt=%q", w.Code, id)
		}
		delete(seen, id)
	}
}
