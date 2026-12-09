package httpapi

import (
	"errors"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/media"
)

func (a collectionAPI) mediaSignedRead(assets *media.AssetService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if assets == nil {
			writeError(w, http.StatusServiceUnavailable, "media storage unavailable")
			return
		}
		result, err := assets.SignedRead(r.Context(), owner, r.PathValue("asset"))
		if errors.Is(err, media.ErrAssetNotFound) {
			writeError(w, http.StatusNotFound, "media asset not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "media storage unavailable")
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}
