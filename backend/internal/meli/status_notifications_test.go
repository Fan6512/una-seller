package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

func TestMarketplaceStatusNotificationsPostgres(t *testing.T) {
	var closed atomic.Bool
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		status, updated := "opened", "2026-11-21T00:00:00Z"
		if closed.Load() {
			status, updated = "closed", "2026-11-22T00:00:00Z"
		}
		switch r.URL.Path {
		case "/marketplace/v2/claims/123":
			fmt.Fprintf(w, `{"id":123,"resource_id":700,"resource":"shipment","status":%q,
"stage":"dispute","type":"mediations","reason_id":"PDD9939","site_id":"MLB","last_updated":%q,
"players":[{"type":"sender","role":"respondent","user_id":987654,"available_actions":[
{"action":"refund","mandatory":true,"due_date":"2026-11-23T09:00:00.000Z"},
{"action":"allow_return","mandatory":false,"due_date":"2026-11-24T09:00:00.000Z"}]},
{"type":"receiver","role":"complainant","user_id":111}]}`, status, updated)
		case "/marketplace/v2/claims/123/detail":
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, `{"action_responsible":"respondent","due_date":null}`)
		case "/marketplace/items/MLB123":
			fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused","sub_status":["under_review"],
"price":29.87,"available_quantity":0,"last_updated":"2026-11-22T00:00:00Z"}`)
		case "/marketplace/items/MLM123":
			fmt.Fprint(w, `{"id":"MLM123","site_id":"MLM","seller_id":987654,"status":"active","sub_status":[],
"price":10.5,"available_quantity":3,"last_updated":"2026-11-22T00:00:00Z"}`)
		default:
			http.NotFound(w, r)
		}
	})
	job := c.job("marketplace_claims", "123", "987654")
	first, err := c.prepare(t, job)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, first); err != nil {
		t.Fatal(err)
	}
	if got := c.count(t, `SELECT count(*) FROM app.meli_claim_notifications WHERE store_id=$1
AND claim_id='123' AND seller_mandatory AND action_responsible='seller'
AND detail_responsible_raw='respondent' AND detail_http_status=206 AND detail_due_state='null'
AND claim_evidence='incomplete' AND due_at='2026-11-23T09:00:00Z'::timestamptz
AND claim_evidence_checked_at=checked_at`, c.store); got != 1 {
		t.Fatal("partial detail erased mandatory claim evidence")
	}
	closed.Store(true)
	newer, err := c.prepare(t, job)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, newer); err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, first); err != nil {
		t.Fatal(err)
	}
	if got := c.count(t, `SELECT count(*) FROM app.meli_claim_notifications WHERE store_id=$1
AND claim_id='123' AND resource_type='shipment' AND related_id='700' AND status='closed'
AND due_at='2026-11-23T09:00:00Z'::timestamptz AND allowed_actions='allow_return,refund'`, c.store); got != 1 {
		t.Fatal("claim status, due date or allowed actions missing")
	}
	item, err := c.prepare(t, c.job("marketplace_items", "MLB123", "987654"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, item); err != nil {
		t.Fatal(err)
	}
	if got := c.count(t, `SELECT count(*) FROM app.meli_item_notifications WHERE store_id=$1
AND item_id='MLB123' AND status='paused' AND sub_status='under_review'
AND price=29.87 AND available_quantity=0`, c.store); got != 1 {
		t.Fatal("item projection missing price or review status")
	}
	if _, err := c.prepare(t, c.job("marketplace_items", "MLM123", "987654")); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("wrong site accepted: %v", err)
	}
	if got := c.count(t, `SELECT count(*) FROM app.meli_published_listings WHERE store_id=$1`, c.store); got != 0 {
		t.Fatal("notification overwrote listing cache")
	}
	if _, err := c.db.Exec(t.Context(), `UPDATE app.meli_store_connections SET status='disconnected' WHERE id=$1`, c.store); err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, item); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("revoked store accepted: %v", err)
	}
}

func TestClaimActionScopeAndMandatoryDeadline(t *testing.T) {
	auth := AuthorizedStore{SellerID: "1234", Verified: true, Markets: []Marketplace{
		{UserID: "987654", SiteID: "MLB", LogisticType: "remote"},
		{UserID: "987655", SiteID: "MLB", LogisticType: "remote"},
	}}
	job := notifications.Job{Topic: "marketplace_claims", ResourceID: "123", NotificationUserID: "987654"}
	// The seller is the complainant. The buyer respondent has different actions.
	payload := func(other string, sellerActions string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":123,"resource_id":700,"resource":"shipment",
"status":"opened","stage":"claim","type":"mediations","reason_id":"PNR9503","site_id":"MLB",
"last_updated":"2026-11-22T00:00:00Z","players":[
{"type":"sender","role":"complainant","user_id":987654,"available_actions":%s},
{"type":"receiver","role":"respondent","user_id":%s,"available_actions":[{"action":"buyer_action","mandatory":true,"due_date":"2026-11-22T01:00:00Z"}]}]}`, sellerActions, other))
	}
	actions := `[{"action":"send_message_to_mediator","mandatory":false,"due_date":"2026-11-22T02:00:00Z"},
{"action":"add_shipping_evidence","mandatory":true,"due_date":"2026-11-23T09:00:00Z"}]`
	n, err := decodeMarketplaceStatusNotice(payload("111", actions), job, auth, time.Now())
	if err != nil || n.actions != "add_shipping_evidence,send_message_to_mediator" ||
		n.dueAt == nil || n.dueAt.Format(time.RFC3339) != "2026-11-23T09:00:00Z" {
		t.Fatalf("wrong seller actions or mandatory deadline: %+v %v", n, err)
	}
	n, err = decodeMarketplaceStatusNotice(payload("111", `[{"action":"send_message_to_mediator","mandatory":false,"due_date":"2026-11-22T02:00:00Z"}]`), job, auth, time.Now())
	if err != nil || n.dueAt != nil {
		t.Fatalf("optional action reported as mandatory: %+v %v", n, err)
	}
	if _, err := decodeMarketplaceStatusNotice(payload("987655", actions), job, auth, time.Now()); !errors.Is(err, notifications.ErrScope) {
		t.Fatalf("notification user disambiguated two mapped participants: %v", err)
	}
	n, err = decodeMarketplaceStatusNotice(payload("111", `[{"action":"refund","mandatory":true,"due_date":"bad"}]`), job, auth, time.Now())
	if err != nil || !n.claim.mandatory || !n.claim.mandatoryDateIncomplete || n.dueAt != nil {
		t.Fatalf("invalid mandatory deadline must retain obligation without invented date: %+v %v", n, err)
	}
	n, err = decodeMarketplaceStatusNotice(payload("111", `[{"action":"refund","mandatory":true,"due_date":123}]`), job, auth, time.Now())
	if err != nil || !n.claim.mandatory || !n.claim.mandatoryDateIncomplete || n.dueAt != nil {
		t.Fatalf("malformed mandatory deadline must retain obligation: %+v %v", n, err)
	}
	applyClaimDetail(&n, json.RawMessage(`{"action_responsible":"complainant","due_date":null}`), http.StatusPartialContent, nil)
	if n.claim.responsible != "seller" || n.claim.evidence != "incomplete" {
		t.Fatalf("seller complainant responsibility not resolved: %+v", n.claim)
	}
	n, err = decodeMarketplaceStatusNotice(payload("111", actions), job, auth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	applyClaimDetail(&n, json.RawMessage(`{"action_responsible":"respondent","due_date":null}`), http.StatusOK, nil)
	if n.claim.responsible != "buyer" || n.claim.evidence != "conflict" || n.dueAt == nil {
		t.Fatalf("conflict must retain mandatory obligation: %+v", n.claim)
	}
	n, err = decodeMarketplaceStatusNotice(payload("111", `[]`), job, auth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	applyClaimDetail(&n, json.RawMessage(`{"action_responsible":"mediator","due_date":null}`), http.StatusOK, nil)
	if n.claim.responsible != "mediator" || n.claim.evidence != "verified" {
		t.Fatalf("mediator responsibility: %+v", n.claim)
	}

	// 206 is not evidence of missing operational fields by itself.
	for _, tc := range []struct {
		name, actions, detail, responsible, evidence, earliest string
	}{
		{"partial buyer", `[]`, `{"action_responsible":"respondent","due_date":null}`, "buyer", "verified", ""},
		{"partial mediator", `[]`, `{"action_responsible":"mediator","due_date":null}`, "mediator", "verified", ""},
		{"partial missing date field", `[]`, `{"action_responsible":"mediator"}`, "mediator", "incomplete", ""},
		{"partial missing actions", `null`, `{"action_responsible":"respondent","due_date":null}`, "buyer", "incomplete", ""},
		{"missing mandatory", `[{"action":"refund","due_date":null}]`, `{"action_responsible":"respondent","due_date":null}`, "buyer", "incomplete", ""},
		{"null mandatory", `[{"action":"refund","mandatory":null}]`, `{"action_responsible":"mediator","due_date":null}`, "mediator", "incomplete", ""},
		{"malformed mandatory", `[{"action":"refund","mandatory":"false"}]`, `{"action_responsible":"respondent","due_date":null}`, "buyer", "incomplete", ""},
		{"unknown flag retains known obligation", `[{"action":"refund","mandatory":true,"due_date":"2026-11-23T09:00:00Z"},{"action":"add_shipping_evidence"}]`, `{"action_responsible":"seller","due_date":"2026-11-24T09:00:00Z"}`, "seller", "incomplete", "2026-11-23T09:00:00Z"},
		{"partial observed seller", actions, `{"action_responsible":"complainant","due_date":null}`, "seller", "incomplete", "2026-11-23T09:00:00Z"},
		{"partial matching seller", actions, `{"action_responsible":"complainant","due_date":"2026-11-23T05:00:00-04:00"}`, "seller", "verified", "2026-11-23T09:00:00Z"},
		{"later mandatory", `[{"action":"refund","mandatory":true,"due_date":"2026-11-23T09:00:00Z"},{"action":"add_shipping_evidence","mandatory":true,"due_date":"2026-11-24T09:00:00Z"}]`, `{"action_responsible":"seller","due_date":"2026-11-24T05:00:00-04:00"}`, "seller", "verified", "2026-11-23T09:00:00Z"},
		{"unmatched mandatory", actions, `{"action_responsible":"seller","due_date":"2026-11-25T09:00:00Z"}`, "seller", "conflict", "2026-11-23T09:00:00Z"},
		{"optional deadline is not a match", actions, `{"action_responsible":"seller","due_date":"2026-11-22T02:00:00Z"}`, "seller", "conflict", "2026-11-23T09:00:00Z"},
		{"unknown second mandatory date", `[{"action":"refund","mandatory":true,"due_date":"2026-11-23T09:00:00Z"},{"action":"add_shipping_evidence","mandatory":true,"due_date":null}]`, `{"action_responsible":"seller","due_date":"2026-11-24T09:00:00Z"}`, "seller", "incomplete", "2026-11-23T09:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, err := decodeMarketplaceStatusNotice(payload("111", tc.actions), job, auth, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			applyClaimDetail(&n, json.RawMessage(tc.detail), http.StatusPartialContent, nil)
			earliest := ""
			if n.dueAt != nil {
				earliest = n.dueAt.Format(time.RFC3339)
			}
			if n.claim.responsible != tc.responsible || n.claim.evidence != tc.evidence ||
				n.claim.httpStatus != http.StatusPartialContent || earliest != tc.earliest {
				t.Fatalf("unexpected detail reconciliation: %+v earliest=%q", n.claim, earliest)
			}
		})
	}
}

func TestItemNotificationOptionalFieldsAndStaleSnapshotPostgres(t *testing.T) {
	var version atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/marketplace/items/MLB123" {
			http.NotFound(w, r)
			return
		}
		switch version.Load() {
		case 0:
			fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused",
"sub_status":["under_review"],"price":29.87,"available_quantity":45,"last_updated":"2026-11-22T00:00:00Z"}`)
		case 1:
			fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused",
"last_updated":"2026-11-23T00:00:00Z"}`)
		case 2:
			fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"active",
"sub_status":[],"price":0,"available_quantity":0,"last_updated":"2026-11-24T00:00:00Z"}`)
		case 3:
			fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused",
"sub_status":["under_review"],"price":99,"available_quantity":99,"last_updated":"2026-11-21T00:00:00Z"}`)
		default:
			fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":987654,"status":"paused",
"sub_status":["aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","cccccccccccccccccccccccccccccccccccccccc","dddddddddddddddddddddddddddddddddddddddd"],"last_updated":"2026-11-25T00:00:00Z"}`)
		}
	})
	job := c.job("marketplace_items", "MLB123", "987654")
	apply := func(v int32) {
		t.Helper()
		version.Store(v)
		resource, err := c.prepare(t, job)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.apply(t, resource); err != nil {
			t.Fatal(err)
		}
	}
	apply(0)
	apply(1)
	if got := c.count(t, `SELECT count(*) FROM app.meli_item_notifications WHERE store_id=$1
AND item_id='MLB123' AND sub_status='under_review' AND price=29.87 AND available_quantity=45
AND last_updated='2026-11-23T00:00:00Z'::timestamptz`, c.store); got != 1 {
		t.Fatal("omitted fields erased existing values")
	}
	apply(2)
	apply(3)
	if got := c.count(t, `SELECT count(*) FROM app.meli_item_notifications WHERE store_id=$1
AND item_id='MLB123' AND status='active' AND sub_status='' AND price=0 AND available_quantity=0
AND last_updated='2026-11-24T00:00:00Z'::timestamptz`, c.store); got != 1 {
		t.Fatal("explicit clear/zero or stale-update protection failed")
	}
	version.Store(4)
	if _, err := c.prepare(t, job); !errors.Is(err, ErrOrderInvalidResponse) {
		t.Fatalf("oversized sub_status reached database write path: %v", err)
	}
}

func TestStorePauseDefersClaimSupplementPostgres(t *testing.T) {
	var c notificationCase
	var pause atomic.Bool
	pause.Store(true)
	c = newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/marketplace/v2/claims/123" {
			if pause.Load() {
				if _, err := c.db.Exec(r.Context(), "UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1", c.store); err != nil {
					http.Error(w, "fixture", 500)
					return
				}
			}
			fmt.Fprint(w, `{"id":123,"resource_id":700,"resource":"shipment","status":"opened","stage":"dispute","type":"mediations","reason_id":"PDD9939","site_id":"MLB","last_updated":"2026-11-21T00:00:00Z","players":[{"type":"sender","role":"respondent","user_id":987654,"available_actions":[{"action":"refund","mandatory":true,"due_date":"2026-11-23T09:00:00.000Z"}]},{"type":"receiver","role":"complainant","user_id":111}]}`)
			return
		}
		if r.URL.Path == "/marketplace/v2/claims/123/detail" {
			fmt.Fprint(w, `{"action_responsible":"respondent","due_date":"2026-11-23T09:00:00.000Z"}`)
			return
		}
		http.NotFound(w, r)
	})
	job := c.job("marketplace_claims", "123", "987654")
	_, err := c.prepare(t, job)
	var deferred *notifications.Deferred
	if !errors.As(err, &deferred) || deferred.Reason != notifications.DeferStorePaused || len(c.calls()) != 1 {
		t.Fatalf("supplement not safely deferred: %v calls=%d", err, len(c.calls()))
	}
	if got := c.count(t, "SELECT count(*) FROM app.meli_claim_notifications WHERE store_id=$1", c.store); got != 0 {
		t.Fatal("partial claim committed", got)
	}
	pause.Store(false)
	if _, err = c.service.updateStoreOperationPreference(t.Context(), c.owner, c.store, false, true); err != nil {
		t.Fatal(err)
	}
	result, err := c.prepare(t, job)
	if err != nil || len(c.calls()) != 3 {
		t.Fatalf("resumed detail missing: %v calls=%d", err, len(c.calls()))
	}
	if err := c.apply(t, result); err != nil {
		t.Fatal(err)
	}
	if got := c.count(t, "SELECT count(*) FROM app.meli_claim_notifications WHERE store_id=$1 AND claim_id='123'", c.store); got != 1 {
		t.Fatal(got)
	}
}
