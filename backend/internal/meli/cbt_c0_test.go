package meli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCBTC0ReadOnlySanitizedAndManaged(t *testing.T) {
	paths := make([]string, 0, 3)
	token := "synthetic-only-access"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token || r.URL.RawQuery != "" {
			t.Error("CBT probe must issue only bearer-authenticated GETs")
		}
		switch r.URL.Path {
		case "/users/me":
			fmt.Fprint(w, `{"id":7000,"site_id":"CBT","status":{"sell":{"allow":true}},"email":"private-email"}`)
		case "/users/7000":
			fmt.Fprint(w, `{"id":7000,"site_id":"CBT","tags":["user_product_seller","warehouse_management","secret-tag"]}`)
		case "/marketplace/users/7000":
			fmt.Fprint(w, `{"user_id":7000,"site_id":"CBT","marketplaces":[{"user_id":8000,"site_id":"MLM","logistic_type":"remote","business_model":"CBT CN Fulfillment Managed","pricing_model":"net_proceeds","user_product":true,"token":"private"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	service := &Service{client: server.Client(), apiURL: server.URL}
	auth := AuthorizedStore{SellerID: "7000", AccessToken: token, Verified: true, Markets: []Marketplace{{UserID: json.Number("8000"), SiteID: "MLM", LogisticType: "remote"}}}
	e, err := service.collectPublicationEvidence(context.Background(), auth)
	if err != nil {
		t.Fatal(err)
	}
	if e.Mode != "fully_managed" || e.EvidenceLevel != "c0_read_only_not_publish_approved" || e.UserProductSeller != "present" || e.Sites[0].PricingModel != "net_proceeds" {
		t.Fatalf("incorrect evidence: %+v", e)
	}
	if !reflect.DeepEqual(paths, []string{"/users/me", "/users/7000", "/marketplace/users/7000"}) {
		t.Fatalf("paths: %v", paths)
	}
	e.CheckedAt = time.Date(2026, 11, 24, 1, 2, 3, 0, time.UTC)
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"7000", "8000", "synthetic-only-access", "private-email", "secret-tag"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("private identity leaked: %s", private)
		}
	}
}

func TestCBTC0ClassificationDoesNotInventLegacyEligibility(t *testing.T) {
	cases := []struct {
		name  string
		tags  string
		sell  string
		sites []PublicationSiteEvidence
		want  string
	}{
		{"managed", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "CBT CN Fulfillment Managed"}}, "fully_managed"},
		{"mixed_managed_unknown", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "CBT CN Fulfillment Managed"}, {BusinessModel: "unverified"}}, "undetermined"},
		{"mixed_managed_standard", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "CBT CN Fulfillment Managed"}, {BusinessModel: "other"}}, "undetermined"},
		{"standard", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "unverified", LogisticType: "remote", UserProduct: "enabled"}}, "standard_up"},
		{"standard_when_flag_missing", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "unverified", LogisticType: "remote", UserProduct: "unverified"}}, "undetermined"},
		{"contradictory_up", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "unverified", UserProduct: "disabled"}}, "undetermined"},
		{"legacy_is_not_approval", "absent", "enabled", []PublicationSiteEvidence{{BusinessModel: "unverified", UserProduct: "disabled"}}, "legacy_candidate"},
		{"unknown_business", "present", "enabled", []PublicationSiteEvidence{{BusinessModel: "other", UserProduct: "enabled"}}, "undetermined"},
		{"disabled_sale", "present", "disabled", []PublicationSiteEvidence{{BusinessModel: "CBT CN Fulfillment Managed"}}, "undetermined"},
		{"missing_tag", "unverified", "enabled", []PublicationSiteEvidence{{BusinessModel: "unverified"}}, "undetermined"},
		{"no_sites", "present", "enabled", nil, "undetermined"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyPublicationEvidence(PublicationEvidence{UserProductSeller: tc.tags, SellAllowed: tc.sell, WarehouseManagement: "absent", Sites: tc.sites})
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestCBTC0RejectsMismatchedChildAndDoesNotExposeBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/me":
			fmt.Fprint(w, `{"id":7000,"site_id":"CBT","status":{"sell":{"allow":true}}}`)
		case "/users/7000":
			fmt.Fprint(w, `{"tags":[]}`)
		case "/marketplace/users/7000":
			fmt.Fprint(w, `{"user_id":7000,"site_id":"CBT","marketplaces":[{"user_id":8999,"site_id":"MLM","logistic_type":"remote","business_model":"secret"}]}`)
		}
	}))
	defer server.Close()
	service := &Service{client: server.Client(), apiURL: server.URL}
	auth := AuthorizedStore{SellerID: "7000", AccessToken: "secret-token", Verified: true, Markets: []Marketplace{{UserID: json.Number("8000"), SiteID: "MLM", LogisticType: "remote"}}}
	_, err := service.collectPublicationEvidence(context.Background(), auth)
	if err == nil || strings.Contains(err.Error(), "8999") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("unsafe validation: %v", err)
	}
}

func TestCBTC0FiltersUnknownBusinessAndPricing(t *testing.T) {
	if got := publicationBusinessModel("provider-secret"); got != "other" {
		t.Fatalf("business leaked: %s", got)
	}
	if got := publicationPricingModel("provider-secret"); got != "other" {
		t.Fatalf("pricing leaked: %s", got)
	}
	if got := publicationCapability(nil); got != "unverified" {
		t.Fatalf("capability: %s", got)
	}
	if got := publicationTag(nil, "user_product_seller"); got != "unverified" {
		t.Fatalf("tag: %s", got)
	}
}

func TestCBTC0RemoteUPWithUnknownBusinessModel(t *testing.T) {
	// Sanitized live shape: all five sites are remote and explicitly UP-enabled.
	base := PublicationEvidence{
		SellAllowed: "enabled", UserProductSeller: "present", WarehouseManagement: "absent",
		Sites: []PublicationSiteEvidence{
			{SiteID: "MLB", LogisticType: "remote", BusinessModel: "other", PricingModel: "net_proceeds", UserProduct: "enabled"},
			{SiteID: "MLM", LogisticType: "remote", BusinessModel: "other", PricingModel: "net_proceeds", UserProduct: "enabled"},
			{SiteID: "MLC", LogisticType: "remote", BusinessModel: "other", PricingModel: "net_proceeds", UserProduct: "enabled"},
			{SiteID: "MCO", LogisticType: "remote", BusinessModel: "other", PricingModel: "net_proceeds", UserProduct: "enabled"},
			{SiteID: "MLA", LogisticType: "remote", BusinessModel: "other", PricingModel: "net_proceeds", UserProduct: "enabled"},
		},
	}
	if got := ClassifyPublicationEvidence(base); got != "standard_up" {
		t.Fatalf("consistent remote UP evidence: got %s", got)
	}
	missing := base
	missing.Sites = append([]PublicationSiteEvidence(nil), base.Sites...)
	for i := range missing.Sites {
		missing.Sites[i].BusinessModel = "unverified"
	}
	if got := ClassifyPublicationEvidence(missing); got != "standard_up" {
		t.Fatalf("consistent remote UP with missing business enum: got %s", got)
	}
	missing.Sites[0].UserProduct = "unverified"
	if got := ClassifyPublicationEvidence(missing); got != "undetermined" {
		t.Fatalf("missing enum must not weaken the UP evidence gate: got %s", got)
	}
	cases := []struct {
		name   string
		mutate func(*PublicationEvidence)
	}{
		{"managed_mixed", func(e *PublicationEvidence) { e.Sites[0].BusinessModel = "CBT CN Fulfillment Managed" }},
		{"fulfillment", func(e *PublicationEvidence) { e.Sites[0].LogisticType = "fulfillment" }},
		{"missing_logistics", func(e *PublicationEvidence) { e.Sites[0].LogisticType = "" }},
		{"disabled_child", func(e *PublicationEvidence) { e.Sites[0].UserProduct = "disabled" }},
		{"unknown_child", func(e *PublicationEvidence) { e.Sites[0].UserProduct = "unverified" }},
		{"missing_parent_tag", func(e *PublicationEvidence) { e.UserProductSeller = "unverified" }},
		{"absent_parent_tag", func(e *PublicationEvidence) { e.UserProductSeller = "absent" }},
		{"warehouse_present", func(e *PublicationEvidence) { e.WarehouseManagement = "present" }},
		{"warehouse_unknown", func(e *PublicationEvidence) { e.WarehouseManagement = "unverified" }},
		{"selling_disabled", func(e *PublicationEvidence) { e.SellAllowed = "disabled" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := base
			e.Sites = append([]PublicationSiteEvidence(nil), base.Sites...)
			tc.mutate(&e)
			if got := ClassifyPublicationEvidence(e); got != "undetermined" {
				t.Fatalf("inconsistent evidence must remain undetermined: got %s", got)
			}
		})
	}
}

func TestCBTC0OfficialModelEndToEnd(t *testing.T) {
	for _, tc := range []struct {
		raw, official, routing string
	}{
		{"CBT CN International Drop Shipping", "CBT CN International Drop Shipping", "other"},
		{"CBT US International Drop Shipping", "CBT US International Drop Shipping", "other"},
		{"CBT CN Fulfillment", "CBT CN Fulfillment", "other"},
		{"CBT CN Fulfillment Managed", "CBT CN Fulfillment Managed", "CBT CN Fulfillment Managed"},
		{"CBT US Fulfillment", "CBT US Fulfillment", "other"},
		{"CBT Local Fulfillment", "CBT Local Fulfillment", "other"},
		{"CBT Local Cross Dock", "CBT Local Cross Dock", "other"},
		{"private-provider-value", "unknown", "other"},
		{"", "unverified", "unverified"},
	} {
		t.Run(tc.official, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic-token" {
					t.Error("expected authenticated GET")
				}
				switch r.URL.Path {
				case "/users/me":
					fmt.Fprint(w, `{"id":7000,"site_id":"CBT","status":{"sell":{"allow":true}}}`)
				case "/users/7000":
					fmt.Fprint(w, `{"id":7000,"site_id":"CBT","tags":["user_product_seller"]}`)
				case "/marketplace/users/7000":
					fmt.Fprintf(w, `{"user_id":7000,"site_id":"CBT","marketplaces":[{"user_id":8000,"site_id":"MLM","logistic_type":"remote","business_model":%q,"user_product":true}]}`, tc.raw)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			service := &Service{client: server.Client(), apiURL: server.URL}
			auth := AuthorizedStore{SellerID: "7000", AccessToken: "synthetic-token", Verified: true, Markets: []Marketplace{{UserID: json.Number("8000"), SiteID: "MLM", LogisticType: "remote"}}}
			e, err := service.collectPublicationEvidence(context.Background(), auth)
			if err != nil {
				t.Fatal(err)
			}
			if len(e.Sites) != 1 || e.Sites[0].OfficialBusinessModel != tc.official || e.Sites[0].BusinessModel != tc.routing {
				t.Fatalf("unexpected evidence: %+v", e)
			}
			wantMode := "standard_up"
			if tc.routing == "CBT CN Fulfillment Managed" {
				wantMode = "fully_managed"
			}
			if e.Mode != wantMode {
				t.Fatalf("routing changed: got %q, want %q", e.Mode, wantMode)
			}
			raw, err := json.Marshal(e)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "private-provider-value") || strings.Contains(string(raw), "synthetic-token") {
				t.Fatal("private value leaked")
			}
			var decoded PublicationEvidence
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(e.Sites, decoded.Sites) {
				t.Fatal("site evidence lost in JSON round trip")
			}
		})
	}
}
