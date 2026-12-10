package meli

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAfterSalesCursorRoundTripIncludesSiteAndSeller(t *testing.T) {
	want := AfterSalesItem{
		Kind:       "claim",
		StoreID:    "6cbe41df-69cb-4594-9bad-a5473aa1a5fb",
		SiteID:     "MLB",
		SellerID:   "987654",
		ResourceID: "123456",
		CreatedAt:  time.Date(2026, 12, 10, 4, 25, 21, 123456789, time.UTC),
	}
	cursor := encodeAfterSalesCursor(want)
	got, err := decodeAfterSalesCursor(cursor)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !got.createdAt.Equal(want.CreatedAt) || got.storeID != want.StoreID ||
		got.siteID != want.SiteID || got.sellerID != want.SellerID || got.resourceID != want.ResourceID || got.kind != want.Kind {
		t.Fatalf("cursor round trip mismatch: got=%+v want=%+v", got, want)
	}
}

func TestAfterSalesCursorRejectsMalformedValues(t *testing.T) {
	validUUID := "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	cases := []string{
		"!",
		base64.RawURLEncoding.EncodeToString([]byte("not-a-time\n" + validUUID + "\nMLB\n987654\n123\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\nnot-a-uuid\nMLB\n987654\n123\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nmlb\n987654\n123\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nMLB\n987654\n\nclaim")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nMLB\n987654\n123\nunknown")),
		base64.RawURLEncoding.EncodeToString([]byte("2026-12-10T04:25:21Z\n" + validUUID + "\nMLB\n\n123\nclaim")),
		strings.Repeat("A", 513),
	}
	for _, raw := range cases {
		if _, err := decodeAfterSalesCursor(raw); !errors.Is(err, ErrInvalidAfterSalesFilter) {
			t.Errorf("decodeAfterSalesCursor(%q) error=%v, want ErrInvalidAfterSalesFilter", raw, err)
		}
	}
}

func TestAfterSalesRejectsInvalidFiltersBeforeDatabaseAccess(t *testing.T) {
	svc := &Service{}
	ctx := context.Background()
	validStore := "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	cases := []struct {
		name                      string
		store, site, kind, status string
		limit                     int
		cursor                    string
	}{
		{name: "invalid store", store: "not-a-uuid"},
		{name: "invalid site", site: "mlb"},
		{name: "invalid kind", kind: "reply"},
		{name: "oversized status", status: strings.Repeat("x", 65)},
		{name: "limit too high", limit: 101},
		{name: "limit negative", limit: -1},
		{name: "invalid cursor", cursor: "!"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storeID := tc.store
			if storeID == "" {
				storeID = validStore
			}
			_, err := svc.ListAfterSales(ctx, "owner", storeID, tc.site, tc.kind, tc.status, tc.limit, tc.cursor)
			if !errors.Is(err, ErrInvalidAfterSalesFilter) {
				t.Fatalf("error=%v, want ErrInvalidAfterSalesFilter", err)
			}
		})
	}
}

func TestAfterSalesPaginationPreservesSameResourceAcrossChildSellersPostgres(t *testing.T) {
	c := newNotificationCase(t, http.NotFound)
	ctx := t.Context()
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_customer_notifications
		(store_id,owner_user_id,parent_seller_id,seller_id,site_id,topic,resource_id,status,created_at,checked_at)
		VALUES($1,$2,$3,'987654','MLB','marketplace_questions','123','UNANSWERED',now(),now()),
		      ($1,$2,$3,'987655','MLB','marketplace_questions','123','UNANSWERED',now(),now())`,
		c.store, c.owner, c.parent); err != nil {
		t.Fatal(err)
	}
	first, err := c.service.ListAfterSales(ctx, c.owner, c.store, "MLB", "question", "", 1, "")
	if err != nil || len(first.Items) != 1 || first.Items[0].SellerID != "987655" || first.NextCursor == "" {
		t.Fatalf("first seller page: %+v %v", first, err)
	}
	second, err := c.service.ListAfterSales(ctx, c.owner, c.store, "MLB", "question", "", 1, first.NextCursor)
	if err != nil || len(second.Items) != 1 || second.Items[0].SellerID != "987654" || second.Items[0].ResourceID != first.Items[0].ResourceID || second.NextCursor != "" {
		t.Fatalf("second seller page: %+v %v", second, err)
	}
}
