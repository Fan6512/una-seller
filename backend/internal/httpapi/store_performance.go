package httpapi

import (
	"errors"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) storePerformance(w http.ResponseWriter, r *http.Request, store string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	out, err := a.service.ReadStorePerformance(r.Context(), owner, store)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, out)
	case errors.Is(err, meli.ErrStoreNotFound):
		writeError(w, http.StatusNotFound, "store not found")
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		writeError(w, http.StatusConflict, "store_operations_paused")
	case errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrRefreshUnknown), errors.Is(err, meli.ErrListingTokenExpired), errors.Is(err, meli.ErrListingAuthorizationChanged):
		writeError(w, http.StatusConflict, "store_performance_unverified")
	default:
		writeError(w, http.StatusServiceUnavailable, "store_performance_unavailable")
	}
}
