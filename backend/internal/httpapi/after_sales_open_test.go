package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestAfterSalesOpenHTTPDispatchCertainty(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{errors.Join(meli.ErrAfterSalesOpenNotDispatched, meli.ErrSiteNotAuthorized), http.StatusNotFound, "after_sales_open_not_dispatched"},
		{errors.Join(meli.ErrAfterSalesOpenNotDispatched, meli.ErrOrderBusy), http.StatusConflict, "after_sales_open_not_dispatched"},
		{errors.Join(meli.ErrAfterSalesOpenNotDispatched, meli.ErrStoreOperationsPaused), http.StatusConflict, "store_operations_paused"},
		{errors.Join(meli.ErrAfterSalesOpenNotDispatched, meli.ErrStoreMessagesPaused), http.StatusConflict, "store_messages_paused"},
		{errors.Join(meli.ErrAfterSalesOpenUnknown, meli.ErrAfterSalesOpenNotDispatched, meli.ErrStoreOperationsPaused), http.StatusServiceUnavailable, "after_sales_open_unknown"},
		{errors.Join(meli.ErrAfterSalesOpenUnknown, meli.ErrSiteNotAuthorized), http.StatusServiceUnavailable, "after_sales_open_unknown"},
		{errors.Join(meli.ErrAfterSalesOpenUnknown, meli.ListingPlatformError(http.StatusServiceUnavailable)), http.StatusServiceUnavailable, "after_sales_open_unknown"},
		{errors.New("unexpected failure"), http.StatusServiceUnavailable, "after_sales_open_unknown"},
	} {
		w := httptest.NewRecorder()
		writeAfterSalesOpenResult(w, meli.AfterSalesRefreshResult{}, tc.err)
		var envelope struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || envelope.Error != tc.code || w.Code != tc.status {
			t.Fatalf("certainty contract: status=%d body=%s", w.Code, w.Body.String())
		}
	}
}
