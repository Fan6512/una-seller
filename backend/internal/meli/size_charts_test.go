package meli

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSizeChartNameAndDerivedSize(t *testing.T) {
	c := ChartCatalog{Headers: []chartAttr{{"BRAND", []chartValue{{Name: "Test"}}}, {"GENDER", []chartValue{{ID: "3"}}}}, Fields: []chartField{{ID: "SIZE", Type: "string", Tags: []string{"required"}}, {ID: "LOCAL", Type: "string", Tags: []string{"main_attribute_candidate"}}}}
	d := ChartDraft{Name: "Tabela 42", Main: "LOCAL", Measure: "BODY_MEASURE", Rows: []map[string]string{{"LOCAL": "42"}}}
	body, err := c.payload(d, []string{"MLB"})
	if err != nil || chartCell(body["rows"].([]chartRow)[0].Attributes, "SIZE").Name != "42" {
		t.Fatalf("derived size: %v", err)
	}
	for _, d.Name = range []string{"A-B", "A(B)", "A_1"} {
		if _, err := c.payload(d, []string{"MLB"}); err == nil {
			t.Fatal(d.Name)
		}
	}
}

func TestSizeCharts(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	var p collections.OwnProduct
	var seller string
	if err := db.QueryRow(ctx, "UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '2 hours' WHERE id=$1 RETURNING seller_id", store).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title) VALUES($1,'mercadolibre','MLB','https://example.invalid','test','Pants') RETURNING id::text,revision`, owner).Scan(&p.ID, &p.Revision); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, "DELETE FROM app.own_products WHERE id=$1", p.ID)
	var creates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "" {
			t.Error("missing auth")
		}
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/categories/CBT123":
			fmt.Fprint(w, `{"id":"CBT123","settings":{"catalog_domain":"CBT-PANTS","max_title_length":60,"max_description_length":50000}}`)
		case "/catalog/charts/CBT/configurations/active_domains":
			fmt.Fprint(w, `{"domains":[{"domain_id":"CBT-PANTS"}]}`)
		case "/domains/CBT-PANTS/technical_specs":
			if r.Method == "GET" {
				fmt.Fprint(w, `{"input":{"groups":[{"components":[{"attributes":[{"id":"GENDER","tags":["grid_template_required"],"values":[{"id":"3","name":"Woman"}]}]}]}]}}`)
				return
			}
			if r.URL.Query().Get("section") != "grids" || !strings.Contains(string(b), "GENDER") {
				t.Error("missing filters")
			}
			fmt.Fprint(w, `{"input":{"groups":[{"components":[{"component":"GRID","ui_config":{"max_allowed":5},"components":[{"attributes":[{"id":"SIZE","value_type":"string","tags":["main_attribute_candidate"]},{"id":"WAIST","value_type":"number_unit","default_unit_id":"cm","tags":["required","BODY_MEASURE"]},{"id":"FIT","value_type":"list","tags":["required"],"values":[{"id":"67","name":"M"}]}]}]}]}]}}`)
		case "/catalog/charts/search":
			if !strings.Contains(string(b), `"seller_id":`+seller) || !strings.Contains(string(b), `"domain_id":"PANTS"`) {
				t.Error("invalid search")
			}
			fmt.Fprintf(w, `{"paging":{"total":2},"charts":[{"id":"67","main_attribute_id":"SIZE","site_id":"CBT","domain_id":"PANTS","seller_id":%s,"type":"SPECIFIC","attributes":[{"id":"GENDER","values":[{"id":"3","name":"Woman"}]}],"names":{"CBT":"Pants"},"rows":[{"id":"67:1","sites":["CBT","MLB"],"attributes":[{"id":"SIZE","values":[{"name":"M"}]}]},{"id":"67:2","sites":["MLB"],"attributes":[{"id":"SIZE","values":[{"name":"L"}]}]}]},{"id":"99","site_id":"CBT","domain_id":"PANTS","seller_id":999,"type":"SPECIFIC","attributes":[{"id":"GENDER","values":[{"id":"3"}]}]}]}`, seller)
		case "/catalog/charts":
			creates.Add(1)
			for _, status := range []int{401, 403, 429} {
				if strings.Contains(string(b), fmt.Sprintf("Refused %d", status)) {
					w.WriteHeader(status)
					return
				}
			}
			if strings.Contains(string(b), "Unknown") {
				w.WriteHeader(503)
				return
			}
			for _, want := range []string{`"MLB":"New"`, `"CBT":"New"`, `"name":"48 cm"`, `"struct":{"number":48,"unit":"cm"}`, `"id":"67","name":"M"`, `"id":"BRAND"`} {
				if !strings.Contains(string(b), want) {
					t.Errorf("missing %s: %s", want, b)
				}
			}
			if strings.Contains(string(b), "67:1") {
				t.Error("copied remote row ID")
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":"123"}`)
		case "/categories/CBT123/attributes":
			fmt.Fprint(w, `[{"id":"SIZE_GRID_ID","tags":{"size_grid_required":true}},{"id":"SIZE","hierarchy":"CHILD_PK"},{"id":"BRAND","value_type":"string"},{"id":"ITEM_CONDITION","value_type":"list","values":[{"id":"2230284","name":"New"}]},{"id":"GENDER","value_type":"list","values":[{"id":"3","name":"Woman"}]}]`)
		case "/categories/CBT123/technical_specs/input":
			fmt.Fprint(w, `{"groups":[{"components":[{"component":"SIZE_GRID","attributes":[{"id":"SIZE","tags":["variation_attribute"]}]}]}]}`)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer server.Close()
	s.client, s.apiURL = server.Client(), server.URL
	q, net := 3, "20"
	p.ListingFields = collections.ListingFields{CategoryID: "CBT123", SellerSKU: "SKU", AvailableQuantity: &q, TargetNetProceedsUSD: &net, Titles: collections.LocalizedTitles{English: "Pants"}, Descriptions: &collections.LocalizedDescriptions{English: "Pants."}, CategoryAttributes: &[]collections.ListingCategoryAttribute{
		{CategoryID: "CBT123", ID: "GENDER", ValueID: "3", Value: "Woman"}, {CategoryID: "CBT123", ID: "BRAND", Value: "Example"}, {CategoryID: "CBT123", ID: "ITEM_CONDITION", ValueID: "2230284", Value: "New"}}}
	in := ChartRequest{Revision: p.Revision, Store: store, Sites: []string{"MLB"}}
	c, e := s.ProductCharts(ctx, owner, p, in)
	if e != nil || len(c.Charts) != 1 || len(c.Fields) != 3 || creates.Load() != 0 {
		t.Fatalf("sync %+v %v", c, e)
	}
	sel := ChartSelection{ID: "67", Rows: map[string]string{"single": "67:1"}}
	if _, e = c.bind(p.ListingFields, "MLM", sel); e == nil {
		t.Fatal("wrong site")
	}
	if _, e = c.bind(p.ListingFields, "MLB", ChartSelection{ID: "67"}); e == nil {
		t.Fatal("guessed row")
	}
	auth, e := s.RequireStoreConnection(ctx, owner, store)
	if e != nil {
		t.Fatal(e)
	}
	prepared, e := s.prepareProductPublication(withStoreActionScope(ctx, owner, store, storePublish, false), auth, p.ListingFields, PublicationConfirmation{Chart: &sel, TitleMode: publication.PlatformAuto, Site: "MLB"}, publicationApproval{listingType: "gold_pro", pictures: publicationPictures{"single": {"picture"}}})
	if e != nil || !strings.Contains(string(prepared.Body), `"value_id":"67:1"`) || !json.Valid(prepared.Body) {
		t.Fatalf("missing wire row %v %s", e, prepared.Body)
	}
	bindings, err := requestedChartBindings(prepared.Body)
	if err != nil || bindings["SKU"] != (chartBinding{"67", "67:1", "M"}) {
		t.Fatal("frozen chart", bindings, err)
	}
	destination := []publication.Attribute{{ID: "SIZE_GRID_ID", ValueName: "89"}, {ID: "SIZE_GRID_ROW_ID", ValueName: "89:2"}, {ID: "SIZE", Values: []publication.Value{{Name: "G"}}}}
	if _, ok := readChartBinding(destination); !ok {
		t.Fatal("resolved row")
	}
	destination[1].ValueName = "67:1"
	if _, ok := readChartBinding(destination); ok {
		t.Fatal("unrelated row")
	}
	family := p.ListingFields
	family.VariantIdentityVersion = 1
	family.Variants = &[]collections.ListingVariant{{VariantID: "red", SellerSKU: "R", AvailableQuantity: &q, TargetNetProceedsUSD: &net}, {VariantID: "blue", SellerSKU: "B", AvailableQuantity: &q, TargetNetProceedsUSD: &net}}
	mapping := ChartSelection{ID: "67", Rows: map[string]string{"red": "67:1"}}
	if _, err := c.bind(family, "MLB", mapping); err == nil {
		t.Fatal("guessed second variant")
	}
	mapping.Rows["blue"] = "67:2"
	familyBody, err := s.prepareProductPublication(withStoreActionScope(ctx, owner, store, storePublish, false), auth, family, PublicationConfirmation{Chart: &mapping, TitleMode: publication.PlatformAuto, Site: "MLB"}, publicationApproval{listingType: "gold_pro", pictures: publicationPictures{"red": {"redpic"}, "blue": {"bluepic"}}})
	if err != nil {
		t.Fatal(err)
	}
	bindings, err = requestedChartBindings(familyBody.Body)
	if err != nil || bindings["R"].row != "67:1" || bindings["B"].row != "67:2" {
		t.Fatal("family", bindings, err)
	}
	in.Create = &ChartDraft{Name: "New", Main: "SIZE", Measure: "BODY_MEASURE", Rows: []map[string]string{{"SIZE": "M", "WAIST": "48", "FIT": "M"}}}
	if _, e = s.ProductCharts(ctx, owner, p, in); e == nil || creates.Load() != 0 {
		t.Fatal("list name accepted")
	}
	in.Create.Rows[0]["FIT"] = "67"
	c, e = s.ProductCharts(ctx, owner, p, in)
	if e != nil || c.Created != "123" {
		t.Fatalf("upload %+v %v", c, e)
	}
	if _, e = s.ProductCharts(ctx, owner, p, in); e == nil || creates.Load() != 1 {
		t.Fatal("replayed")
	}
	in.Create.Name = "Unknown"
	if _, e = s.ProductCharts(ctx, owner, p, in); e != ErrPublicationReadback {
		t.Fatal("unknown result", e)
	}
	if _, e = s.ProductCharts(ctx, owner, p, in); e == nil || creates.Load() != 2 {
		t.Fatal("unknown replayed")
	}
	for _, status := range []int{401, 403, 429} {
		in.Create.Name = fmt.Sprintf("Refused %d", status)
		for i := 0; i < 2; i++ {
			if _, e = s.ProductCharts(ctx, owner, p, in); e == nil || !strings.Contains(e.Error(), fmt.Sprintf("HTTP %d", status)) {
				t.Fatal("explicit refusal", status, e)
			}
		}
	}
	in.Sites = []string{"XXX"}
	if _, e = s.ProductCharts(ctx, owner, p, in); e != ErrSiteNotAuthorized || creates.Load() != 8 {
		t.Fatal("site authorization", e)
	}
}
