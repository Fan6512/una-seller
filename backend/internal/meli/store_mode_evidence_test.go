package meli

import "testing"

func TestOfficialBusinessModelEvidence(t *testing.T) {
	for _, v := range []string{
		"CBT CN International Drop Shipping",
		"CBT US International Drop Shipping",
		"CBT CN Fulfillment",
		"CBT CN Fulfillment Managed",
		"CBT US Fulfillment",
		"CBT Local Fulfillment",
		"CBT Local Cross Dock",
	} {
		t.Run(v, func(t *testing.T) {
			if got := officialBusinessModel(v); got != v {
				t.Fatalf("official model = %q, want %q", got, v)
			}
			want := "other"
			if v == "CBT CN Fulfillment Managed" {
				want = v
			}
			if got := publicationBusinessModel(v); got != want {
				t.Fatalf("routing evidence = %q, want %q", got, want)
			}
		})
	}
	if got := officialBusinessModel(""); got != "unverified" {
		t.Fatalf("missing model = %q", got)
	}
	if got := officialBusinessModel("unexpected private value"); got != "unknown" {
		t.Fatalf("unknown model = %q", got)
	}
}

func TestOfficialBusinessModelDoesNotChangePublicationRouting(t *testing.T) {
	e := PublicationEvidence{
		SellAllowed: "enabled", UserProductSeller: "absent",
		Sites: []PublicationSiteEvidence{{
			BusinessModel: "other", UserProduct: "disabled",
		}},
	}
	before := ClassifyPublicationEvidence(e)
	e.Sites[0].OfficialBusinessModel = "CBT CN International Drop Shipping"
	if got := ClassifyPublicationEvidence(e); got != before || got != publicationUnverified {
		t.Fatalf("routing changed: before=%q after=%q", before, got)
	}
}
