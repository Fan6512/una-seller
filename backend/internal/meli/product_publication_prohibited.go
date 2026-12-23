package meli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/publication"
)

// The seller-scoped response already includes seller-specific exceptions.
// Only the exact model/logistic/site combination grants category clearance.
// An empty response or missing combination is not proof of allowance.
type publicationCategoryRestrictions struct {
	Category struct {
		ID string `json:"id"`
	} `json:"category"`
	Restrictions []struct {
		BusinessModel string `json:"business_model"`
		LogisticType  string `json:"logistic_type"`
		Sites         []struct {
			SiteID string `json:"site_id"`
			Status string `json:"status"`
		} `json:"sites"`
	} `json:"restrictions"`
	Error string `json:"error"`
}

const (
	categoryRestrictionUnknown    = "\u6682\u65e0\u6cd5\u6838\u5b9e\u5f53\u524d\u5e97\u94fa\u53ca\u76ee\u6807\u7ad9\u70b9\u7684\u7c7b\u76ee\u520a\u767b\u9650\u5236\uff0c\u8bf7\u7a0d\u540e\u91cd\u8bd5"
	categoryRestrictionProhibited = "\u7f8e\u5ba2\u591a\u7981\u6b62\u5f53\u524d\u5e97\u94fa\u4ee5\u6b64\u4e1a\u52a1\u6a21\u5f0f\u548c\u7269\u6d41\u65b9\u5f0f\u5728\u76ee\u6807\u7ad9\u70b9\u520a\u767b\u8be5\u7c7b\u76ee"
)

func (r publicationCategoryRestrictions) status(category, model, logistic, site string) string {
	if r.Error != "" || r.Category.ID != category || model == "" || model == "unknown" || model == "unverified" || officialBusinessModel(model) != model {
		return "unknown"
	}
	groups, matches, status := 0, 0, "unknown"
	for _, restriction := range r.Restrictions {
		if restriction.BusinessModel != model || restriction.LogisticType != logistic {
			continue
		}
		groups++
		for _, destination := range restriction.Sites {
			if destination.SiteID == site {
				matches++
				status = destination.Status
			}
		}
	}
	if groups != 1 || matches != 1 || (status != "allowed" && status != "prohibited") {
		return "unknown"
	}
	return status
}

func (s *Service) checkPublicationCategory(ctx context.Context, owner, store string, auth AuthorizedStore, scope publication.ReadbackScope, evidence PublicationEvidence, category string) error {
	if !cbtCategoryID.MatchString(category) {
		return PublicationInputError{ErrCategoryInvalid}
	}
	unknown := PublicationInputError{errors.New(categoryRestrictionUnknown)}
	model, matches := "", 0
	for _, target := range evidence.Sites {
		if target.SiteID == scope.Site && target.LogisticType == scope.Logistic {
			matches++
			model = target.OfficialBusinessModel
		}
	}
	if matches != 1 || model == "" || model == "unknown" || model == "unverified" || officialBusinessModel(model) != model {
		return unknown
	}
	// Reuse the current store scope, but never rotate or use a changed grant
	// between the C0 identity observation and this new seller-specific GET.
	// The existing creation reservation separately revalidates authorization.
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		return err
	}
	if row.operationsPaused {
		return ErrStoreOperationsPaused
	}
	if row.sellerID != scope.ParentSellerID || row.status != "connected" || row.marketsStatus != "verified" ||
		row.expires == nil || !row.expires.After(time.Now()) || row.lock != nil ||
		!bytes.Equal(auth.accessCipher, row.accessCipher) || !bytes.Equal(auth.marketsJSON, row.marketsJSON) {
		return ErrPublicationConflict
	}
	var result publicationCategoryRestrictions
	status, err := s.listingGET(ctx, auth.AccessToken, "/categories/prohibited?category_id="+category, &result, nil)
	if err != nil {
		if errors.Is(err, ErrStoreOperationsPaused) || errors.Is(err, ErrStoreReadOnly) || errors.Is(err, ErrStorePublicationDisabled) {
			return err
		}
		return unknown
	}
	if status != http.StatusOK {
		return unknown
	}
	switch result.status(category, model, scope.Logistic, scope.Site) {
	case "allowed":
		return nil
	case "prohibited":
		return PublicationInputError{errors.New(categoryRestrictionProhibited)}
	default:
		return unknown
	}
}
