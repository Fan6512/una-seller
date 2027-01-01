package meli

import (
	"context"
	"github.com/Fan6512/una-seller/backend/internal/procurement"
	"testing"
	"time"
)

type testBuyerReader struct {
	grant  procurement.BuyerGrant
	rows   []procurement.BuyerRecord
	calls  int
	onRead func()
}

func (r *testBuyerReader) Resolve(_ context.Context, link procurement.SalesLink) (procurement.BuyerGrant, error) {
	g := r.grant
	g.Link = link
	return g, nil
}

func (r *testBuyerReader) Read(_ context.Context, _ procurement.BuyerGrant) ([]procurement.BuyerRecord, error) {
	r.calls++
	if r.onRead != nil {
		r.onRead()
	}
	return r.rows, nil
}

func TestBuyerOrderRead(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx := context.Background()
	scope := OrderScope{Site: "MLB", Logistic: "remote"}
	_, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE id=$1`, store)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO app.meli_orders
 (store_id,site_id,logistic_type,seller_id,order_id,status,currency_id,total_amount,date_created,last_updated)
 SELECT $1::uuid,'MLB','remote','987654',id,'paid','USD',12.34,now(),now() FROM unnest(ARRAY['401','402']) id`, store)
	if err != nil {
		t.Fatal(err)
	}
	const purchase = "12345678"
	original, err := s.SaveOrderPurchaseWithShipping(ctx, owner, store, scope, "401", purchase, "10", "", "SF001", nil)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (procurement.BuyerReport, error) {
		return s.ReadBuyerOrder(ctx, owner, store, scope, "401", original.UpdatedAt.Format(time.RFC3339Nano))
	}
	if _, err = read(); err == nil {
		t.Fatal("default enabled")
	}
	paid, refund := int64(1200), int64(200)
	row := procurement.BuyerRecord{Buyer: "buyer", Purchase: purchase, Currency: "CNY", Unit: "fen", Paid: &paid, Refunded: &refund, Settled: true, ParcelsComplete: true, Parcels: []procurement.BuyerParcel{{ID: "p", Tracking: "SF001"}}}
	r := &testBuyerReader{grant: procurement.BuyerGrant{Buyer: "buyer", Binding: "binding", AuthRevision: 1, CredentialRevision: 1, Expires: time.Now().Add(time.Hour), Logistics: true, WholeCostVerified: true}, rows: []procurement.BuyerRecord{row}}
	s.cfg.BuyerReader = r
	if _, err = read(); err == nil || r.calls != 0 {
		t.Fatal("missing historical permission")
	}
	r.grant.HistoricalOrders = true
	if _, err = s.ReadBuyerOrder(ctx, owner, store, scope, "401", original.UpdatedAt.Add(time.Microsecond).Format(time.RFC3339Nano)); err != ErrOrderPurchaseConflict || r.calls != 0 {
		t.Fatal("stale manual revision reached buyer")
	}
	if _, err = s.ReadHXY(ctx, owner, store, scope, "401", ""); err != ErrOrderPurchaseConflict {
		t.Fatal("missing manual revision reached logistics")
	}
	if _, err = s.ReadBuyerOrder(ctx, "550e8400-e29b-41d4-a716-446655440000", store, scope, "401", original.UpdatedAt.Format(time.RFC3339Nano)); err == nil || r.calls != 0 {
		t.Fatal("wrong owner")
	}
	got, err := read()
	if err != nil || got.Cost != "match" || got.Domestic != "match" || got.Net != "10.00" || got.Refund != "2.00" || !got.Review {
		t.Fatal(got, err)
	}
	r.rows[0].Parcels = append(r.rows[0].Parcels, procurement.BuyerParcel{ID: "p2", Tracking: "SF002"})
	r.rows[0].Split = true
	if got, err = read(); err != nil || got.Domestic != "multiple" || len(got.Tracking) != 2 || got.Net != "" {
		t.Fatal(got, err)
	}
	r.rows = []procurement.BuyerRecord{row, row}
	if got, err = read(); err != nil || got.Reference != "multiple" || got.Net != "" || len(got.Tracking) != 0 {
		t.Fatal(got, err)
	}
	r.rows = []procurement.BuyerRecord{row}
	r.onRead = func() { r.grant.AuthRevision++ }
	if _, err = read(); err == nil {
		t.Fatal("stale authorization")
	}
	r.onRead = func() {
		if _, e := db.Exec(ctx, "UPDATE app.meli_orders SET updated_at=clock_timestamp() WHERE store_id=$1", store); e != nil {
			t.Fatal(e)
		}
	}
	if _, err = read(); err == nil {
		t.Fatal("stale order")
	}
	r.onRead = nil
	if _, err = s.SaveOrderPurchase(ctx, owner, store, scope, "402", purchase, "5", nil); err != nil {
		t.Fatal(err)
	}
	if got, err = read(); err != nil || got.Cost != "unknown" || got.Net != "" {
		t.Fatal(got, err)
	}
	saved, err := s.GetOrderPurchase(ctx, owner, store, scope, "401")
	if err != nil || !saved.UpdatedAt.Equal(original.UpdatedAt) || *saved.CostCNY != "10" {
		t.Fatal(saved, err)
	}
}
