package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) storeSiteVisibility(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet {
		items, err := a.service.HiddenStoreSites(r.Context(), owner)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "store site preferences unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	var body struct {
		StoreID string `json:"store_id"`
		SiteID  string `json:"site_id"`
		Visible *bool  `json:"visible"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.Visible == nil || !collections.ValidUserID(body.StoreID) || !meli.ValidStoreSitePreferenceID(body.SiteID) {
		writeError(w, http.StatusBadRequest, "invalid store site preference")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid store site preference")
		return
	}
	err := a.service.SetStoreSiteVisible(r.Context(), owner, body.StoreID, body.SiteID, *body.Visible)
	switch {
	case errors.Is(err, meli.ErrStoreNotFound):
		writeError(w, http.StatusNotFound, "store or site not found")
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "store site preferences unavailable")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"visible": *body.Visible})
	}
}
