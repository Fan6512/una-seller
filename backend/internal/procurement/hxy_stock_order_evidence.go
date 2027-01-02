package procurement

import (
	"encoding/json"
	"errors"
)

// The vendor's stock-order list is not the sales-order parcel tracking API.
// This scope must already be independently bound by an authenticated caller;
// neither tracking number equality nor response data establishes that binding.
// It deliberately carries the same authority/revision fences as the order pilot.
type hxyStockOrderScope struct {
	orderScope                      hxyOrderScope
	warehouse, stockOrder, tracking string
}

const hxyStockOrderReadPath = "/customer/warehouse_stock_order/fetch/search_list"

var errHXYStockOrderNotObserved = errors.New("HXY stock order not observed in this read")

func (s hxyStockOrderScope) valid() bool {
	return s.orderScope.valid() && hxyIdentifier.MatchString(s.warehouse) && hxyIdentifier.MatchString(s.stockOrder) && hxyDomesticTracking.MatchString(s.tracking)
}

type hxyStockOrderRequest struct{ scope hxyStockOrderScope }

func planHXYStockOrderRead(s hxyStockOrderScope) (hxyStockOrderRequest, error) {
	if !s.valid() {
		return hxyStockOrderRequest{}, ErrInvalid
	}
	return hxyStockOrderRequest{s}, nil
}

func (r hxyStockOrderRequest) payload() map[string]any {
	return map[string]any{"warehouseId": r.scope.warehouse, "warehouseStockOrderId": r.scope.stockOrder, "trackingNo": r.scope.tracking, "page": 1, "pageSize": 10}
}

type hxyStockOrderPage struct {
	request hxyStockOrderRequest
	status  int
	body    []byte
}

// Only fixed status observations leave the parser. Warehouse processing status
// is distinct from proven parcel receipt or warehouse inventory availability.
// Archived gmt* receipt/in-storage timestamp fields have null-only schema types;
// even a non-null response cannot be interpreted without a verified contract.
type hxyStockOrderProjection struct {
	stockOrderStatus, receiptTime, storageTime, internationalHandoff, officialShipment string
}

func projectHXYStockOrder(start, current hxyStockOrderScope, page hxyStockOrderPage) (hxyStockOrderProjection, error) {
	var zero hxyStockOrderProjection
	req, err := planHXYStockOrderRead(start)
	if err != nil || page.request != req || page.status != 200 {
		return zero, ErrInvalid
	}
	if start != current {
		return zero, ErrConflict
	}
	envelope, err := decodeHXYObject(page.body)
	if err != nil {
		return zero, err
	}
	data, ok := envelope["data"].(map[string]any)
	_, shadow := envelope["orderList"]
	if !ok || shadow || envelope["result"] != "success" || data["page"] != json.Number("1") || data["pageSize"] != json.Number("10") {
		return zero, ErrInvalid
	}
	rows, ok := data["orderList"].([]any)
	if !ok {
		return zero, ErrInvalid
	}
	if len(rows) > 1 {
		return zero, ErrConflict
	}
	if len(rows) == 0 {
		if data["total"] != json.Number("0") {
			return zero, ErrInvalid
		}
		return zero, errHXYStockOrderNotObserved
	}
	if data["total"] != json.Number("1") {
		return zero, ErrInvalid
	}
	row, ok := rows[0].(map[string]any)
	if !ok {
		return zero, ErrInvalid
	}
	// Stock-order export types these IDs as strings. Do not coerce other types.
	if row["customerId"] != start.orderScope.customer || row["accountId"] != start.orderScope.externalAccount ||
		row["warehouseId"] != start.warehouse || row["warehouseStockOrderId"] != start.stockOrder || row["trackingNo"] != start.tracking {
		return zero, ErrConflict
	}
	out := hxyStockOrderProjection{stockOrderStatus: "unknown", receiptTime: "not_verified", storageTime: "not_verified", internationalHandoff: "not_provided", officialShipment: "not_provided"}
	switch row["status"] {
	case "draft", "wait_sign", "wait_check", "wait_qc", "wait_in_storage", "finish", "discard":
		out.stockOrderStatus = row["status"].(string)
	}
	return out, nil
}
