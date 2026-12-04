package aicore

import (
	"context"
	"errors"
	"testing"
)

type resolverStub struct {
	generator       TextGenerator
	translator      Translator
	generatorOwner  string
	translatorOwner string
	generatorErr    error
	translatorErr   error
}

func (r *resolverStub) ResolveTextGenerator(ctx context.Context, owner string) (TextGenerator, error) {
	r.generatorOwner = owner
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.generator, r.generatorErr
}

func (r *resolverStub) ResolveTranslator(ctx context.Context, owner string) (Translator, error) {
	r.translatorOwner = owner
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.translator, r.translatorErr
}

type generatorStub func(context.Context, GenerationRequest) (string, error)

func (g generatorStub) Generate(ctx context.Context, request GenerationRequest) (string, error) {
	return g(ctx, request)
}

type translatorStub func(context.Context, TranslationRequest) (map[string]string, error)

func (t translatorStub) Translate(ctx context.Context, request TranslationRequest) (map[string]string, error) {
	return t(ctx, request)
}

func TestServiceResolvesAndDelegatesOwnerCapabilities(t *testing.T) {
	ctx := context.Background()
	resolver := &resolverStub{}
	resolver.generator = generatorStub(func(_ context.Context, request GenerationRequest) (string, error) {
		if request.SystemPrompt != "system" || request.Input.(map[string]string)["title"] != "Cup" {
			t.Fatalf("unexpected generation request: %#v", request)
		}
		return `{"ok":true}`, nil
	})
	resolver.translator = translatorStub(func(_ context.Context, request TranslationRequest) (map[string]string, error) {
		if request.SourceLanguage != "en" || request.TargetLanguage != TargetSimplifiedChinese ||
			len(request.Texts) != 1 || request.Texts[0] != "Cup" {
			t.Fatalf("unexpected translation request: %#v", request)
		}
		return map[string]string{"Cup": "杯子"}, nil
	})
	service := NewService(resolver)

	generated, err := service.Generate(ctx, " owner-1 ", GenerationRequest{
		SystemPrompt: "system", Input: map[string]string{"title": "Cup"},
	})
	if err != nil || generated != `{"ok":true}` || resolver.generatorOwner != "owner-1" {
		t.Fatalf("generation result=%q owner=%q err=%v", generated, resolver.generatorOwner, err)
	}
	translated, err := service.Translate(ctx, "owner-1", TranslationRequest{
		SourceLanguage: "en", TargetLanguage: TargetSimplifiedChinese, Texts: []string{"Cup"},
	})
	if err != nil || translated["Cup"] != "杯子" || resolver.translatorOwner != "owner-1" {
		t.Fatalf("translation result=%v owner=%q err=%v", translated, resolver.translatorOwner, err)
	}
}

func TestServiceRejectsInvalidOrUnconfiguredCapabilities(t *testing.T) {
	ctx := context.Background()
	resolver := &resolverStub{}
	service := NewService(resolver)
	if _, err := service.Generate(ctx, "", GenerationRequest{SystemPrompt: "prompt", Input: map[string]string{"x": "y"}}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty owner error=%v", err)
	}
	if _, err := service.Generate(ctx, "owner", GenerationRequest{}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty generation error=%v", err)
	}
	if _, err := service.Generate(ctx, "owner", GenerationRequest{SystemPrompt: "prompt", Input: map[string]string{"x": "y"}}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing generator error=%v", err)
	}
	if _, err := service.Translate(ctx, "owner", TranslationRequest{TargetLanguage: "zh-Hans"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty translation error=%v", err)
	}
	if _, err := service.Translate(ctx, "owner", TranslationRequest{TargetLanguage: "zh-Hans", Texts: []string{"Cup"}}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing translator error=%v", err)
	}
}

func TestServicePropagatesResolverErrorsAndContextCancellation(t *testing.T) {
	ctx := context.Background()
	resolver := &resolverStub{generatorErr: errors.New("credential unavailable")}
	service := NewService(resolver)
	if _, err := service.ResolveTextGenerator(ctx, "owner"); err == nil || err.Error() != "credential unavailable" {
		t.Fatalf("resolver error=%v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := service.ResolveTextGenerator(cancelled, "owner"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled resolution error=%v", err)
	}
}
