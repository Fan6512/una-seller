package meli

import (
	"context"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/publication"
)

func TestPublicationRecordsExactTargetsPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var parent, product string
	var revision int64
	if err := db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1`, store).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title,images,listing_fields) VALUES($1,'mercadolibre','MLB','https://example.invalid/records','source','saved','[{"url":"https://example.invalid/source.jpg"}]','{"images":[{"url":"https://example.invalid/cover.jpg"}]}') RETURNING id::text,revision`, owner).Scan(&product, &revision); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec(context.Background(), `DELETE FROM app.cbt_publication_attempts WHERE own_product_id=$1`, product); err != nil {
			t.Error(err)
		}
		if _, err := db.Exec(context.Background(), `DELETE FROM app.own_products WHERE id=$1`, product); err != nil {
			t.Error(err)
		}
	})
	insert := func(site, child, state, code string, status int, released bool, age int) string {
		t.Helper()
		var id string
		err := db.QueryRow(ctx, `INSERT INTO app.cbt_publication_attempts(owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256,state,platform_http_status,platform_error_code,submitted_at,active_request_deadline,released_at,recovery_audit)
 VALUES($1,$2,$3,$4,$5,'remote',$6,$7,'platform_auto','test',decode('7b7d','hex'),decode(repeat('00',32),'hex'),$8,$9,$10,now()-($11::int*interval '1 minute'),now()-interval '1 second',CASE WHEN $12 THEN now() END,CASE WHEN $12 THEN '[{"action":"confirmed_not_created","operator":"service_global_rejection"}]'::jsonb ELSE '[]'::jsonb END) RETURNING request_id::text`, owner, product, store, revision, site, parent, child, state, status, code, age, released).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	insert("MLB", "987654", "pending_verify", "body.invalid_fields", 400, true, 10)
	newest := insert("MLB", "987654", "pending_verify", "body.required_fields", 400, true, 5)
	// Released history belongs only to that exact target. An active row
	// still fences every sibling site of the same product/store.
	check := func(site, child string, want error) {
		t.Helper()
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		scope := publication.ReadbackScope{ParentSellerID: parent, SiteSellerID: child, Site: site, Logistic: "remote"}
		if _, got := checkPublicationRetry(ctx, tx, owner, product, store, revision+1, scope); got != want {
			t.Fatalf("%s guard got %v want %v", site, got, want)
		}
	}
	check("MLB", "987654", ErrPublicationConflict)
	check("MLM", "987999", nil)
	unknown := insert("MLM", "987999", "submitting", "private_payload_not_for_display", 503, false, 1)
	check("MLC", "987000", ErrPublicationConflict)
	records, err := s.PublicationRecords(ctx, owner, product)
	if err != nil || len(records) != 2 {
		t.Fatalf("records: %+v %v", records, err)
	}
	history, err := s.PublicationHistory(ctx, owner, "saved", "", 0)
	if err != nil || len(history) != 3 || history[0].RequestID != unknown || history[0].PlatformErrorCode != "" || history[1].ProductID != product {
		t.Fatalf("history %+v %v", history, err)
	}
	if rows, err := s.PublicationHistory(ctx, owner, "mlb", "confirmed_not_created", 1); err != nil || len(rows) != 1 {
		t.Fatalf("filter %+v %v", rows, err)
	}
	if rows, err := s.PublicationHistory(ctx, store, "", "", 0); err != nil || len(rows) != 0 {
		t.Fatal("history scope", err)
	}
	for _, r := range history {
		if r.MainImageURL != "https://example.invalid/cover.jpg" {
			t.Fatalf("missing product cover for %s", r.State)
		}
	}
	if _, err := db.Exec(ctx, "UPDATE app.own_products SET collected_images_managed=true WHERE id=$1 AND owner_user_id=$2", product, owner); err != nil {
		t.Fatal(err)
	}
	managed, err := s.PublicationHistory(ctx, owner, "", "", 0)
	if err != nil || len(managed) == 0 {
		t.Fatal("managed history", err)
	}
	for _, r := range managed {
		if r.MainImageURL != "" {
			t.Fatal("managed history exposed a stale source image")
		}
	}
	bySite := map[string]PublicationRecord{}
	for _, r := range records {
		if r.MainImageURL != "" {
			t.Fatal("cover leaked into target lookup")
		}
		bySite[r.Site] = r
	}
	a, b := bySite["MLB"], bySite["MLM"]
	if a.RequestID != newest || a.State != "confirmed_not_created" || a.Guidance != "new_approval_required" || a.PlatformErrorCode != "body.required_fields" || a.SiteSeller != "987654" || !a.ScopeCurrent {
		t.Fatalf("historical exact record: %+v", a)
	}
	if b.RequestID != unknown || b.State != "pending_verify" || b.Guidance != "operator_review" || b.PlatformErrorCode != "" || b.ScopeCurrent || b.PlatformHTTPStatus != 503 {
		t.Fatalf("unknown sibling: %+v", b)
	}
	if r, err := s.PublicationRecords(ctx, store, product); err != nil || len(r) != 0 {
		t.Fatalf("cross-owner records: %+v %v", r, err)
	}
	if r, err := s.PublicationRecords(ctx, owner, store); err != nil || len(r) != 0 {
		t.Fatalf("wrong product records: %+v %v", r, err)
	}
	// The live creation fence still owns the whole store, not a sibling site.
	var active int
	if err = db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_attempts WHERE own_product_id=$1 AND released_at IS NULL`, product).Scan(&active); err != nil || active != 1 {
		t.Fatal("record read changed active reservation")
	}
}
