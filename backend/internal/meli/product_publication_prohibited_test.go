package meli

import (
	"encoding/json"
	"testing"
)

func TestPublicationCategoryRestrictionScope(t *testing.T) {
	const model = "CBT CN International Drop Shipping"
	const body = `{"category":{"id":"CBT1045"},"restrictions":[{"business_model":"CBT CN International Drop Shipping","logistic_type":"remote","sites":[{"site_id":"MLB","status":"allowed"},{"site_id":"MLM","status":"prohibited"}]},{"business_model":"CBT Local Fulfillment","logistic_type":"fulfillment","sites":[{"site_id":"MLM","status":"allowed"}]}]}`
	for _, tc := range []struct{ name, raw, category, model, logistic, site, want string }{
		{"allowed with seller exceptions", body, "CBT1045", model, "remote", "MLB", "allowed"},
		{"other destination prohibited", body, "CBT1045", model, "remote", "MLM", "prohibited"},
		{"same destination other logistics allowed", body, "CBT1045", "CBT Local Fulfillment", "fulfillment", "MLM", "allowed"},
		{"missing destination", body, "CBT1045", model, "remote", "MCO", "unknown"},
		{"other model not inferred", body, "CBT1045", "CBT US International Drop Shipping", "remote", "MLB", "unknown"},
		{"other category", body, "CBT1046", model, "remote", "MLB", "unknown"},
		{"empty restrictions", `{"category":{"id":"CBT1045"},"restrictions":[]}`, "CBT1045", model, "remote", "MLM", "unknown"},
		{"unknown official business model", `{"category":{"id":"CBT1045"},"restrictions":[{"business_model":"unknown","logistic_type":"remote","sites":[{"site_id":"MLB","status":"allowed"}]}]}`, "CBT1045", "unknown", "remote", "MLB", "unknown"},
		{"duplicate target ambiguous", `{"category":{"id":"CBT1045"},"restrictions":[{"business_model":"CBT CN International Drop Shipping","logistic_type":"remote","sites":[{"site_id":"MLB","status":"allowed"},{"site_id":"MLB","status":"prohibited"}]}]}`, "CBT1045", model, "remote", "MLB", "unknown"},
		{"missing status", `{"category":{"id":"CBT1045"},"restrictions":[{"business_model":"CBT CN International Drop Shipping","logistic_type":"remote","sites":[{"site_id":"MLB"}]}]}`, "CBT1045", model, "remote", "MLB", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var restrictions publicationCategoryRestrictions
			if err := json.Unmarshal([]byte(tc.raw), &restrictions); err != nil {
				t.Fatal(err)
			}
			if got := restrictions.status(tc.category, tc.model, tc.logistic, tc.site); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}
