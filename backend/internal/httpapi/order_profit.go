package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func (a storeAPI) orderProfit(w http.ResponseWriter, r *http.Request, store, orderID string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "order_method_not_allowed"})
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("site") == "" || q.Get("logistic_type") == "" ||
		len(q["site"]) != 1 || len(q["logistic_type"]) != 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_scope_required"})
		return
	}
	scope := meli.OrderScope{Site: q.Get("site"), Logistic: q.Get("logistic_type")}
	var out meli.OrderProfit
	var err error
	if r.Method == http.MethodGet {
		out, err = a.service.GetOrderProfit(r.Context(), owner, store, scope, orderID)
	} else {
		var input struct {
			Revision       string `json:"revision"`
			NetUSD         string `json:"net_usd"`
			PackingCostCNY string `json:"packing_cost_cny"`
			ClearNet       bool   `json:"clear_net"`
			Confirmed      bool   `json:"confirmed"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF ||
			(input.NetUSD != "" && !input.Confirmed) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_profit_invalid"})
			return
		}
		out, err = a.service.SaveOrderProfit(r.Context(), owner, store, scope, orderID,
			input.Revision, input.NetUSD, input.PackingCostCNY, input.ClearNet, input.Confirmed)
	}
	switch {
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "store_operations_paused"})
	case errors.Is(err, meli.ErrStoreReadOnly):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "store_read_only"})
	case errors.Is(err, meli.ErrOrderProfitInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_profit_invalid"})
	case errors.Is(err, meli.ErrOrderProfitConflict), errors.Is(err, meli.ErrOrderAuthorizationChanged):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "order_profit_conflict"})
	case errors.Is(err, meli.ErrOrderNotFound), errors.Is(err, meli.ErrStoreNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "order_not_found"})
	case errors.Is(err, meli.ErrSiteNotAuthorized):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "order_site_not_authorized"})
	case err != nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "order_unavailable"})
	default:
		writeJSON(w, http.StatusOK, out)
	}
}
