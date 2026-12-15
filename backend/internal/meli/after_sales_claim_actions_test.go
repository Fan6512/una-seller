package meli

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type claimActionTestState struct {
	mu         sync.Mutex
	status     string
	stage      string
	resolution string
	actions    []map[string]any
	expected   []map[string]any
	history    []map[string]any
	offers     map[string]any
	hijackPost bool
	mutatePost bool
	denyPath   string
	denyBody   string
	stallPost  bool
	posts      atomic.Int32
}

func newClaimActionCase(t *testing.T) (notificationCase, *claimActionTestState) {
	t.Helper()
	if os.Getenv("CI") == "true" && os.Getenv("TEST_DATABASE_URL") == "" {
		t.Fatal("claim action CI requires isolated PostgreSQL")
	}
	state := &claimActionTestState{
		status: "opened",
		stage:  "claim",
		actions: []map[string]any{
			{"action": "allow_partial_refund", "mandatory": false, "due_date": nil},
			{"action": "open_dispute", "mandatory": false, "due_date": nil},
			{"action": "refund", "mandatory": false, "due_date": nil},
			{"action": "send_message_to_complainant", "mandatory": false, "due_date": nil},
		},
		expected: []map[string]any{
			{"player_role": "complainant", "user_id": 111, "expected_resolution": "return_product", "status": "pending", "details": []any{}},
		},
		offers: map[string]any{
			"currency_id": "USD",
			"available_offers": []map[string]any{
				{"amount": json.Number("10.10125"), "percentage": json.Number("50.125")},
				{"amount": json.Number("8.081"), "percentage": json.Number("40.25")},
			},
		},
		mutatePost: true,
	}
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == state.denyPath {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(state.denyBody))
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/v2/claims/123":
			players := []map[string]any{
				{"type": "seller", "role": "respondent", "user_id": 987654, "available_actions": state.actions},
				{"type": "buyer", "role": "complainant", "user_id": 111, "available_actions": []any{}},
			}
			if state.stage == "dispute" {
				players = append(players, map[string]any{"type": "mediator", "role": "mediator", "user_id": 222, "available_actions": []any{}})
			}
			claim := map[string]any{
				"id": 123, "resource_id": 700, "resource": "order",
				"status": state.status, "stage": state.stage, "type": "mediations",
				"reason_id": "PDD9939", "site_id": "MLB",
				"last_updated": time.Now().UTC().Format(time.RFC3339Nano),
				"players":      players,
			}
			if state.resolution != "" {
				claim["resolution"] = map[string]any{"reason": state.resolution}
			}
			_ = json.NewEncoder(w).Encode(claim)
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/v2/claims/123/detail":
			_, _ = w.Write([]byte(`{"action_responsible":"respondent","due_date":null}`))
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/v2/claims/123/expected-resolutions":
			_ = json.NewEncoder(w).Encode(state.expected)
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/v2/claims/123/partial-refund/available-offers":
			_ = json.NewEncoder(w).Encode(state.offers)
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/v2/claims/123/actions-history":
			_ = json.NewEncoder(w).Encode(state.history)
		case r.Method == http.MethodGet && r.URL.Path == "/marketplace/v2/claims/123/messages":
			if state.stage == "dispute" {
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"sender_role": "mediator", "receiver_role": "respondent",
					"message": "Please provide the requested information.", "translated_message": "",
					"date_created": time.Now().UTC().Format(time.RFC3339Nano), "status": "available", "stage": "dispute",
					"message_moderation": map[string]any{"status": "clean"},
				}})
			} else {
				_, _ = w.Write([]byte("[]"))
			}
		case r.Method == http.MethodPost && (r.URL.Path == "/marketplace/v2/claims/123/actions/open-dispute" ||
			r.URL.Path == "/marketplace/v2/claims/123/expected-resolutions/refund" ||
			r.URL.Path == "/marketplace/v2/claims/123/expected-resolutions/partial-refund"):
			state.posts.Add(1)
			action := "open_dispute"
			percentage := ""
			switch r.URL.Path {
			case "/marketplace/v2/claims/123/expected-resolutions/refund":
				action = "refund"
			case "/marketplace/v2/claims/123/expected-resolutions/partial-refund":
				action = "partial_refund"
				var body struct {
					Percentage json.Number `json:"percentage"`
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid partial refund payload")
				}
				percentage = body.Percentage.String()
				if percentage != "50.125" {
					t.Errorf("partial refund percentage = %q, want exact allowed 50.125", percentage)
				}
			}
			hijack, mutate := state.hijackPost, state.mutatePost
			if mutate {
				now := time.Now().UTC().Format(time.RFC3339Nano)
				switch action {
				case "open_dispute":
					state.stage = "dispute"
					state.actions = []map[string]any{
						{"action": "send_message_to_mediator", "mandatory": false, "due_date": nil},
						{"action": "refund", "mandatory": false, "due_date": nil},
					}
					state.history = append(state.history, map[string]any{
						"action_name": "open_dispute", "player_role": "respondent",
						"claim_stage": "claim", "claim_status": "opened", "date_created": now,
					})
				case "refund":
					state.expected = []map[string]any{
						{"player_role": "complainant", "user_id": 111, "expected_resolution": "refund", "status": "pending", "details": []any{}, "date_created": now},
					}
					state.history = append(state.history, map[string]any{
						"action_name": "refund", "player_role": "respondent",
						"claim_stage": "claim", "claim_status": "opened", "date_created": now,
					})
				case "partial_refund":
					state.expected = []map[string]any{
						{"player_role": "complainant", "user_id": 111, "expected_resolution": "return_product", "status": "rejected", "details": []any{}, "date_created": now},
						{"player_role": "respondent", "user_id": 987654, "expected_resolution": "partial_refund", "status": "pending",
							"details": []map[string]string{
								{"key": "percentage", "value": percentage},
								{"key": "seller_amount", "value": "10.10125"},
								{"key": "seller_currency", "value": "US$"},
							}, "date_created": now},
					}
					state.history = append(state.history, map[string]any{
						"action_name": "allow_partial_refund", "player_role": "respondent",
						"claim_stage": "claim", "claim_status": "opened", "date_created": now,
					})
				}
			}
			if state.stallPost {
				timer := time.NewTimer(5 * time.Second)
				defer timer.Stop()
				select {
				case <-r.Context().Done():
				case <-timer.C:
					t.Error("mock POST was not canceled by client timeout")
				}
				return
			}
			if hijack {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Errorf("hijack response: %v", err)
					return
				}
				_ = conn.Close()
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("[]"))
		default:
			t.Errorf("unexpected claim action test request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if os.Getenv("CI") == "true" {
		var version int
		if err := c.db.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil || version/10000 != 17 {
			t.Fatalf("claim action CI requires PG17: version=%d err=%v", version, err)
		}
	}
	c.service.cfg.AfterSalesClaimActionsEnabled = true
	resource, err := c.prepare(t, c.job("marketplace_claims", "123", "987654"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.apply(t, resource); err != nil {
		t.Fatal(err)
	}
	return c, state
}

func claimActionRequest(c notificationCase, action, requestID string) ClaimActionRequest {
	return ClaimActionRequest{
		AfterSalesTarget: AfterSalesTarget{c.store, "MLB", "987654", "123"},
		Action:           action, RequestID: requestID, Confirmed: true,
	}
}

func TestClaimActionOptionsAndPartialRefundUsesExactPlatformOfferPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	ctx := t.Context()
	target := AfterSalesTarget{c.store, "MLB", "987654", "123"}
	options, err := c.service.ClaimActionOptions(ctx, c.owner, target)
	if err != nil || !options.CanPartialRefund || len(options.Offers) != 2 || options.CurrencyID != "USD" ||
		options.Offers[0].Percentage != "50.125" {
		t.Fatalf("partial refund options not derived from platform offers: %+v %v", options, err)
	}
	invalid := claimActionRequest(c, "partial_refund", "11111111-1111-4111-8111-111111111111")
	invalid.Percentage, invalid.Amount, invalid.CurrencyID = "35.5", "10.10125", "USD"
	if _, err := c.service.ExecuteClaimAction(ctx, c.owner, invalid); !errors.Is(err, ErrClaimActionUnavailable) || state.posts.Load() != 0 {
		t.Fatalf("unlisted percentage reached platform POST: %v posts=%d", err, state.posts.Load())
	}
	valid := claimActionRequest(c, "partial_refund", "22222222-2222-4222-8222-222222222222")
	valid.Percentage, valid.Amount, valid.CurrencyID = "50.125", "10.10125", "USD"
	result, err := c.service.ExecuteClaimAction(ctx, c.owner, valid)
	if err != nil || result.State != "submitted" || result.Amount == "" || result.Percentage == "" || state.posts.Load() != 1 {
		t.Fatalf("partial offer should be submitted, not marked refunded: %+v err=%v posts=%d", result, err, state.posts.Load())
	}
	again, err := c.service.ExecuteClaimAction(ctx, c.owner, valid)
	if err != nil || again.RequestID != valid.RequestID || state.posts.Load() != 1 {
		t.Fatalf("same request id replayed POST: %+v err=%v posts=%d", again, err, state.posts.Load())
	}
	other := claimActionRequest(c, "refund", "33333333-3333-4333-8333-333333333333")
	if _, err := c.service.ExecuteClaimAction(ctx, c.owner, other); !errors.Is(err, ErrClaimActionUnknown) || state.posts.Load() != 1 {
		t.Fatalf("active partial refund did not fence a second action: %v posts=%d", err, state.posts.Load())
	}
	state.mu.Lock()
	state.expected[1]["status"] = "rejected"
	state.mu.Unlock()
	result, err = c.service.RecheckClaimAction(ctx, c.owner, target)
	if !errors.Is(err, ErrClaimActionRejected) || result.State != "rejected" || state.posts.Load() != 1 {
		t.Fatalf("recheck did not observe rejected buyer offer without POST: %+v %v posts=%d", result, err, state.posts.Load())
	}
}

func TestClaimFullRefundIsPendingUntilClosedResolutionIsReadBackPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	ctx := t.Context()
	request := claimActionRequest(c, "refund", "44444444-4444-4444-8444-444444444444")
	result, err := c.service.ExecuteClaimAction(ctx, c.owner, request)
	if err != nil || result.State != "submitted" || state.posts.Load() != 1 {
		t.Fatalf("full refund POST must not be reported as completed: %+v %v posts=%d", result, err, state.posts.Load())
	}
	state.mu.Lock()
	state.status = "closed"
	state.resolution = "payment_refunded"
	state.mu.Unlock()
	target := request.AfterSalesTarget
	result, err = c.service.RecheckClaimAction(ctx, c.owner, target)
	if err != nil || result.State != "accepted" || result.ResolutionReason != "payment_refunded" || state.posts.Load() != 1 {
		t.Fatalf("closed final resolution not recognized without another POST: %+v %v posts=%d", result, err, state.posts.Load())
	}
}

func TestClaimDisputeActionRefreshesMediatorRecipientPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	ctx := t.Context()
	c.service.cfg.AfterSalesClaimMessagesEnabled = true
	c.service.cfg.AfterSalesClaimRepliesEnabled = true
	request := claimActionRequest(c, "open_dispute", "55555555-5555-4555-8555-555555555555")
	result, err := c.service.ExecuteClaimAction(ctx, c.owner, request)
	if err != nil || result.State != "accepted" || result.ClaimStage != "dispute" {
		t.Fatalf("mediation transition not verified: %+v %v", result, err)
	}
	thread, err := c.service.ClaimMessages(ctx, c.owner, request.AfterSalesTarget)
	if err != nil || thread.Receiver != "mediator" || !thread.CanReply || state.posts.Load() != 1 {
		t.Fatalf("dispute thread did not route replies to mediator: %+v %v", thread, err)
	}
	options, err := c.service.ClaimActionOptions(ctx, c.owner, request.AfterSalesTarget)
	if err != nil || !options.CanRefund {
		t.Fatalf("terminal mediation receipt incorrectly blocked a newly allowed refund: %+v %v", options, err)
	}
	refund := claimActionRequest(c, "refund", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	refundResult, err := c.service.ExecuteClaimAction(ctx, c.owner, refund)
	if err != nil || refundResult.State != "submitted" || state.posts.Load() != 2 {
		t.Fatalf("follow-up refund after mediation was not allowed by live platform action: %+v %v posts=%d", refundResult, err, state.posts.Load())
	}
}

func TestClaimActionTransportUnknownRechecksReadOnlyAndNeverRepeatsPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	ctx := t.Context()
	state.mu.Lock()
	state.hijackPost = true
	state.mutatePost = false
	state.mu.Unlock()
	request := claimActionRequest(c, "refund", "66666666-6666-4666-8666-666666666666")
	result, err := c.service.ExecuteClaimAction(ctx, c.owner, request)
	if !errors.Is(err, ErrClaimActionUnknown) || result.State != "unknown" || state.posts.Load() != 1 {
		t.Fatalf("ambiguous POST did not become durable unknown: %+v %v posts=%d", result, err, state.posts.Load())
	}
	result, err = c.service.RecheckClaimAction(ctx, c.owner, request.AfterSalesTarget)
	if !errors.Is(err, ErrClaimActionUnknown) || result.State != "unknown" || state.posts.Load() != 1 {
		t.Fatalf("manual recheck must be GET-only: %+v %v posts=%d", result, err, state.posts.Load())
	}
	other := claimActionRequest(c, "refund", "77777777-7777-4777-8777-777777777777")
	if _, err := c.service.ExecuteClaimAction(ctx, c.owner, other); !errors.Is(err, ErrClaimActionUnknown) || state.posts.Load() != 1 {
		t.Fatalf("unknown operation did not block a second POST: %v posts=%d", err, state.posts.Load())
	}
}

func TestClaimActionTransportErrorCanBeResolvedByImmediateReadbackPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	ctx := t.Context()
	state.mu.Lock()
	state.hijackPost = true
	state.mutatePost = true
	state.mu.Unlock()
	request := claimActionRequest(c, "refund", "88888888-8888-4888-8888-888888888888")
	result, err := c.service.ExecuteClaimAction(ctx, c.owner, request)
	if err != nil || result.State != "submitted" || state.posts.Load() != 1 {
		t.Fatalf("transport error with platform action evidence should reconcile as submitted: %+v %v posts=%d", result, err, state.posts.Load())
	}
}

func TestClaimActionsDefaultOffDoesNotReadOrWritePlatformPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	c.service.cfg.AfterSalesClaimActionsEnabled = false
	target := AfterSalesTarget{c.store, "MLB", "987654", "123"}
	before := len(c.calls())
	if _, err := c.service.ClaimActionOptions(t.Context(), c.owner, target); !errors.Is(err, ErrClaimActionsDisabled) {
		t.Fatalf("claim action options should remain default-off: %v", err)
	}
	request := claimActionRequest(c, "refund", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	if _, err := c.service.ExecuteClaimAction(t.Context(), c.owner, request); !errors.Is(err, ErrClaimActionsDisabled) {
		t.Fatalf("default-off execution should be disabled: %v", err)
	}
	if state.posts.Load() != 0 || len(c.calls()) != before {
		t.Fatalf("default-off gate allowed platform access: posts=%d calls=%d", state.posts.Load(), len(c.calls())-before)
	}
}

func TestClaimActionsFailClosedForModel6RestrictedSellerPostgres(t *testing.T) {
	const model6Body = `{"code":403,"error":"forbidden_error","message":"Forbidden for CBT model 6 sellers."}`
	for _, tc := range []struct {
		name string
		path string
	}{
		{"claim", "/marketplace/v2/claims/123"},
		{"expected", "/marketplace/v2/claims/123/expected-resolutions"},
		{"offers", "/marketplace/v2/claims/123/partial-refund/available-offers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, state := newClaimActionCase(t)
			state.mu.Lock()
			state.denyPath, state.denyBody = tc.path, model6Body
			state.mu.Unlock()
			target := AfterSalesTarget{c.store, "MLB", "987654", "123"}
			if _, err := c.service.ClaimActionOptions(t.Context(), c.owner, target); !errors.Is(err, ErrClaimActionRestricted) {
				t.Fatalf("Model 6 restriction not surfaced: %v", err)
			}
			for _, action := range []string{"refund", "open_dispute", "partial_refund"} {
				// The offers endpoint is consulted only for partial refunds.
				if tc.name == "offers" && action != "partial_refund" {
					continue
				}
				request := claimActionRequest(c, action, "99999999-9999-4999-8999-999999999999")
				if action == "partial_refund" {
					request.Percentage, request.Amount, request.CurrencyID = "50.125", "10.10125", "USD"
				}
				if _, err := c.service.ExecuteClaimAction(t.Context(), c.owner, request); !errors.Is(err, ErrClaimActionRestricted) {
					t.Fatalf("Model 6 restriction did not block %s: %v", action, err)
				}
			}
			if state.posts.Load() != 0 || c.count(t, "SELECT count(*) FROM app.meli_claim_actions WHERE store_id=$1", c.store) != 0 {
				t.Fatalf("restricted seller received a POST or reservation: posts=%d", state.posts.Load())
			}
		})
	}
}

func TestClaimActionGenericForbiddenRemainsFailClosedPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	for _, body := range []string{
		`{"code":403,"error":"forbidden_error","message":"Other authorization failure"}`,
		`{"code":403,"error":"forbidden_error","message":"Forbidden for CBT model 6 sellers."}` + strings.Repeat(" ", 8192),
	} {
		state.mu.Lock()
		state.denyPath, state.denyBody = "/marketplace/v2/claims/123", body
		state.mu.Unlock()
		request := claimActionRequest(c, "refund", "cccccccc-cccc-4ccc-8ccc-cccccccccccc")
		if _, err := c.service.ExecuteClaimAction(t.Context(), c.owner, request); !errors.Is(err, ListingPlatformError(http.StatusForbidden)) || errors.Is(err, ErrClaimActionRestricted) {
			t.Fatalf("unproven Model 6 must stay generic 403: %v", err)
		}
	}
	if state.posts.Load() != 0 || c.count(t, "SELECT count(*) FROM app.meli_claim_actions WHERE store_id=$1", c.store) != 0 {
		t.Fatal("generic 403 allowed a write or reservation")
	}
}

func TestClaimActionSuccessfulPOSTWithoutEvidenceStaysUnknownPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	state.mu.Lock()
	state.mutatePost = false
	state.mu.Unlock()
	request := claimActionRequest(c, "refund", "dddddddd-dddd-4ddd-8ddd-dddddddddddd")
	result, err := c.service.ExecuteClaimAction(t.Context(), c.owner, request)
	if !errors.Is(err, ErrClaimActionUnknown) || result.State != "unknown" || state.posts.Load() != 1 {
		t.Fatalf("HTTP 200 alone must not complete refund: %+v %v posts=%d", result, err, state.posts.Load())
	}
	result, err = c.service.RecheckClaimAction(t.Context(), c.owner, request.AfterSalesTarget)
	if !errors.Is(err, ErrClaimActionUnknown) || result.State != "unknown" || state.posts.Load() != 1 {
		t.Fatalf("missing evidence must stay unknown without POST: %+v %v posts=%d", result, err, state.posts.Load())
	}
}

func TestClaimActionActualTimeoutNeverRepeatsPostgres(t *testing.T) {
	c, state := newClaimActionCase(t)
	state.mu.Lock()
	state.stallPost = true
	state.mutatePost = false
	state.mu.Unlock()
	client := *c.service.client
	client.Timeout = time.Second
	c.service.client = &client
	ctx := t.Context()
	request := claimActionRequest(c, "refund", "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee")
	result, err := c.service.ExecuteClaimAction(ctx, c.owner, request)
	if !errors.Is(err, ErrClaimActionUnknown) || result.State != "unknown" || state.posts.Load() != 1 {
		t.Fatalf("timed-out POST must persist unknown: %+v %v posts=%d", result, err, state.posts.Load())
	}
	stored, err := c.service.claimActionByRequest(ctx, c.owner, request.AfterSalesTarget, request.RequestID)
	if err != nil || stored == nil || stored.State != "unknown" {
		t.Fatalf("unknown receipt not persisted: %+v %v", stored, err)
	}
	for _, id := range []string{request.RequestID, "ffffffff-ffff-4fff-8fff-ffffffffffff"} {
		if _, err := c.service.ExecuteClaimAction(ctx, c.owner, claimActionRequest(c, "refund", id)); !errors.Is(err, ErrClaimActionUnknown) || state.posts.Load() != 1 {
			t.Fatalf("timeout replay issued another POST: %v posts=%d", err, state.posts.Load())
		}
	}
	state.mu.Lock()
	state.status, state.resolution = "closed", "payment_refunded"
	state.mu.Unlock()
	result, err = c.service.RecheckClaimAction(ctx, c.owner, request.AfterSalesTarget)
	if err != nil || result.State != "accepted" || result.ResolutionReason != "payment_refunded" || state.posts.Load() != 1 {
		t.Fatalf("timeout recovery must use final GET evidence only: %+v %v posts=%d", result, err, state.posts.Load())
	}
}

func TestClaimActionNoWriteRejectionIsNarrow(t *testing.T) {
	if got := claimActionNoWriteRejection(http.StatusBadRequest, []byte(`{"error":"bad_request_error","message":"35.5 is not a valid percentage"}`)); got != "platform_action_rejected" {
		t.Fatalf("explicit invalid offer should be a no-write rejection, got %q", got)
	}
	if got := claimActionNoWriteRejection(http.StatusBadRequest, []byte(`{"error":"bad_request_error","message":"temporary platform failure"}`)); got != "" {
		t.Fatalf("generic 400 must remain ambiguous, got %q", got)
	}
	if got := claimActionNoWriteRejection(http.StatusInternalServerError, []byte(`{"error":"server_error"}`)); got != "" {
		t.Fatalf("server error must remain ambiguous, got %q", got)
	}
}
