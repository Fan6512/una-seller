package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) syncStoreMarketplaces(w http.ResponseWriter, r *http.Request, storeID string) {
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
	var body struct {
		Confirmed bool `json:"confirmed"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || !body.Confirmed || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "marketplace_sync_confirmation_required")
		return
	}
	added, err := a.service.SyncMarketplaceAdditions(r.Context(), owner, storeID)
	switch {
	case errors.Is(err, meli.ErrStoreNotFound):
		writeError(w, http.StatusNotFound, "store not found")
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		writeError(w, http.StatusConflict, "store_operations_paused")
	case errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrRefreshUnknown):
		writeError(w, http.StatusForbidden, "store needs reauthorization")
	case errors.Is(err, meli.ErrCBTProbeCooldown):
		w.Header().Set("Retry-After", "30")
		writeError(w, http.StatusTooManyRequests, "marketplace_sync_busy")
	case errors.Is(err, meli.ErrCBTMarketplaceMismatch):
		writeError(w, http.StatusConflict, "marketplace_mapping_mismatch")
	case errors.Is(err, meli.ErrCBTProbeStale):
		writeError(w, http.StatusConflict, "marketplace_sync_stale")
	case errors.Is(err, meli.ErrCBTMarketplaceUnknown):
		writeError(w, http.StatusServiceUnavailable, "marketplace_sync_unknown")
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "marketplace_sync_unconfirmed")
	default:
		writeJSON(w, http.StatusOK, map[string]int{"added": added})
	}
}
