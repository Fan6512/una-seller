package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

type copyBatchService interface {
	CopyBatchAPIsEnabled() bool
	StartCopyBatch(context.Context, string, meli.CopyBatchInput) (meli.CopyBatchStatus, error)
	GetCopyBatch(context.Context, string, string) (meli.CopyBatchStatus, error)
	CancelCopyBatchVersioned(context.Context, string, string, *int64) (meli.CopyBatchStatus, error)
	PauseCopyBatch(context.Context, string, string, int64) (meli.CopyBatchStatus, error)
	ResumeCopyBatch(context.Context, string, string, int64) (meli.CopyBatchStatus, error)
}

type copyBatchControlInput struct {
	ControlVersion *int64 `json:"control_version"`
}

func decodeCopyBatchJSON(w http.ResponseWriter, r *http.Request, limit int64, target any) error {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		return errCopyBatchContentType
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if trailing := dec.Decode(new(any)); trailing != io.EOF {
		if trailing == nil {
			return errors.New("multiple JSON values")
		}
		return trailing
	}
	return nil
}

var errCopyBatchContentType = errors.New("content type required")

func (a collectionAPI) copyBatchRoute(service copyBatchService, action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		method := http.MethodPost
		if action == "status" {
			method = http.MethodGet
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			writeCopyBatchError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		// Keep routes registered so clients receive a stable 503 until the
		// isolated build, explicit runtime opt-in, complete schema preflight,
		// and live batch worker are all present. A nil service is unavailable.
		if service == nil || !service.CopyBatchAPIsEnabled() {
			w.Header().Set("Retry-After", "5")
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_api_disabled", "copy batch API disabled")
			return
		}

		var out meli.CopyBatchStatus
		var err error
		switch action {
		case "create":
			var in meli.CopyBatchInput
			decodeErr := decodeCopyBatchJSON(w, r, 64<<10, &in)
			if decodeErr != nil {
				var maxBytesErr *http.MaxBytesError
				switch {
				case errors.As(decodeErr, &maxBytesErr):
					writeCopyBatchError(w, http.StatusRequestEntityTooLarge, "request_too_large", "copy batch request exceeds 64 KiB")
				case errors.Is(decodeErr, errCopyBatchContentType):
					writeCopyBatchError(w, http.StatusUnsupportedMediaType, "content_type_required", "expected application/json")
				default:
					writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
				}
				return
			}
			out, err = service.StartCopyBatch(r.Context(), owner, in)
		case "status":
			out, err = service.GetCopyBatch(r.Context(), owner, r.PathValue("batch"))
		case "cancel":
			var expectedVersion *int64
			body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
			if readErr != nil {
				var maxBytesErr *http.MaxBytesError
				if errors.As(readErr, &maxBytesErr) {
					writeCopyBatchError(w, http.StatusRequestEntityTooLarge, "request_too_large", "copy batch control request exceeds 4 KiB")
				} else {
					writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
				}
				return
			}
			if len(bytes.TrimSpace(body)) > 0 {
				r.Body = io.NopCloser(bytes.NewReader(body))
				var in copyBatchControlInput
				if decodeErr := decodeCopyBatchJSON(w, r, 4096, &in); decodeErr != nil {
					var maxBytesErr *http.MaxBytesError
					switch {
					case errors.As(decodeErr, &maxBytesErr):
						writeCopyBatchError(w, http.StatusRequestEntityTooLarge, "request_too_large", "copy batch control request exceeds 4 KiB")
					case errors.Is(decodeErr, errCopyBatchContentType):
						writeCopyBatchError(w, http.StatusUnsupportedMediaType, "content_type_required", "expected application/json")
					default:
						writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
					}
					return
				}
				if in.ControlVersion == nil || *in.ControlVersion < 0 {
					writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "control_version is required")
					return
				}
				expectedVersion = in.ControlVersion
			}
			out, err = service.CancelCopyBatchVersioned(r.Context(), owner, r.PathValue("batch"), expectedVersion)
		case "pause", "resume":
			var in copyBatchControlInput
			if decodeErr := decodeCopyBatchJSON(w, r, 4096, &in); decodeErr != nil {
				var maxBytesErr *http.MaxBytesError
				switch {
				case errors.As(decodeErr, &maxBytesErr):
					writeCopyBatchError(w, http.StatusRequestEntityTooLarge, "request_too_large", "copy batch control request exceeds 4 KiB")
				case errors.Is(decodeErr, errCopyBatchContentType):
					writeCopyBatchError(w, http.StatusUnsupportedMediaType, "content_type_required", "expected application/json")
				default:
					writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
				}
				return
			}
			if in.ControlVersion == nil || *in.ControlVersion < 0 {
				writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "control_version is required")
				return
			}
			if action == "pause" {
				out, err = service.PauseCopyBatch(r.Context(), owner, r.PathValue("batch"), *in.ControlVersion)
			} else {
				out, err = service.ResumeCopyBatch(r.Context(), owner, r.PathValue("batch"), *in.ControlVersion)
			}
		default:
			writeCopyBatchError(w, http.StatusNotFound, "copy_batch_not_found", "copy batch not found")
			return
		}
		switch {
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			writeCopyBatchError(w, http.StatusConflict, "store_operations_paused", "store operations paused")
		case errors.Is(err, meli.ErrCopyBatchNotFound):
			writeCopyBatchError(w, http.StatusNotFound, "copy_batch_not_found", "copy batch not found")
		case errors.Is(err, meli.ErrCopyBatchRequestConflict):
			writeCopyBatchError(w, http.StatusConflict, "request_id_payload_conflict", "request id was already used with a different selection set")
		case errors.Is(err, meli.ErrCopyBatchAnchorUnavailable):
			writeCopyBatchError(w, http.StatusUnprocessableEntity, "batch_anchor_unavailable", "no selected source is currently authorized for the coordinator")
		case errors.Is(err, meli.ErrCopyBatchSelectionTooSmall):
			var small *meli.CopyBatchSelectionTooSmallError
			if errors.As(err, &small) {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error":                "batch selection must contain at least two distinct source coordinates",
					"reason_code":          "batch_selection_too_small",
					"normalized_selection": small.Selection,
				})
				return
			}
			writeCopyBatchError(w, http.StatusBadRequest, "batch_selection_too_small", "batch selection must contain at least two distinct source coordinates")
		case errors.Is(err, meli.ErrCopyBatchTerminal):
			writeCopyBatchError(w, http.StatusConflict, "copy_batch_terminal", "copy batch is already terminal")
		case errors.Is(err, meli.ErrCopyBatchCompletionPending):
			writeCopyBatchError(w, http.StatusConflict, "copy_batch_completion_pending", "batch work is complete and awaits final settlement")
		case errors.Is(err, meli.ErrCopyBatchVersionConflict):
			writeCopyBatchError(w, http.StatusConflict, "copy_batch_version_conflict", "copy batch control version is stale; refresh and retry")
		case errors.Is(err, meli.ErrCopyBatchPausePending):
			writeCopyBatchError(w, http.StatusConflict, "copy_batch_pause_pending", "copy batch pause has not converged")
		case errors.Is(err, meli.ErrCopyBatchInvalid):
			writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
		case errors.Is(err, meli.ErrCopyBatchesDisabled):
			w.Header().Set("Retry-After", "5")
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_api_disabled", "copy batch API disabled")
		case err != nil:
			w.Header().Set("Retry-After", "5")
			log.Printf("copy batch %s failed owner=%s batch=%s error_type=%T", action, owner, r.PathValue("batch"), err)
			message := "copy batch unavailable; retry the same operation"
			if action == "create" {
				message = "copy batch unavailable; retry with the same request id and payload"
			}
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_unavailable", message)
		default:
			status := http.StatusOK
			if action == "create" {
				status = http.StatusAccepted
			}
			writeJSON(w, status, out)
		}
	}
}

func writeCopyBatchError(w http.ResponseWriter, status int, reason, message string) {
	writeJSON(w, status, map[string]string{"error": message, "reason_code": reason})
}
