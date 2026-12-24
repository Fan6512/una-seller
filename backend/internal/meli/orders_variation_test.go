package meli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestOrderDetailRetainsOfficialVariationAttributes(t *testing.T) {
	const base = `{"id":101,"site_id":"MLB","seller":{"id":456},"status":"paid","currency_id":"USD","total_amount":20,"date_created":"2026-11-19T12:00:00Z","last_updated":"2026-11-19T12:01:00Z","order_items":[{"element_id":1,"item":{"id":"MLB1","title":"Product","variation_id":1234,"variation_attributes":ATTR},"quantity":2,"unit_price":10,"currency_id":"USD"}]}`
	for _, tc := range []struct {
		attributes string
		count      int
		known      bool
	}{
		{`[{"name":"Color","value_name":"Red"},{"name":"Size","value_name":"M"}]`, 2, true},
		{`[{"name":"Color","value_name":"Red"},{"name":"Incomplete","value_name":null}]`, 0, false},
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

// Exercise the same production expression used by refresh and sync writes.
func TestOrderVariationSnapshotPreservesExactLineEvidencePostgres(t *testing.T) {
	_, db, _, _ := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const stored = `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"Previous","variation_attributes":[{"name":"Color","value_name":"Red"}],"image_url":"https://example.invalid/image.jpg"}]`
	// A partial descriptor must not overwrite previously confirmed evidence.
	invalid, err := parseOrderDetail([]byte(`{"id":101,"site_id":"MLB","seller":{"id":456},"status":"paid","currency_id":"USD","total_amount":20,"date_created":"2026-11-19T12:00:00Z","last_updated":"2026-11-19T12:01:00Z","order_items":[{"element_id":1,"item":{"id":"MLB1","title":"New","variation_id":2,"variation_attributes":[{"name":"Color","value_name":"Blue"},{"name":"Size","value_name":null}]},"quantity":2,"unit_price":10,"currency_id":"USD"}]}`), "101", "456", "MLB")
	if err != nil {
		t.Fatal(err)
	}
	mixed, err := json.Marshal(invalid.Items)
	if err != nil {
		t.Fatal(err)
	}
	const conflicted = `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"Previous","variation_attributes_conflict":true}]`
	for _, tc := range []struct {
		name, incoming, previous string
		contains                 string
		absent                   bool
	}{
		{"same", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New"}]`, stored, "Red", false},
		{"mixedInvalidPreserves", string(mixed), stored, "Red", false},
		{"mixedInvalidNoHistory", string(mixed), "[]", "", true},
		{"differentVariation", `[{"element_id":"1","item_id":"MLB1","variation_id":"3","title":"New"}]`, stored, "", true},
		{"differentItem", `[{"element_id":"1","item_id":"MLB2","variation_id":"2","title":"New"}]`, stored, "", true},
		{"noElement", `[{"item_id":"MLB1","variation_id":"2","title":"New"}]`, stored, "", true},
		{"explicitEmpty", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New","variation_attributes":[]}]`, stored, `"variation_attributes": []`, false},
		{"newValue", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New","variation_attributes":[{"name":"Color","value_name":"Blue"}]}]`, stored, "Blue", false},
		{"incomingConflict", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New","variation_attributes_conflict":true}]`, stored, "", true},
		{"missingAfterConflict", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New"}]`, conflicted, "", true},
		{"newEvidenceAfterConflict", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New","variation_attributes":[{"name":"Color","value_name":"Blue"}]}]`, conflicted, "Blue", false},
		{"ambiguous", `[{"element_id":"1","item_id":"MLB1","variation_id":"2","title":"New"}]`, `[{"element_id":"1","item_id":"MLB1","variation_id":"2","variation_attributes":[{"name":"Color","value_name":"Red"}]},{"element_id":"1","item_id":"MLB1","variation_id":"2"}]`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw string
			if err := db.QueryRow(ctx, "SELECT ("+orderItemsWithSavedImages("$1::jsonb", "$2::jsonb")+")::text", tc.incoming, tc.previous).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(raw, `"title": "New"`) || strings.Contains(raw, "Previous") {
				t.Fatalf("replaced original title: %s", raw)
			}
			if tc.absent && strings.Contains(raw, `"variation_attributes":`) {
				t.Fatalf("restored unmatched evidence: %s", raw)
			}
			if !tc.absent && !strings.Contains(raw, tc.contains) {
				t.Fatalf("missing expected evidence: %s", raw)
			}
			expectConflict := tc.name == "incomingConflict" || tc.name == "missingAfterConflict" || tc.name == "ambiguous"
			if strings.Contains(raw, `"variation_attributes_conflict": true`) != expectConflict {
				t.Fatalf("incorrect conflict persistence: %s", raw)
			}
			if tc.name != "same" && tc.name != "mixedInvalidPreserves" && strings.Contains(raw, "Red") {
				t.Fatalf("restored stale value: %s", raw)
			}
		})
	}
}

func TestDuplicateOrderElementVariationEvidenceDoesNotBlockCommercialDedup(t *testing.T) {
	const prefix = `{"id":101,"site_id":"MLB","seller":{"id":456},"status":"paid","currency_id":"USD","total_amount":20,"date_created":"2026-11-19T12:00:00Z","last_updated":"2026-11-19T12:01:00Z","order_items":[`
	row := func(attrs, price string) string {
		return `{"element_id":1,"item":{"id":"MLB1","title":"Product","variation_id":1234` + attrs + `},"quantity":2,"unit_price":` + price + `,"currency_id":"USD"}`
	}
	const red = `,"variation_attributes":[{"name":"Color","value_name":"Red"}]`
	const blue = `,"variation_attributes":[{"name":"Color","value_name":"Blue"}]`
	const empty = `,"variation_attributes":[]`
	const redM = `,"variation_attributes":[{"name":"Color","value_name":"Red"},{"name":"Size","value_name":"M"}]`
	const mRed = `,"variation_attributes":[{"name":"Size","value_name":"M"},{"name":"Color","value_name":"Red"}]`
	for _, tc := range []struct {
		name     string
		attrs    []string
		conflict bool
		count    int
	}{
		{"missingFirst", []string{"", red}, false, 1},
		{"missingLast", []string{red, ""}, false, 1},
		{"same", []string{red, red}, false, 1},
		{"trimSpace", []string{red, `,"variation_attributes":[{"name":" Color ","value_name":" Red "}]`}, false, 1},
		{"emptySame", []string{empty, empty}, false, 0},
		{"orderIndependent", []string{redM, mRed}, false, 2},
		{"different", []string{red, blue}, true, 0},
		{"emptyConflict", []string{empty, red}, true, 0},
		{"conflictStays", []string{red, blue, red}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []string{}
			for _, attrs := range tc.attrs {
				rows = append(rows, row(attrs, "10"))
			}
			order, err := parseOrderDetail([]byte(prefix+strings.Join(rows, ",")+"]}"), "101", "456", "MLB")
			if err != nil || len(order.Items) != 1 || orderSalesAmountUSD(order.Items) != "20.00" {
				t.Fatalf("commercial line not deduplicated: %+v %v", order, err)
			}
			line := order.Items[0]
			if line.VariationAttributesConflict != tc.conflict {
				t.Fatalf("variation conflict: %+v", line)
			}
			if tc.conflict {
				if line.VariationAttributes != nil {
					t.Fatalf("conflict emitted specification: %+v", line)
				}
				raw, _ := json.Marshal(line)
				if !strings.Contains(string(raw), `"variation_attributes_conflict":true`) {
					t.Fatalf("conflict lost at persistence boundary: %s", raw)
				}
			} else if line.VariationAttributes == nil || len(*line.VariationAttributes) != tc.count {
				t.Fatalf("missing confirmed attributes: %+v", line)
			}
		})
	}
	if _, err := parseOrderDetail([]byte(prefix+row(red, "10")+","+row(red, "11")+"]}"), "101", "456", "MLB"); err == nil {
		t.Fatal("contradictory commercial amount accepted")
	}
}
