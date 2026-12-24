package meli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOrderDetailRetainsOfficialVariationAttributes(t *testing.T) {
	const base = `{"id":101,"site_id":"MLB","seller":{"id":456},"status":"paid","currency_id":"USD","total_amount":20,"date_created":"2026-11-19T12:00:00Z","last_updated":"2026-11-19T12:01:00Z","order_items":[{"element_id":1,"item":{"id":"MLB1","title":"Product","variation_id":1234,"variation_attributes":ATTR},"quantity":2,"unit_price":10,"currency_id":"USD"}]}`
	for _, tc := range []struct {
		attributes string
		count      int
		known      bool
	}{
		{`[{"name":"Color","value_name":"Red"},{"name":"Size","value_name":"M"},{"name":"Incomplete","value_name":null}]`, 2, true},
		{`null`, 0, false}, {`[]`, 0, true}, {`{"unexpected":42}`, 0, false}, {`[{"name":"Missing","value_name":123}]`, 0, false},
	} {
		record, err := parseOrderDetail([]byte(strings.Replace(base, "ATTR", tc.attributes, 1)), "101", "456", "MLB")
		if err != nil {
			t.Fatal(err)
		}
		line := record.Items[0]
		if line.Title != "Product" || line.VariationID != "1234" || (line.VariationAttributes != nil) != tc.known {
			t.Fatalf("invalid projection: %+v", line)
		}
		if tc.known && len(*line.VariationAttributes) != tc.count {
			t.Fatalf("invalid count: %+v", line)
		}
		raw, err := json.Marshal(line)
		if err != nil {
			t.Fatal(err)
		}
		if tc.count == 2 && (!strings.Contains(string(raw), `"value_name":"Red"`) || !strings.Contains(string(raw), `"value_name":"M"`)) {
			t.Fatalf("missing official evidence: %s", raw)
		}
		if !tc.known && strings.Contains(string(raw), "variation_attributes") {
			t.Fatalf("unverified specification projected: %s", raw)
		}
		if tc.known && tc.count == 0 && !strings.Contains(string(raw), `"variation_attributes":[]`) {
			t.Fatalf("empty authoritative evidence lost: %s", raw)
		}
	}
}
