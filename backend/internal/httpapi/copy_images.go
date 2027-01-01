package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
)

type copyImageGate interface {
	CopyTasksEnabled() bool
}

func (a collectionAPI) copyImageRoute(gate copyImageGate, assets *media.AssetService, upload bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if gate == nil || !gate.CopyTasksEnabled() {
			if assets == nil {
				writeError(w, 503, "product copy disabled")
				return
			}
			managed, err := a.store.IsCollectedImagesManaged(r.Context(), owner, r.PathValue("id"))
			if err != nil || !managed {
				writeError(w, 503, "product copy disabled")
				return
			}
		}
		if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
			writeError(w, http.StatusForbidden, "origin not allowed")
			return
		}
		id := r.PathValue("id")
		if upload {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				writeError(w, http.StatusMethodNotAllowed, "method not allowed")
				return
			}
			if assets == nil {
				writeError(w, http.StatusServiceUnavailable, "media storage unavailable")
				return
			}
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if kind != "image/jpeg" && kind != "image/png" && kind != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "expected JPEG or PNG bytes")
				return
			}
			if err := a.store.CheckCopyImageUpload(r.Context(), owner, id); err != nil {
				writeCopyImageError(w, err)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
			defer cancel()
			var asset string
			var err error
			status := http.StatusCreated
			if kind == "application/json" {
				var in struct {
					SHA256 string `json:"sha256"`
				}
				dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
				dec.DisallowUnknownFields()
				if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
					writeError(w, http.StatusBadRequest, "invalid digest lookup")
					return
				}
				asset, err = assets.FindVerifiedOriginal(ctx, owner, in.SHA256)
				if errors.Is(err, media.ErrAssetNotFound) {
					writeError(w, http.StatusNotFound, "media asset not found")
					return
				}
				status = http.StatusOK
			} else {
				asset, err = assets.UploadOriginal(ctx, owner, r.URL.Query().Get("sha256"), http.MaxBytesReader(w, r.Body, media.MaxOriginalBytes+1))
			}
			if errors.Is(err, media.ErrIntakeBusy) {
				writeError(w, http.StatusTooManyRequests, "image intake busy")
				return
			}
			if errors.Is(err, media.ErrInvalidOriginal) {
				writeError(w, http.StatusBadRequest, "invalid original image")
				return
			}
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "media storage unavailable")
				return
			}
			// Upload does not attach or change the product; explicit CAS edit
			// is required. Orphaned verified originals are retained.
			writeJSON(w, status, map[string]string{"asset_id": asset})
			return
		}
		var out collections.CopyImageState
		var err error
		switch r.Method {
		case http.MethodGet:
			out, err = a.store.GetCopyImageState(r.Context(), owner, id)
		case http.MethodPut:
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if kind != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
				return
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			dec.DisallowUnknownFields()
			var in collections.CopyImageEdit
			if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
				writeError(w, http.StatusBadRequest, "invalid image edit")
				return
			}
			out, err = a.store.EditCopyImages(r.Context(), owner, id, in)
		default:
			w.Header().Set("Allow", "GET, PUT")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err != nil {
			writeCopyImageError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func writeCopyImageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, collections.ErrNotFound):
		writeError(w, http.StatusNotFound, "copied product not found")
	case errors.Is(err, collections.ErrProductArchived):
		writeError(w, http.StatusConflict, "请先恢复产品库商品，再上传或编辑图片。")
	case errors.Is(err, collections.ErrDraftConflict):
		writeError(w, http.StatusConflict, "product changed; reload before editing images")
	case errors.Is(err, collections.ErrCopyImageEditInvalid):
		writeError(w, http.StatusBadRequest, "invalid image edit")
	default:
		writeError(w, http.StatusServiceUnavailable, "image editor unavailable; reload product")
	}
}

func (a collectionAPI) importCollectedImages(assets *media.AssetService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			writeError(w, 405, "method not allowed")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
			writeError(w, 403, "origin not allowed")
			return
		}
		if assets == nil {
			writeError(w, 503, "图片存储未启用")
			return
		}
		kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || kind != "application/json" {
			writeError(w, 415, "expected application/json")
			return
		}
		var in struct {
			Revision int64 `json:"expected_revision"`
			Confirm  bool  `json:"confirm"`
			Manual   bool  `json:"manual"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || !in.Confirm || in.Revision < 1 {
			writeError(w, 400, "请核对当前商品版本并确认转存")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		id := r.PathValue("id")
		var ids map[string][]string
		if !in.Manual {
			sources, err := a.store.CollectedImageSources(ctx, owner, id, in.Revision)
			if err != nil {
				writeCopyImageError(w, err)
				return
			}
			ids, err = assets.ImportCollected(ctx, owner, sources)
			if errors.Is(err, media.ErrIntakeBusy) {
				writeError(w, 429, "图片处理繁忙，请稍后重试")
				return
			}
			if errors.Is(err, media.ErrInvalidOriginal) {
				writeError(w, 422, "原图来源、数量或格式不支持，请检查图片或手动上传")
				return
			}
			if err != nil || ids == nil {
				writeError(w, 503, "转存未完成，未替换商品图片。请重试或手动上传")
				return
			}
		}
		state, err := a.store.AttachCollectedImages(ctx, owner, id, in.Revision, ids)
		if err != nil {
			writeCopyImageError(w, err)
			return
		}
		writeJSON(w, 200, state)
	}
}
