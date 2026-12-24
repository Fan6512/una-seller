package meli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAfterSalesCursorRoundTripIncludesSiteAndSeller(t *testing.T) {
	want := AfterSalesItem{
		Kind:       "claim",
		StoreID:    "6cbe41df-69cb-4594-9bad-a5473aa1a5fb",
		SiteID:     "MLB",
		SellerID:   "987654",
		ResourceID: "123456",
		CreatedAt:  time.Date(2026, 12, 10, 4, 25, 21, 123456789, time.UTC),
	}
	cursor := encodeAfterSalesCursor(want)
	got, err := decodeAfterSalesCursor(cursor)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !got.createdAt.Equal(want.CreatedAt) || got.storeID != want.StoreID ||
		got.siteID != want.SiteID || got.sellerID != want.SellerID || got.resourceID != want.ResourceID || got.kind != want.Kind {
		t.Fatalf("cursor round trip mismatch: got=%+v want=%+v", got, want)
	}
}

func TestAfterSalesCursorRejectsMalformedValues(t *testing.T) {
	validUUID := "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	cases := []string{
		"!",
		base64.RawURLEncoding.EncodeToString([]byte("not-a-time\n" + validUUID + "\nMLB\n987654\n123\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\nnot-a-uuid\nMLB\n987654\n123\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nmlb\n987654\n123\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nMLB\n987654\n\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nMLB\n987654\n123\nunknown")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nMLB\n\n123\nclaim")),
		strings.Repeat("A", 513),
	}
	for _, raw := range cases {
		if _, err := decodeAfterSalesCursor(raw); !errors.Is(err, ErrInvalidAfterSalesFilter) {
			t.Errorf("decodeAfterSalesCursor(%q) error=%v, want ErrInvalidAfterSalesFilter", raw, err)
		}
	}
}

func TestAfterSalesRejectsInvalidFiltersBeforeDatabaseAccess(t *testing.T) {
	svc := &Service{}
	ctx := context.Background()
	validStore := "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	cases := []struct {
		name                      string
		store, site, kind, status string
		limit                     int
		cursor                    string
	}{
		{name: "invalid store", store: "not-a-uuid"},
		{name: "invalid site", site: "mlb"},
		{name: "invalid kind", kind: "reply"},
		{name: "oversized status", status: strings.Repeat("x", 65)},
		{name: "limit too high", limit: 101},
		{name: "limit negative", limit: -1},
		{name: "invalid cursor", cursor: "!"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storeID := tc.store
			if storeID == "" {
				storeID = validStore
			}
			_, err := svc.ListAfterSales(ctx, "owner", storeID, tc.site, tc.kind, tc.status, tc.limit, tc.cursor)
			if !errors.Is(err, ErrInvalidAfterSalesFilter) {
				t.Fatalf("error=%v, want ErrInvalidAfterSalesFilter", err)
			}
		})
	}
}

func TestAfterSalesPaginationPreservesSameResourceAcrossChildSellersPostgres(t *testing.T) {
	c := newNotificationCase(t, http.NotFound)
	ctx := t.Context()
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,status,created_at,checked_at)
		VALUES($1,$2,$3,'987654','MLB','marketplace_questions','123','UNANSWERED',now(),now()),
		      ($1,$2,$3,'987655','MLB','marketplace_questions','123','UNANSWERED',now(),now())`,
		c.store, c.owner, c.parent); err != nil {
		t.Fatal(err)
	}
	first, err := c.service.ListAfterSales(ctx, c.owner, c.store, "MLB", "question", "", 1, "")
	if err != nil || len(first.Items) != 1 || first.Items[0].SellerID != "987655" || first.NextCursor == "" {
		t.Fatalf("first seller page: %+v %v", first, err)
	}
	second, err := c.service.ListAfterSales(ctx, c.owner, c.store, "MLB", "question", "", 1, first.NextCursor)
	if err != nil || len(second.Items) != 1 || second.Items[0].SellerID != "987654" || second.Items[0].ResourceID != first.Items[0].ResourceID || second.NextCursor != "" {
		t.Fatalf("second seller page: %+v %v", second, err)
	}
}

func TestAfterSalesConversationReadsOnlyExactLocalPackPostgres(t *testing.T) {
	c := newNotificationCase(t, http.NotFound)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Microsecond)
	_, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,related_id,status,direction,body,created_at,checked_at)
		VALUES($1,$2,$3,'987654','MLB','marketplace_messages','old','700','available','incoming','fixture buyer',$4,$4),
		($1,$2,$3,'987654','MLB','marketplace_messages','new','700','available','outgoing','fixture seller',$5,$4),
		($1,$2,$3,'987654','MLB','marketplace_messages','pack','701','available','incoming','other pack',$5,$4),
		($1,$2,$3,'987655','MLB','marketplace_messages','seller','700','available','incoming','other seller',$5,$4),
		($1,$2,$3,'987654','MLM','marketplace_messages','site','700','available','incoming','other site',$5,$4),
		($1,$2,$3,'987654','MLB','marketplace_questions','question','700','UNANSWERED','','other topic',$5,$4)`,
		c.store, c.owner, c.parent, now, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	first, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 1, "")
	if err != nil || len(first.Items) != 1 || first.Items[0].Body != "fixture seller" || first.Items[0].Direction != "outgoing" || first.NextCursor == "" {
		t.Fatalf("seller reply missing on first page: %+v %v", first, err)
	}
	second, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "700", 1, first.NextCursor)
	if err != nil || len(second.Items) != 1 || second.Items[0].Body != "fixture buyer" || second.Items[0].Direction != "incoming" || second.NextCursor != "" {
		t.Fatalf("buyer message or page isolation failed: %+v %v", second, err)
	}
	if _, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987655", "700", 1, first.NextCursor); !errors.Is(err, ErrInvalidAfterSalesFilter) {
		t.Fatalf("accepted another seller's cursor: %v", err)
	}
	if _, err := c.service.ListAfterSalesConversation(ctx, c.owner, c.store, "MLB", "987654", "701", 1, first.NextCursor); !errors.Is(err, ErrInvalidAfterSalesFilter) {
		t.Fatalf("accepted another pack's cursor: %v", err)
	}
	for _, scope := range [][2]string{{"9f25a96b-321b-411b-bc4a-99fa9c65bf42", c.store}, {c.owner, "873219d4-613f-4298-94ec-f2db7e5746cc"}} {
		foreign, err := c.service.ListAfterSalesConversation(ctx, scope[0], scope[1], "MLB", "987654", "700", 50, "")
		if err != nil || len(foreign.Items) != 0 {
			t.Fatalf("conversation leaked across owner or store: %+v %v", foreign, err)
		}
	}
	if len(c.calls()) != 0 {
		t.Fatal("opening a local conversation must never contact the upstream")
	}
	var unchanged int
	if err := c.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_customer_notifications
		WHERE store_id=$1 AND checked_at=$2`, c.store, now).Scan(&unchanged); err != nil || unchanged != 6 {
		t.Fatalf("local projection changed after opening: count=%d err=%v", unchanged, err)
	}
}

func TestClaimMessagesPostgres(t *testing.T) {
	for _, receipt := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"json", 201, `"status 201 created"`, "accepted"},
		{"raw", 200, "status 201 created", "accepted"},
		{"empty", 201, "", "unknown"},
		{"async", 202, "status 201 created", "unknown"},
		{"html", 200, "<html>status 201 created</html>", "unknown"},
		{"proxy_json", 200, `{"status":201}`, "unknown"},
		{"redirect", 307, "status 201 created", "unknown"},
		{"forbidden", 403, `{"code":403,"error":"forbidden_error"}`, "unknown"},
		{"limited", 429, `{"error":"rate_limited"}`, "unknown"},
		{"duplicate", 400, `{"status":400,"error":"bad_request","message":"Action already performed"}`, "unknown"},
		{"unverified_422", 422, `{"status":422,"error":"invalid_receiver"}`, "unknown"},
		{"auth_denied", 401, `{"code":401,"error":"unauthorized_request_error","message":"Invalid caller.id","cause":null}`, "rejected"},
		{"policy_denied", 403, `{"code":"PA_UNAUTHORIZED_RESULT_FROM_POLICIES","blocked_by":"PolicyAgent","message":"At least one policy returned UNAUTHORIZED.","status":403}`, "rejected"},
	} {
		t.Run(receipt.name, func(t *testing.T) {
			var posts, readsAfterPost atomic.Int32
			var participant, messageMode atomic.Int32
			c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.URL.Path == "/marketplace/v2/claims/123/actions/send-message" {
					posts.Add(1)
					var body map[string]string
					if json.NewDecoder(r.Body).Decode(&body) != nil || body["receiver_role"] != "mediator" || body["message"] != "reply" || len(body) != 2 {
						t.Error("wrong recipient or payload")
					}
					if receipt.status == 307 {
						w.Header().Set("Location", "/redirected")
					}
					w.WriteHeader(receipt.status)
					_, _ = w.Write([]byte(receipt.body))
					return
				}
				if r.Method != "GET" {
					t.Error("unexpected write")
				}
				if posts.Load() > 0 {
					readsAfterPost.Add(1)
				}
				switch r.URL.Path {
				case "/marketplace/v2/claims/123":
					payload := `{"id":123,"resource_id":700,"resource":"order","status":"opened","stage":"dispute","type":"mediations","reason_id":"PDD9939","site_id":"MLB","last_updated":"2026-11-21T00:00:00Z","players":[{"role":"respondent","user_id":987654,"available_actions":[{"action":"send_message_to_mediator","mandatory":false},{"action":"send_message_to_complainant","mandatory":false}]},{"role":"complainant","user_id":111},{"role":"mediator","user_id":222}]}`
					switch participant.Load() {
					case 1:
						payload = strings.Replace(payload, `,{"role":"mediator","user_id":222}`, "", 1)
					case 2:
						payload = strings.Replace(payload, `"user_id":222}`, `"user_id":222},{"role":"mediator","user_id":333}`, 1)
					case 3:
						payload = strings.Replace(payload, "222", "333", 1)
					case 4:
						payload = strings.Replace(payload, "send_message_to_mediator", "other", 1)
					}
					w.Write([]byte(payload))
				case "/marketplace/v2/claims/123/messages":
					// Documented GET roles are independent of the permitted POST receiver.
					payload := `[{"sender_role":"complainant","receiver_role":"respondent","message":"visible","translated_message":"visible translation","date_created":"2026-11-23T00:00:00Z","stage":"dispute","status":"available","message_moderation":{"status":"clean"}},{"sender_role":"respondent","receiver_role":"complainant","message":"hidden","translated_message":"hidden","date_created":"2026-11-22T00:00:00Z","status":"available"},{"sender_role":"mediator","receiver_role":"complainant","message":"out of seller scope","date_created":"2026-11-24T00:00:00Z","status":"available","message_moderation":{"status":"clean"}}]`
					switch messageMode.Load() {
					case 1:
						payload = strings.TrimSuffix(payload, "]") + `,{"sender_role":"unknown_role","receiver_role":"respondent","message":"private","translated_message":"private","date_created":"2026-11-25T00:00:00Z","stage":"dispute","status":"available","message_moderation":{"status":"clean"}}]`
					case 2:
						payload = strings.Replace(payload, `"message":"hidden","translated_message":"hidden","date_created":"2026-11-22T00:00:00Z","status":"available"`, `"message":"own reviewed","translated_message":"own translation","date_created":"2026-11-22T00:00:00Z","status":"moderated","message_moderation":{"status":"clean"}`, 1)
					case 3:
						payload = strings.Replace(payload, `"status":"available","message_moderation":{"status":"clean"}`, `"status":"moderated","message_moderation":{"status":"clean"}`, 1)
					case 4:
						payload = strings.TrimSuffix(payload, "]") + `,{"sender_role":"respondent","receiver_role":"unknown_role","message":"private","date_created":"2026-11-25T00:00:00Z","stage":"dispute","status":"available","message_moderation":{"status":"clean"}}]`
					}
					w.Write([]byte(payload))
				default:
					http.NotFound(w, r)
				}
			})
			ctx := t.Context()
			target := AfterSalesTarget{c.store, "MLB", "987654", "123"}
			if _, err := c.service.ClaimMessages(ctx, c.owner, target); !errors.Is(err, ErrAfterSalesSyncDisabled) {
				t.Fatal(err)
			}
			c.service.cfg.AfterSalesClaimMessagesEnabled = true
			if _, err := c.service.ClaimMessages(ctx, c.owner, target); !errors.Is(err, ErrSiteNotAuthorized) || len(c.calls()) != 0 {
				t.Fatal("missing claim did not fail closed", err)
			}
			resource, err := c.prepare(t, c.job("marketplace_claims", "123", "987654"))
			if err != nil {
				t.Fatal(err)
			}
			if err = c.apply(t, resource); err != nil {
				t.Fatal(err)
			}
			result, err := c.service.ClaimMessages(ctx, c.owner, target)
			if err != nil || result.Receiver != "mediator" || len(result.Messages) != 2 || result.Messages[0].Body != "visible" || result.Messages[1].Body != "" || result.Messages[1].Translation != "" || len(result.Revision) != 64 {
				t.Fatal("invalid thread", err)
			}
			reply := AfterSalesReply{AfterSalesTarget: target, Kind: "claim", Text: "reply", Confirmed: true, Revision: result.Revision, Receiver: "mediator"}
			send := func() error { return c.service.ReplyAfterSales(ctx, c.owner, reply) }
			if result.CanReply || !errors.Is(send(), ErrAfterSalesSyncDisabled) {
				t.Fatal("gate")
			}
			c.service.cfg.AfterSalesClaimRepliesEnabled = true
			if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) {
				t.Fatal("stale", err)
			}
			result, err = c.service.ClaimMessages(ctx, c.owner, target)
			if err != nil || !result.CanReply {
				t.Fatal(err)
			}
			reply.Revision = result.Revision
			reply.Receiver = "complainant"
			if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) {
				t.Fatal("wrong receiver", err)
			}
			reply.Receiver = "mediator"
			if receipt.name == "json" {
				for i := int32(1); i <= 4; i++ {
					participant.Store(i)
					if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 0 {
						t.Fatal(i, err)
					}
				}
				participant.Store(0)
				for _, mode := range []int32{1, 3, 4} {
					messageMode.Store(mode)
					blocked, err := c.service.ClaimMessages(ctx, c.owner, target)
					if err != nil || blocked.CanReply || len(blocked.Messages) != 2 || blocked.AmbiguousMessages != (mode != 3) {
						t.Fatal("ambiguous or moderated counterpart history authorized a reply", mode, err)
					}
					if mode == 3 && (blocked.Messages[0].Body != "" || blocked.Messages[0].Translation != "") {
						t.Fatal("counterpart moderated message was disclosed")
					}
					if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 0 {
						t.Fatal("unsafe history reached POST", mode, err)
					}
				}
				messageMode.Store(2)
				reviewed, err := c.service.ClaimMessages(ctx, c.owner, target)
				if err != nil || !reviewed.CanReply || reviewed.Messages[1].Body != "own reviewed" || reviewed.Messages[1].Translation != "own translation" {
					t.Fatal("own clean moderated message was not shown", err)
				}
				if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 0 {
					t.Fatal("changed visible history did not invalidate confirmation", err)
				}
				messageMode.Store(0)
			}
			err = send()
			proof := ReplyDraftEvidence{Revision: reply.Revision, ContentHash: fmt.Sprintf("%x", replyHash(reply.Text))}
			wrong := ReplyDraftEvidence{Revision: reply.Revision, ContentHash: fmt.Sprintf("%x", replyHash("different claim reply"))}
			if receipt.want == "rejected" {
				if !errors.Is(err, ErrClaimReplyRejected) || posts.Load() != 1 || readsAfterPost.Load() != 0 {
					t.Fatal("explicit rejection", err, posts.Load(), readsAfterPost.Load())
				}
				if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 1 {
					t.Fatal("stale retry was not stopped", err, posts.Load())
				}
				fresh, err := c.service.ClaimMessages(ctx, c.owner, target, proof)
				if err != nil || !fresh.CanReply || fresh.ReplyState != "rejected" || fresh.DraftReceiptState != "rejected" || fresh.Revision == reply.Revision {
					t.Fatal("fresh confirmation was not offered", err, fresh)
				}
				mismatch, err := c.service.ClaimMessages(ctx, c.owner, target, wrong)
				if err != nil || !mismatch.CanReply || mismatch.DraftReceiptState != "" {
					t.Fatal("different draft incorrectly linked to rejected receipt", err, mismatch)
				}
				reply.Revision = fresh.Revision
				if err := send(); !errors.Is(err, ErrClaimReplyRejected) || posts.Load() != 2 {
					t.Fatal("one explicit retry", err, posts.Load())
				}
				final, err := c.service.ClaimMessages(ctx, c.owner, target)
				if err != nil || final.CanReply || final.ReplyState != "rejected" {
					t.Fatal("a third attempt must not be offered", err, final)
				}
				reply.Revision = final.Revision
				if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 2 {
					t.Fatal("third attempt reached POST", err, posts.Load())
				}
				var attempt int
				if err := c.db.QueryRow(ctx, "SELECT attempt FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&attempt); err != nil || attempt != 2 {
					t.Fatal("durable attempt", err, attempt)
				}
				return
			}
			if receipt.want == "unknown" && !errors.Is(err, ErrReplyUnknown) || receipt.want == "accepted" && err != nil {
				t.Fatal(err)
			}
			reply.Text = "changed"
			if err := send(); !errors.Is(err, ErrReplyUnknown) || posts.Load() != 1 {
				t.Fatal("repeat", err, posts.Load())
			}
			if _, err = c.db.Exec(ctx, "UPDATE app.after_sales_replies SET retry_at=now() WHERE store_id=$1", c.store); err != nil {
				t.Fatal(err)
			}
			if err = c.service.RecoverReply(ctx); err != nil {
				t.Fatal(err)
			}
			var state string
			if err = c.db.QueryRow(ctx, "SELECT state FROM app.after_sales_replies WHERE store_id=$1", c.store).Scan(&state); err != nil || state != receipt.want || readsAfterPost.Load() != 0 {
				t.Fatal(err, state, readsAfterPost.Load())
			}
			if receipt.want == "accepted" {
				if _, err := c.db.Exec(ctx, "UPDATE app.meli_claim_notifications SET checked_at=checked_at+interval '1 second' WHERE store_id=$1 AND claim_id='123'", c.store); err != nil {
					t.Fatal(err)
				}
				refreshed, err := c.service.ClaimMessages(ctx, c.owner, target, proof)
				if err != nil || refreshed.Revision == reply.Revision || refreshed.ReplyState != "accepted" || refreshed.DraftReceiptState != "accepted" || refreshed.CanReply {
					t.Fatal("projection refresh unlocked an accepted turn", err, refreshed)
				}
				mismatch, err := c.service.ClaimMessages(ctx, c.owner, target, wrong)
				if err != nil || mismatch.DraftReceiptState != "" {
					t.Fatal("accepted receipt must not clear an unrelated draft", err, mismatch)
				}
				reply.Revision = refreshed.Revision
				if err := send(); !errors.Is(err, ErrAfterSalesHistoryChanged) || posts.Load() != 1 {
					t.Fatal("new revision resent an accepted turn", err, posts.Load())
				}
			}
		})
	}
}

func TestClaimReplyTurnRequiresActiveStageAndParticipant(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		stage, seller, other, sender, receiver string
	}{
		{"claim", "complainant", "respondent", "respondent", "respondent"},
		{"claim", "respondent", "complainant", "complainant", "complainant"},
		{"dispute", "respondent", "complainant", "complainant", "mediator"},
		{"dispute", "complainant", "respondent", "respondent", "mediator"},
		{"dispute", "respondent", "complainant", "mediator", "mediator"},
	} {
		message := claimMessage{Sender: tc.sender, Receiver: tc.seller, Stage: tc.stage, Body: "synthetic", Created: now, Status: "available"}
		message.Moderation.Status = "clean"
		turn := func(messages ...claimMessage) string {
			return claimReplyTurn(messages, tc.stage, tc.seller, tc.other, tc.receiver)
		}
		if turn(message) == "" {
			t.Fatalf("rejected valid roles %+v", tc)
		}
		if turn(message, message) != "" || turn() != "" {
			t.Fatal("tied or empty latest message")
		}
		if tc.stage == "dispute" && claimReplyTurn([]claimMessage{message}, tc.stage, tc.seller, tc.other, tc.other) != "" {
			t.Fatal("dispute must never authorize direct counterpart contact")
		}
		newer := message
		newer.Created = now.Add(time.Second)
		newer.Sender, newer.Receiver = tc.seller, tc.receiver
		if turn(message, newer) != "" {
			t.Fatal("newer seller message must fence an older incoming turn")
		}
		message.Status = "moderated"
		if turn(message) != "" {
			t.Fatal("moderated incoming message authorized a reply")
		}
		message.Status = "available"
		message.Moderation.Status = "pending"
		if turn(message) != "" {
			t.Fatal("pending moderation authorized a reply")
		}
		message.Moderation.Status = "clean"
		message.Stage = "earlier"
		if turn(message) != "" {
			t.Fatalf("allowed stale-stage turn %+v", tc)
		}
	}
}

func TestClaimMessageTextVisibility(t *testing.T) {
	for _, tc := range []struct {
		sender, status, moderation string
		want                       bool
	}{
		{"respondent", "available", "clean", true},
		{"complainant", "available", "clean", true},
		{"respondent", "moderated", "clean", true},
		{"complainant", "moderated", "clean", false},
		{"respondent", "moderated", "rejected", false},
		{"respondent", "moderated", "pending", false},
		{"respondent", "moderated", "", false},
		{"respondent", "available", "non_moderated", false},
		{"respondent", "rejected", "clean", false},
		{"complainant", "pending_translation", "clean", false},
		{"respondent", "unknown", "clean", false},
	} {
		message := claimMessage{Sender: tc.sender, Status: tc.status}
		message.Moderation.Status = tc.moderation
		if got := claimMessageTextVisible(message, "respondent"); got != tc.want {
			t.Fatalf("visibility %+v: got %t", tc, got)
		}
	}
}

func TestVerifiedClaimReplyReceiptRequiresDocumented201(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{http.StatusCreated, `"status 201 created"`, true},
		{http.StatusOK, `"status 201 created"`, true},
		{http.StatusCreated, "status 201 created", true},
		{http.StatusOK, "status 201 created", true},
		{http.StatusCreated, "", false},
		{http.StatusCreated, "<html>OK</html>", false},
		{http.StatusOK, "<html>OK</html>", false},
		{http.StatusAccepted, `"status 201 created"`, false},
	} {
		if got := verifiedClaimReceipt(tc.status, strings.NewReader(tc.body)); got != tc.want {
			t.Fatalf("status=%d body=%q got=%t want=%t", tc.status, tc.body, got, tc.want)
		}
	}
}

func TestClaimReceiptRecoveryRemainsLocalWithSendingDisabledPostgres(t *testing.T) {
	var reads atomic.Int32
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	ctx := t.Context()
	c.service.cfg.AfterSalesClaimRepliesEnabled = false
	_, err := c.db.Exec(ctx, `INSERT INTO app.after_sales_replies(store_id,owner_user_id,site_id,seller_id,kind,conversation_id,revision,state,retry_at,content_hash,source_hash)
 VALUES($1,$2,'MLB','987654','claim','123','turn','reserved',now(),$3,$4)`, c.store, c.owner, replyHash("reply"), replyHash("source"))
	if err != nil {
		t.Fatal(err)
	}
	if err = c.service.RecoverReply(ctx); err != nil {
		t.Fatal(err)
	}
	var state string
	if err = c.db.QueryRow(ctx, "SELECT state FROM app.after_sales_replies WHERE store_id=$1 AND kind='claim'", c.store).Scan(&state); err != nil || state != "unknown" || reads.Load() != 0 {
		t.Fatal(state, reads.Load(), err)
	}
	if err = c.service.RecheckAfterSalesReply(ctx, c.owner, "claim", AfterSalesTarget{c.store, "MLB", "987654", "123"}); !errors.Is(err, ErrInvalidAfterSalesFilter) || reads.Load() != 0 {
		t.Fatal("claim manual recovery must not read platform", err, reads.Load())
	}
}
