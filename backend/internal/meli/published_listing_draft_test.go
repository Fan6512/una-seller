package meli

import (
	"encoding/json"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"strings"
	"testing"
)

func TestPublishedListingDraftProjection(t *testing.T) {
	raw := json.RawMessage(`{"id":"MLB1","site_id":"MLB","seller_id":123,"title":"Found title","description":"Original text","partial":true,"price":123.45,"currency_id":"BRL","available_quantity":3,"category_id":"MLB100","pictures":[{"secure_url":"https://example.invalid/pic.jpg"},{"url":"http://example.invalid/unsafe"}],"attributes":[{"id":"BRAND","value_name":"Example"},{"id":"PACKAGE_WEIGHT","value_name":"0.2 kg"}],"variations":[]}`)
	var d listingDetail
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	p := projectPublishedListingDraft(d, raw, collections.PublishedListingSource{SiteID: "MLB"}, nil)
	if p.Title != "Found title" || p.Description != "Original text" || p.SourceURL != "" || p.PublishedListingSource.SourceCategory != "MLB100" || len(p.PublishedListingSource.SourceImages) != 1 || p.Price != nil || p.Currency != nil ||
		p.ListingFields.Titles.Preferred() != "" || p.ListingFields.CategoryID != "" || p.ListingFields.TargetNetProceedsUSD != nil || p.ListingFields.AvailableQuantity != nil || (p.ListingFields.Images == nil || len(*p.ListingFields.Images) != 1 || len(p.Images) != 1) || p.ListingFields.Brand != "Example" || p.ListingFields.WeightG != "200" {
		t.Fatalf("unsafe projection: %+v", p)
	}
	if err := p.ListingFields.ValidateDraft(); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct{ site, reason string }{{"MLB", "缺少葡语站点标题"}, {"MLM", "缺少西语站点标题"}} {
		err := validatePublicationDraft(p.ListingFields, PublicationConfirmation{Site: target.site, TitleMode: publication.Localized})
		if err == nil || !strings.Contains(err.Error(), target.reason) {
			t.Fatalf("draft missing target validation: %v", err)
		}
	}
	raw = json.RawMessage(`{"id":"MLB2","site_id":"MLB","seller_id":123,"partial":true}`)
	d = listingDetail{}
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	p = projectPublishedListingDraft(d, raw, collections.PublishedListingSource{SiteID: "MLB"}, nil)
	if p.Title != "MLB2" || p.SourceTitle != "" || p.ListingFields.Titles.Preferred() != "" || len(p.PublishedListingSource.Missing) < 4 {
		t.Fatalf("incomplete draft: %+v", p)
	}
	if err := p.ListingFields.ValidateDraft(); err != nil {
		t.Fatal(err)
	}
}
