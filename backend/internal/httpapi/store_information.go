package httpapi

import (
	"errors"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) storeInformation(w http.ResponseWriter, r *http.Request) {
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
	items, err := a.service.ListStoreInformation(r.Context(), owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "store_information_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a storeAPI) refreshStoreInformation(w http.ResponseWriter, r *http.Request, store string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	result, err := a.service.RefreshStoreInformation(r.Context(), owner, store)
	switch {
	case errors.Is(err, meli.ErrStoreNotFound):
		writeError(w, http.StatusNotFound, "store not found")
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		writeError(w, http.StatusConflict, "store_operations_paused")
	case errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrRefreshUnknown), errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrCBTProbeStale):
		writeError(w, http.StatusConflict, "store_information_authorization_unverified")
	case errors.Is(err, meli.ErrCBTProbeCooldown):
		w.Header().Set("Retry-After", "40")
		writeError(w, http.StatusTooManyRequests, "store_information_busy")
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "store_information_refresh_unconfirmed")
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
