package notifications

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"testing"
)

func TestNotificationHintOnlyFinishPostgres(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	const topic = "marketplace_messages"
	const resource = "a35cf79864a845ca9a3bf6aee59bb4d7"
	h := testReceiver(t, p)
	assertACK(t, h, 200, topic, resource, testChildA, "hint-trigger")
	w := NewWorker(p, testApp, map[string]Prepare{
		topic: func(context.Context, Job) (VerifiedResource, error) {
			return VerifiedResource{}, errors.New("unexpected prepare")
		},
	})
	j, err := w.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	applied := 0
	hint := VerifiedResource{Topic: topic, SellerID: j.NotificationUserID, HintOnly: true,
		Apply: func(context.Context, LocalWriter) error {
			applied++
			return nil
		}}
	for _, bad := range []VerifiedResource{
		{Topic: topic, ResourceID: resource, SellerID: j.NotificationUserID, HintOnly: true, Apply: hint.Apply},
		{Topic: topic, SellerID: testChildB, HintOnly: true, Apply: hint.Apply},
		{Topic: "marketplace_questions", SellerID: j.NotificationUserID, HintOnly: true, Apply: hint.Apply},
		{Topic: topic, SellerID: j.NotificationUserID, Apply: hint.Apply},
	} {
		if err := w.finish(ctx, j, bad); !errors.Is(err, ErrScope) || applied != 0 {
			t.Fatalf("unsafe hint result accepted: %v", err)
		}
	}
	otherJob := j
	otherJob.Topic, otherJob.ResourceID = "marketplace_questions", "123"
	otherHint := hint
	otherHint.Topic = otherJob.Topic
	if err := w.finish(ctx, otherJob, otherHint); !errors.Is(err, ErrScope) || applied != 0 {
		t.Fatalf("non-message hint result accepted: %v", err)
	}
	if err := w.finish(ctx, j, hint); err != nil || applied != 1 {
		t.Fatalf("authenticated hint trigger did not complete: %v", err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1`, testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_customer_notifications WHERE store_id=$1`, testStoreA)
}

func TestNotificationPausedStoresDoNotClaimPostgres(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	const messages = "marketplace_messages"
	h := testReceiver(t, p)
	assertACK(t, h, 200, messages, "a35cf79864a845ca9a3bf6aee59bb4d8", testChildA, "paused-msg")
	assertACK(t, h, 200, testOrder, "990111", testChildA, "paused-order")
	assertACK(t, h, 200, testOrder, "990222", testChildB, "active-order")
	if _, err := p.DB.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=false,messages_enabled=false WHERE id=$1::uuid", testStoreA); err != nil {
		t.Fatal(err)
	}
	// Retried already-committed delivery remains an ACK, but a new paused
	// delivery is explicitly not accepted, so it cannot grow the parked backlog.
	assertACK(t, h, 200, testOrder, "990111", testChildA, "paused-order")
	assertACK(t, h, 503, testOrder, "990333", testChildA, "paused-new-order")
	assertACK(t, h, 503, messages, "e35cf79864a845ca9a3bf6aee59bb4d8", testChildA, "paused-new-message")
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1`, testStoreA)
	assertACK(t, h, 200, testOrder, "990444", testChildB, "active-new-order")
	badPrepare := func(context.Context, Job) (VerifiedResource, error) {
		return VerifiedResource{}, errors.New("unexpected platform prepare")
	}
	w := NewWorker(p, testApp, map[string]Prepare{messages: badPrepare, testOrder: badPrepare})
	j, err := w.claim(ctx)
	if err != nil || j.StoreID != testStoreB {
		t.Fatalf("other store not independently eligible: store=%s err=%v", j.StoreID, err)
	}
	j, err = w.claim(ctx)
	if err != nil || j.StoreID != testStoreB {
		t.Fatalf("new active order not claimed: %v", err)
	}
	if _, err = w.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("paused store unexpectedly claimed: %v", err)
	}
	assertCount(t, ctx, p, 2, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND attempts=0 AND lease_token IS NULL AND dead_at IS NULL`, testStoreA)
	if _, err := p.DB.Exec(ctx, "UPDATE app.meli_store_connections SET operations_enabled=true WHERE id=$1::uuid", testStoreA); err != nil {
		t.Fatal(err)
	}
	assertACK(t, h, 503, messages, "e35cf79864a845ca9a3bf6aee59bb4d8", testChildA, "paused-new-message")
	j, err = w.claim(ctx)
	if err != nil || j.StoreID != testStoreA || j.Topic != testOrder {
		t.Fatalf("enabled store order not resumed independently of message switch: store=%s topic=%s err=%v", j.StoreID, j.Topic, err)
	}
	if _, err = w.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("message intake switch bypassed: %v", err)
	}
	if _, err := p.DB.Exec(ctx, "UPDATE app.meli_store_connections SET messages_enabled=true WHERE id=$1::uuid", testStoreA); err != nil {
		t.Fatal(err)
	}
	j, err = w.claim(ctx)
	if err != nil || j.StoreID != testStoreA || j.Topic != messages {
		t.Fatalf("message did not resume: store=%s topic=%s err=%v", j.StoreID, j.Topic, err)
	}
}
