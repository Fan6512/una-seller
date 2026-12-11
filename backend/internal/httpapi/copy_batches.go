package httpapi

import (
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
	CancelCopyBatch(context.Context, string, string) (meli.CopyBatchStatus, error)
}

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
		// This gate is intentionally false in D3.5B. Keep routes registered so
		// clients receive a stable 503 rather than a misleading 404, but no
		// create/query/cancel operation is externally reachable before D3.5F.
		// The concrete *meli.Service gate is nil-receiver safe and compile-time
		// false in this phase; service==nil additionally handles a nil interface.
		if service == nil || !service.CopyBatchAPIsEnabled() {
			w.Header().Set("Retry-After", "5")
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_api_disabled", "copy batch API disabled")
			return
		}

		var out meli.CopyBatchStatus
		var err error
		switch action {
		case "create":
			mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if mediaType != "application/json" {
				writeCopyBatchError(w, http.StatusUnsupportedMediaType, "content_type_required", "expected application/json")
				return
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
			dec.DisallowUnknownFields()
			var in meli.CopyBatchInput
			decodeErr := dec.Decode(&in)
			if decodeErr == nil {
				if trailingErr := dec.Decode(new(any)); trailingErr != io.EOF {
					if trailingErr == nil {
						decodeErr = errors.New("multiple JSON values")
					} else {
						decodeErr = trailingErr
					}
				}
			}
			if decodeErr != nil {
				var maxBytesErr *http.MaxBytesError
				if errors.As(decodeErr, &maxBytesErr) {
					writeCopyBatchError(w, http.StatusRequestEntityTooLarge, "request_too_large", "copy batch request exceeds 64 KiB")
				} else {
					writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
				}
				return
			}
			out, err = service.StartCopyBatch(r.Context(), owner, in)
		case "status":
			out, err = service.GetCopyBatch(r.Context(), owner, r.PathValue("batch"))
		case "cancel":
			out, err = service.CancelCopyBatch(r.Context(), owner, r.PathValue("batch"))
		default:
			writeCopyBatchError(w, http.StatusNotFound, "copy_batch_not_found", "copy batch not found")
			return
		}
		switch {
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
		case errors.Is(err, meli.ErrCopyBatchInvalid):
			writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid copy batch request")
		case errors.Is(err, meli.ErrCopyBatchesDisabled):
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
