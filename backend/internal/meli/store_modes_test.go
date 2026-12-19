package meli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStoreModesAreIndependentAndFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, business, op, listing string
		up                          *bool
	}{
		{"CN IDS vs FTI ambiguity", "CBT CN International Drop Shipping", "ids_or_fti", "up", storeModeBool(true)},
		{"CN fulfillment", "CBT CN Fulfillment", "cn_fulfillment", "up", storeModeBool(true)},
		{"managed UP", "CBT CN Fulfillment Managed", "fully_managed", "up", storeModeBool(true)},
		{"managed non-UP", "CBT CN Fulfillment Managed", "fully_managed", "legacy_candidate", storeModeBool(false)},
		{"managed absent UP", "CBT CN Fulfillment Managed", "fully_managed", "undetermined", nil},
		{"US IDS", "CBT US International Drop Shipping", "self_shipping", "up", storeModeBool(true)},
		{"local fulfillment", "CBT Local Fulfillment", "local_fulfillment", "up", storeModeBool(true)},
		{"US fulfillment", "CBT US Fulfillment", "us_fulfillment", "up", storeModeBool(true)},
		{"local cross dock", "CBT Local Cross Dock", "cross_dock", "up", storeModeBool(true)},
		{"unknown model", "other", "undetermined", "up", storeModeBool(true)},
		{"missing fields", "", "undetermined", "undetermined", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := Store{Status: "connected", MarketsStatus: "verified", PublicationMode: "undetermined",
				Marketplaces: []Marketplace{{BusinessModel: tc.business, UserProduct: tc.up}}}
			applyStoreModes(&st)
			if st.OperationMode != tc.op || st.ListingMode != tc.listing || st.PublicationMode != "undetermined" {
				t.Fatalf("unexpected independent modes: %+v", st)
			}
		})
	}
}

func storeModeBool(value bool) *bool { return &value }

func TestStoreModesMixedUnavailableAndRechecked(t *testing.T) {
	st := Store{Status: "connected", MarketsStatus: "verified", Marketplaces: []Marketplace{
		{BusinessModel: "CBT CN International Drop Shipping", UserProduct: storeModeBool(true)},
		{BusinessModel: "CBT CN Fulfillment Managed", UserProduct: storeModeBool(false)},
	}}
	applyStoreModes(&st)
	if st.OperationMode != "mixed" || st.ListingMode != "mixed" {
		t.Fatalf("mixed modes collapsed: %+v", st)
	}
	st.PublicationEvidence = &PublicationEvidence{Sites: []PublicationSiteEvidence{
		{BusinessModel: "CBT CN Fulfillment Managed", UserProduct: "enabled"},
		{BusinessModel: "CBT CN Fulfillment Managed", UserProduct: "enabled"},
	}}
	applyStoreModes(&st)
	if st.OperationMode != "fully_managed" || st.ListingMode != "up" {
		t.Fatalf("new proof did not supersede grant: %+v", st)
	}
	st.PublicationEvidence.Sites[1].BusinessModel = "unverified"
	applyStoreModes(&st)
	if st.OperationMode != "undetermined" || st.ListingMode != "up" {
		t.Fatalf("incomplete business model affected UP: %+v", st)
	}
	st.Status = "disconnected"
	applyStoreModes(&st)
	if st.OperationMode != "undetermined" || st.ListingMode != "undetermined" {
		t.Fatalf("disconnected account retained classified modes: %+v", st)
	}
}

func TestKnownBusinessModelsDoNotOpenLegacyPublicationRouting(t *testing.T) {
	for _, model := range []string{"CBT CN International Drop Shipping", "CBT CN Fulfillment", "CBT Local Fulfillment", "CBT US International Drop Shipping", "CBT US Fulfillment", "CBT Local Cross Dock"} {
		proof := PublicationEvidence{SellAllowed: "enabled", UserProductSeller: "absent", Sites: []PublicationSiteEvidence{
			{BusinessModel: publicationBusinessModel(model), LogisticType: "remote", UserProduct: "disabled"},
		}}
		if got := ClassifyPublicationEvidence(proof); got != publicationUnverified {
			t.Fatalf("model %s unexpectedly opened publication route %s", model, got)
		}
	}
}

func TestBindingMarketplaceOptionalModeMetadata(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/users/123" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("marketplace read must use the authorized identity")
		}
		_, _ = w.Write([]byte(`{"user_id":123,"site_id":"CBT","marketplaces":[{"user_id":456,"site_id":"MLB","logistic_type":"remote","business_model":"CBT CN International Drop Shipping","user_product":false},{"user_id":789,"site_id":"MLM","logistic_type":"remote","business_model":{"unexpected":true},"user_product":"unknown"},{"user_id":987,"site_id":"MCO","logistic_type":"remote","business_model":"unreviewed-provider-string"}]}`))
	}))
	defer mock.Close()
	s := Service{apiURL: mock.URL, client: mock.Client()}
	markets, err := s.getMarketplaces(context.Background(), "123", "synthetic")
	if err != nil || len(markets) != 3 {
		t.Fatalf("optional metadata broke verified identity: %+v %v", markets, err)
	}
	if markets[0].BusinessModel != "CBT CN International Drop Shipping" || markets[0].UserProduct == nil || *markets[0].UserProduct {
		t.Fatalf("missing explicit disabled UP flag: %+v", markets[0])
	}
	if markets[1].BusinessModel != "" || markets[1].UserProduct != nil || markets[2].BusinessModel != "other" {
		t.Fatal("malformed or unreviewed optional fields were promoted to known modes")
	}
}
