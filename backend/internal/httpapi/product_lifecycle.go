package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func (a collectionAPI) productLifecycle(w http.ResponseWriter, r *http.Request) {
	owner, ok := a.owner(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != "POST" {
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
	var in struct {
		Action   string                         `json:"action"`
		Products []collections.ProductSelection `json:"products"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || (in.Action != "archive" && in.Action != "restore") {
		writeError(w, 400, "invalid lifecycle request")
		return
	}
	err := a.store.SetProductArchive(r.Context(), owner, in.Products, in.Action == "archive")
	switch {
	case err == nil:
		writeJSON(w, 200, map[string]int{"changed": len(in.Products)})
	case errors.Is(err, collections.ErrNotFound):
		writeError(w, 404, "product not found")
	case errors.Is(err, collections.ErrLifecycleInput):
		writeError(w, 400, "invalid product selection")
	case errors.Is(err, collections.ErrProductBusy):
		writeError(w, 409, "有进行中或待核实的刊登或图片任务，不能移入回收站。")
	case errors.Is(err, collections.ErrDraftConflict):
		writeError(w, 409, "商品已变化，请重新读取。")
	default:
		writeError(w, 500, "操作结果未确认，请刷新列表核实。")
	}
}
