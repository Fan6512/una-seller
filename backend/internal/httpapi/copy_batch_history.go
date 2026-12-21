package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a collectionAPI) copyBatchHistoryRoute(s *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if s == nil {
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_api_disabled", "copy batch API disabled")
			return
		}
		q := r.URL.Query()
		for k, v := range q {
			if len(v) != 1 || (k != "limit" && k != "cursor" && k != "request_id" && k != "active") {
				writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid query")
				return
			}
		}
		limit := 20
		if raw := q.Get("limit"); raw != "" {
			var err error
			limit, err = strconv.Atoi(raw)
			if err != nil || limit < 1 || limit > 50 {
				writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid limit")
				return
			}
		}
		var out meli.CopyBatchHistory
		var err error
		if q.Has("active") {
			if q.Get("active") != "true" || q.Has("request_id") {
				writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid active history query")
				return
			}
			out, err = s.ListActiveCopyBatches(r.Context(), owner, limit, q.Get("cursor"))
		} else {
			out, err = s.ListCopyBatches(r.Context(), owner, limit, q.Get("cursor"), q.Get("request_id"))
		}
		switch {
		case errors.Is(err, meli.ErrCopyBatchInvalid):
			writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid history query")
		case err != nil:
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_unavailable", "copy batch history unavailable")
		default:
			writeJSON(w, http.StatusOK, out)
		}
	}
}

func (a collectionAPI) copyBatchContinueRoute(s *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if s == nil {
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_api_disabled", "copy batch API disabled")
			return
		}
		var in meli.CopyBatchContinueInput
		if err := decodeCopyBatchJSON(w, r, 4096, &in); err != nil {
			writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid continuation request")
			return
		}
		out, err := s.ContinueCopyBatch(r.Context(), owner, r.PathValue("batch"), in.RequestID)
		switch {
		case errors.Is(err, meli.ErrCopyBatchNotFound):
			writeCopyBatchError(w, http.StatusNotFound, "copy_batch_not_found", "copy batch not found")
		case errors.Is(err, meli.ErrCopyBatchRequestConflict), errors.Is(err, meli.ErrCopyBatchSuccessorExists):
			writeCopyBatchError(w, http.StatusConflict, "copy_batch_continuation_conflict", "refresh existing batch and successor")
		case errors.Is(err, meli.ErrCopyBatchContinuationBlocked):
			writeCopyBatchError(w, http.StatusUnprocessableEntity, "copy_batch_continuation_blocked", "未完成商品的身份或未提交结果尚不能确认")
		case errors.Is(err, meli.ErrCopyBatchInvalid):
			writeCopyBatchError(w, http.StatusBadRequest, "invalid_copy_batch", "invalid continuation request")
		case err != nil:
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_unavailable", "retry using the same request ID")
		default:
			writeJSON(w, http.StatusAccepted, out)
		}
	}
}

func (a collectionAPI) copyBatchCapabilitiesRoute(s *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		out, err := s.CopyBatchCapabilities(r.Context(), owner)
		if err != nil {
			writeCopyBatchError(w, http.StatusServiceUnavailable, "copy_batch_unavailable", "copy batch capabilities unavailable")
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}
