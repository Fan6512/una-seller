package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"time"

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

func (a collectionAPI) assetPreview(assets *media.AssetService, thumbnail bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
			writeError(w, 403, "origin not allowed")
			return
		}
		method := http.MethodGet
		if thumbnail {
			method = http.MethodPost
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, 405, "method not allowed")
			return
		}
		if assets == nil {
			writeError(w, 503, "media storage unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		if !thumbnail {
			usage, err := assets.Usage(ctx, owner)
			if err != nil {
				writeError(w, 503, "media usage unavailable")
				return
			}
			writeJSON(w, 200, usage)
			return
		}
		var size int
		switch r.URL.RawQuery {
		case "size=200":
			size = 200
		case "size=600":
			size = 600
		default:
			writeError(w, 400, "invalid preview size")
			return
		}
		data, mime, err := assets.Thumbnail(ctx, owner, r.PathValue("asset"), size)
		if errors.Is(err, media.ErrAssetNotFound) {
			writeError(w, 404, "media asset not found")
			return
		}
		if errors.Is(err, media.ErrIntakeBusy) {
			writeError(w, 429, "image preview busy")
			return
		}
		if err != nil {
			writeError(w, 503, "image preview unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"data_url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)})
	}
}
