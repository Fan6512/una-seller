package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) publishedListingPriceAutomation(w http.ResponseWriter, r *http.Request, owner, store, listing string) {
	w.Header().Set("Cache-Control", "no-store")
	if a.service == nil {
		writeListingError(w, http.StatusServiceUnavailable, "listing_price_automation_unavailable", "listing service is not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeListingError(w, http.StatusMethodNotAllowed, "listing_price_automation_method", "method not allowed")
		return
	}

	query := r.URL.Query()
	if len(query["site"]) != 1 || len(query["logistic_type"]) != 1 {
		writeListingError(w, http.StatusBadRequest, "listing_price_automation_scope", "a single site and logistic_type are required")
		return
	}
	scope := meli.ListingScope{Site: query.Get("site"), Logistic: query.Get("logistic_type")}
	result, err := a.service.GetPublishedPriceAutomation(r.Context(), owner, store, scope, listing)
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}

	status, code := http.StatusBadGateway, "listing_price_automation_unavailable"
	var platform meli.ListingPlatformError
	switch {
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		status, code = http.StatusConflict, "store_operations_paused"
	case errors.Is(err, meli.ErrListingPriceAutomationListingMissing):
		status, code = http.StatusNotFound, "listing_price_automation_listing_missing"
	case errors.Is(err, meli.ErrStoreNotFound):
		status, code = http.StatusNotFound, "listing_store_missing"
	case errors.Is(err, meli.ErrSiteNotAuthorized):
		status, code = http.StatusForbidden, "listing_site_unverified"
	case errors.Is(err, meli.ErrReauthorizationRequired):
		status, code = http.StatusForbidden, "listing_reauthorization"
	case errors.Is(err, meli.ErrListingTokenExpired):
		status, code = http.StatusConflict, "listing_token_expired"
	case errors.Is(err, meli.ErrRefreshUnknown):
		status, code = http.StatusConflict, "listing_refresh_unknown"
	case errors.Is(err, meli.ErrListingAuthorizationChanged):
		status, code = http.StatusConflict, "listing_auth_changed"
	case errors.Is(err, context.Canceled):
		status, code = http.StatusRequestTimeout, "listing_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		status, code = http.StatusGatewayTimeout, "listing_timeout"
	case errors.As(err, &platform):
		if int(platform) == http.StatusUnauthorized || int(platform) == http.StatusForbidden || int(platform) == http.StatusPreconditionFailed {
			status, code = http.StatusForbidden, "listing_platform_auth"
		} else if int(platform) == http.StatusTooManyRequests {
			status, code = http.StatusTooManyRequests, "listing_rate_limited"
		}
	}
	writeListingError(w, status, code, "platform price automation could not be verified")
}
