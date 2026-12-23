package httpapi

import (
	"encoding/json"
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"io"
	"net/http"
)

func (a storeAPI) storeOperationSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "PUT")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var body struct {
		StoreID string `json:"store_id"`
		Setting string `json:"setting"`
		Enabled *bool  `json:"enabled"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil || body.Enabled == nil || !collections.ValidUserID(body.StoreID) || (body.Setting != "operations" && body.Setting != "messages" && body.Setting != "read_only" && body.Setting != "publication") {
		writeError(w, http.StatusBadRequest, "invalid store operation setting")
		return
	}
	if err := d.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid store operation setting")
		return
	}
	settings, err := a.service.SetStoreOperationPreference(r.Context(), owner, body.StoreID, body.Setting, *body.Enabled)
	switch {
	case errors.Is(err, meli.ErrStoreNotFound):
		writeError(w, http.StatusNotFound, "store not found")
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, "store operation settings unavailable")
	default:
		writeJSON(w, http.StatusOK, settings)
	}
}
