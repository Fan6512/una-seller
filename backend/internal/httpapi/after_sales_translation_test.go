package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

const draftTranslationRoute = "/api/v1/stores/after-sales/translate"
const draftTranslationOwnerA = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
const draftTranslationOwnerB = "8cbe41df-69cb-4594-9bad-a5473aa1a5fb"

type draftTranslationTransport func(*http.Request) (*http.Response, error)

func (f draftTranslationTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func draftTestResponse(status int, payload string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}, nil
}

func draftRequest(t *testing.T, handler http.Handler, method, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, draftTranslationRoute, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func draftBody(text, target string) string {
	data, _ := json.Marshal(map[string]any{"text": text, "target_language": target, "confirmed_provider": true})
	return string(data)
}

func TestClaimEvidenceValidityUsesServerAge(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		checked time.Time
		want    int64
	}{
		{now, 300000}, {now.Add(-4 * time.Minute), 60000},
		{now.Add(-5 * time.Minute), 0}, {now.Add(-6 * time.Minute), 0},
		{now.Add(time.Second), 0}, {time.Time{}, 0},
	} {
		if got := claimEvidenceValidForMS(tc.checked, now); got != tc.want {
			t.Fatalf("server TTL=%d want %d", got, tc.want)
		}
	}
}

func TestAfterSalesDraftTranslationRouteRejectsWithoutPersonalProvider(t *testing.T) {
	// Even an operator-owned translator must never be used for customer text.
	operator := NewAzureTranslationService("mock-operator", "region")
	operator.provider.(*azureTranslationProvider).client.Transport = draftTranslationTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("operator translator accessed for a customer draft")
		return nil, errors.New("unexpected call")
	})
	handler := HandlerWithServices(&collections.Store{}, stubVerifier{id: draftTranslationOwnerA}, nil, operator, nil)
	for _, tc := range []struct {
		method, token, body string
		status              int
	}{
		{http.MethodGet, "synthetic", "", 405},
		{http.MethodPost, "", draftBody("Hola", "zh"), 401},
		{http.MethodPost, "synthetic", `{"text":"Hola","target_language":"zh"}`, 400},
		{http.MethodPost, "synthetic", draftBody("Hola", "en"), 400},
		{http.MethodPost, "synthetic", draftBody(" ", "zh"), 400},
		{http.MethodPost, "synthetic", draftBody(strings.Repeat("中", 501), "es"), 400},
		{http.MethodPost, "synthetic", draftBody("hola\x00", "zh"), 400},
		{http.MethodPost, "synthetic", draftBody("pedido 2000012345678901", "zh"), 422},
		{http.MethodPost, "synthetic", draftBody("api key: secret", "zh"), 422},
		{http.MethodPost, "synthetic", draftBody("buyer@example.com", "zh"), 422},
		{http.MethodPost, "synthetic", `{"text":"Hola","target_language":"zh","confirmed_provider":true,"owner":"other"}`, 400},
		{http.MethodPost, "synthetic", draftBody("Hola", "zh") + ` {}`, 400},
		{http.MethodPost, "synthetic", draftBody("2件，20cm，205型号", "es"), 503},
		{http.MethodPost, "synthetic", draftBody("发货时间 2026-12-26 12:30", "es"), 503},
		{http.MethodPost, "synthetic", draftBody("2024-02-29 12:30:45 可发货", "es"), 503},
		{http.MethodPost, "synthetic", draftBody("2025-02-29 12:30", "es"), 422},
		{http.MethodPost, "synthetic", draftBody("+2026-12-26 12:30", "es"), 422},
		{http.MethodPost, "synthetic", draftBody("123 2026-12-26 12:30", "es"), 422},
		{http.MethodPost, "synthetic", draftBody("2026-12-26 12:30 联系电话 123456789", "es"), 422},
		{http.MethodPost, "synthetic", draftBody("2026-12-26 12:30 buyer@example.com", "es"), 422},
		{http.MethodPost, "synthetic", draftBody("2026-12-26 12:30:999999999", "es"), 422},
	} {
		w := draftRequest(t, handler, tc.method, tc.token, tc.body)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("route status %d want %d, no-store %q", w.Code, tc.status, w.Header().Get("Cache-Control"))
		}
		expected := map[int]string{
			405: "after_sales_translation_method", 400: "after_sales_translation_invalid",
			422: "after_sales_translation_sensitive", 503: "after_sales_translation_unconfigured",
		}[tc.status]
		if expected != "" {
			assertDraftTranslationError(t, w, tc.status, expected)
		}
	}
	r := httptest.NewRequest(http.MethodPost, draftTranslationRoute, strings.NewReader(draftBody("Hola", "zh")))
	r.Header.Set("Authorization", "Bearer synthetic")
	r.Header.Set("Origin", "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("extension origin gained translation access")
	}
}

type draftTranslationVerifier struct{}

func (draftTranslationVerifier) Verify(_ context.Context, token string) (string, error) {
	switch token {
	case "mock-a":
		return draftTranslationOwnerA, nil
	case "mock-b":
		return draftTranslationOwnerB, nil
	}
	return "", errors.New("invalid mock token")
}

func TestAfterSalesDraftTranslationOwnerAndQuota(t *testing.T) {
	services := make(map[string]*TranslationService)
	calls := make(map[string]int)
	for _, owner := range []string{draftTranslationOwnerA, draftTranslationOwnerB} {
		service := NewAzureTranslationService("mock-"+owner, "region")
		p := service.provider.(*azureTranslationProvider)
		p.client.Transport = draftTranslationTransport(func(r *http.Request) (*http.Response, error) {
			calls[owner]++
			if r.Header.Get("Ocp-Apim-Subscription-Key") != "mock-"+owner || r.URL.Query().Get("to") != "es" {
				t.Fatal("wrong account identity or target")
			}
			var inputs []struct{ Text string }
			if json.NewDecoder(r.Body).Decode(&inputs) != nil || len(inputs) != 1 || inputs[0].Text != "你好" {
				t.Fatal("provider did not receive exactly the requested text")
			}
			return draftTestResponse(200, `[{"translations":[{"text":"Hola","to":"es"}]}]`)
		})
		services[owner] = service
	}
	a := collectionAPI{store: &collections.Store{}, verifier: draftTranslationVerifier{}}
	handler := a.afterSalesDraftTranslation(func(_ context.Context, owner string) (*TranslationService, error) {
		return services[owner], nil
	})
	for _, token := range []string{"mock-a", "mock-b"} {
		w := draftRequest(t, handler, http.MethodPost, token, draftBody("你好", "es"))
		var result map[string]string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result["text"] != "Hola" || len(result) != 1 {
			t.Fatal("owner draft was not translated")
		}
		w = draftRequest(t, handler, http.MethodPost, token, draftBody("你好", "es"))
		assertDraftTranslationError(t, w, 429, "after_sales_translation_limited")
	}
	for owner, service := range services {
		if calls[owner] != 1 || len(service.cache) != 0 || len(service.pending) != 0 {
			t.Fatal("unexpected duplicate or private text entered metadata cache")
		}
	}
}

func assertDraftTranslationError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var payload map[string]string
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &payload) != nil || len(payload) != 2 ||
		payload["error"] != code || payload["message"] == "" {
		t.Fatalf("expected translation error %d %s, got %d %s", status, code, w.Code, w.Body.String())
	}
}

func TestAfterSalesDraftTranslationErrorCategories(t *testing.T) {
	a := collectionAPI{store: &collections.Store{}, verifier: draftTranslationVerifier{}}
	for _, tc := range []struct {
		name, code string
		status     int
		err        error
	}{
		{"rebind", "after_sales_translation_rebind", 409, errAccountCredentialRebind},
		{"config", "after_sales_translation_config_unavailable", 503, errors.New("private resolver detail")},
		{"unconfigured", "after_sales_translation_unconfigured", 503, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := a.afterSalesDraftTranslation(func(context.Context, string) (*TranslationService, error) {
				return nil, tc.err
			})
			w := draftRequest(t, h, http.MethodPost, "mock-a", draftBody("Hola", "zh"))
			assertDraftTranslationError(t, w, tc.status, tc.code)
			if strings.Contains(w.Body.String(), "private resolver detail") {
				t.Fatal("resolver details leaked")
			}
		})
	}
	service := NewTranslationService("baidu", "", "", "mock-id", "mock-secret")
	calls := 0
	service.provider.(*baiduTranslationProvider).client.Transport = draftTranslationTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return draftTestResponse(http.StatusBadGateway, `{"error_code":"private provider detail"}`)
	})
	handler := func() http.Handler {
		return a.afterSalesDraftTranslation(func(context.Context, string) (*TranslationService, error) { return service, nil })
	}
	w := draftRequest(t, handler(), http.MethodPost, "mock-a", draftBody("你好\n\n谢谢", "es"))
	assertDraftTranslationError(t, w, 422, "after_sales_translation_paragraphs")
	service.providerGate <- struct{}{}
	w = draftRequest(t, handler(), http.MethodPost, "mock-a", draftBody("Hola", "zh"))
	<-service.providerGate
	assertDraftTranslationError(t, w, 429, "after_sales_translation_busy")
	if calls != 0 {
		t.Fatal("invalid or busy translation unexpectedly dispatched")
	}
	w = draftRequest(t, handler(), http.MethodPost, "mock-a", draftBody("Hola", "zh"))
	assertDraftTranslationError(t, w, 503, "after_sales_translation_unavailable")
	if calls != 1 || strings.Contains(w.Body.String(), "private provider detail") {
		t.Fatal("provider failure retried or disclosed provider details")
	}
}

func TestAfterSalesDraftTranslationBudgetBoundaries(t *testing.T) {
	budget := &draftTranslationBudget{owners: make(map[string]draftTranslationUsage)}
	now := time.Now()
	for i := 0; i < 30; i++ {
		release, ok := budget.acquire(draftTranslationOwnerA, 500, now.Add(time.Duration(i)*draftTranslationInterval))
		if !ok {
			t.Fatalf("quota rejected valid request %d", i)
		}
		if _, ok = budget.acquire(draftTranslationOwnerA, 1, now.Add(time.Duration(i)*draftTranslationInterval)); ok {
			t.Fatal("same owner had two active requests")
		}
		release()
	}
	if _, ok := budget.acquire(draftTranslationOwnerA, 1, now.Add(time.Minute*2)); ok {
		t.Fatal("character quota exceeded")
	}
	release, ok := budget.acquire(draftTranslationOwnerA, 500, now.Add(draftTranslationWindow))
	if !ok {
		t.Fatal("elapsed quota window did not reset")
	}
	release()
}

func TestAfterSalesDraftTranslationProviderTargetsAndCache(t *testing.T) {
	for _, provider := range []string{"azure", "baidu", "volcengine"} {
		for _, target := range []string{"zh", "es", "pt"} {
			t.Run(provider+"/"+target, func(t *testing.T) {
				const source = "Synthetic 2 items"
				const translated = "Synthetic translation"
				var service *TranslationService
				var calls int
				switch provider {
				case "azure":
					service = NewAzureTranslationService("mock", "region")
					p := service.provider.(*azureTranslationProvider)
					wantTarget := target
					if target == "zh" {
						wantTarget = "zh-Hans"
					}
					p.client.Transport = draftTranslationTransport(func(r *http.Request) (*http.Response, error) {
						calls++
						if r.URL.Query().Get("to") != wantTarget || r.URL.Query().Get("from") != "" {
							t.Fatal("invalid Azure language mapping")
						}
						return draftTestResponse(200, fmt.Sprintf(`[{"translations":[{"text":%q,"to":%q}]}]`, translated, wantTarget))
					})
				case "baidu":
					service = NewTranslationService("baidu", "", "", "mock-id", "mock-secret")
					p := service.provider.(*baiduTranslationProvider)
					wantTarget := target
					if target == "es" {
						wantTarget = "spa"
					}
					p.client.Transport = draftTranslationTransport(func(r *http.Request) (*http.Response, error) {
						calls++
						if r.FormValue("to") != wantTarget || r.FormValue("from") != "auto" || r.FormValue("q") != source || r.URL.RawQuery != "" {
							t.Fatal("invalid Baidu mapping or source")
						}
						return draftTestResponse(200, fmt.Sprintf(`{"from":"en","to":%q,"trans_result":[{"src":%q,"dst":%q}]}`, wantTarget, source, translated))
					})
				case "volcengine":
					service = NewVolcengineTranslationService("mock-id", "mock-secret")
					p := service.provider.(*volcengineTranslationProvider)
					p.client.Transport = draftTranslationTransport(func(r *http.Request) (*http.Response, error) {
						calls++
						var body struct {
							TargetLanguage string
							SourceLanguage string
							TextList       []string
						}
						if json.NewDecoder(r.Body).Decode(&body) != nil || body.TargetLanguage != target || body.SourceLanguage != "" || len(body.TextList) != 1 || body.TextList[0] != source || r.Header.Get("Authorization") == "" {
							t.Fatal("invalid Volcengine source, target or signed request")
						}
						return draftTestResponse(200, fmt.Sprintf(`{"ResponseMetadata":{},"TranslationList":[{"Translation":%q}]}`, translated))
					})
				}
				result, err := service.translateAfterSalesDraft(t.Context(), target, source)
				if err != nil || result != translated || calls != 1 || len(service.cache) != 0 || len(service.pending) != 0 {
					t.Fatalf("draft result failed: err=%v calls=%d", err, calls)
				}
			})
		}
	}
}

func TestAfterSalesDraftTranslationUnavailableDoesNotRetry(t *testing.T) {
	service := NewTranslationService("baidu", "", "", "mock-id", "mock-secret")
	calls := 0
	service.provider.(*baiduTranslationProvider).client.Transport = draftTranslationTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return draftTestResponse(http.StatusBadGateway, `{"error_code":"52001"}`)
	})
	if result, err := service.translateAfterSalesDraft(t.Context(), "es", "你好"); result != "" || !errors.Is(err, errDraftTranslationFailed) || calls != 1 {
		t.Fatalf("provider failure unexpectedly retried or fabricated result: %v calls=%d", err, calls)
	}
	if _, err := service.translateAfterSalesDraft(t.Context(), "pt", "你好\n\n谢谢"); !errors.Is(err, errDraftTranslationParagraphs) || calls != 1 {
		t.Fatal("ambiguous blank paragraphs dispatched")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := service.translateAfterSalesDraft(ctx, "zh", "Hola"); err == nil || calls != 1 {
		t.Fatal("cancelled request dispatched")
	}
	service.providerGate <- struct{}{}
	defer func() { <-service.providerGate }()
	if _, err := service.translateAfterSalesDraft(t.Context(), "es", "你好"); !errors.Is(err, errDraftTranslationBusy) || calls != 1 {
		t.Fatal("private translation bypassed shared provider gate")
	}
}

func TestAfterSalesDraftTranslationRejectsInvalidOrCancelledProviderReply(t *testing.T) {
	for _, response := range []string{
		`[]`,
		`[{"translations":[{"text":"Obrigado","to":"pt"}]}]`,
		`[{"translations":[{"text":"  ","to":"es"}]}]`,
		`[{"translations":[{"text":"Hola\u0000","to":"es"}]}]`,
	} {
		service := NewAzureTranslationService("mock", "region")
		service.provider.(*azureTranslationProvider).client.Transport = draftTranslationTransport(func(*http.Request) (*http.Response, error) {
			return draftTestResponse(200, response)
		})
		if result, err := service.translateAfterSalesDraft(t.Context(), "es", "你好"); result != "" || !errors.Is(err, errDraftTranslationFailed) {
			t.Fatal("an invalid response was treated as a translation")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	service := NewAzureTranslationService("mock", "region")
	service.provider.(*azureTranslationProvider).client.Transport = draftTranslationTransport(func(*http.Request) (*http.Response, error) {
		cancel()
		return draftTestResponse(200, `[{"translations":[{"text":"Hola","to":"es"}]}]`)
	})
	if result, err := service.translateAfterSalesDraft(ctx, "es", "你好"); result != "" || err == nil || len(service.cache) != 0 {
		t.Fatal("late provider result escaped cancellation")
	}
}

func TestAfterSalesDraftTranslationBaiduParagraphAlignment(t *testing.T) {
	for _, tc := range []struct {
		response, want string
	}{
		{`{"from":"zh","to":"spa","trans_result":[{"src":"你好","dst":"Hola"},{"src":"谢谢","dst":"Gracias"}]}`, "Hola\nGracias"},
		{`{"from":"zh","to":"spa","trans_result":[{"src":"谢谢","dst":"Gracias"},{"src":"你好","dst":"Hola"}]}`, ""},
	} {
		service := NewTranslationService("baidu", "", "", "mock-id", "mock-secret")
		calls := 0
		service.provider.(*baiduTranslationProvider).client.Transport = draftTranslationTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.FormValue("q") != "你好\n谢谢" {
				t.Fatal("paragraph content changed before translation")
			}
			return draftTestResponse(200, tc.response)
		})
		result, err := service.translateAfterSalesDraft(t.Context(), "es", "你好\n谢谢")
		if result != tc.want || (err == nil) != (tc.want != "") || calls != 1 {
			t.Fatal("provider paragraph alignment or single dispatch violated")
		}
	}
}
