package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) importPublishedListingDraft(w http.ResponseWriter, r *http.Request, owner, store, item string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "method not allowed")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
		writeError(w, 403, "origin not allowed")
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeError(w, 415, "expected application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var in struct {
		Site     string `json:"site_id"`
		Logistic string `json:"logistic_type"`
	}
	if !collections.ValidUserID(store) || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "listing_import_identity", "code": "listing_import_identity"})
		return
	}
	result, err := a.service.ImportPublishedListingDraft(r.Context(), owner, store, meli.ListingScope{Site: in.Site, Logistic: in.Logistic}, item)
	if err == nil {
		writeJSON(w, 200, result)
		return
	}
	if errors.Is(err, collections.ErrProductArchived) {
		writeJSON(w, 409, map[string]string{"error": "来源商品已移入回收站，请先恢复原商品。", "code": "product_archived", "product_id": result.ProductID})
		return
	}
	status, code := 500, "listing_import_unavailable"
	switch {
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		status, code = 409, "store_operations_paused"
	case errors.Is(err, meli.ErrListingAuthorizationChanged):
		status, code = 403, "listing_import_unverified"
	case errors.Is(err, meli.ErrListingIdentity):
		status, code = 400, "listing_import_identity"
	case errors.Is(err, meli.ErrStoreNotFound), errors.Is(err, meli.ErrListingDescriptionMissing):
		status, code = 404, "listing_import_not_found"
	case errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrRefreshUnknown):
		status, code = 403, "listing_import_unverified"
	}
	writeJSON(w, status, map[string]string{"error": code, "code": code})
}
