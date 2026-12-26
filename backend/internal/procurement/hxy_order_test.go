package procurement

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

const hxyEmpty = `{"result":"success","data":{"page":1,"pageSize":10,"total":"0","orderList":[]}}`

func hxyExample(t *testing.T) (hxyOrderScope, []hxyOrderPage) {
	t.Helper()
	s := hxyOrderScope{owner: "owner", store: "store", site: "MLB", logistic: "remote", seller: "seller", order: "0009007199254740993001", storeGeneration: "gen", account: "local-account", tenant: "tenant", customer: "9007199254740993001", externalAccount: "9007199254740993003", platformShop: "SHOP-TEST", authRevision: 1, credentialRevision: 2}
	plan, err := planHXYOrderReads(s)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("testdata/hxy_order_synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	var pages []hxyOrderPage
	for i, r := range plan {
		p := hxyOrderPage{r, 200, []byte(hxyEmpty)}
		if i == 2 {
			p.body = fixture
		}
		pages = append(pages, p)
	}
	return s, pages
}
func TestHXYOrderPlanAndProjection(t *testing.T) {
	s, pages := hxyExample(t)
	if hxyOrderReadMethod != "POST" || hxyOrderReadPath != "/customer/order/fetch/search_order_page" {
		t.Fatal("unexpected operation")
	}
	for i, tab := range strings.Fields("wait_submit part_submit wait_process has_process has_problem has_closed") {
		want := map[string]string{"tab": tab, "page": "1", "pageSize": "10", "platform": "mercadolibre", "isCb": "1", "platformOrderSn": s.order}
		if !reflect.DeepEqual(want, pages[i].request.payload()) {
			t.Fatal("request not exact")
		}
	}
	p, e := projectHXYOrder(s, s, hxyOrderReferences{"DOM-TEST", "BUY-TEST"}, pages)
	if e != nil || p != (hxyOrderProjection{"wait_process", "wait_process", "pending_processing", "no", "match", "not_reported", "not_provided"}) {
		t.Fatalf("%+v %v", p, e)
	}
	raw := string(pages[2].body)
	pages[2].body = []byte(strings.NewReplacer(`"stage": "wait_process"`, `"stage": "future_stage"`, `"isAlibbServiceOrder": 0`, `"isAlibbServiceOrder": null`, `"packages": null`, `"packages": [{"items":[{"purchaseOrderList":[{"purchasePlatform":"1688","purchaseOrderSn":"BUY-TEST"}]}]}]`).Replace(raw))
	p, e = projectHXYOrder(s, s, hxyOrderReferences{"UNKNOWN", "BUY-TEST"}, pages)
	if e != nil || p.stage != "unknown" || p.warehouseMeaning != "unknown" || p.alibbService != "unknown" || p.domesticTracking != "different" || p.purchase1688Reference != "match" || p.officialShipment != "not_provided" {
		t.Fatalf("%+v %v", p, e)
	}
	pages[2].body = []byte(strings.NewReplacer(`"trackingNo": "DOM-TEST"`, `"trackingNo": null`, `"purchaseOrderList": null`, `"purchaseOrderList": [{"purchasePlatform":"other","purchaseOrderSn":"BUY-TEST"}]`).Replace(raw))
	p, e = projectHXYOrder(s, s, hxyOrderReferences{}, pages)
	if e != nil || p.domesticTracking != "not_reported" || p.purchase1688Reference != "not_reported" || p.officialShipment != "not_provided" {
		t.Fatal("mixed unrelated identifiers")
	}
	pages[2].body = []byte(strings.Replace(raw, `{"trackingNo": "DOM-TEST"}`, `{"trackingNo":"A"},{"trackingNo":"B"}`, 1))
	p, e = projectHXYOrder(s, s, hxyOrderReferences{"A", ""}, pages)
	if e != nil || p.domesticTracking != "multiple" {
		t.Fatal("ambiguous references")
	}
}
func TestHXYOrderStageProjectionDoesNotEchoIDs(t *testing.T) {
	for _, c := range []struct{ name, input, want string }{
		{"known", `"wait_process"`, "wait_process"},
		{"undefined", "null", ""},
		{"future", `"future_stage"`, "unknown"},
		{"numericString", `"9007199254740993001"`, "unknown"},
		{"numeric", "9007199254740993001", "unknown"},
		{"tracking", `"DOM-TEST"`, "unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, pages := hxyExample(t)
			raw := string(pages[2].body)
			pages[2].body = []byte(strings.NewReplacer(`"stage": "wait_process"`, `"stage": `+c.input, `"processStatus": "wait_process"`, `"processStatus": `+c.input).Replace(raw))
			p, err := projectHXYOrder(s, s, hxyOrderReferences{}, pages)
			meaning := "unknown"
			if c.name == "known" {
				meaning = "pending_processing"
			}
			if err != nil || p.stage != c.want || p.process != c.want || p.warehouseMeaning != meaning {
				t.Fatal("status projection not restricted", err)
			}
		})
	}
}

func TestHXYOrderRejectsUntrustedResponse(t *testing.T) {
	cases := []struct{ name, from, to string }{
		{"order", "0009007199254740993001", "9007199254740993001"}, {"shop", "SHOP-TEST", "OTHER"}, {"customer", `"customerId": 9007199254740993001`, `"customerId": 9007199254740993002`},
		{"account", `"accountId": 9007199254740993003`, `"accountId": 9e18`}, {"CBT", `"isCb": 1`, `"isCb": false`}, {"site", `"BR"`, `"MX"`}, {"platform", "mercadolibre", "other"},
		{"wrong-tab", `"tab": "wait_process"`, `"tab": "has_process"`}, {"duplicate", `"site": "BR"`, `"site":"MX","s\u0069te":"BR"`}, {"case-fold", `"site": "BR"`, `"Site": "BR"`},
		{"bad-total", `"total": "1"`, `"total": "11"`}, {"wrong-page", `"page": 1`, `"page": 2`}, {"wrong-pagesize", `"pageSize": 10`, `"pageSize": 1`},
		{"bad-result", "success", "failed"}, {"shadow", `"result":`, `"orderList":[],"result":`}, {"malformed-list", `"purchaseOrderList": null`, `"purchaseOrderList": {}`},
		{"invalid-number", `"trackingNo": "DOM-TEST"`, `"trackingNo": 1.25`}, {"trailing", "}\n}", "}\n} {}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, p := hxyExample(t)
			raw := string(p[2].body)
			if !strings.Contains(raw, c.from) {
				t.Fatal("test fixture mismatch")
			}
			p[2].body = []byte(strings.Replace(raw, c.from, c.to, 1))
			if r, e := projectHXYOrder(s, s, hxyOrderReferences{}, p); e == nil || r != (hxyOrderProjection{}) {
				t.Fatal("unsafe partial result")
			}
		})
	}
}
func TestHXYOrderScopeCompletenessAndBudget(t *testing.T) {
	s, p := hxyExample(t)
	if r, e := projectHXYOrder(s, s, hxyOrderReferences{}, p[:5]); e == nil || r != (hxyOrderProjection{}) {
		t.Fatal("accepted partial tabs")
	}
	for _, setting := range []string{"owner", "store", "site", "logistic", "seller", "order", "account", "tenant", "customer", "externalAccount", "platformShop", "storeGeneration", "authRevision", "credentialRevision"} {
		t.Run(setting, func(t *testing.T) {
			changed := s
			switch setting {
			case "owner":
				changed.owner = "other"
			case "store":
				changed.store = "other"
			case "site":
				changed.site = "MLM"
			case "logistic":
				changed.logistic = "other"
			case "seller":
				changed.seller = "other"
			case "order":
				changed.order = "other"
			case "account":
				changed.account = "other"
			case "tenant":
				changed.tenant = "other"
			case "customer":
				changed.customer = "111"
			case "externalAccount":
				changed.externalAccount = "111"
			case "platformShop":
				changed.platformShop = "111"
			case "storeGeneration":
				changed.storeGeneration = "new"
			case "authRevision":
				changed.authRevision++
			case "credentialRevision":
				changed.credentialRevision++
			}
			if _, e := projectHXYOrder(s, changed, hxyOrderReferences{}, p); !errors.Is(e, ErrConflict) {
				t.Fatal("stale scope")
			}
		})
	}
	for _, c := range []string{"second-match", "wrong-request", "HTTP", "oversize", "nested", "many-values", "malformed"} {
		t.Run(c, func(t *testing.T) {
			s, p := hxyExample(t)
			switch c {
			case "second-match":
				p[3].body = []byte(strings.ReplaceAll(string(p[2].body), "wait_process", "has_process"))
			case "wrong-request":
				p[4].request = p[1].request
			case "HTTP":
				p[5].status = 302
			case "oversize":
				p[5].body = make([]byte, hxyPageLimit+1)
			case "nested":
				p[5].body = []byte(strings.Replace(hxyEmpty, `"success"`, fmt.Sprintf(`"success","x":%s0%s`, strings.Repeat("[", 22), strings.Repeat("]", 22)), 1))
			case "many-values":
				p[5].body = []byte(strings.Replace(hxyEmpty, `"success"`, `"success","x":[`+strings.Repeat("0,", 8200)+"0]", 1))
			case "malformed":
				p[5].body = []byte(`{}` + `{}`)
			}
			if r, e := projectHXYOrder(s, s, hxyOrderReferences{}, p); e == nil || r != (hxyOrderProjection{}) {
				t.Fatal("returned partial")
			}
		})
	}
	p[2].body = []byte(hxyEmpty)
	if _, e := projectHXYOrder(s, s, hxyOrderReferences{}, p); !errors.Is(e, ErrNotFound) {
		t.Fatal("no match")
	}
	s.credentialRevision = 0
	if _, e := planHXYOrderReads(s); e == nil {
		t.Fatal("missing revision")
	}
	if _, e := decodeHXYObject([]byte{0xff}); e == nil {
		t.Fatal("invalid utf8")
	}
	if got := hxyScalarID(json.Number("9007199254740993003")); got != "9007199254740993003" {
		t.Fatal("rounded identifier")
	}
}
