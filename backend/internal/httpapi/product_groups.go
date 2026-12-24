package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func (a collectionAPI) productGroups(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := a.owner(w, r)
	if !ok {
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/product-groups"), "/")
	if path == "" {
		switch r.Method {
		case http.MethodGet:
			limit, offset := 30, 0
			var err error
			if v := r.URL.Query().Get("limit"); v != "" {
				limit, err = strconv.Atoi(v)
				if err != nil {
					writeError(w, 400, "invalid limit")
					return
				}
			}
			if v := r.URL.Query().Get("offset"); v != "" {
				offset, err = strconv.Atoi(v)
				if err != nil {
					writeError(w, 400, "invalid offset")
					return
				}
			}
			includeTotal := r.URL.Query().Get("include_total") == "1"
			// A current desktop requests an extra row for compatibility with
			// old servers, but with an exact total the lookahead is redundant.
			if v := r.URL.Query().Get("page_size"); includeTotal && v != "" {
				size, parseErr := strconv.Atoi(v)
				if parseErr != nil || size < 1 || size >= 100 || limit != size+1 {
					writeError(w, 400, "invalid product group page size")
					return
				}
				limit = size
			}
			items, total, err := a.store.ListProductGroupPage(r.Context(), owner, limit, offset, includeTotal)
			if errors.Is(err, collections.ErrProductGroupInvalid) {
				writeError(w, 400, "invalid product group query")
				return
			}
			if err != nil {
				writeError(w, 500, "product groups unavailable")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			response := map[string]any{"items": items, "limit": limit, "offset": offset}
			if total != nil {
				response["total"] = *total
			}
			writeJSON(w, 200, response)
		case http.MethodPost:
			in, ok := decodeProductGroupInput(w, r)
			if !ok {
				return
			}
			g, err := a.store.CreateProductGroup(r.Context(), owner, in)
			if errors.Is(err, collections.ErrProductGroupInvalid) {
				writeError(w, 400, "invalid product group")
				return
			}
			if errors.Is(err, collections.ErrNotFound) {
				writeError(w, 404, "one or more source products not found")
				return
			}
			if errors.Is(err, collections.ErrSourceAlreadyPromoted) {
				writeProductGroupSourceAlreadyPromoted(w, productGroupPromotedSourceID(err))
				return
			}
			if errors.Is(err, collections.ErrSourceAlreadyGrouped) {
				writeProductGroupSourceAlreadyGrouped(w, productGroupConflictingSourceID(err))
				return
			}
			if errors.Is(err, collections.ErrProductGroupConflict) {
				writeProductGroupRevisionConflict(w)
				return
			}
			if err != nil {
				writeError(w, 500, "product group not created")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 201, map[string]any{"group": g})
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, 405, "method not allowed")
		}
		return
	}
	parts := strings.Split(path, "/")
	if !collections.ValidUserID(parts[0]) {
		writeError(w, 404, "product group not found")
		return
	}
	id := parts[0]
	if len(parts) == 2 && parts[1] == "ai-copy" {
		a.productGroupAICopy(w, r, owner, id)
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			g, err := a.store.GetProductGroup(r.Context(), owner, id)
			if errors.Is(err, collections.ErrNotFound) {
				writeError(w, 404, "product group not found")
				return
			}
			if err != nil {
				writeError(w, 500, "product group unavailable")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"group": g})
		case http.MethodPut:
			in, ok := decodeProductGroupInput(w, r)
			if !ok {
				return
			}
			g, err := a.store.UpdateProductGroup(r.Context(), owner, id, in)
			writeProductGroupError(w, err)
			if err == nil {
				w.Header().Set("Cache-Control", "no-store")
				writeJSON(w, 200, map[string]any{"group": g})
			}
		case http.MethodDelete:
			rev, err := strconv.ParseInt(r.URL.Query().Get("expected_revision"), 10, 64)
			if err != nil || rev < 1 {
				writeError(w, 400, "expected_revision required")
				return
			}
			err = a.store.DeleteProductGroup(r.Context(), owner, id, rev)
			writeProductGroupError(w, err)
			if err == nil {
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			writeError(w, 405, "method not allowed")
		}
		return
	}
	if len(parts) == 2 && parts[1] == "members" && r.Method == http.MethodPost {
		var in struct {
			SourceProductID  string `json:"source_product_id"`
			ExpectedRevision int64  `json:"expected_revision"`
		}
		if !decodeStrictJSON(w, r, &in, 4096) {
			return
		}
		g, err := a.store.AddProductGroupMember(r.Context(), owner, id, in.SourceProductID, in.ExpectedRevision)
		writeProductGroupError(w, err)
		if err == nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"group": g})
		}
		return
	}
	if len(parts) == 3 && parts[1] == "members" && r.Method == http.MethodDelete {
		if !collections.ValidUserID(parts[2]) {
			writeError(w, 404, "group member not found")
			return
		}
		rev, err := strconv.ParseInt(r.URL.Query().Get("expected_revision"), 10, 64)
		if err != nil || rev < 1 {
			writeError(w, 400, "expected_revision required")
			return
		}
		err = a.store.RemoveProductGroupMember(r.Context(), owner, id, parts[2], rev)
		writeProductGroupError(w, err)
		if err == nil {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	writeError(w, 404, "product group route not found")
}
func decodeProductGroupInput(w http.ResponseWriter, r *http.Request) (collections.ProductGroupInput, bool) {
	var in collections.ProductGroupInput
	if !decodeStrictJSON(w, r, &in, 64<<10) {
		return in, false
	}
	return in, true
}
func decodeStrictJSON(w http.ResponseWriter, r *http.Request, out any, max int64) bool {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeError(w, 415, "expected application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, max))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		writeError(w, 400, "invalid JSON")
		return false
	}
	if dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "trailing JSON data")
		return false
	}
	return true
}
func writeProductGroupError(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		return
	case errors.Is(err, collections.ErrNotFound):
		writeError(w, 404, "product group or source product not found")
	case errors.Is(err, collections.ErrSourceAlreadyPromoted):
		writeProductGroupSourceAlreadyPromoted(w, productGroupPromotedSourceID(err))
	case errors.Is(err, collections.ErrSourceAlreadyGrouped):
		writeProductGroupSourceAlreadyGrouped(w, productGroupConflictingSourceID(err))
	case errors.Is(err, collections.ErrProductGroupConflict):
		writeProductGroupRevisionConflict(w)
	case errors.Is(err, collections.ErrProductGroupInvalid):
		writeError(w, 400, "invalid product group")
	default:
		writeError(w, 500, "product group operation failed")
	}
}

func productGroupPromotedSourceID(err error) string {
	var promotedErr *collections.SourceAlreadyPromotedError
	if errors.As(err, &promotedErr) && promotedErr != nil {
		return promotedErr.SourceProductID
	}
	return ""
}

func writeProductGroupSourceAlreadyPromoted(w http.ResponseWriter, sourceProductID string) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error":             "该来源已转入产品箱，不能加入同款组。",
		"code":              "SOURCE_ALREADY_PROMOTED",
		"source_product_id": sourceProductID,
	})
}

func productGroupConflictingSourceID(err error) string {
	var groupedErr *collections.SourceAlreadyGroupedError
	if errors.As(err, &groupedErr) && groupedErr != nil {
		return groupedErr.SourceProductID
	}
	return ""
}

func writeProductGroupSourceAlreadyGrouped(w http.ResponseWriter, sourceProductID string) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error":             "该来源已属于一个有效同款组，不能重复添加。",
		"code":              "SOURCE_ALREADY_GROUPED",
		"source_product_id": sourceProductID,
	})
}

func writeProductGroupRevisionConflict(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]string{
		"error": "同款组已被其他操作更新，请重新读取服务器版本后再继续。",
		"code":  "PRODUCT_GROUP_REVISION_CONFLICT",
	})
}
