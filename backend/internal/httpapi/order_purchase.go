package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

// orderPurchase stores manually verified sourcing and purchase information.
// It neither accesses 1688 nor submits a shipment to Mercado Libre.
func (a storeAPI) orderPurchase(w http.ResponseWriter, r *http.Request, store, orderID string) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "order_method_not_allowed"})
		return
	}
	q := r.URL.Query()
	if q.Get("site") == "" || q.Get("logistic_type") == "" ||
		len(q["site"]) != 1 || len(q["logistic_type"]) != 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_scope_required"})
		return
	}
	scope := meli.OrderScope{Site: q.Get("site"), Logistic: q.Get("logistic_type")}
	if q.Has("evidence") {
		kind := q.Get("evidence")
		buyer := kind == "buyer" && a.service.BuyerReadEnabled()
		hxy := kind == "hxy" && a.service.HXYEnabled()
		if len(q["revision"]) != 1 || q.Get("revision") == "" || len(q["evidence"]) != 1 || r.Method != http.MethodGet || (!buyer && !hxy) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_purchase_invalid"})
			return
		}
		var result any
		var err error
		if buyer {
			result, err = a.service.ReadBuyerOrder(r.Context(), owner, store, scope, orderID, q.Get("revision"))
		} else {
			result, err = a.service.ReadHXY(r.Context(), owner, store, scope, orderID, q.Get("revision"))
		}
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "order_unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, result)
		return
	}
	var record *meli.OrderPurchase
	var notes *meli.ManualSourcing
	var err error
	if r.Method == http.MethodGet {
		notes = new(meli.ManualSourcing)
		record, err = a.service.GetOrderPurchaseDetails(r.Context(), owner, store, scope, orderID, notes)
	} else {
		var request struct {
			Sourcing               *meli.ManualSourcing `json:"sourcing"`
			PurchaseOrderID        string               `json:"purchase_order_id"`
			CostCNY                string               `json:"cost_cny"`
			WarehouseAddress       string               `json:"warehouse_address"`
			PurchaseTrackingNumber string               `json:"purchase_tracking_number"`
			UpdatedAt              *time.Time           `json:"updated_at"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF ||
			(request.Sourcing == nil && request.PurchaseOrderID == "" && (request.PurchaseTrackingNumber == "" || request.CostCNY == "")) || strings.TrimSpace(request.PurchaseOrderID) != request.PurchaseOrderID {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_purchase_invalid"})
			return
		}
		notes = request.Sourcing
		record, err = a.service.SaveManualProcurement(r.Context(), owner, store, scope, orderID,
			request.PurchaseOrderID, request.CostCNY, request.WarehouseAddress,
			request.PurchaseTrackingNumber, request.UpdatedAt, notes)
	}
	switch {
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "store_operations_paused"})
	case errors.Is(err, meli.ErrStoreReadOnly):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "store_read_only"})
	case errors.Is(err, meli.ErrOrderPurchaseConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "order_purchase_conflict"})
	case errors.Is(err, meli.ErrTrackingUnavailable):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "tracking_purchase_unavailable"})
	case errors.Is(err, meli.ErrOrderPurchaseInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "order_purchase_invalid"})
	case errors.Is(err, meli.ErrStoreNotFound), errors.Is(err, meli.ErrOrderNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "order_not_found"})
	case errors.Is(err, meli.ErrSiteNotAuthorized):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "order_site_not_authorized"})
	case err != nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "order_unavailable"})
	default:
		if r.Method == http.MethodGet {
			addresses, listErr := a.service.ListPurchaseWarehouses(r.Context(), owner, store, scope)
			if listErr != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "order_unavailable"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"purchase": record, "sourcing": notes, "hxy_enabled": a.service.HXYEnabled() && scope.Site == "MLB" && scope.Logistic == "remote", "buyer_read_enabled": a.service.BuyerReadEnabled(), "warehouse_addresses": addresses, "tracking_purchase_enabled": a.service.TrackingPurchaseEnabled(r.Context(), owner, store, scope, orderID)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"purchase": record, "sourcing": notes, "order_id": orderID})
	}
}
