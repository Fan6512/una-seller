package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a collectionAPI) productCharts(service *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			writeError(w, 405, "method not allowed")
			return
		}
		if service == nil {
			writeError(w, 503, "尺码表服务不可用")
			return
		}
		var in meli.ChartRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		dec.DisallowUnknownFields()
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Revision < 1 || in.Store == "" {
			writeError(w, 400, "请检查尺码表参数")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		p, err := a.store.GetOwnProduct(ctx, owner, r.PathValue("id"))
		if err != nil {
			writeError(w, 404, "商品不可用")
			return
		}
		result, err := service.ProductCharts(ctx, owner, p, in)
		var invalid meli.PublicationInputError
		switch {
		case err == nil:
			writeJSON(w, 200, result)
		case errors.As(err, &invalid):
			writeError(w, 422, invalid.Error())
		case errors.Is(err, meli.ErrPublicationConflict):
			writeError(w, 409, "商品已变化，请重新打开")
		case errors.Is(err, meli.ErrStoreReadOnly), errors.Is(err, meli.ErrStorePublicationDisabled), errors.Is(err, meli.ErrStoreOperationsPaused), errors.Is(err, meli.ErrStoreNotFound), errors.Is(err, meli.ErrSiteNotAuthorized):
			writeError(w, 403, "请核对店铺授权、站点和刊登权限")
		default:
			writeError(w, 503, "尺码表操作未确认，请同步核实，勿重复上传")
		}
	}
}
