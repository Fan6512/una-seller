package notifications

import (
	"context"
	"errors"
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
