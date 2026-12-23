package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

type copyTaskService interface {
	CopyTasksEnabled() bool
	StartCopyTask(context.Context, string, meli.CopyTaskInput) (meli.CopyTaskStatus, error)
	GetCopyTask(context.Context, string, string) (meli.CopyTaskStatus, error)
	CancelCopyTask(context.Context, string, string) (meli.CopyTaskStatus, error)
}

func (a collectionAPI) copyTaskRoute(service copyTaskService, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		method := http.MethodPost
		if action == "status" {
			method = http.MethodGet
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		enabled := service != nil && service.CopyTasksEnabled()
		if action == "status" || action == "cancel" {
			if local, ok := service.(interface{ CopyTaskLocalAPIsEnabled() bool }); ok {
				enabled = local.CopyTaskLocalAPIsEnabled()
			}
		}
		if !enabled {
			writeError(w, http.StatusServiceUnavailable, "product copy disabled")
			return
		}
		var out meli.CopyTaskStatus
		var err error
		switch action {
		case "start":
			mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mediaType != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
				return
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			var in meli.CopyTaskInput
			if err := dec.Decode(&in); err != nil || dec.Decode(new(any)) != io.EOF {
				writeError(w, http.StatusBadRequest, "invalid copy selection")
				return
			}
			out, err = service.StartCopyTask(r.Context(), owner, in)
		case "status":
			out, err = service.GetCopyTask(r.Context(), owner, r.PathValue("task"))
		case "cancel":
			out, err = service.CancelCopyTask(r.Context(), owner, r.PathValue("task"))
		default:
			writeError(w, http.StatusNotFound, "copy task not found")
			return
		}
		switch {
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			writeError(w, http.StatusConflict, "store_operations_paused")
		case errors.Is(err, meli.ErrCopyTaskNotFound), errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "copy task or store not found")
		case errors.Is(err, meli.ErrListingIdentity):
			writeError(w, http.StatusBadRequest, "invalid copy selection")
		case errors.Is(err, meli.ErrCopyTaskTerminal):
			writeError(w, http.StatusConflict, "copy task already terminal")
		case errors.Is(err, meli.ErrCopyRequestConflict),
			errors.Is(err, meli.ErrListingAuthorizationChanged), errors.Is(err, meli.ErrSiteNotAuthorized),
			errors.Is(err, meli.ErrListingTokenExpired):
			writeError(w, http.StatusConflict, "copy request or source authorization conflict")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "copy task unavailable; retry with the same request id")
		default:
			status := http.StatusOK
			if action == "start" {
				status = http.StatusAccepted
			}
			writeJSON(w, status, out)
		}
	}
}
