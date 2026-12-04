package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/aicore"
)

type aicoreFixtureTranslationProvider struct{}

func (aicoreFixtureTranslationProvider) translate(ctx context.Context, source string, texts []string) []string {
	out := make([]string, len(texts))
	for i, text := range texts {
		if ctx.Err() != nil {
			return nil
		}
		out[i] = "zh:" + source + ":" + text
	}
	return out
}

func TestAICoreAdaptersReuseExistingServices(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		var request struct {
			Model          string              `json:"model"`
			Messages       []map[string]string `json:"messages"`
			ResponseFormat map[string]string   `json:"response_format"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.Model != "fixture" ||
			len(request.Messages) != 2 || request.Messages[0]["content"] != "fixture system prompt" ||
			!strings.Contains(request.Messages[1]["content"], "Glass cup") ||
			request.ResponseFormat["type"] != "json_object" {
			t.Errorf("unexpected completion payload: %#v", request)
			http.Error(w, "invalid payload", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"finish_reason": "stop",
				"message":       map[string]string{"content": `{"ok":true}`},
			}},
		})
	}))
	defer upstream.Close()

	generator, err := NewAICopyService(upstream.URL+"/v1", "synthetic-key", "fixture")
	if err != nil || generator == nil {
		t.Fatalf("create existing AI copy service: %v", err)
	}
	translator := newTranslationService("fixture", aicoreFixtureTranslationProvider{})
	core := newAccountAICore(nil, generator, translator)

	ctx := context.Background()
	request := aicore.GenerationRequest{
		SystemPrompt: "fixture system prompt",
		Input:        map[string]string{"title": "Glass cup"},
	}
	content, err := core.Generate(ctx, "owner-a", request)
	if err != nil || content != `{"ok":true}` || calls.Load() != 1 {
		t.Fatalf("generation content=%q calls=%d err=%v", content, calls.Load(), err)
	}
	if _, err := core.Generate(ctx, "owner-a", request); !errors.Is(err, aicore.ErrRateLimited) {
		t.Fatalf("existing per-owner cooldown was not preserved: %v", err)
	}
	if _, err := core.Generate(ctx, "owner-b", request); err != nil || calls.Load() != 2 {
		t.Fatalf("another owner should have an independent cooldown: calls=%d err=%v", calls.Load(), err)
	}

	translated, err := core.Translate(ctx, "owner-a", aicore.TranslationRequest{
		SourceLanguage: "en", TargetLanguage: aicore.TargetSimplifiedChinese, Texts: []string{"product"},
	})
	if err != nil || translated["product"] != "zh:en:product" {
		t.Fatalf("existing machine translation adapter result=%v err=%v", translated, err)
	}
	if _, err := core.Translate(ctx, "owner-a", aicore.TranslationRequest{
		SourceLanguage: "en", TargetLanguage: "es", Texts: []string{"product"},
	}); !errors.Is(err, aicore.ErrUnsupportedTarget) {
		t.Fatalf("unsupported translation target error=%v", err)
	}
}

type aicoreAccountServicesStub struct {
	ai                 *AICopyService
	translation        *TranslationService
	aiOwner            string
	translationOwner   string
	aiErr              error
	translationErr     error
}

func (s *aicoreAccountServicesStub) AI(_ context.Context, owner string) (*AICopyService, error) {
	s.aiOwner = owner
	return s.ai, s.aiErr
}

func (s *aicoreAccountServicesStub) Translation(_ context.Context, owner string) (*TranslationService, error) {
	s.translationOwner = owner
	return s.translation, s.translationErr
}

func TestAICoreResolverScopesCredentialsAndCapabilitiesIndependently(t *testing.T) {
	ctx := context.Background()
	defaultAI := &AICopyService{}
	defaultTranslation := &TranslationService{}
	ownerAI := &AICopyService{}
	ownerTranslation := &TranslationService{}
	translationErr := errors.New("translation credential unavailable")
	accounts := &aicoreAccountServicesStub{
		ai: ownerAI, translation: ownerTranslation, translationErr: translationErr,
	}
	core := newAccountAICore(accounts, defaultAI, defaultTranslation)

	generator, err := core.ResolveTextGenerator(ctx, "owner-a")
	if err != nil || generator == nil || accounts.aiOwner != "owner-a" {
		t.Fatalf("owner AI resolution generator=%T owner=%q err=%v", generator, accounts.aiOwner, err)
	}
	if _, err := core.ResolveTranslator(ctx, "owner-a"); !errors.Is(err, translationErr) {
		t.Fatalf("translation credential error=%v", err)
	}

	// A broken AI credential must not block the independent translation capability.
	aiErr := errors.New("AI credential unavailable")
	accounts.aiErr = aiErr
	accounts.translationErr = nil
	translator, err := core.ResolveTranslator(ctx, "owner-b")
	if err != nil || translator == nil || accounts.translationOwner != "owner-b" {
		t.Fatalf("owner translation resolution translator=%T owner=%q err=%v", translator, accounts.translationOwner, err)
	}
	if _, err := core.ResolveTextGenerator(ctx, "owner-b"); !errors.Is(err, aiErr) {
		t.Fatalf("AI credential error=%v", err)
	}

	// When account credentials are enabled, missing owner config never falls
	// back to the process-wide default service.
	accounts.ai = nil
	accounts.aiErr = nil
	if _, err := core.ResolveTextGenerator(ctx, "owner-c"); !errors.Is(err, aicore.ErrNotConfigured) {
		t.Fatalf("missing owner AI config unexpectedly fell back: %v", err)
	}
}
