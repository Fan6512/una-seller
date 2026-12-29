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

func (a storeAPI) publicationRules(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, 405, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	store := r.URL.Query().Get("store_id")
	if !collections.ValidUserID(store) {
		writeError(w, 400, "无效的店铺")
		return
	}
	var change *meli.StorePublicationRules
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF || change == nil || !change.Valid() {
			writeError(w, 400, "请检查文案长度、替换原词和前后缀内容")
			return
		}
	}
	result, err := a.service.PublicationRules(r.Context(), owner, store, change)
	switch {
	case errors.Is(err, meli.ErrPublicationConflict):
		writeError(w, 409, "店铺或文案规则已变化，请重新读取")
	case err != nil:
		writeError(w, 503, "店铺刊登规则暂不可用")
	default:
		writeJSON(w, 200, result)
	}
}
