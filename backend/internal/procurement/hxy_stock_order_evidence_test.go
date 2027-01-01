package procurement

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func hxyStockExample(t *testing.T) (hxyStockOrderScope, hxyStockOrderPage) {
	t.Helper()
	scope, _ := hxyExample(t)
	s := hxyStockOrderScope{scope, "WH-TEST", "STOCK-TEST", "DOM/TEST"}
	r, err := planHXYStockOrderRead(s)
	if err != nil {
		t.Fatal(err)
	}
	row := map[string]any{"customerId": scope.customer, "accountId": scope.externalAccount, "warehouseId": s.warehouse, "warehouseStockOrderId": s.stockOrder, "trackingNo": s.tracking, "status": "finish", "gmtSign": nil, "gmtInStorageEnd": nil, "gmtFinish": nil, "shippingFee": "12.25", "goodsList": []map[string]any{{"goodsSkuId": "SKU-TEST", "quantity": "12"}}}
	raw, err := json.Marshal(map[string]any{"result": "success", "data": map[string]any{"page": 1, "pageSize": 10, "total": 1, "orderList": []any{row}}})
	if err != nil {
		t.Fatal(err)
	}
	return s, hxyStockOrderPage{r, 200, raw}
}
func TestHXYStockOrderProjection(t *testing.T) {
	s, p := hxyStockExample(t)
	if hxyStockOrderReadPath != "/customer/warehouse_stock_order/fetch/search_list" {
		t.Fatal("wrong endpoint")
	}
	if !reflect.DeepEqual(p.request.payload(), map[string]any{"warehouseId": "WH-TEST", "warehouseStockOrderId": "STOCK-TEST", "trackingNo": "DOM/TEST", "page": 1, "pageSize": 10}) {
		t.Fatal("wrong payload")
	}
	for _, status := range []string{"draft", "wait_sign", "wait_check", "wait_qc", "wait_in_storage", "finish", "discard", "unknown-sensitive-value"} {
		t.Run(status, func(t *testing.T) {
			page := p
			page.body = []byte(strings.Replace(string(p.body), `"status":"finish"`, `"status":"`+status+`"`, 1))
			want := status
			if status == "unknown-sensitive-value" {
				want = "unknown"
			}
			got, err := projectHXYStockOrder(s, s, page)
			if err != nil || got != (hxyStockOrderProjection{want, "not_verified", "not_verified", "not_provided", "not_provided"}) {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
	// Non-null timestamps and logistics-like fields remain uninterpreted until a vendor contract is verified.
	p.body = []byte(strings.Replace(string(p.body), `"gmtSign":null`, `"gmtSign":"2026-12-28 13:12:14","tracking_url":"secret","gmtInStorageStart":123`, 1))
	got, err := projectHXYStockOrder(s, s, p)
	if err != nil || got.receiptTime != "not_verified" || got.storageTime != "not_verified" || got.officialShipment != "not_provided" {
		t.Fatalf("%+v %v", got, err)
	}
}
func TestHXYStockOrderRejectsUnboundOrIncomplete(t *testing.T) {
	s, p := hxyStockExample(t)
	for _, field := range []string{"customerId", "accountId", "warehouseId", "warehouseStockOrderId", "trackingNo"} {
		t.Run(field, func(t *testing.T) {
			obj, _ := decodeHXYObject(p.body)
			row := obj["data"].(map[string]any)["orderList"].([]any)[0].(map[string]any)
			row[field] = "OTHER"
			raw, _ := json.Marshal(obj)
			page := p
			page.body = raw
			if out, e := projectHXYStockOrder(s, s, page); !errors.Is(e, ErrConflict) || out != (hxyStockOrderProjection{}) {
				t.Fatalf("%+v %v", out, e)
			}
		})
	}
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"empty", `{"result":"success","data":{"page":1,"pageSize":10,"total":0,"orderList":[]}}`, errHXYStockOrderNotObserved},
		{"truncated", `{"result":"success","data":{"page":1,"pageSize":10,"total":2,"orderList":[]}}`, ErrInvalid},
		{"duplicate", `{"result":"success","data":{"page":1,"pageSize":10,"total":2,"orderList":[{},{}]}}`, ErrConflict},
		{"wrong-page", `{"result":"success","data":{"page":2,"pageSize":10,"total":0,"orderList":[]}}`, ErrInvalid},
		{"duplicate-key", `{"result":"success","result":"success","data":{}}`, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := p
			page.body = []byte(tc.body)
			if out, e := projectHXYStockOrder(s, s, page); !errors.Is(e, tc.want) || out != (hxyStockOrderProjection{}) {
				t.Fatalf("%+v %v", out, e)
			}
		})
	}
	now := s
	now.orderScope.authRevision++
	if out, e := projectHXYStockOrder(s, now, p); !errors.Is(e, ErrConflict) || out != (hxyStockOrderProjection{}) {
		t.Fatalf("%+v %v", out, e)
	}
	now = s
	now.warehouse = ""
	if _, e := planHXYStockOrderRead(now); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	page := p
	page.status = 503
	if _, e := projectHXYStockOrder(s, s, page); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
}
