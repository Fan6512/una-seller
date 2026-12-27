package procurement

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
)

// An in-memory input from a future authenticated caller, NOT an authorization
// mechanism. Never construct this scope from request parameters or HXY rows.
type hxyOrderScope struct {
	owner, store, site, logistic, seller, order                               string
	storeGeneration, account, tenant, customer, externalAccount, platformShop string
	authRevision, credentialRevision                                          int64
}

var hxyIdentifier = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
var hxyDigits = regexp.MustCompile("^[0-9]+$")
var hxyOrderNumber = regexp.MustCompile("^[0-9]{1,30}$")

// Match Core's manual purchase tracking contract without importing the meli package.
// Vendor references outside this format are not comparable in this pilot.
var hxyDomesticTracking = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_/-]{2,79}$")

// Six non-atomic tabs may all miss an order in transit between tabs. This is
// neither authoritative absence nor an instruction to remove existing evidence.
var errHXYOrderNotObserved = errors.New("HXY order not observed in this read")

func (s hxyOrderScope) valid() bool {
	// Only the MLB/Remote <-> BR lane has evidence in the archived order pilot.
	if s.site != "MLB" || s.logistic != "remote" || !hxyOrderNumber.MatchString(s.order) || s.authRevision < 1 || s.credentialRevision < 1 {
		return false
	}
	for _, id := range []string{s.owner, s.store, s.seller, s.storeGeneration, s.account, s.tenant} {
		if !validID(id) {
			return false
		}
	}
	for _, id := range []string{s.customer, s.externalAccount, s.platformShop} {
		if !hxyIdentifier.MatchString(id) {
			return false
		}
	}
	return true
}

const hxyOrderReadMethod = "POST" // read-only semantics; not in the D1 stock budget
const hxyOrderReadPath = "/customer/order/fetch/search_order_page"
const hxyPageLimit = 128 << 10

type hxyOrderRequest struct {
	scope hxyOrderScope
	tab   string
}

func planHXYOrderReads(s hxyOrderScope) ([]hxyOrderRequest, error) {
	if !s.valid() {
		return nil, ErrInvalid
	}
	var plan []hxyOrderRequest
	for _, tab := range [...]string{"wait_submit", "part_submit", "wait_process", "has_process", "has_problem", "has_closed"} {
		plan = append(plan, hxyOrderRequest{s, tab})
	}
	return plan, nil
}
func (r hxyOrderRequest) payload() map[string]string {
	return map[string]string{"platform": "mercadolibre", "isCb": "1", "platformOrderSn": r.scope.order, "tab": r.tab, "page": "1", "pageSize": "10"}
}

type hxyOrderPage struct {
	request hxyOrderRequest
	status  int
	body    []byte
}
type hxyOrderReferences struct{ domestic, purchase1688 string }

// Only provenance/consistency leaves the parser. No amounts, tracking numbers,
// buyer identifiers, URLs or raw response payloads enter the projection.
type hxyOrderProjection struct {
	stage, process, warehouseMeaning, alibbService            string
	domesticTracking, purchase1688Reference, officialShipment string
}

func (refs hxyOrderReferences) valid() bool {
	return (refs.domestic == "" || hxyDomesticTracking.MatchString(refs.domestic)) &&
		(refs.purchase1688 == "" || hxyIdentifier.MatchString(refs.purchase1688))
}

type hxyOrderAccumulator struct {
	// The bound round also requires independent vendor shop ID on every row.
	shop  string
	seen  bool
	found hxyOrderProjection
}

func (a *hxyOrderAccumulator) projection() (hxyOrderProjection, error) {
	if !a.seen {
		return hxyOrderProjection{}, errHXYOrderNotObserved
	}
	return a.found, nil
}

// Both snapshots must come from the verified binding. A real caller would also
// have to revalidate before each dispatch and at publication (see gate doc).
func projectHXYOrder(start, current hxyOrderScope, refs hxyOrderReferences, pages []hxyOrderPage) (hxyOrderProjection, error) {
	var zero hxyOrderProjection
	plan, err := planHXYOrderReads(start)
	if err != nil || len(pages) != len(plan) {
		return zero, ErrInvalid
	}
	if start != current {
		return zero, ErrConflict
	}
	if !refs.valid() {
		return zero, ErrInvalid
	}
	var a hxyOrderAccumulator
	for i, p := range pages {
		if err = a.add(plan[i], refs, p); err != nil {
			return zero, err
		}
	}
	return a.projection()
}

func (a *hxyOrderAccumulator) add(expected hxyOrderRequest, refs hxyOrderReferences, p hxyOrderPage) error {
	start := expected.scope

	if p.request != expected || p.status != 200 || len(p.body) > hxyPageLimit {
		return ErrInvalid
	}
	envelope, err := decodeHXYObject(p.body)
	if err != nil {
		return err
	}
	data, ok := envelope["data"].(map[string]any)
	_, shadow := envelope["orderList"]
	if !ok || envelope["result"] != "success" || shadow || data["page"] != json.Number("1") || data["pageSize"] != json.Number("10") {
		return ErrInvalid
	}
	rows, ok := data["orderList"].([]any)
	if !ok || len(rows) > 10 || hxyScalarID(data["total"]) != strconv.Itoa(len(rows)) {
		return ErrInvalid
	}
	for _, x := range rows {
		row, ok := x.(map[string]any)
		if !ok {
			return ErrInvalid
		}
		if a.seen || (a.shop != "" && hxyScalarID(row["shopId"]) != a.shop) || hxyScalarID(row["platformOrderSn"]) != start.order || hxyScalarID(row["platformShopId"]) != start.platformShop ||
			hxyScalarID(row["customerId"]) != start.customer || hxyScalarID(row["accountId"]) != start.externalAccount ||
			row["site"] != "BR" || row["platform"] != "mercadolibre" || hxyScalarID(row["isCb"]) != "1" || row["tab"] != p.request.tab {
			return ErrConflict
		}
		a.found, err = hxyRowProjection(row, refs, p.request.tab)
		if err != nil {
			return err
		}
		a.seen = true
	}
	return nil
}

func hxyScalarID(v any) string {
	return hxyScalar(v, hxyIdentifier)
}

func hxyScalar(v any, pattern *regexp.Regexp) string {
	switch x := v.(type) {
	case string:
		if pattern.MatchString(x) {
			return x
		}
	case json.Number:
		if len(x) <= 128 && hxyDigits.MatchString(string(x)) && pattern.MatchString(string(x)) {
			return string(x)
		}
	}
	return ""
}

// Only an evidenced stage/process enum may leave the parser. A status field
// can carry arbitrary vendor data (including IDs). Never echo an unknown value.
func hxyWarehouseCode(v any) string {
	if v == "wait_process" {
		return "wait_process"
	}
	return "unknown"
}

func hxyRowProjection(row map[string]any, refs hxyOrderReferences, tab string) (hxyOrderProjection, error) {
	out := hxyOrderProjection{warehouseMeaning: "unknown", alibbService: "unknown", officialShipment: "not_provided"}
	out.stage = hxyWarehouseCode(row["stage"])
	out.process = hxyWarehouseCode(row["processStatus"])
	if tab == "wait_process" && out.stage == tab && out.process == tab {
		out.warehouseMeaning = "pending_processing"
	}
	if flag := row["isAlibbServiceOrder"]; flag != nil {
		switch hxyScalarID(flag) {
		case "0":
			out.alibbService = "no"
		case "1":
			out.alibbService = "yes"
		default:
			// A new vendor enum needs explicit evidence before accepting this row.
			return hxyOrderProjection{}, ErrInvalid
		}
	}
	domestic, purchases := map[string]bool{}, map[string]bool{}
	record := func(v any, dest map[string]bool, pattern *regexp.Regexp) error {
		if v == nil || v == "" {
			return nil
		}
		id := hxyScalar(v, pattern)
		if id == "" {
			return ErrInvalid
		}
		dest[id] = true
		return nil
	}
	scanItem := func(item map[string]any) error {
		if err := eachHXYRow(item["headPackages"], func(p map[string]any) error { return record(p["trackingNo"], domestic, hxyDomesticTracking) }); err != nil {
			return err
		}
		return eachHXYRow(item["purchaseOrderList"], func(p map[string]any) error {
			if p["purchasePlatform"] == "1688" {
				return record(p["purchaseOrderSn"], purchases, hxyIdentifier)
			}
			return nil
		})
	}
	if err := eachHXYRow(row["items"], scanItem); err != nil {
		return hxyOrderProjection{}, err
	}
	if err := eachHXYRow(row["packages"], func(p map[string]any) error {
		return eachHXYRow(p["items"], scanItem)
	}); err != nil {
		return hxyOrderProjection{}, err
	}
	out.domesticTracking = hxyCompareReference(domestic, refs.domestic)
	out.purchase1688Reference = hxyCompareReference(purchases, refs.purchase1688)
	return out, nil
}

func eachHXYRow(v any, visit func(map[string]any) error) error {
	if v == nil {
		return nil
	}
	rows, ok := v.([]any)
	if !ok {
		return ErrInvalid
	}
	for _, x := range rows {
		r, ok := x.(map[string]any)
		if !ok {
			return ErrInvalid
		}
		if err := visit(r); err != nil {
			return err
		}
	}
	return nil
}
func hxyCompareReference(values map[string]bool, expected string) string {
	switch {
	case len(values) == 0:
		return "not_reported"
	case len(values) > 1:
		return "multiple"
	case expected == "":
		return "reported"
	case values[expected]:
		return "match"
	default:
		return "different"
	}
}
