// Package aicore defines the provider-neutral contracts shared by AI-backed
// business capabilities. It deliberately owns neither credentials nor provider
// selection; those remain with the account configuration and HTTP adapters.
package aicore

import (
	"context"
	"errors"
	"strings"
)

var (
	ErrNotConfigured     = errors.New("AI capability is not configured")
	ErrRateLimited       = errors.New("AI capability rate limited")
	ErrInvalidRequest    = errors.New("invalid AI capability request")
	ErrUnsupportedTarget = errors.New("unsupported translation target")
)

// TargetSimplifiedChinese is the target currently supported by the existing
// marketplace-label translation providers. Generative product translation to
// other locales uses TextGenerator with a business-owned prompt.
const TargetSimplifiedChinese = "zh-Hans"

// GenerationRequest carries a system prompt and structured, already-authorized
// business input. Provider output is untrusted and must be validated by the
// calling business capability before it is saved or displayed.
type GenerationRequest struct {
	SystemPrompt string
	Input        any
}

// TextGenerator is the common interface for generative text tasks, including
// generation and prompt-driven translation.
type TextGenerator interface {
	Generate(context.Context, GenerationRequest) (string, error)
}

// TranslationRequest describes a provider-backed translation operation.
// SourceLanguage may be empty when the provider supports auto-detection.
type TranslationRequest struct {
	SourceLanguage string
	TargetLanguage string
	Texts          []string
}

// Translator is for conventional machine-translation providers. It is
// separate from prompt-driven translation performed through TextGenerator.
type Translator interface {
	Translate(context.Context, TranslationRequest) (map[string]string, error)
}

// ProviderResolver resolves each capability independently for an authenticated
// owner. Independent resolution prevents an unrelated credential problem from
// disabling another capability.
type ProviderResolver interface {
	ResolveTextGenerator(context.Context, string) (TextGenerator, error)
	ResolveTranslator(context.Context, string) (Translator, error)
}

// Service is the small shared entry point used by business modules. It does
// not select a fallback provider, store secrets, or perform automatic failover.
type Service struct {
	resolver ProviderResolver
}

func NewService(resolver ProviderResolver) *Service {
	return &Service{resolver: resolver}
}

func (s *Service) ResolveTextGenerator(ctx context.Context, owner string) (TextGenerator, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, ErrInvalidRequest
	}
	if s == nil || s.resolver == nil {
		return nil, ErrNotConfigured
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	generator, err := s.resolver.ResolveTextGenerator(ctx, owner)
	if err != nil {
		return nil, err
	}
	if generator == nil {
		return nil, ErrNotConfigured
	}
	return generator, nil
}

func (s *Service) ResolveTranslator(ctx context.Context, owner string) (Translator, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, ErrInvalidRequest
	}
	if s == nil || s.resolver == nil {
		return nil, ErrNotConfigured
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	translator, err := s.resolver.ResolveTranslator(ctx, owner)
	if err != nil {
		return nil, err
	}
	if translator == nil {
		return nil, ErrNotConfigured
	}
	return translator, nil
}

func (s *Service) Generate(ctx context.Context, owner string, request GenerationRequest) (string, error) {
	if strings.TrimSpace(request.SystemPrompt) == "" || request.Input == nil {
		return "", ErrInvalidRequest
	}
	generator, err := s.ResolveTextGenerator(ctx, owner)
	if err != nil {
		return "", err
	}
	return generator.Generate(ctx, request)
}

func (s *Service) Translate(ctx context.Context, owner string, request TranslationRequest) (map[string]string, error) {
	if strings.TrimSpace(request.TargetLanguage) == "" || len(request.Texts) == 0 || len(request.Texts) > 120 {
		return nil, ErrInvalidRequest
	}
	translator, err := s.ResolveTranslator(ctx, owner)
	if err != nil {
		return nil, err
	}
	return translator.Translate(ctx, request)
}
