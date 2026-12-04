package httpapi

import (
	"context"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/aicore"
)

// accountAICoreResolver adapts the existing account-scoped services to the
// shared capability contracts. Credentials stay inside AccountServices.
type aiCoreAccountServices interface {
	AI(context.Context, string) (*AICopyService, error)
	Translation(context.Context, string) (*TranslationService, error)
}

type accountAICoreResolver struct {
	accounts           aiCoreAccountServices
	defaultAI          *AICopyService
	defaultTranslation *TranslationService
}

func newAccountAICore(accounts *AccountServices, ai *AICopyService, translator *TranslationService) *aicore.Service {
	if accounts == nil {
		return newAccountAICoreWithResolver(nil, ai, translator)
	}
	return newAccountAICoreWithResolver(accounts, ai, translator)
}

func newAccountAICoreWithResolver(accounts aiCoreAccountServices, ai *AICopyService, translator *TranslationService) *aicore.Service {
	return aicore.NewService(accountAICoreResolver{
		accounts: accounts, defaultAI: ai, defaultTranslation: translator,
	})
}

// ResolveTextGenerator intentionally resolves only the AI credential. A
// translation-key rebind must not block a text-generation request, or vice versa.
func (r accountAICoreResolver) ResolveTextGenerator(ctx context.Context, owner string) (aicore.TextGenerator, error) {
	service := r.defaultAI
	if r.accounts != nil {
		var err error
		service, err = r.accounts.AI(ctx, owner)
		if err != nil {
			return nil, err
		}
	}
	if service == nil {
		return nil, nil
	}
	return aicoreTextGenerator{owner: owner, service: service}, nil
}

func (r accountAICoreResolver) ResolveTranslator(ctx context.Context, owner string) (aicore.Translator, error) {
	service := r.defaultTranslation
	if r.accounts != nil {
		var err error
		service, err = r.accounts.Translation(ctx, owner)
		if err != nil {
			return nil, err
		}
	}
	if service == nil {
		return nil, nil
	}
	return aicoreTranslator{service: service}, nil
}

type aicoreTextGenerator struct {
	owner   string
	service *AICopyService
}

func (g aicoreTextGenerator) Generate(ctx context.Context, request aicore.GenerationRequest) (string, error) {
	if g.service == nil {
		return "", aicore.ErrNotConfigured
	}
	release, ok := g.service.acquire(g.owner, time.Now())
	if !ok {
		return "", aicore.ErrRateLimited
	}
	defer release()
	return g.service.complete(ctx, request.SystemPrompt, request.Input)
}

type aicoreTranslator struct {
	service *TranslationService
}

func (t aicoreTranslator) Translate(ctx context.Context, request aicore.TranslationRequest) (map[string]string, error) {
	if t.service == nil {
		return nil, aicore.ErrNotConfigured
	}
	if request.TargetLanguage != aicore.TargetSimplifiedChinese {
		return nil, aicore.ErrUnsupportedTarget
	}
	return t.service.translate(ctx, request.SourceLanguage, request.Texts), nil
}
