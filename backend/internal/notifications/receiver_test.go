package notifications

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type captureSink struct {
	events []Event
	err    error
}

func (s *captureSink) Enqueue(_ context.Context, e Event) error {
	s.events = append(s.events, e)
	return s.err
}

const token = "synthetic-private-ingress-token-for-tests"
const sample = `{"_id":"event123","application_id":2069392825111111,"user_id":"465432224","topic":"marketplace_orders","resource":"/marketplace/orders/1499111111","received":"2019-10-09T13:58:23.329Z","attempts":1}`

func TestReceiverValidatesBeforeDurableACK(t *testing.T) {
	s := &captureSink{}
	h, err := NewReceiver("2069392825111111", token, s)
	if err != nil {
		t.Fatal(err)
	}
	post := func(method, body, auth string) int {
		r := httptest.NewRequest(method, Path, strings.NewReader(body))
		r.Header.Set(ingressHeader, auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for _, tc := range []struct {
		method, body, auth string
		want               int
	}{
		{"GET", sample, token, 405},
		{"POST", sample, "", 403},
		{"POST", strings.Replace(sample, "2069392825111111", "999", 1), token, 400},
		{"POST", strings.Replace(sample, "/marketplace/orders/1499111111", "https://evil.example/1499111111", 1), token, 400},
		{"POST", strings.Replace(sample, "/marketplace/orders/1499111111", "/marketplace/orders/1499111111?x=1", 1), token, 400},
		{"POST", strings.Replace(sample, "marketplace_orders", "marketplace_questions", 1), token, 400},
		{"POST", sample + " {}", token, 400},
		{"POST", sample + strings.Repeat(" ", maxBody), token, 400},
	} {
		if got := post(tc.method, tc.body, tc.auth); got != tc.want {
			t.Fatalf("status %d want %d", got, tc.want)
		}
	}
	if len(s.events) != 0 {
		t.Fatal("invalid notification reached sink")
	}
	if got := post("POST", sample, token); got != http.StatusOK {
		t.Fatalf("valid status %d", got)
	}
	if got := post("POST", strings.Replace(sample, `"attempts":1`, `"attempts":2`, 1), token); got != 200 {
		t.Fatal(got)
	}
	if len(s.events) != 2 || s.events[0].Key != s.events[1].Key || s.events[0].ResourceID != "1499111111" {
		t.Fatal("retry identity changed")
	}
	s.err = errors.New("storage unavailable")
	if got := post("POST", sample, token); got != 503 {
		t.Fatal("storage failure acknowledged")
	}
	s.err = ErrScopeUnavailable
	if got := post("POST", sample, token); got != 503 {
		t.Fatal("temporarily unavailable seller must be retryable")
	}
	s.err = ErrScope
	if got := post("POST", sample, token); got != 403 {
		t.Fatal("unmapped seller acknowledged")
	}
}

func TestParseRejectCodes(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"invalid_json", "{", "invalid_json"},
		{"invalid_application_id", strings.Replace(sample, "2069392825111111", "999", 1), "invalid_application_id"},
		{"invalid_user_id", strings.Replace(sample, `"user_id":"465432224"`, `"user_id":"bad"`, 1), "invalid_user_id"},
		{"unsupported_topic", strings.Replace(sample, "marketplace_orders", "marketplace_item_competition", 1), "unsupported_topic"},
		{"invalid_resource_path", strings.Replace(sample, "/marketplace/orders/1499111111", "/marketplace/other/1499111111", 1), "invalid_resource_path"},
		{"invalid_resource_id", strings.Replace(sample, "/marketplace/orders/1499111111", "/marketplace/orders/0", 1), "invalid_resource_id"},
		{"invalid_received", strings.Replace(sample, "2019-10-09T13:58:23.329Z", "bad", 1), "invalid_received"},
		{"trailing_json", sample + " {}", "invalid_json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(strings.NewReader(tc.body), "2069392825111111")
			if err == nil || parseRejectCode(err) != tc.want {
				t.Fatalf("reject code = %q, want %q (err=%v)", parseRejectCode(err), tc.want, err)
			}
		})
	}
}

func TestParseRejectsOversizedBodyWithFixedCode(t *testing.T) {
	body := sample + strings.Repeat(" ", maxBody)
	request := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
	reader := http.MaxBytesReader(httptest.NewRecorder(), request.Body, maxBody)
	_, err := parse(reader, "2069392825111111")
	if err == nil || parseRejectCode(err) != "body_too_large" {
		t.Fatalf("oversized body reject code = %q, want body_too_large (err=%v)", parseRejectCode(err), err)
	}
}

func TestParseRejectTopicUsesAllowlistedLabel(t *testing.T) {
	body := strings.Replace(sample, "marketplace_orders", "items", 1)
	_, err := parse(strings.NewReader(body), "2069392825111111")
	if err == nil || parseRejectCode(err) != "unsupported_topic" || parseRejectTopic(err) != "items" {
		t.Fatalf("unexpected unsupported topic result: code=%q topic=%q err=%v", parseRejectCode(err), parseRejectTopic(err), err)
	}

	body = strings.Replace(sample, "marketplace_orders", "private-topic-value", 1)
	_, err = parse(strings.NewReader(body), "2069392825111111")
	if err == nil || parseRejectTopic(err) != "other" {
		t.Fatalf("unknown topic label was not redacted: topic=%q err=%v", parseRejectTopic(err), err)
	}
}

func TestReceiverLogsFixedRejectReasons(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)

	s := &captureSink{}
	h, err := NewReceiver("2069392825111111", token, s)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(sample, "2069392825111111", "999", 1)
	r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
	r.Header.Set(ingressHeader, token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(output.String(), "outcome=invalid_application_id topic=marketplace_orders http_status=400") {
		t.Fatalf("400 reason not logged: status=%d logs=%q", w.Code, output.String())
	}
	if strings.Contains(output.String(), "1499111111") {
		t.Fatal("receiver log leaked resource ID")
	}

	output.Reset()
	h, err = NewReceiverForTopics("2069392825111111", token, s, []string{"marketplace_orders"})
	if err != nil {
		t.Fatal(err)
	}
	body = strings.Replace(strings.Replace(sample, "marketplace_orders", "marketplace_claims", 1),
		"/marketplace/orders/1499111111", "/marketplace/claims/123", 1)
	r = httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
	r.Header.Set(ingressHeader, token)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(output.String(), "outcome=topic_disabled topic=marketplace_claims http_status=503") {
		t.Fatalf("503 reason not logged: status=%d logs=%q", w.Code, output.String())
	}
	if len(s.events) != 0 {
		t.Fatal("disabled topic reached sink")
	}
}

func TestReceiverRequiresExplicitConfiguration(t *testing.T) {
	if _, err := NewReceiver("123", "", &captureSink{}); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := NewReceiver("", "synthetic-private-ingress-token-for-tests", &captureSink{}); err == nil {
		t.Fatal("empty app accepted")
	}
}

func TestOpaqueNotificationID(t *testing.T) {
	body := strings.Replace(sample, "event123", "event:/v2.测试+id=", 1)
	first, err := parse(strings.NewReader(body), "2069392825111111")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := parse(strings.NewReader(strings.Replace(body, `"attempts":1`, `"attempts":2`, 1)), "2069392825111111")
	if err != nil || retry.Key != first.Key || len(first.Key) != 64 {
		t.Fatal("opaque ID must hash consistently on retry")
	}
}

func TestWorkerActivationRequiresAllAcceptedTopics(t *testing.T) {
	prepare := func(context.Context, Job) (VerifiedResource, error) {
		return VerifiedResource{}, nil
	}
	for _, handlers := range []map[string]Prepare{
		nil,
		{"marketplace_orders": prepare},
		{"marketplace_shipments": prepare},
		{"marketplace_orders": prepare, "marketplace_shipments": nil},
	} {
		if err := NewWorker(PostgresInbox{}, "123", handlers).ValidateActivation(); err == nil {
			t.Fatal("incomplete handler registry accepted")
		}
	}
	if err := NewWorker(PostgresInbox{}, "123", map[string]Prepare{
		"marketplace_orders": prepare, "marketplace_shipments": prepare,
		"marketplace_questions": prepare, "marketplace_messages": prepare,
		"marketplace_claims": prepare, "marketplace_items": prepare,
	}).ValidateActivation(); err != nil {
		t.Fatal(err)
	}
}

func TestCustomerNotificationResourceAllowlist(t *testing.T) {
	for _, tc := range []struct {
		topic, path, id string
	}{
		{"marketplace_questions", "/marketplace/questions/123", "123"},
		{"marketplace_messages", "/marketplace/messages/a35cf79864a845ca9a3bf6aee59bb4d7", "a35cf79864a845ca9a3bf6aee59bb4d7"},
		{"marketplace_messages", "/marketplace/messages/../../orders/1", ""},
		{"marketplace_messages", "/marketplace/messages/abc123abc123abc123?mark_as_read=true", ""},
		{"marketplace_questions", "/marketplace/questions/123/answers", ""},
		{"marketplace_claims", "/marketplace/claims/123", "123"},
		{"marketplace_items", "/marketplace/items/MLB123", "MLB123"},
		{"marketplace_items", "/marketplace/items/CBT123", ""},
		{"marketplace_items", "/marketplace/items/MLB123/price_to_win", ""},
	} {
		body := strings.Replace(strings.Replace(sample, "marketplace_orders", tc.topic, 1), "/marketplace/orders/1499111111", tc.path, 1)
		got, err := parse(strings.NewReader(body), "2069392825111111")
		if tc.id == "" {
			if err == nil {
				t.Fatalf("unsafe resource accepted: %s", tc.path)
			}
		} else if err != nil || got.ResourceID != tc.id {
			t.Fatalf("valid resource rejected: %s %v", tc.path, err)
		}
	}
}

func TestObservationLabelsNeverExpandAdmission(t *testing.T) {
	s := &captureSink{}
	h, err := NewReceiver(testApp, token, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, topic := range []string{
		"items", "marketplace_item_competition", "marketplace_cbt_item_uptin",
		"up_migration", "marketplace_price_suggestion", "price_suggestion",
		"marketplace_orders_on_site", "fbm_stock_operations", "marketplace_fbm_stock",
		"public_offers", "public_candidates", "user_products", "marketplace_user_products",
		"user_products_families", "marketplace_user_products_families",
	} {
		t.Run(topic, func(t *testing.T) {
			body := strings.Replace(sample, "marketplace_orders", topic, 1)
			_, err := parse(strings.NewReader(body), testApp)
			if err == nil || parseRejectCode(err) != "unsupported_topic" || parseRejectTopic(err) != topic {
				t.Fatalf("unexpected rejection: %v label=%q", err, parseRejectTopic(err))
			}
			r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
			r.Header.Set(ingressHeader, token)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 400 || len(s.events) != 0 {
				t.Fatalf("observed topic admitted: %d", w.Code)
			}
			if _, err := ParseEnabledTopics(topic); err == nil {
				t.Fatal("observation label allowed activation")
			}
		})
	}
	for _, topic := range []string{"private-value", "items\nforged=1", "marketplace_orders_on_site.mlm", "MARKETPLACE_ORDERS", strings.Repeat("x", 1000)} {
		if safeTopicCode(topic) != "other" {
			t.Fatal("unrecognized label escaped fixed set")
		}
	}
}
