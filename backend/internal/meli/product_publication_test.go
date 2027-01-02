package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPublicationReservationLocksStoreBeforeProduct(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	var parent string
	var accessCipher, marketsJSON []byte
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections
 SET access_token_expires_at=now()+interval '2 hours'
 WHERE id=$1::uuid RETURNING seller_id,access_token_ciphertext,marketplaces`, store).
		Scan(&parent, &accessCipher, &marketsJSON); err != nil {
		t.Fatal(err)
	}
	const child = "987654"
	pictures := []byte(`{"single":["photo"]}`)
	var product string
	var revision int64
	if err := db.QueryRow(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES ($1::uuid,'mercadolibre','MLB','https://example.invalid/lock-order','source','saved')
 RETURNING id::text,revision`, owner).Scan(&product, &revision); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, query := range []string{
			`DELETE FROM app.cbt_publication_identities i USING app.cbt_publication_attempts a
 WHERE i.request_id=a.request_id AND a.own_product_id=$1::uuid`,
			`DELETE FROM app.cbt_publication_attempts WHERE own_product_id=$1::uuid`,
			`DELETE FROM app.cbt_publication_jobs WHERE own_product_id=$1::uuid`,
			`DELETE FROM app.cbt_publication_skips WHERE own_product_id=$1::uuid`,
			`DELETE FROM app.cbt_publication_inputs WHERE own_product_id=$1::uuid`,
			`DELETE FROM app.own_products WHERE id=$1::uuid`,
		} {
			if _, err := db.Exec(c, query, product); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := db.Exec(ctx, `INSERT INTO app.cbt_publication_inputs
 (owner_user_id,own_product_id,store_id,product_revision,site_id,parent_seller_id,site_seller_id,
  listing_type_id,pictures_by_variant,approved_until)
 VALUES ($1::uuid,$2::uuid,$3::uuid,$4,'MLB',$5,$6,'gold_pro',$7::jsonb,now()+interval '1 hour')`,
		owner, product, store, revision, parent, child, string(pictures)); err != nil {
		t.Fatal(err)
	}

	blocker, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx)
	var lockedStore string
	if err := blocker.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, store, owner).Scan(&lockedStore); err != nil {
		t.Fatal(err)
	}

	auth := AuthorizedStore{SellerID: parent, accessCipher: accessCipher, marketsJSON: marketsJSON}
	scope := publication.ReadbackScope{ParentSellerID: parent, SiteSellerID: child, Site: "MLB", Logistic: "remote"}
	approval := publicationApproval{parent: parent, child: child, listingType: "gold_pro"}
	prepared := publication.Prepared{
		Body:     []byte(`{}`),
		Variants: []publication.ExpectedVariant{{Key: publication.SingleKey, SKU: "SKU"}},
	}
	input := PublicationConfirmation{StoreID: store, Site: "MLB", Revision: revision, TitleMode: publication.PlatformAuto}
	type reservationResult struct {
		attempt publicationAttempt
		err     error
	}
	done := make(chan reservationResult, 1)
	go func() {
		attempt, err := s.reservePublication(ctx, owner, product, input, auth, scope, approval, pictures, prepared)
		done <- reservationResult{attempt: attempt, err: err}
	}()

	// Wait until the reservation is blocked on the store row. With the old
	// product -> store order, it already owns FOR UPDATE on own_products here.
	var waitingQuery string
	deadline := time.Now().Add(2 * time.Second)
	for waitingQuery == "" && time.Now().Before(deadline) {
		qctx, qcancel := context.WithTimeout(ctx, 100*time.Millisecond)
		err := db.QueryRow(qctx, `SELECT query FROM pg_stat_activity
 WHERE wait_event_type='Lock' AND pid<>pg_backend_pid()
 AND query ILIKE '%meli_store_connections%' AND query ILIKE '%FOR UPDATE%'
 ORDER BY query_start DESC LIMIT 1`).Scan(&waitingQuery)
		qcancel()
		if err == nil {
			break
		}
		select {
		case result := <-done:
			t.Fatalf("reservation returned before waiting on the merchant lock: %v", result.err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if waitingQuery == "" {
		_ = blocker.Rollback(ctx)
		t.Fatal("reservation never waited on the locked merchant connection")
	}

	if _, err := blocker.Exec(ctx, `SET LOCAL lock_timeout='500ms'`); err != nil {
		t.Fatal(err)
	}
	var lockedProduct string
	err = blocker.QueryRow(ctx, `SELECT id::text FROM app.own_products
 WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR KEY SHARE`, product, owner).Scan(&lockedProduct)
	if err != nil {
		_ = blocker.Rollback(ctx)
		var reservationErr error
		select {
		case result := <-done:
			reservationErr = result.err
		case <-time.After(2 * time.Second):
		}
		t.Fatalf("publication acquired the product before the store lock (reverse lock order): %v; reservation error: %v",
			err, reservationErr)
	}
	if err := blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatalf("publication reservation failed after the store lock was released: %v", result.err)
		}
		if result.attempt.id == "" {
			t.Fatal("publication reservation returned an empty request ID")
		}
	case <-ctx.Done():
		t.Fatalf("publication reservation did not finish: %v", ctx.Err())
	}
}

func TestProductPublicationPostgresHTTP(t *testing.T) {
	for _, scenario := range []struct {
		name                    string
		mode                    publication.TitleMode
		family, partial, lost   bool
		rejectedRetry, timedOut bool
		globalRejected          bool
		transient               int
	}{
		{name: "single_auto", mode: publication.PlatformAuto},
		{name: "night_429", mode: publication.PlatformAuto, lost: true, rejectedRetry: true, transient: 429},
		{name: "night_500", mode: publication.PlatformAuto, lost: true, rejectedRetry: true, transient: 500},
		{name: "published_snapshot_import", mode: publication.PlatformAuto},
		{name: "single_rejected_then_retry", mode: publication.PlatformAuto, lost: true, rejectedRetry: true},
		{name: "single_global_rejected_then_retry", mode: publication.PlatformAuto, globalRejected: true, rejectedRetry: true},
		{name: "family_global_rejected_then_retry", mode: publication.PlatformAuto, family: true, globalRejected: true, rejectedRetry: true},
		{name: "single_timeout_no_resend", mode: publication.PlatformAuto, lost: true, timedOut: true},
		{name: "family_rules", mode: publication.Localized, family: true},
		{name: "multi_prohibited", mode: publication.PlatformAuto, family: true},
		{name: "multi_all_failed", mode: publication.PlatformAuto, family: true},
		{name: "append_direct", mode: publication.PlatformAuto, family: true},
		{name: "single_site_failed", mode: publication.PlatformAuto},
		{name: "single_queue", mode: publication.PlatformAuto},
		{name: "queue_collected", mode: publication.PlatformAuto},
		{name: "queue_collected_cos", mode: publication.PlatformAuto},
		{name: "queue_managed", mode: publication.PlatformAuto},
		{name: "queue_variant_images", mode: publication.PlatformAuto, family: true},
		{name: "queue_copy_limit", mode: publication.Localized},
		{name: "queue_family_limit_auto", mode: publication.PlatformAuto},
		{name: "queue_family_limit_localized", mode: publication.Localized},
		{name: "queue_wrong_category", mode: publication.Localized},
		{name: "queue_missing_limit", mode: publication.Localized},
		{name: "batch_failed", mode: publication.PlatformAuto, family: true},
		{name: "batch", mode: publication.PlatformAuto, family: true},
		{name: "job_corrected", mode: publication.PlatformAuto, family: true},
		{name: "job_reselect", mode: publication.PlatformAuto, family: true},
		{name: "job_skipped", mode: publication.PlatformAuto, family: true},
		{name: "multi_job_unknown", mode: publication.PlatformAuto, family: true},
		{name: "multi_job", mode: publication.PlatformAuto, family: true},
		{name: "multi_unknown", mode: publication.PlatformAuto, family: true},
		{name: "multi_body_rejected", mode: publication.PlatformAuto, family: true},
		{name: "multi_rejected", mode: publication.PlatformAuto, family: true},
		{name: "multi", mode: publication.PlatformAuto, family: true},
		{name: "family_auto", mode: publication.PlatformAuto, family: true},
		{name: "family_localized", mode: publication.Localized, family: true},
		{name: "partial", mode: publication.PlatformAuto, family: true, partial: true},
		{name: "lost_response", mode: publication.PlatformAuto, family: true, lost: true},
		{name: "confirmed_absent", mode: publication.PlatformAuto, family: true, lost: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			var parent string
			if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '2 hours'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&parent); err != nil {
				t.Fatal(err)
			}
			const child = "987654"
			const category = "CBT416197"
			const red, blue = "11111111111111111111111111111111", "22222222222222222222222222222222"
			quantity, net := 2, "25.125"
			f := collections.ListingFields{
				BulletPoints: []string{"AI_REFERENCE_ONLY_SENTINEL"},
				Titles:       collections.LocalizedTitles{English: "Cotton shirt", Portuguese: "Camisa de algodão"},
				Descriptions: &collections.LocalizedDescriptions{English: "Cotton.", Portuguese: "De algodão."},
				CategoryID:   category, SellerSKU: "RED", AvailableQuantity: &quantity, TargetNetProceedsUSD: &net,
				PurchasePrice: "99.99", Attributes: []collections.ListingAttribute{{Name: "采集属性", Value: "辅助说明"}},
				CategoryAttributes: &[]collections.ListingCategoryAttribute{
					{CategoryID: category, ID: "ITEM_CONDITION", ValueID: "2230284", Value: "new"},
					{CategoryID: category, ID: "BRAND", Value: " Example "},
					{CategoryID: category, ID: "UNIT_VOLUME", Value: "010.00", UnitID: "mL"},
					{CategoryID: "CBT123", ID: "UNKNOWN_HISTORY", Value: "ignore-me"},
				},
			}
			pictures := publicationPictures{publication.SingleKey: {"photo-red"}}
			if scenario.family {
				f.VariantIdentityVersion = 1
				*f.CategoryAttributes = append(*f.CategoryAttributes, collections.ListingCategoryAttribute{CategoryID: category, ID: "COLOR", ValueID: "1", Value: "root-only"})
				f.Variants = &[]collections.ListingVariant{
					{VariantID: red, SellerSKU: "RED", AvailableQuantity: &quantity, TargetNetProceedsUSD: &net,
						CategoryAttributes: &[]collections.ListingCategoryAttribute{{CategoryID: category, ID: "COLOR", ValueID: "1", Value: "wrong label"}}},
					{VariantID: blue, SellerSKU: "BLUE", AvailableQuantity: new(int), TargetNetProceedsUSD: &net,
						CategoryAttributes: &[]collections.ListingCategoryAttribute{{CategoryID: category, ID: "COLOR", ValueID: "2", Value: "blue"}}},
				}
				pictures = publicationPictures{red: {"photo-red"}, blue: {"photo-blue"}}
			}
			var product string
			imported := scenario.name == "queue_collected_cos"
			var secondReceipt reviewedUploads
			collected, managed := imported || scenario.name == "queue_collected" || scenario.name == "multi_job" || scenario.name == "multi_job_unknown", scenario.name == "queue_managed"
			const sourceURL = "https://example.com/red.png"
			const otherURL = "https://example.com/blue.png"
			variantImages := scenario.name == "queue_variant_images" || collected && scenario.family
			if variantImages {
				f.Images = &[]collections.Image{{URL: sourceURL, Type: "main"}}
				(*f.Variants)[1].ImageURLs = []string{otherURL}
			}
			if managed || collected {
				f.WeightG, f.LengthCM, f.WidthCM, f.HeightCM = "150", "10", "15", "5"
				f.Pricing = &collections.ProductPricingState{Mode: "manual"}
			}
			fields, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if scenario.name == "published_snapshot_import" {
				if _, err = db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
                VALUES($1::uuid,'MLB','remote','MLB999',jsonb_build_object('id','MLB999','site_id','MLB','seller_id',$2::text,'partial',true,'title','Existing site title','category_id','MLB999','price',88,'available_quantity',3,'variations','[]'::jsonb))`, store, child); err != nil {
					t.Fatal(err)
				}
				// Even if import accidentally added an upstream call, the
				// fixture is bound to loopback, never the real marketplace.
				var calls atomic.Int32
				denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != http.MethodGet {
						t.Error("unexpected provider write during import")
					}
					http.Error(w, "fixture has no fresh source evidence", 404)
				}))
				s.apiURL, s.client = denied.URL, denied.Client()
				imported, e := s.ImportPublishedListingDraft(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "MLB999")
				denied.Close()
				if e != nil || !imported.Created || imported.ProductID == "" || calls.Load() < 1 || calls.Load() > publishedDraftMaxGET {
					t.Fatalf("local import %+v %v calls=%d", imported, e, calls.Load())
				}
				product = imported.ProductID
				replay, e := s.ImportPublishedListingDraft(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "MLB999")
				if e != nil || replay.Created || replay.ProductID != product {
					t.Fatal("active source replay", replay, e)
				}
				if _, e = db.Exec(ctx, "UPDATE app.own_products SET archived_at=now() WHERE owner_user_id=$1 AND id=$2", owner, product); e != nil {
					t.Fatal(e)
				}
				replay, e = s.ImportPublishedListingDraft(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, "MLB999")
				if !errors.Is(e, collections.ErrProductArchived) || replay.Created || replay.ProductID != product {
					t.Fatal("archived source replay", replay, e)
				}
				if _, e = db.Exec(ctx, "UPDATE app.own_products SET archived_at=NULL WHERE owner_user_id=$1 AND id=$2", owner, product); e != nil {
					t.Fatal(e)
				}

			} else if collected {
				box := &collections.Store{DB: db}
				images := []collections.ImageInput{{URL: sourceURL, Type: "main"}}
				var variants collections.Field[[]collections.VariantInput]
				if scenario.family {
					images = append(images, collections.ImageInput{URL: otherURL, Type: "additional"})
					variants = collections.Field[[]collections.VariantInput]{Present: true, Value: []collections.VariantInput{{Attributes: map[string]string{"Color": "Red"}}, {Attributes: map[string]string{"Color": "Blue"}}}}
					for i := range *f.Variants {
						(*f.Variants)[i].VariantID = ""
					}
				}
				source, _, e := box.Save(ctx, owner, collections.Input{Variants: variants, Platform: "amazon", Site: "US", SourceURL: "https://www.amazon.com/dp/B0G0000001", Status: "complete", Title: collections.Field[string]{Present: true, Value: "Unedited shirt"}, Images: collections.Field[[]collections.ImageInput]{Present: true, Value: images}})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() {
					if _, e := db.Exec(context.Background(), "DELETE FROM app.source_products WHERE id=$1 AND owner_user_id=$2", source.ID, owner); e != nil {
						t.Error(e)
					}
				})
				draft, e := box.SaveWorkingDraft(ctx, owner, source.ID, collections.WorkingDraftInput{Title: "Cotton shirt", Notes: "中文备注", ListingFields: &f})
				if e != nil {
					t.Fatal(e)
				}
				promoted, created, e := box.Promote(ctx, owner, source.ID, draft.Revision)
				if e != nil || !created {
					t.Fatal("promote", e)
				}
				product = promoted.ID
				if scenario.family {
					v := *promoted.ListingFields.Variants
					pictures = publicationPictures{v[0].VariantID: {"photo-red"}, v[1].VariantID: {"photo-blue"}}
				}
			} else if managed {
				scope := ListingScope{Site: "MLB", Logistic: "remote"}
				if _, e := db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details)
 VALUES($1,'MLB','remote','MLB12','{"id":"MLB12","seller_id":987654,"title":"Original","price":9,"thumbnail":"https://http2.mlstatic.com/red.jpg"}')`, store); e != nil {
					t.Fatal(e)
				}
				queued, e := s.enqueueCopyTask(ctx, owner, store, "aa000000-0000-4000-8000-000000000001", scope, "MLB12")
				if e != nil {
					t.Fatal(e)
				}
				task, e := s.claimCopyTask(ctx)
				if e != nil || task.ID != queued.ID {
					t.Fatal("claim", e)
				}
				row, _, e := s.listingScope(ctx, owner, store, scope)
				if e != nil {
					t.Fatal(e)
				}
				candidate := importProductCandidate{
					Source:  ImportSource{Key: ImportSourceKey{owner, parent, "up", "500"}},
					Product: collections.OwnProduct{SourcePlatform: "mercadolibre", SourceSite: "MLB", SourceURL: "https://produto.mercadolivre.com.br/MLB12", SourceTitle: "Original", Title: "Original", BulletPoints: []string{}, Variants: []collections.Variant{}, ListingFields: collections.ListingFields{Variants: &[]collections.ListingVariant{}}},
					Images:  []importImageSlot{{Variant: -1, URL: "https://http2.mlstatic.com/red.jpg"}},
					Review:  []importConversionIssue{{Code: "source_review", Variant: -1}},
				}
				product, e = s.completeCopyTask(ctx, task, row, candidate)
				if e != nil {
					t.Fatal("copy", e)
				}
			} else if err = db.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title,notes,listing_fields)
 VALUES($1::uuid,'amazon','US','https://example.invalid/product','source','saved','中文备注',$2::jsonb) RETURNING id::text`, owner, string(fields)).Scan(&product); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for _, query := range []string{
					`DELETE FROM app.cbt_publication_identities i USING app.cbt_publication_attempts a WHERE i.request_id=a.request_id AND a.own_product_id=$1::uuid`,
					`DELETE FROM app.cbt_publication_attempts WHERE own_product_id=$1::uuid`,
					`DELETE FROM app.cbt_publication_jobs WHERE own_product_id=$1::uuid`,
					`DELETE FROM app.cbt_publication_skips WHERE own_product_id=$1::uuid`,
					`DELETE FROM app.cbt_publication_inputs WHERE own_product_id=$1::uuid`,
					`DELETE FROM app.own_products WHERE id=$1::uuid`,
				} {
					if _, err := db.Exec(c, query, product); err != nil {
						t.Error(err)
					}
				}
			})
			if scenario.name == "published_snapshot_import" {
				var approvals, attempts int
				if err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.cbt_publication_inputs WHERE own_product_id=$1::uuid),
                (SELECT count(*) FROM app.cbt_publication_attempts WHERE own_product_id=$1::uuid)`, product).Scan(&approvals, &attempts); err != nil || approvals != 0 || attempts != 0 {
					t.Fatalf("import inherited target approval or attempt %d %d %v", approvals, attempts, err)
				}
			}
			img, err := json.Marshal(pictures)
			if err != nil {
				t.Fatal(err)
			}
			if managed || collected || variantImages {
				key := sourceURL
				revision := int64(1)
				if imported {
					if err = db.QueryRow(ctx, `INSERT INTO app.media_assets(owner_user_id,sha256,storage_profile,object_key,byte_size,content_type,width,height)
VALUES ($1::uuid,$2,'test','originals/'||$1::uuid::text||'/'||$2,100,'image/png',10,10) RETURNING id::text`, owner, strings.Repeat("c", 64)).Scan(&key); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if _, e := db.Exec(context.Background(), "DELETE FROM app.media_refs WHERE owner_user_id=$1 AND own_product_id=$2", owner, product); e != nil {
							t.Error(e)
						}
					})
					state, e := (&collections.Store{DB: db}).AttachCollectedImages(ctx, owner, product, revision, map[string][]string{"": {key}})
					if e != nil || !state.LocalReady {
						t.Fatalf("attach: %+v %v", state.Reasons, e)
					}
					revision = state.Revision
				}
				if managed {
					t.Cleanup(func() {
						for _, query := range []string{"DELETE FROM app.media_refs WHERE owner_user_id=$1", "DELETE FROM app.meli_copy_tasks WHERE owner_user_id=$1"} {
							if _, e := db.Exec(context.Background(), query, owner); e != nil {
								t.Error(e)
							}
						}
					})
					box := &collections.Store{DB: db}
					f.Variants = &[]collections.ListingVariant{}
					f.VariantIdentityVersion = 1
					edited, e := box.UpdateOwnProduct(ctx, owner, product, collections.OwnProductEdit{Title: "Cotton shirt", Notes: "中文备注", ListingFields: &f, ExpectedRevision: 1})
					if e != nil || !edited.ManagedCopyImages {
						t.Fatal("save copy", e)
					}
					revision = edited.Revision
					if err = db.QueryRow(ctx, `INSERT INTO app.media_assets(owner_user_id,sha256,storage_profile,object_key,byte_size,content_type,width,height)
 VALUES ($1::uuid,$2,'test','originals/'||$1::uuid::text||'/'||$2,100,'image/png',10,10) RETURNING id::text`, owner, strings.Repeat("b", 64)).Scan(&key); err != nil {
						t.Fatal(err)
					}
					replacement, e := box.EditCopyImages(ctx, owner, product, collections.CopyImageEdit{Action: "set_group", ExpectedRevision: revision, Slots: &[]collections.CopyImageSelection{{AssetID: key}}})
					if e != nil || len(replacement.Slots) != 1 || replacement.Slots[0].AssetID == nil || *replacement.Slots[0].AssetID != key {
						t.Fatal("replace copied image", e)
					}
					revision = replacement.Revision
				}
				receipt := reviewedUploads{owner: owner, product: product, store: store, site: "MLB", parent: parent, child: child, listingType: "gold_pro", revision: revision, until: time.Now().Add(time.Hour), bySource: map[string]string{key: "photo-red"}}
				if imported {
					stale := receipt
					stale.bySource = map[string]string{sourceURL: "photo-red"}
					if e := s.acceptReviewedUploads(ctx, stale); e == nil {
						t.Fatal("accepted stale source after import")
					}
				}
				if variantImages {
					if e := s.acceptReviewedUploads(ctx, receipt); !errors.Is(e, ErrPublicationNotReady) {
						t.Fatal("incomplete variant accepted", e)
					}
					receipt.bySource[otherURL] = "photo-blue"
				}
				if managed {
					if e := s.acceptReviewedUploads(ctx, receipt); !errors.Is(e, ErrPublicationNotReady) {
						t.Fatal("missing source review", e)
					}
					state, e := (&collections.Store{DB: db}).EditCopyImages(ctx, owner, product, collections.CopyImageEdit{Action: "confirm_review", ExpectedRevision: revision})
					if e != nil || !state.LocalReady {
						t.Fatal("review", state.Reasons, e)
					}
				}
				for _, change := range []func(*reviewedUploads){
					func(r *reviewedUploads) { r.child = "123" },
					func(r *reviewedUploads) { r.revision++ },
					func(r *reviewedUploads) { r.owner = store },
					func(r *reviewedUploads) { r.store = owner },
					func(r *reviewedUploads) { r.product = store },
					func(r *reviewedUploads) { r.until = time.Now().Add(-time.Hour) },
					func(r *reviewedUploads) { r.bySource = map[string]string{"wrong": "photo-red"} },
				} {
					bad := receipt
					change(&bad)
					if e := s.acceptReviewedUploads(ctx, bad); e == nil {
						t.Fatal("invalid receipt accepted")
					}
				}
				if managed || imported || scenario.name == "queue_variant_images" || scenario.name == "queue_collected" {
					testPictureGrant(t, s, db, receipt, true)
					testPictureGrant(t, s, db, receipt, false)
				} else if e := s.acceptReviewedUploads(ctx, receipt); e != nil {
					t.Fatal("valid handoff", e)
				}
				if e := s.acceptReviewedUploads(ctx, receipt); !errors.Is(e, ErrPublicationConflict) {
					t.Fatal("overwrite", e)
				}
				if collected && scenario.family {
					secondReceipt = receipt
					secondReceipt.child = "987655"
					secondReceipt.site = "MLM"
				}
				if managed || imported {
					for _, change := range []string{"image_review=NULL", `pictures_by_variant='{"single":["manual"]}'`, "approved_until=approved_until+interval '1 hour'"} {
						tx, e := db.Begin(ctx)
						if e != nil {
							t.Fatal(e)
						}
						if _, e = tx.Exec(ctx, "UPDATE app.cbt_publication_inputs SET "+change+" WHERE own_product_id=$1", product); e != nil {
							tx.Rollback(ctx)
							t.Fatal(e)
						}
						var exposed bool
						e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM app.cbt_reviewed_publication_inputs WHERE own_product_id=$1)", product).Scan(&exposed)
						tx.Rollback(ctx)
						if e != nil || exposed {
							t.Fatal("unreviewed copy offered", change, e)
						}
					}
				}
			} else if _, err = db.Exec(ctx, `INSERT INTO app.cbt_publication_inputs(owner_user_id,own_product_id,store_id,product_revision,site_id,
 parent_seller_id,site_seller_id,listing_type_id,pictures_by_variant,approved_until)
 VALUES($1::uuid,$2::uuid,$3::uuid,1,'MLB',$4,$5,'gold_pro',$6::jsonb,now()+interval '1 hour')`, owner, product, store, parent, child, string(img)); err != nil {
				t.Fatal(err)
			}
			box := &collections.Store{DB: db}
			p, err := box.GetOwnProduct(ctx, owner, product)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET nickname='Official publication store',display_name='巴西主店' WHERE id=$1::uuid`, store); err != nil {
				t.Fatal(err)
			}
			targets, err := s.PublicationTargets(ctx, owner, p)
			if err != nil || len(targets) != 1 || targets[0].ListingType != "gold_pro" || targets[0].StoreName != "巴西主店" {
				t.Fatalf("targets=%+v err=%v", targets, err)
			}

			const globalFamily = "9007199254740993"
			corrected := scenario.name == "job_corrected" || scenario.name == "multi_prohibited"
			skipped := scenario.name == "job_corrected" || scenario.name == "job_skipped" || scenario.name == "job_reselect"
			oneFailed := scenario.name == "single_site_failed" || scenario.name == "batch_failed"
			direct := scenario.name == "append_direct"
			allFailed := scenario.name == "multi_all_failed"
			var wrongSKU atomic.Bool
			var missingMapping, existsMapping atomic.Bool
			var recovered [3]atomic.Bool
			var mapped [3]atomic.Bool
			prohibited := scenario.name == "multi_prohibited" || skipped
			multi := strings.HasPrefix(scenario.name, "multi") && !prohibited
			var added atomic.Int32
			const siteFamily = "9007199254740995"
			var posts atomic.Int32
			var restrictionCase, restrictionCalls atomic.Int32
			var resolved, retryApproved atomic.Bool
			postStarted, release := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
					t.Error("missing scoped OAuth token")
				}
				if r.Method == http.MethodPost {
					if (oneFailed || allFailed) && (r.URL.Path == "/global/user-products/U1" || r.URL.Path == "/global/user-products/U2") {
						n := int(r.URL.Path[len(r.URL.Path)-1] - '0')
						body, _ := io.ReadAll(r.Body)
						if recovered[n].Swap(true) || bytes.Contains(body, []byte("MLM")) || bytes.Count(body, []byte("MLB")) != 1 {
							t.Error("duplicate or wrong site")
						}
						added.Add(1)
						fmt.Fprintf(w, `{"site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U%d","site_items":[{"site_id":"MLB","item_id":"MLB%d"}]}`, parent, n, n)
						return
					}
					if (direct || skipped) && (r.URL.Path == "/global/user-products/U1" || r.URL.Path == "/global/user-products/U2") {
						n := int(r.URL.Path[len(r.URL.Path)-1] - '0')
						body, _ := io.ReadAll(r.Body)
						if mapped[n].Swap(true) || bytes.Contains(body, []byte("MLB")) || !bytes.Contains(body, []byte("MLM")) {
							t.Error("wrong skipped retry")
						}
						added.Add(1)
						fmt.Fprintf(w, `{"site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U%d","site_items":[{"site_id":"MLM","item_id":"MLM%d"}]}`, parent, n, n)
						return
					}
					if multi && r.URL.Path == "/global/user-products/U1" {
						b, _ := io.ReadAll(r.Body)
						if added.Add(1) != 1 || bytes.Contains(b, []byte("MLB")) || bytes.Count(b, []byte("MLM")) != 1 || !bytes.Contains(b, []byte(`"net_proceeds":25.125`)) {
							t.Errorf("bad retry %s", b)
						}
						if scenario.name == "multi_unknown" || scenario.name == "multi_job_unknown" {
							http.Error(w, "unknown", 500)
							return
						}
						if scenario.name == "multi_body_rejected" {
							w.Header().Set("Content-Type", "application/json")
							w.WriteHeader(400)
							fmt.Fprint(w, `{"error":"body.invalid_fields","status":400,"message":"invalid request","cause":[]}`)
							return
						}
						if scenario.name == "multi_rejected" {
							fmt.Fprintf(w, `{"site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U1","site_items":[{"site_id":"MLM","error":{"status":400,"error":"validation_error"}}]}`, parent)
							return
						}
						fmt.Fprintf(w, `{"site_id":"CBT","seller_id":%s,"siteless_user_product_id":"U1","site_items":[{"site_id":"MLM","item_id":"MLM1"}]}`, parent)
						return
					}
					post := posts.Add(1)
					if post != 1 && !(post == 2 && corrected && resolved.Load()) && !(post == 2 && scenario.rejectedRetry && retryApproved.Load()) {
						t.Error("duplicate official POST")
						http.Error(w, "duplicate", 500)
						return
					}
					want := publication.SinglePath
					if scenario.family {
						want = publication.FamilyPath
					}
					if r.URL.Path != want {
						t.Errorf("unexpected POST path %s", r.URL.Path)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
					if scenario.name == "single_queue" && !bytes.Contains(body, []byte(`"sale_terms":[{"value_id":"2230280","id":"WARRANTY_TYPE"},{"id":"WARRANTY_TIME","value_name":"90 days"}]`)) {
						t.Errorf("queued warranty absent from create: %s", body)
					}
					if corrected && post == 2 {
						if bytes.Contains(body, []byte("MLB")) || bytes.Count(body, []byte(`"site_id":"MLM"`)) != 2 || bytes.Count(body, []byte("CBT888")) != 2 {
							t.Errorf("wrong corrected request %s", body)
						}
						w.WriteHeader(http.StatusCreated)
						fmt.Fprintf(w, `[{"seller_id":%s,"site_id":"CBT","siteless_user_product_id":"U11","siteless_family_id":777,"site_items":[{"item_id":"MLM1","site_id":"MLM","seller_id":987655,"logistic_type":"remote"}]},{"seller_id":%s,"site_id":"CBT","siteless_user_product_id":"U12","siteless_family_id":777,"site_items":[{"item_id":"MLM2","site_id":"MLM","seller_id":987655,"logistic_type":"remote"}]}]`, parent, parent)
						return
					}
					if (prohibited || scenario.name == "batch") && (bytes.Contains(body, []byte("MLM")) || bytes.Contains(body, []byte("MLC")) || bytes.Count(body, []byte(`"site_id":"MLB"`)) != 2) {
						t.Errorf("skipped site sent: %s", body)
					}
					if managed && (!bytes.Contains(body, []byte(`"family_name":"Cotton shirt"`)) || bytes.Contains(body, []byte("Original"))) {
						t.Errorf("copy did not use edited title: %s", body)
					}
					if variantImages && (!bytes.Contains(body, []byte(`"id":"photo-blue"`)) || bytes.Contains(body, []byte("example.com"))) {
						t.Error("incorrect target picture mapping")
					}
					if multi && bytes.Count(body, []byte(`"site_id":"MLM"`)) != 2 {
						t.Errorf("missing destination %s", body)
					}
					var persisted []byte
					var digest, state, mode string
					var variants int
					err = db.QueryRow(r.Context(), `SELECT payload,encode(payload_sha256,'hex'),state,title_mode,
 (SELECT count(*) FROM app.cbt_publication_identities i WHERE i.request_id=a.request_id)
 FROM app.cbt_publication_attempts a WHERE request_id=$1::uuid`, r.Header.Get("X-Request-ID")).Scan(&persisted, &digest, &state, &mode, &variants)
					if err != nil || state != "submitting" || mode != string(scenario.mode) || !bytes.Equal(persisted, body) ||
						digest != (publication.Prepared{Body: body}).PayloadSHA256() || variants != len(pictures) {
						t.Errorf("intent not durable before POST: %s %s %d %v", state, mode, variants, err)
					}
					if scenario.name == "family_rules" {
						for _, expected := range []string{`"available_quantity":0`, `"family_name":"Summer Linen shirt"`, `"name":"TestBrand"`, `"plain_text":"Linen.\nDry flat"`, `"plain_text":"Info\nDe algodão."`} {
							if bytes.Count(body, []byte(expected)) != 2 {
								t.Errorf("missing variant override %s: %s", expected, body)
							}
						}
					}
					if strings.Contains(string(body), "AI_REFERENCE_ONLY_SENTINEL") || strings.Contains(string(body), "bullet_points") || strings.Contains(string(body), "ignore-me") || strings.Contains(string(body), "root-only") || strings.Contains(string(body), "99.99") || strings.Contains(string(body), "辅助说明") || strings.Contains(string(body), "中文备注") ||
						!strings.Contains(string(body), `"global_net_proceeds":25.125`) || !strings.Contains(string(body), `"name":"10 mL"`) ||
						!strings.Contains(string(body), `"listing_type_id":"gold_pro"`) || !strings.Contains(string(body), `"id":"photo-red"`) ||
						(strings.Contains(string(body), `Camisa de algodão"`) != (scenario.mode == publication.Localized)) {
						t.Errorf("unexpected wire payload: %s", body)
					}
					if post == 1 {
						close(postStarted)
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
					}
					if scenario.timedOut {
						// The request reached the platform; delay the reply beyond the HTTP
						// deadline. A timeout is not evidence that no listing was created.
						<-r.Context().Done()
						return
					}
					if post == 1 && scenario.transient != 0 {
						w.Header().Set("Retry-After", "120")
						w.WriteHeader(scenario.transient)
						fmt.Fprint(w, `{"error":"validation_error"}`)
						return
					}
					if post == 1 && scenario.globalRejected {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprint(w, `{"error":"body.required_fields","status":400,"message":"Missing fields","cause":[]}`)
						return
					}
					if post == 1 && (scenario.name == "confirmed_absent" || scenario.rejectedRetry) {
						w.WriteHeader(http.StatusBadRequest)
						fmt.Fprint(w, `{"error":"validation_error","message":"private response","cause":[{"type":"warning","code":"item.title.empty"},{"type":"error","code":"item.price.below_minimum"}]}`)
						return
					}
					if scenario.lost && post == 1 {
						conn, _, err := w.(http.Hijacker).Hijack()
						if err != nil {
							t.Error(err)
							return
						}
						_ = conn.Close()
						return
					}
					hint := func(n int, site bool) string {
						dest := ""
						if site {
							dest = fmt.Sprintf(`{"item_id":"MLB%d","site_id":"MLB","seller_id":%s,"user_product_id":"MLBU%d","logistic_type":"remote"}`, n, child, n)
						}
						if oneFailed || allFailed {
							dest = fmt.Sprintf(`{"site_id":"MLB","logistic_type":"remote","seller_id":%s,"error":{"error":"validation_error","status":400,"cause":[{"type":"warning","code":"item.title.empty"},{"type":"error","code":"item.invalid"}]}}`, child)
						}
						if multi {
							if n == 1 || allFailed {
								dest += `,{"site_id":"MLM","logistic_type":"remote","seller_id":987655,"error":{"error":"validation_error","status":400,"cause":[{"type":"warning","code":"item.title.empty"},{"type":"error","code":"item.invalid"}]}}`
							} else {
								dest += `,{"site_id":"MLM","logistic_type":"remote","seller_id":987655,"item_id":"MLM2","user_product_id":"MLMU2"}`
							}
						}
						return fmt.Sprintf(`{"seller_id":%s,"site_id":"CBT","siteless_user_product_id":"U%d","siteless_family_id":%s,"site_items":[%s]}`, parent, n, globalFamily, dest)
					}
					w.WriteHeader(http.StatusCreated)
					if scenario.family {
						fmt.Fprintf(w, "[%s,%s]", hint(2, !scenario.partial), hint(1, true))
						return
					}
					fmt.Fprint(w, hint(1, true))
					return
				}
				if r.URL.Query().Get("search_type") == "scan" {
					seller, site := child, "MLB"
					if r.URL.Path == "/marketplace/users/987655/items/search" {
						seller, site = "987655", "MLM"
					}
					if r.Method != http.MethodGet || r.URL.Path != "/marketplace/users/"+seller+"/items/search" {
						t.Error("unexpected scan")
					}
					if r.URL.Query().Get("scroll_id") == "next-"+site {
						fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"limit":50,"total":%d}}`, seller, len(pictures))
						return
					}
					ids := []string{}
					if r.URL.Query().Get("scroll_id") != "" {
						t.Error("unexpected scan cursor")
					}
					for i := 1; i <= len(pictures); i++ {
						ids = append(ids, fmt.Sprintf("%s%d", site, i))
					}
					json.NewEncoder(w).Encode(map[string]any{"seller_id": json.Number(seller), "results": ids, "scroll_id": "next-" + site, "paging": map[string]int{"limit": 50, "total": len(pictures)}})
					return
				}
				category := category
				if corrected && resolved.Load() {
					category = "CBT888"
				}
				switch r.URL.Path {
				case "/user-products/U11", "/user-products/U12":
					n := r.URL.Path[len(r.URL.Path)-1:]
					fmt.Fprintf(w, `{"id":"U1%s","user_id":%s,"family_id":777,"attributes":[{"id":"SELLER_SKU","values":[{"name":%q}]}]}`, n, parent, map[string]string{"1": "RED", "2": "BLUE"}[n])
				case "/marketplace/user-products/U11/mapping", "/marketplace/user-products/U12/mapping":
					n := strings.Split(r.URL.Path, "/")[3][2:]
					fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U1%s","site_items":[{"item_id":"MLM%s","site_id":"MLM","logistic_type":"remote"}]}]`, parent, n, n)
				case "/sites/CBT/user-products-families/777":
					fmt.Fprintf(w, `{"family_id":777,"user_id":%s,"user_products_ids":["U11","U12"]}`, parent)
				case "/marketplace/users/987655/items/search":
					fmt.Fprint(w, `{"seller_id":987655,"results":["MLM123"],"paging":{"total":1}}`)
				case "/marketplace/users/" + child + "/items/search":
					if r.Method != "GET" || r.URL.Query().Get("seller_sku") == "" {
						t.Error("missing exact seller SKU")
					}
					if scenario.transient == 500 {
						w.WriteHeader(504)
						return
					}
					if scenario.transient == 429 {
						w.WriteHeader(429)
						return
					}
					fmt.Fprintf(w, `{"seller_id":%s,"results":[],"paging":{"total":0}}`, child)
				case "/users/me":
					fmt.Fprintf(w, `{"id":%s,"site_id":"CBT","status":{"sell":{"allow":true}}}`, parent)
				case "/users/" + parent:
					fmt.Fprint(w, `{"tags":["user_product_seller"]}`)
				case "/marketplace/users/" + parent:
					model := "CBT CN International Drop Shipping"
					if restrictionCase.Load() == 7 {
						model = ""
					}
					if direct || multi || prohibited {
						fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","marketplaces":[{"user_id":987655,"site_id":"MLM","logistic_type":"remote","business_model":"CBT CN International Drop Shipping","pricing_model":"net_proceeds","user_product":true},{"user_id":%s,"site_id":"MLB","logistic_type":"remote","business_model":%q,"pricing_model":"net_proceeds","user_product":true}]}`, parent, child, model)
					} else {
						fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","marketplaces":[{"user_id":%s,"site_id":"MLB","logistic_type":"remote","business_model":%q,"pricing_model":"net_proceeds","user_product":true}]}`, parent, child, model)
					}
				case "/categories/prohibited":
					restrictionCalls.Add(1)
					if r.Method != http.MethodGet || r.URL.RawQuery != "category_id="+category {
						t.Errorf("unexpected category request %s %s", r.Method, r.URL.String())
					}
					state, returnedCategory := "allowed", category
					switch restrictionCase.Load() {
					case 1:
						state = "prohibited"
					case 2:
						returnedCategory = "CBT999"
					case 3:
						fmt.Fprintf(w, `{"category":{"id":%q},"restrictions":[]}`, category)
						return
					case 4:
						http.Error(w, "denied", 403)
						return
					case 5:
						w.Header().Set("Retry-After", "30")
						http.Error(w, "limited", 429)
						return
					case 6:
						state = "future_unknown"
					}
					if direct || multi || (skipped || corrected) && resolved.Load() {
						fmt.Fprintf(w, `{"category":{"id":%q},"restrictions":[{"business_model":"CBT CN International Drop Shipping","logistic_type":"remote","sites":[{"site_id":"MLB","status":%q},{"site_id":"MLM","status":"allowed"}]}]}`, returnedCategory, state)
					} else {
						fmt.Fprintf(w, `{"category":{"id":%q},"restrictions":[{"business_model":"CBT CN International Drop Shipping","logistic_type":"remote","sites":[{"site_id":"MLB","status":%q},{"site_id":"MLM","status":"prohibited"}]}]}`, returnedCategory, state)
					}
				case "/categories/" + category:
					limit := 60
					if scenario.name == "queue_copy_limit" {
						limit = 20
					}
					if strings.HasPrefix(scenario.name, "queue_family_limit_") {
						limit = 255 // a permissive category does not relax ERP's 60-rune cap.
					}
					if scenario.name == "queue_wrong_category" {
						category = "CBT999"
					}
					if scenario.name == "queue_missing_limit" {
						limit = 0
					}
					fmt.Fprintf(w, `{"id":%q,"settings":{"max_title_length":%d,"max_description_length":50000}}`, category, limit)
				case "/categories/" + category + "/technical_specs/input":
					fmt.Fprint(w, `{"groups":[{"components":[{"component":"TEXT","attributes":[{"id":"UNIT_VOLUME","tags":["required"]}]}]}]}`)
				case "/categories/" + category + "/attributes":
					fmt.Fprint(w, `[
 {"id":"ITEM_CONDITION","value_type":"list","tags":{"required":true},"values":[{"id":"2230284","name":"New"}]},
 {"id":"BRAND","value_type":"string","hierarchy":"PARENT_PK"},
 {"id":"COLOR","value_type":"list","hierarchy":"CHILD_PK","values":[{"id":"1","name":"Red"},{"id":"2","name":"Blue"}]},
 {"id":"PACKAGE_WEIGHT","value_type":"number_unit","default_unit":"g","allowed_units":[{"id":"g"}]},
 {"id":"PACKAGE_LENGTH","value_type":"number_unit","default_unit":"cm","allowed_units":[{"id":"cm"}]},
 {"id":"PACKAGE_HEIGHT","value_type":"number_unit","default_unit":"cm","allowed_units":[{"id":"cm"}]},
 {"id":"PACKAGE_WIDTH","value_type":"number_unit","default_unit":"cm","allowed_units":[{"id":"cm"}]},
 {"id":"UNIT_VOLUME","value_type":"number_unit","allowed_units":[{"id":"mL"}]}]`)
				case "/marketplace/users/cap":
					if direct || multi || prohibited {
						fmt.Fprintf(w, `[{"user_id":987655,"site_id":"MLM","logistic_type":"remote","quota":10,"total_items":1},{"user_id":%s,"site_id":"MLB","logistic_type":"remote","quota":10,"total_items":1}]`, child)
					} else {
						fmt.Fprintf(w, `[{"user_id":%s,"site_id":"MLB","logistic_type":"remote","quota":10,"total_items":1}]`, child)
					}
				case "/user-products/U1", "/user-products/U2":
					if r.Header.Get("X-API-Version") != "2" {
						t.Error("missing UP API version")
					}
					n := r.URL.Path[len(r.URL.Path)-1:]
					sku := "RED"
					if !scenario.family && wrongSKU.Load() {
						sku = "OTHER"
					}
					if n == "2" {
						sku = "BLUE"
						if wrongSKU.Load() {
							sku = "RED"
						}
					}
					fmt.Fprintf(w, `{"id":"U%s","user_id":%s,"family_id":%s,"attributes":[{"id":"SELLER_SKU","values":[{"name":%q}]}]}`, n, parent, globalFamily, sku)
				case "/marketplace/user-products/U1/mapping", "/marketplace/user-products/U2/mapping":
					n := strings.Split(r.URL.Path, "/")[3][1:]
					if missingMapping.Load() {
						fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s"}]`, parent, n)
						return
					}
					if !existsMapping.Load() && (oneFailed || allFailed) && !recovered[n[0]-'0'].Load() {
						fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s","site_items":[]}]`, parent, n)
						return
					}
					extra := ""
					if (direct || skipped) && mapped[n[0]-'0'].Load() || multi && !allFailed && (n == "2" || (scenario.name == "multi" || scenario.name == "multi_job") && added.Load() > 0) {
						extra = fmt.Sprintf(`{"item_id":"MLM%s","site_id":"MLM","logistic_type":"remote"},`, n)
					}
					fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U%s","site_items":[%s{"item_id":"MLB%s","site_id":"MLB","logistic_type":"remote"}]}]`, parent, n, extra, n)
				case "/marketplace/items/MLM1", "/marketplace/items/MLM2":
					n := r.URL.Path[len(r.URL.Path)-1:]
					fmt.Fprintf(w, `{"id":"MLM%s","title":"Cotton shirt","status":"active","seller_id":987655,"site_id":"MLM","user_logistic_type":"remote","user_product_id":"MLMU%s","family_id":555}`, n, n)
				case "/user-products/MLMU1", "/user-products/MLMU2":
					fmt.Fprintf(w, `{"id":"MLMU%s","user_id":987655,"family_id":555,"family_name":"Automatic translation"}`, r.URL.Path[len(r.URL.Path)-1:])
				case "/sites/MLM/user-products-families/555":
					fmt.Fprint(w, `{"family_id":555,"user_id":987655,"user_products_ids":["MLMU1","MLMU2"]}`)
				case "/marketplace/items/MLB1", "/marketplace/items/MLB2":
					n := r.URL.Path[len(r.URL.Path)-1:]
					seller := child
					if scenario.partial && n == "2" && !resolved.Load() {
						seller = "8000"
					}
					fmt.Fprintf(w, `{"id":"MLB%s","title":"Cotton shirt","status":"active","seller_id":%s,"site_id":"MLB","user_logistic_type":"remote","user_product_id":"MLBU%s","family_id":%s}`, n, seller, n, siteFamily)
				case "/user-products/MLBU1", "/user-products/MLBU2":
					n := r.URL.Path[len(r.URL.Path)-1:]
					title := "Automatic translation"
					if scenario.mode == publication.Localized && resolved.Load() {
						title = "Camisa de algodão"
						if scenario.name == "family_rules" {
							title = "Summer " + title
						}
					}
					fmt.Fprintf(w, `{"id":"MLBU%s","user_id":%s,"family_id":%s,"family_name":%q}`, n, child, siteFamily, title)
				case "/sites/CBT/user-products-families/" + globalFamily:
					fmt.Fprintf(w, `{"family_id":%s,"user_id":%s,"user_products_ids":["U1","U2"]}`, globalFamily, parent)
				case "/sites/MLB/user-products-families/" + siteFamily:
					fmt.Fprintf(w, `{"family_id":%s,"user_id":%s,"user_products_ids":["MLBU1","MLBU2"]}`, siteFamily, child)
				default:
					t.Errorf("unexpected GET %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			s.apiURL, s.client = server.URL, server.Client()
			receipt := &mockRetryReceipt{RoundTripper: s.client.Transport}
			if scenario.transient != 0 {
				s.client.Transport = receipt
			}
			if scenario.timedOut {
				s.client.Timeout = 2 * time.Second
			}
			in := PublicationConfirmation{StoreID: store, Site: "MLB", Revision: p.Revision, TitleMode: scenario.mode}
			if scenario.name == "family_rules" {
				change := StorePublicationRules{Rules: &PublicationCopyRules{
					Title:      PublicationAffixes{Prefix: "Summer", PrefixOn: true},
					English:    PublicationAffixes{Suffix: "Dry flat", SuffixOn: true},
					Portuguese: PublicationAffixes{Prefix: "Info", PrefixOn: true},
					Replace:    true, Find: "Cotton", With: "Linen",
				}}
				saved, e := s.PublicationRules(ctx, owner, store, &change)
				if e != nil || saved.Revision != 1 {
					t.Fatalf("save rules: %v %v", saved, e)
				}
				if _, e = s.PublicationRules(ctx, owner, store, &change); !errors.Is(e, ErrPublicationConflict) {
					t.Fatal("stale save accepted")
				}
				if _, e = s.PublicationRules(ctx, store, store, nil); !errors.Is(e, ErrPublicationConflict) {
					t.Fatal("other owner read rules")
				}
				var staleRules PublicationInputError
				if _, e = s.SubmitPublication(ctx, owner, p, in); !errors.As(e, &staleRules) || posts.Load() != 0 {
					t.Fatal("stale submit accepted")
				}
				stock, brand := 0, "TestBrand"
				in.Stock, in.Brand, in.RulesRevision = &stock, &brand, saved.Revision
			}
			if scenario.name == "published_snapshot_import" {
				// The synthetic approval below is a test-only prerequisite
				// of the ordinary publication service, not imported authority.
				// Missing fields must still reject before create reservation.
				if p.PublishedListingSource == nil || p.PublishedListingSource.ListingID != "MLB999" || p.ListingFields.Titles.Preferred() != "" {
					t.Fatalf("import source/projection missing: %+v", p)
				}
				var invalid PublicationInputError
				if _, err = s.SubmitPublication(ctx, owner, p, in); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "缺少英文商品标题") || !strings.Contains(err.Error(), "缺少类目") {
					t.Fatalf("incomplete imported draft not rejected with specific reasons: %v", err)
				}
				var attempts int
				if err = db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_attempts WHERE own_product_id=$1::uuid`, product).Scan(&attempts); err != nil || attempts != 0 || posts.Load() != 0 {
					t.Fatalf("incomplete draft reserved or POSTed %d %d %v", attempts, posts.Load(), err)
				}
				// Fill the same draft via the real CAS-protected product edit
				// path. Require an independent handoff for the newly saved revision.
				f.Images = &[]collections.Image{{URL: sourceURL, Type: "main"}}
				variants := []collections.ListingVariant{}
				f.Variants = &variants
				f.VariantIdentityVersion = 1
				f.Pricing = &collections.ProductPricingState{Mode: "manual"}
				p, err = box.UpdateOwnProduct(ctx, owner, product, collections.OwnProductEdit{
					Title: f.Titles.English, Notes: "中文备注", ListingFields: &f, ExpectedRevision: p.Revision,
				})
				if err != nil || p.ID != product || p.Revision != 2 || p.PublishedListingSource == nil || p.PublishedListingSource.ListingID != "MLB999" {
					t.Fatalf("saved same imported draft %+v %v", p, err)
				}
				if list, e := s.PublicationTargets(ctx, owner, p); e != nil || len(list) != 0 {
					t.Fatal("revision inherited approval", list, e)
				}
				if err = s.acceptReviewedUploads(ctx, reviewedUploads{owner: owner, product: product, store: store, site: "MLB", parent: parent, child: child, listingType: "gold_pro", revision: p.Revision, until: time.Now().Add(time.Hour), bySource: map[string]string{sourceURL: "photo-red"}}); err != nil {
					t.Fatal(err)
				}
				in.Revision = p.Revision
			}
			if scenario.name == "single_auto" {
				for _, gate := range []struct {
					setting string
					block   bool
					want    error
				}{{"read_only", true, ErrStoreReadOnly}, {"publication", false, ErrStorePublicationDisabled}} {
					if _, err := s.SetStoreOperationPreference(ctx, owner, store, gate.setting, gate.block); err != nil {
						t.Fatal(err)
					}
					targets, err := s.PublicationTargets(ctx, owner, p)
					if err != nil || len(targets) != 0 {
						t.Fatalf("protected target still offered: %+v %v", targets, err)
					}
					if _, err := s.SubmitPublication(ctx, owner, p, in); !errors.Is(err, gate.want) || posts.Load() != 0 {
						t.Fatalf("protected publication: %v posts=%d", err, posts.Load())
					}
					if _, err := s.SetStoreOperationPreference(ctx, owner, store, gate.setting, !gate.block); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := s.SubmitPublication(ctx, owner, p, PublicationConfirmation{StoreID: store, Site: "MLB", Revision: p.Revision + 1, TitleMode: scenario.mode}); !errors.Is(err, ErrPublicationConflict) {
				t.Fatalf("stale revision: %v", err)
			}
			if _, err := s.SubmitPublication(ctx, owner, p, PublicationConfirmation{StoreID: store, Site: "MLM", Revision: p.Revision, TitleMode: scenario.mode}); !errors.Is(err, ErrPublicationNotReady) {
				t.Fatalf("unapproved site: %v", err)
			}
			checkSync := func(sites ...string) {
				t.Helper()
				selection := []collections.ProductSelection{{ID: product, Revision: p.Revision}}
				if e := box.SetProductArchive(ctx, owner, selection, true); e != nil {
					t.Fatal(e)
				}
				find := func(synced bool) {
					t.Helper()
					for _, site := range sites {
						for i := 1; i <= len(pictures); i++ {
							id := fmt.Sprintf("%s%d", site, i)
							page, e := s.SearchPublished(ctx, owner, store, ListingScope{Site: site, Logistic: "remote"}, 0, id, true)
							var item listingDetail
							if e != nil || len(page.Items) != 1 || json.Unmarshal(page.Items[0], &item) != nil || item.ID != id || item.UserProduct == nil || *item.UserProduct != fmt.Sprintf("%sU%d", site, i) || synced && (page.SyncedAt == nil || item.Title == nil || *item.Title != "Cotton shirt") {
								t.Fatalf("listing %s after sync=%t: %+v %v", id, synced, item, e)
							}
						}
					}
				}
				find(false)
				s.cfg.ListingTasksEnabled = true
				s.listingWorkerRequests = newListingWorkerRequestGate(time.Millisecond, 1)
				run, e := s.StartListingInitialization(ctx, owner, store)
				if e != nil {
					t.Fatal(e)
				}
				if e = s.runListingTaskStep(ctx); e != nil {
					t.Fatal(e)
				}
				checkpoint, e := s.GetListingInitializationStatus(ctx, owner, store)
				if e != nil || checkpoint.Discovered != len(pictures) || checkpoint.Processed != 0 {
					t.Fatalf("first scan checkpoint %+v %v", checkpoint, e)
				}
				if resumed, e := s.ResumeListingInitialization(ctx, owner, store); e != nil || resumed != run {
					t.Fatal("lost scan checkpoint", resumed, e)
				}
				for range 11 {
					if e = s.runListingTaskStep(ctx); e != nil {
						t.Fatal(e)
					}
				}
				status, e := s.GetListingInitializationStatus(ctx, owner, store)
				if e != nil || status.ID != run || status.State != "completed" || status.Saved != len(sites)*len(pictures) {
					t.Fatalf("sync %+v %v", status, e)
				}
				selection[0].Revision++
				if e = box.SetProductArchive(ctx, owner, selection, false); e != nil {
					t.Fatal(e)
				}
				find(true)
				restored, e := box.GetOwnProduct(ctx, owner, product)
				if e != nil || restored.Revision != p.Revision+2 {
					t.Fatal("restore", e)
				}
				var again PublicationBatch
				if e = json.Unmarshal([]byte(fmt.Sprintf(`{"batch_id":%q,"settings":{"store_id":%q,"site_ids":["MLB"],"title_mode":"platform_auto"},"items":[{"product_id":%q,"expected_revision":%d}]}`, owner, store, product, restored.Revision)), &again); e != nil {
					t.Fatal(e)
				}
				again.Settings.Sites = sites
				if e = s.QueuePublication(ctx, owner, &again); !errors.Is(e, ErrPublicationAlreadyListed) || posts.Load() != 1 {
					t.Fatal("restored product offered again", e)
				}
				if managed {
					var unchanged bool
					if e = db.QueryRow(ctx, `SELECT details='{"id":"MLB12","seller_id":987654,"title":"Original","price":9,"thumbnail":"https://http2.mlstatic.com/red.jpg"}'::jsonb FROM app.meli_published_listings WHERE store_id=$1 AND listing_id='MLB12'`, store).Scan(&unchanged); e != nil || !unchanged {
						t.Fatal("source changed", e)
					}
				}
			}
			recoverRejected := func(failed PublicationRecord) {
				if failed.Guidance != "retry_destination_only" || failed.Site != "MLB" {
					t.Fatalf("not eligible %+v", failed)
				}
				wrongSKU.Store(true)
				if _, e := s.RetryPublicationSite(ctx, owner, p, store, "MLB", failed.RequestID, 0); e == nil || added.Load() != 0 {
					t.Fatal("ambiguous identity sent")
				}
				wrongSKU.Store(false)
				for _, flag := range []*atomic.Bool{&missingMapping, &existsMapping} {
					flag.Store(true)
					if _, e := s.RetryPublicationSite(ctx, owner, p, store, "MLB", failed.RequestID, 0); e == nil || added.Load() != 0 {
						t.Fatal("missing or existing mapping sent")
					}
					flag.Store(false)
				}
				type outcome struct {
					res PublicationResult
					err error
				}
				results := make(chan outcome, 2)
				for range 2 {
					go func() {
						res, e := s.RetryPublicationSite(ctx, owner, p, store, "MLB", failed.RequestID, 0)
						results <- outcome{res, e}
					}()
				}
				first, second := <-results, <-results
				if first.err != nil {
					first, second = second, first
				}
				if second.err == nil {
					t.Fatal("concurrent retry accepted twice")
				}
				got, e := first.res, first.err
				if e != nil || got.State != "success" || int(added.Load()) != len(pictures) || posts.Load() != 1 {
					t.Fatalf("recover %+v %v added=%d", got, e, added.Load())
				}
				if _, e = s.RetryPublicationSite(ctx, owner, p, store, "MLB", failed.RequestID, 0); e == nil || int(added.Load()) != len(pictures) {
					t.Fatal("retry replayed")
				}
			}
			if scenario.name == "single_queue" || strings.HasPrefix(scenario.name, "queue_") {
				close(release)
				s.cfg.PublicationWorkerEnabled = true
				var b PublicationBatch
				if err := json.Unmarshal([]byte(fmt.Sprintf(`{"batch_id":%q,"settings":{"store_id":%q,"site_ids":["MLB"],"title_mode":%q,"warranty":{"type":"seller","days":90}},"items":[{"product_id":%q,"expected_revision":1}]}`, product, store, scenario.mode, product)), &b); err != nil {
					t.Fatal(err)
				}
				b.Items[0].Revision = p.Revision
				if scenario.name == "queue_copy_limit" || strings.HasPrefix(scenario.name, "queue_family_limit_") {
					prefix := "Summer"
					if strings.HasPrefix(scenario.name, "queue_family_limit_") {
						prefix = strings.Repeat("x", 60)
					}
					settings := StorePublicationRules{Rules: &PublicationCopyRules{Title: PublicationAffixes{PrefixOn: true, Prefix: prefix}}}
					saved, e := s.PublicationRules(ctx, owner, store, &settings)
					if e != nil {
						t.Fatal(e)
					}
					b.Settings.RulesRevision = saved.Revision
				}
				request, cancelRequest := context.WithCancel(ctx)
				err := s.QueuePublication(request, owner, &b)
				cancelRequest()
				if err != nil || posts.Load() != 0 {
					t.Fatalf("enqueue made a platform call or failed: %v", err)
				}
				if e := box.SetProductArchive(ctx, owner, []collections.ProductSelection{{ID: product, Revision: p.Revision}}, true); !errors.Is(e, collections.ErrProductBusy) {
					t.Fatal("archived queued product", e)
				}
				if targets, err := s.PublicationTargets(ctx, owner, p); err != nil || len(targets) != 0 {
					t.Fatalf("queued target still offered: %+v %v", targets, err)
				}
				if scenario.name == "single_queue" {
					if _, e := s.SubmitPublication(ctx, owner, p, in); !errors.Is(e, ErrPublicationConflict) || posts.Load() != 0 {
						t.Fatalf("direct create raced queued job: %v", e)
					}
				}
				if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET lease=gen_random_uuid(),lease_until=now()-interval '1 minute' WHERE batch_id=$1`, b.ID); err != nil {
					t.Fatal(err)
				}
				for attempt := range 2 {
					ok, err := s.runPublicationJob(ctx)
					if err != nil || !ok {
						t.Fatalf("resume: %v %v", ok, err)
					}
					if scenario.name == "queue_wrong_category" || scenario.name == "queue_missing_limit" {
						rows, err := s.PublicationHistory(ctx, owner, "", "failed", 0)
						if err != nil || len(rows) != 1 || !strings.Contains(rows[0].SkipReason, "无法读取平台类目") || posts.Load() != 0 {
							t.Fatalf("wrong or incomplete category accepted: %+v %v", rows, err)
						}
						return
					}
					if scenario.name == "queue_copy_limit" || strings.HasPrefix(scenario.name, "queue_family_limit_") {
						rows, err := s.PublicationHistory(ctx, owner, "", "failed", 0)
						want := "站点标题已达 24 字，最多 20 字"
						if strings.HasPrefix(scenario.name, "queue_family_limit_") {
							want = "最多 60 字"
						}
						if err != nil || len(rows) != 1 || !strings.Contains(rows[0].SkipReason, want) || posts.Load() != 0 {
							t.Fatalf("copy-limit history: %+v %v, posts=%d", rows, err, posts.Load())
						}
						return
					}
					if attempt == 1 {
						break
					}
					if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=false,lease_until=now()-interval '1 minute' WHERE batch_id=$1`, b.ID); err != nil {
						t.Fatal(err)
					}
				}
				jobs, err := s.PublicationJobs(ctx, owner, 0)
				if err != nil || len(jobs) != 1 || jobs[0].State != "success" || posts.Load() != 1 {
					t.Fatalf("resumed queue: %+v %v posts=%d", jobs, err, posts.Load())
				}
				if collected || managed {
					checkSync("MLB")
				}
				return
			}
			if scenario.name == "single_site_failed" {
				close(release)
				got, e := s.SubmitPublication(ctx, owner, p, in)
				if e != nil || got.State != "site_failed" {
					t.Fatalf("single initial %+v %v", got, e)
				}
				failed, e := s.PublicationHistory(ctx, owner, "", "site_failed", 0)
				if e != nil || len(failed) != 1 || !failed[0].SingleSiteFailure {
					t.Fatalf("single record %+v %v", failed, e)
				}
				recoverRejected(failed[0])
				return
			}
			if oneFailed {
				close(release)
				in.AllowPartial = true
				in.Sites = []string{"MLB", "MLC"}
				got, e := s.SubmitPublication(ctx, owner, p, in)
				if e != nil || len(got.Results) != 2 || got.Results[0].State != "site_failed" || got.Results[1].State != "not_submitted" || posts.Load() != 1 {
					t.Fatalf("one destination failed %+v %v", got, e)
				}
				failed, e := s.PublicationHistory(ctx, owner, "", "site_failed", 0)
				if e != nil || len(failed) != 1 || !failed[0].SingleSiteFailure || len(failed[0].SiteErrors) != len(pictures) {
					t.Fatalf("single failure %+v %v", failed, e)
				}
				recoverRejected(failed[0])
				return
			}
			if scenario.name == "batch" {
				close(release)
				in.AllowPartial = true
				in.Site = "MLM"
				in.Sites = []string{"MLM", "MLC"}
				none, e := s.SubmitPublication(ctx, owner, p, in)
				if e != nil || len(none.Results) != 2 || none.Results[0].State != "not_submitted" || none.Results[1].State != "not_submitted" || posts.Load() != 0 {
					t.Fatalf("all refused %+v %v", none, e)
				}
				in.Sites = []string{"MLM", "MLB", "MLC"}
				got, e := s.SubmitPublication(ctx, owner, p, in)
				if e != nil || len(got.Results) != 3 || got.Results[0].State != "not_submitted" || got.Results[1].State != "success" || got.Results[2].State != "not_submitted" || posts.Load() != 1 {
					t.Fatalf("mixed %+v %v", got, e)
				}
				skipped, e := s.PublicationHistoryWithItems(ctx, owner, "MLM", "not_submitted", 0)
				if e != nil || len(skipped) != 2 || skipped[0].SkipReason == "" || skipped[0].ProductID != p.ID {
					t.Fatalf("history %+v %v", skipped, e)
				}
				if _, e = s.SubmitPublication(ctx, owner, p, in); !errors.Is(e, ErrPublicationConflict) || posts.Load() != 1 {
					t.Fatal("duplicate batch")
				}
				return
			}
			if direct || multi || prohibited {
				if _, err = db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces=marketplaces||'[{"site_id":"MLM","user_id":987655,"logistic_type":"remote"}]'::jsonb WHERE id=$1`, store); err != nil {
					t.Fatal(err)
				}
				if collected {
					if e := s.acceptReviewedUploads(ctx, secondReceipt); e != nil {
						t.Fatal("second destination", e)
					}
				} else if _, err = db.Exec(ctx, `INSERT INTO app.cbt_publication_inputs(owner_user_id,own_product_id,store_id,product_revision,site_id,parent_seller_id,site_seller_id,listing_type_id,pictures_by_variant,approved_until)
 VALUES($1,$2,$3,1,'MLM',$4,'987655','gold_pro',$5,now()+interval '1 hour')`, owner, product, store, parent, string(img)); err != nil {
					t.Fatal(err)
				}
				close(release)
				if direct {
					if _, e := db.Exec(ctx, `UPDATE app.own_products SET revision=2 WHERE id=$1`, product); e != nil {
						t.Fatal(e)
					}
					if _, e := db.Exec(ctx, `UPDATE app.cbt_publication_inputs SET product_revision=2 WHERE own_product_id=$1`, product); e != nil {
						t.Fatal(e)
					}
					p.Revision = 2
					in.Revision = 2
					got, e := s.SubmitPublication(ctx, owner, p, in)
					if e != nil || got.State != "success" {
						t.Fatalf("source %+v %v", got, e)
					}
					in.Site = "MLM"
					in.Warranty = &publication.Warranty{Type: "seller", Days: 30}
					in.AllowPartial = true
					before := posts.Load()
					_, reject := s.SubmitPublication(ctx, owner, p, in)
					var invalid PublicationInputError
					if !errors.As(reject, &invalid) || added.Load() != 0 || posts.Load() != before {
						t.Fatalf("explicit warranty on existing UP: %v", reject)
					}
					var skips int
					if e = db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_skips WHERE owner_user_id=$1 AND own_product_id=$2`, owner, p.ID).Scan(&skips); e != nil || skips != 0 {
						t.Fatalf("preflight mutated skips: %d %v", skips, e)
					}
					in.Warranty = nil
					// A released row is not by itself a safe absence receipt.
					var old string
					e = db.QueryRow(ctx, `INSERT INTO app.cbt_publication_attempts(owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256,state,released_at,completed_at)
SELECT owner_user_id,own_product_id,store_id,1,'MLM',logistic_type,parent_seller_id,(SELECT site_seller_id FROM app.cbt_publication_inputs WHERE own_product_id=$1 AND site_id='MLM'),title_mode,site_family_name,payload,payload_sha256,'pending_verify',now(),now() FROM app.cbt_publication_attempts WHERE request_id=$2 RETURNING request_id::text`, product, got.RequestID).Scan(&old)
					if e != nil {
						t.Fatal(e)
					}
					if _, e = s.SubmitPublication(ctx, owner, p, in); !errors.Is(e, ErrPublicationConflict) || added.Load() != 0 {
						t.Fatalf("unproven release admitted: %v", e)
					}
					if _, e = db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET recovery_audit=jsonb_build_array(jsonb_build_object('action','confirmed_not_created','at',released_at,'operator','fixture','evidence_ref','sandbox/verified','siteless_up_id',NULL)) WHERE request_id=$1`, old); e != nil {
						t.Fatal(e)
					}
					for i := 0; i < 2; i++ {
						got, e = s.SubmitPublication(ctx, owner, p, in)
						if e != nil || got.State != "success" || got.Site != "MLM" || added.Load() != 2 || posts.Load() != 1 {
							t.Fatalf("append %+v %v adds %d", got, e, added.Load())
						}
					}
					return
				}
				if allFailed {
					in.Sites = []string{"MLB", "MLM"}
					got, e := s.SubmitPublication(ctx, owner, p, in)
					if e != nil || len(got.Results) != 2 || got.Results[0].State != "site_failed" || got.Results[1].State != "site_failed" {
						t.Fatalf("initial failures %+v %v", got, e)
					}
					rows, e := s.PublicationHistory(ctx, owner, "", "site_failed", 0)
					if e != nil || len(rows) != 2 {
						t.Fatalf("all failed %+v %v", rows, e)
					}
					if rows[0].Site == "MLB" {
						recoverRejected(rows[0])
					} else {
						recoverRejected(rows[1])
					}
					rows, e = s.PublicationHistory(ctx, owner, "", "site_failed", 0)
					if e != nil || len(rows) != 1 || rows[0].Site != "MLM" {
						t.Fatalf("sibling overwritten %+v %v", rows, e)
					}
					return
				}
				changeCategory := func() {
					rows, e := s.PublicationHistory(ctx, owner, "saved", "failed", 0)
					if e != nil || len(rows) != 1 || rows[0].Site != "MLM" || !strings.Contains(rows[0].SkipReason, "MLM · "+category) || !strings.Contains(rows[0].SkipReason, "重新刊登") {
						t.Fatalf("category failure %+v %v", rows, e)
					}
					if _, e = db.Exec(ctx, `UPDATE app.own_products SET listing_fields=replace(listing_fields::text,'CBT416197','CBT888')::jsonb,revision=revision+1 WHERE id=$1`, product); e != nil {
						t.Fatal(e)
					}
					p, e = box.GetOwnProduct(ctx, owner, product)
					if e != nil || p.Revision != 2 {
						t.Fatal(e)
					}
					unapproved := in
					unapproved.Site, unapproved.Sites, unapproved.Revision = "MLM", nil, 2
					if _, e = s.SubmitPublication(ctx, owner, p, unapproved); e == nil || posts.Load() != 1 {
						t.Fatal("unapproved category retry", e)
					}
					if _, e = db.Exec(ctx, `UPDATE app.cbt_publication_inputs SET product_revision=2 WHERE own_product_id=$1 AND site_id='MLM'`, product); e != nil {
						t.Fatal(e)
					}
					available, e := s.PublicationTargets(ctx, owner, p)
					if e != nil || len(available) != 2 || available[1].Site != "MLM" || available[1].State != "" {
						t.Fatalf("corrected targets %+v %v", available, e)
					}
					resolved.Store(true)
				}
				verifyCorrection := func() {
					rows, e := s.PublicationHistory(ctx, owner, "saved", "failed", 0)
					if e != nil || len(rows) != 0 || posts.Load() != 2 || added.Load() != 0 {
						t.Fatalf("failure after correction %+v %v posts=%d", rows, e, posts.Load())
					}
					rows, e = s.PublicationHistory(ctx, owner, "", "success", 0)
					if e != nil || len(rows) != 2 || rows[0].Site != "MLM" || rows[0].Revision != 2 || rows[1].Site != "MLB" || rows[1].Revision != 1 {
						t.Fatalf("corrected history %+v %v", rows, e)
					}
				}
				if strings.HasPrefix(scenario.name, "multi_job") || skipped {
					want, version, count := "site_failed", 0, int32(1)
					if skipped {
						want, version, count = "not_submitted", -1, 2
					}
					var b PublicationBatch
					if err = json.Unmarshal([]byte(fmt.Sprintf(`{"batch_id":%q,"settings":{"store_id":%q,"site_ids":["MLB","MLM"],"title_mode":"platform_auto"},"items":[{"product_id":%q,"expected_revision":1}]}`, product, store, product)), &b); err != nil {
						t.Fatal(err)
					}
					var stale string
					if e := db.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title,notes,listing_fields)
 VALUES($1,'amazon','US','https://example.invalid/stale','source','stale','',$2::jsonb) RETURNING id::text`, owner, string(fields)).Scan(&stale); e != nil {
						t.Fatal(e)
					}
					t.Cleanup(func() {
						for _, query := range []string{`DELETE FROM app.cbt_publication_jobs WHERE own_product_id=$1`, `DELETE FROM app.own_products WHERE id=$1`} {
							if _, e := db.Exec(context.Background(), query, stale); e != nil {
								t.Error(e)
							}
						}
					})
					b.Items = append(b.Items, b.Items[0])
					b.Items[0].Product = stale
					b.Items[0].Revision = 2
					if err := s.CheckPublicationWorkerSchema(ctx); err != nil {
						t.Fatal(err)
					}
					if err := s.QueuePublication(ctx, owner, &b); !errors.Is(err, ErrPublicationWorkerDisabled) {
						t.Fatal("disabled worker", err)
					}
					s.cfg.PublicationWorkerEnabled = true
					b.Items[1].Draft = true
					if err := s.QueuePublication(ctx, owner, &b); !errors.Is(err, ErrPublicationChartDraft) {
						t.Fatal("unfinished chart accepted", err)
					}
					b.Items[1].Draft = false
					if e := s.QueuePublication(ctx, owner, &b); e != nil {
						t.Fatal(e)
					}
					if e := s.QueuePublication(ctx, owner, &b); !errors.Is(e, ErrPublicationConflict) {
						t.Fatal("duplicate", e)
					}
					check := func(first, second string) {
						t.Helper()
						jobs, e := s.PublicationJobs(ctx, owner, 0)
						if e != nil || len(jobs) != 4 || jobs[2].State != first || jobs[3].State != second {
							t.Fatalf("jobs %+v %v", jobs, e)
						}
					}
					run := func() {
						t.Helper()
						if ok, e := s.runPublicationJob(ctx); !ok || e != nil {
							t.Fatal("work", ok, e)
						}
					}
					if scenario.name == "multi_job" {
						// Changing the store after confirmation must not invalidate or rewrite either target.
						changed := StorePublicationRules{Rules: &PublicationCopyRules{Title: PublicationAffixes{PrefixOn: true, Prefix: "changed"}}}
						if _, e := s.PublicationRules(ctx, owner, store, &changed); e != nil {
							t.Fatal(e)
						}
					}
					check("queued", "queued")
					if rows, e := s.PublicationHistory(ctx, owner, "", "publishing", 0); e != nil || len(rows) != 4 || rows[0].State != "queued" {
						t.Fatalf("queued rows: %+v %v", rows, e)
					}
					if jobs, e := s.PublicationJobs(ctx, store, 0); e != nil || len(jobs) != 0 {
						t.Fatal("owner isolation", e)
					}
					run()
					jobs, e := s.PublicationJobs(ctx, owner, 0)
					if e != nil || len(jobs) != 4 || jobs[0].State != "not_submitted" || jobs[1].Reason == "" || jobs[2].State != "queued" || posts.Load() != 0 {
						t.Fatalf("stale %+v %v", jobs, e)
					}
					run()
					check("success", want)
					if _, e := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=false,lease_until=now()-interval '1 minute' WHERE batch_id=$1 AND own_product_id=$1`, product); e != nil {
						t.Fatal(e)
					}
					run()
					check("success", want)
					if added.Load() != 0 || posts.Load() != 1 {
						t.Fatal("replayed after restart")
					}
					var retry PublicationBatch
					if e := json.Unmarshal([]byte(fmt.Sprintf(`{"batch_id":%q,"retry":[{"product_id":%q,"generation":0,"revision":1,"sites":{"MLB":0}}]}`, product, product)), &retry); e != nil {
						t.Fatal(e)
					}
					if e := s.QueuePublication(ctx, owner, &retry); !errors.Is(e, ErrPublicationConflict) {
						t.Fatal("retried success", e)
					}
					if scenario.name == "job_corrected" {
						records, err := s.PublicationHistory(ctx, owner, "", "failed", 0)
						if err != nil {
							t.Fatal(err)
						}
						found := false
						for _, r := range records {
							if r.ProductID == product && r.Site == "MLM" && r.BatchID == product && r.Generation != nil && *r.Generation == 0 {
								found = true
							}
						}
						if !found {
							t.Fatalf("missing original retry target %+v", records)
						}
						changeCategory()
						retry.Retry[0].Revision = 2
						retry.Retry[0].Sites = map[string]int{"MLM": -1}
						if e := s.QueuePublication(ctx, owner, &retry); e != nil {
							t.Fatal(e)
						}
						run()
						verifyCorrection()
						return
					}
					resolved.Store(true)
					if scenario.name == "job_reselect" {
						available, e := s.PublicationTargets(ctx, owner, p)
						if e != nil || len(available) != 2 || available[0].Site != "MLB" || available[0].State != "success" || available[1].Site != "MLM" || available[1].State != "" {
							t.Fatalf("supplement destinations %+v %v", available, e)
						}
						b.ID = stale
						b.Items = b.Items[1:]
						if e := s.QueuePublication(ctx, owner, &b); e != nil {
							t.Fatal(e)
						}
						retry.Retry[0].Sites = map[string]int{"MLM": -1}
						if err := s.QueuePublication(ctx, owner, &retry); !errors.Is(err, ErrPublicationConflict) {
							t.Fatalf("concurrent older retry: %v", err)
						}
						rows, e := s.PublicationHistory(ctx, owner, "", "publishing", 0)
						if e != nil || len(rows) != 1 || rows[0].Site != "MLM" || rows[0].ProductID != product {
							t.Fatalf("mixed targets %+v %v", rows, e)
						}
						run()
						rows, e = s.PublicationHistory(ctx, owner, "", "success", 0)
						if e != nil || len(rows) != 2 || added.Load() != 2 || posts.Load() != 1 {
							t.Fatalf("reselect result %+v %v posts=%d added=%d", rows, e, posts.Load(), added.Load())
						}
						return
					}
					retry.Retry[0].Sites = map[string]int{"MLM": version}
					if scenario.name == "multi_job" {
						if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET read_only_protection=true WHERE id=$1`, store); err != nil {
							t.Fatal(err)
						}
						if err := s.QueuePublication(ctx, owner, &retry); !errors.Is(err, ErrStoreReadOnly) {
							t.Fatal("retry bypassed protection", err)
						}
						if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET read_only_protection=false WHERE id=$1`, store); err != nil {
							t.Fatal(err)
						}
					}
					if e := s.QueuePublication(ctx, owner, &retry); e != nil {
						t.Fatal(e)
					}
					check("success", "queued")
					for _, state := range []string{"publishing", "failed", ""} {
						rows, err := s.PublicationHistory(ctx, owner, "", state, 0)
						if err != nil {
							t.Fatal(err)
						}
						count := 0
						for _, row := range rows {
							if row.ProductID == product && row.Site == "MLM" {
								count++
								if row.State != "queued" {
									t.Fatalf("old failure visible during retry: %+v", row)
								}
							}
						}
						if state == "failed" && count != 0 || state != "failed" && count != 1 {
							t.Fatalf("duplicate or missing target %q: %+v", state, rows)
						}
					}
					run()
					if scenario.name == "multi_job_unknown" {
						check("success", "failed_locked")
						if e := box.SetProductArchive(ctx, owner, []collections.ProductSelection{{ID: product, Revision: p.Revision}}, true); !errors.Is(e, collections.ErrProductBusy) {
							t.Fatal("unknown was archived", e)
						}
						mixed := b
						mixed.ID = stale
						b.ID = stale
						b.Items = b.Items[1:]
						if err := s.QueuePublication(ctx, owner, &b); !errors.Is(err, ErrPublicationAllBusy) || b.Busy != 1 {
							t.Fatalf("new batch on unresolved attempt: %v", err)
						}
						jobs, e := s.PublicationJobs(ctx, owner, 0)
						if e != nil || jobs[3].Retry == nil || *jobs[3].Retry != -2 {
							t.Fatalf("manual recheck disabled %+v %v", jobs, e)
						}
						retry.Retry[0].Generation = jobs[3].Generation
						retry.Retry[0].Sites = map[string]int{"MLM": -2}
						if e := s.QueuePublication(ctx, owner, &retry); e != nil {
							t.Fatal(e)
						}
						run()
						check("success", "failed_locked")
						if posts.Load() != 1 || added.Load() != 1 {
							t.Fatal("unconfirmed SKU retried a write")
						}
						if err := s.QueuePublication(ctx, owner, &mixed); err != nil || mixed.Busy != 1 {
							t.Fatalf("mixed batch busy=%d err=%v", mixed.Busy, err)
						}
						var queued []string
						if err := db.QueryRow(ctx, `SELECT array_agg(own_product_id::text) FROM app.cbt_publication_jobs WHERE batch_id=$1`, mixed.ID).Scan(&queued); err != nil || len(queued) != 1 || queued[0] != stale {
							t.Fatalf("mixed batch queued=%v err=%v", queued, err)
						}
						return
					}
					check("success", "success")
					b.ID = stale
					b.Items = b.Items[1:]
					if e := s.QueuePublication(ctx, owner, &b); !errors.Is(e, ErrPublicationAlreadyListed) {
						t.Fatal("expected explicit all-skipped result", e)
					}
					if jobs, e := s.PublicationJobs(ctx, owner, 0); e != nil || len(jobs) != 4 {
						t.Fatalf("repeated success enqueued %+v %v", jobs, e)
					}
					for _, group := range []string{"failed", "publishing"} {
						rows, e := s.PublicationHistory(ctx, owner, "", group, 0)
						if e != nil {
							t.Fatal(e)
						}
						for _, row := range rows {
							if row.ProductID == product {
								t.Fatalf("duplicate success in %s: %+v", group, row)
							}
						}
					}
					if added.Load() != count || posts.Load() != 1 {
						t.Fatal("wrong posts")
					}
					if e := s.QueuePublication(ctx, owner, &retry); !errors.Is(e, ErrPublicationConflict) {
						t.Fatal("replayed", e)
					}
					if collected {
						checkSync("MLB", "MLM")
					}
					return
				}
				if prohibited {
					in.Site = "MLM"
					in.Sites = []string{"MLM", "MLB"}
					got, e := s.SubmitPublication(ctx, owner, p, in)
					if e != nil || len(got.Results) != 2 || got.Results[0].State != "not_submitted" || !strings.Contains(got.Results[0].SkipReason, categoryRestrictionProhibited) || got.Results[1].State != "success" || posts.Load() != 1 {
						t.Fatalf("category isolation %+v %v", got, e)
					}
					changeCategory()
					in.Revision = 2
					in.Sites = nil
					got, e = s.SubmitPublication(ctx, owner, p, in)
					if e != nil || got.State != "success" {
						t.Fatalf("corrected %+v %v", got, e)
					}
					verifyCorrection()
					return
				}
				in.Sites = []string{"MLB", "MLC"}
				if _, e := s.SubmitPublication(ctx, owner, p, in); e == nil || posts.Load() != 0 {
					t.Fatal("submitted unauthorized site subset")
				}
				in.Sites = []string{"MLB", "MLM"}
				res, e := s.SubmitPublication(ctx, owner, p, in)
				if e != nil || len(res.Results) != 2 || res.Results[0].State != "success" || res.Results[1].State != "site_failed" || posts.Load() != 1 {
					t.Fatalf("submit %+v %v", res, e)
				}
				if _, e = s.SubmitPublication(ctx, owner, p, in); !errors.Is(e, ErrPublicationConflict) || posts.Load() != 1 {
					t.Fatal("duplicate multi request accepted")
				}
				failed, e := s.PublicationHistory(ctx, owner, "", "site_failed", 0)
				if e != nil || len(failed) != 1 || failed[0].Guidance != "retry_destination_only" || failed[0].SingleSiteFailure || failed[0].Site != "MLM" || failed[0].SiteErrors["U1"] != "item.invalid" {
					t.Fatalf("failed site history %+v %v", failed, e)
				}
				records, e := s.PublicationRecords(ctx, owner, p.ID)
				if e != nil || len(records) != 2 {
					t.Fatalf("records %+v %v", records, e)
				}
				if _, e = s.RetryPublicationSite(ctx, owner, p, store, "MLB", res.RequestID, 0); e == nil {
					t.Fatal("successful site retried")
				}
				id := res.Results[1].RequestID
				got, e := s.RetryPublicationSite(ctx, owner, p, store, "MLM", id, 0)
				want := map[string]string{"multi": "success", "multi_unknown": "pending_verify", "multi_rejected": "site_failed", "multi_body_rejected": "site_failed"}[scenario.name]
				if e != nil || got.State != want || added.Load() != 1 {
					t.Fatalf("retry %+v %v count=%d", got, e, added.Load())
				}
				if scenario.name == "multi_body_rejected" {
					rows, e := s.PublicationHistory(ctx, owner, "", "failed", 0)
					if e != nil || len(rows) != 1 || len(rows[0].PendingUPs) != 0 || rows[0].SiteErrors["U1"] != "body.invalid_fields" {
						t.Fatalf("body rejection %+v %v", rows, e)
					}
					// Simulate another variant consumed immediately before a worker crash.
					if _, e = db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET recovery_audit=recovery_audit||'[{"action":"add_site","up":"U2"},{"action":"add_site","up":"U3"}]'::jsonb WHERE request_id=$1`, id); e != nil {
						t.Fatal(e)
					}
					rows, e = s.PublicationHistory(ctx, owner, "", "failed", 0)
					if e != nil || len(rows) != 1 || rows[0].Guidance != "verify_only" || len(rows[0].PendingUPs) != 1 || rows[0].PendingUPs[0] != "U3" || rows[0].SiteErrors["U1"] != "body.invalid_fields" {
						t.Fatalf("mixed results %+v %v", rows, e)
					}
					if _, e = s.RetryPublicationSite(ctx, owner, p, store, "MLM", id, rows[0].RetryVersion); !errors.Is(e, ErrPublicationConflict) || added.Load() != 1 {
						t.Fatalf("pending variant did not block retry %v", e)
					}
				}
				if scenario.name == "multi_unknown" {
					rows, e := s.PublicationHistory(ctx, owner, "", "failed", 0)
					if e != nil || len(rows) != 1 || len(rows[0].PendingUPs) != 1 || rows[0].PendingUPs[0] != "U1" || rows[0].Verification != "candidate" {
						t.Fatalf("unverified match %+v %v", rows, e)
					}
				}
				if _, e = s.RetryPublicationSite(ctx, owner, p, store, "MLM", id, 0); e == nil || added.Load() != 1 || posts.Load() != 1 {
					t.Fatal("repeated")
				}
				return
			}
			if scenario.name == "single_auto" {
				for _, check := range []struct {
					scenario int32
					want     string
					get      bool
				}{
					{1, categoryRestrictionProhibited, true},
					{2, categoryRestrictionUnknown, true},
					{3, categoryRestrictionUnknown, true},
					{4, categoryRestrictionUnknown, true},
					{5, categoryRestrictionUnknown, true},
					{6, categoryRestrictionUnknown, true},
					{7, categoryRestrictionUnknown, false},
				} {
					restrictionCase.Store(check.scenario)
					before := restrictionCalls.Load()
					got, err := s.SubmitPublication(ctx, owner, p, in)
					if check.scenario == 1 {
						rows, e := s.PublicationHistory(ctx, owner, "", "failed", 0)
						if e != nil || err != nil || got.State != "not_submitted" || len(rows) != 1 || rows[0].Site != "MLB" || rows[0].SkipReason != got.SkipReason || !strings.Contains(got.SkipReason, category) || !strings.Contains(got.SkipReason, check.want) || restrictionCalls.Load() != before+1 {
							t.Fatalf("single prohibited %+v %+v %v %v", got, rows, err, e)
						}
					} else {
						var invalid PublicationInputError
						if !errors.As(err, &invalid) || err.Error() != check.want || (restrictionCalls.Load() == before+1) != check.get || (!check.get && restrictionCalls.Load() != before) {
							t.Fatalf("restriction case %d: %v GET delta=%d", check.scenario, err, restrictionCalls.Load()-before)
						}
					}
					var attempts int
					if err := db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_attempts WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid`, owner, product).Scan(&attempts); err != nil || attempts != 0 || posts.Load() != 0 {
						t.Fatalf("blocked category created attempt=%d posts=%d err=%v", attempts, posts.Load(), err)
					}
				}
				// The existing success flow below now proves that the same
				// saved draft can proceed on an explicitly allowed target.
				restrictionCase.Store(0)
			}
			if scenario.name == "single_auto" {
				// A missing field on the saved revision must fail before any create
				// request or durable creation reservation, not merely in the UI.
				for _, missing := range []struct {
					path []string
					want string
				}{
					{[]string{"category_id"}, "缺少类目"},
					{[]string{"target_net_proceeds_usd"}, "缺少目标净回款"},
					{[]string{"titles", "en"}, "缺少英文商品标题"},
				} {
					if _, err := db.Exec(ctx, `UPDATE app.own_products SET listing_fields=jsonb_set($2::jsonb,$3::text[],'""') WHERE id=$1::uuid`, product, string(fields), missing.path); err != nil {
						t.Fatal(err)
					}
					bad, err := box.GetOwnProduct(ctx, owner, product)
					if err != nil {
						t.Fatal(err)
					}
					var invalid PublicationInputError
					if _, err = s.SubmitPublication(ctx, owner, bad, in); !errors.As(err, &invalid) || !strings.Contains(err.Error(), missing.want) {
						t.Fatalf("missing field %v: %v", missing.path, err)
					}
					var attempts int
					if err := db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_attempts WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid`, owner, product).Scan(&attempts); err != nil || attempts != 0 || posts.Load() != 0 {
						t.Fatalf("missing field created attempt=%d posts=%d err=%v", attempts, posts.Load(), err)
					}
				}
				if _, err := db.Exec(ctx, `UPDATE app.own_products SET listing_fields=$2::jsonb WHERE id=$1::uuid`, product, string(fields)); err != nil {
					t.Fatal(err)
				}
				if _, err = db.Exec(ctx, `UPDATE app.own_products SET listing_fields=jsonb_set(listing_fields,'{category_attributes,2,unit_id}','"fake"') WHERE id=$1::uuid`, product); err != nil {
					t.Fatal(err)
				}
				bad, err := box.GetOwnProduct(ctx, owner, product)
				if err != nil {
					t.Fatal(err)
				}
				var invalid PublicationInputError
				if _, err = s.SubmitPublication(ctx, owner, bad, in); !errors.As(err, &invalid) {
					t.Fatalf("unverified unit: %v", err)
				}
				if _, err = db.Exec(ctx, `UPDATE app.own_products SET listing_fields=$2::jsonb WHERE id=$1::uuid`, product, string(fields)); err != nil {
					t.Fatal(err)
				}
			}
			type submission struct {
				result PublicationResult
				err    error
			}
			done := make(chan submission, 1)
			go func() { r, err := s.SubmitPublication(ctx, owner, p, in); done <- submission{r, err} }()
			select {
			case <-postStarted:
			case early := <-done:
				t.Fatalf("create never reached mock: %+v, %v", early.result, early.err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			duplicate, err := s.SubmitPublication(ctx, owner, p, in)
			close(release)
			if err != nil || duplicate.State != "submitting" || len(duplicate.Pending) != len(pictures) {
				t.Fatalf("concurrent duplicate=%+v err=%v", duplicate, err)
			}
			got := <-done
			if scenario.globalRejected {
				if got.err != nil || got.result.State != "rejected" || got.result.RequestID != duplicate.RequestID || got.result.PlatformErrorCode != "body.required_fields" || len(got.result.Pending) != 0 || posts.Load() != 1 {
					t.Fatalf("definite rejection: %+v %v posts=%d", got.result, got.err, posts.Load())
				}
				var released, audited bool
				if err := db.QueryRow(ctx, `SELECT released_at IS NOT NULL, recovery_audit->0->>'action'='confirmed_not_created' AND length(recovery_audit->0->>'response_sha256')=64
 FROM app.cbt_publication_attempts WHERE request_id=$1::uuid`, duplicate.RequestID).Scan(&released, &audited); err != nil || !released || !audited {
					t.Fatalf("release audit %t %t %v", released, audited, err)
				}
				next, err := box.GetOwnProduct(ctx, owner, product)
				if err != nil || next.Revision != p.Revision+1 {
					t.Fatalf("new revision %d %v", next.Revision, err)
				}
				history, err := s.PublicationTargets(ctx, owner, next)
				if err != nil || len(history) != 1 || history[0].State != "rejected" || history[0].PlatformErrorCode != "body.required_fields" {
					t.Fatalf("reopened rejection history: %+v %v", history, err)
				}
				if _, err := s.SubmitPublication(ctx, owner, next, in); !errors.Is(err, ErrPublicationConflict) || posts.Load() != 1 {
					t.Fatalf("stale confirmation accepted: %v", err)
				}
				in.Revision = next.Revision
				if _, err := s.SubmitPublication(ctx, owner, next, in); !errors.Is(err, ErrPublicationNotReady) || posts.Load() != 1 {
					t.Fatalf("old approval reused: %v", err)
				}
				if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_inputs SET product_revision=$2
 WHERE own_product_id=$1::uuid AND store_id=$3::uuid AND site_id='MLB'`, product, next.Revision, store); err != nil {
					t.Fatal(err)
				}
				approved, err := s.PublicationTargets(ctx, owner, next)
				if err != nil || len(approved) != 1 || approved[0].State != "" {
					t.Fatalf("new approval shadowed by released attempt: %+v %v", approved, err)
				}
				// Even a new approval cannot override an incomplete receipt.
				var receipt []byte
				if err := db.QueryRow(ctx, `SELECT recovery_audit FROM app.cbt_publication_attempts WHERE request_id=$1`, duplicate.RequestID).Scan(&receipt); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET recovery_audit=recovery_audit #- '{0,response_sha256}' WHERE request_id=$1`, duplicate.RequestID); err != nil {
					t.Fatal(err)
				}
				if _, err := s.SubmitPublication(ctx, owner, next, in); !errors.Is(err, ErrPublicationConflict) || posts.Load() != 1 {
					t.Fatalf("missing receipt permitted retry: %v posts=%d", err, posts.Load())
				}
				if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET recovery_audit=$2::jsonb WHERE request_id=$1`, duplicate.RequestID, string(receipt)); err != nil {
					t.Fatal(err)
				}
				retryApproved.Store(true)
				retried, err := s.SubmitPublication(ctx, owner, next, in)
				if err != nil || retried.State != "success" || retried.RequestID == duplicate.RequestID || len(retried.Variants) != len(pictures) || posts.Load() != 2 {
					t.Fatalf("fresh approval retry %+v %v posts=%d", retried, err, posts.Load())
				}
				replay, err := s.SubmitPublication(ctx, owner, next, in)
				if err != nil || replay.RequestID != retried.RequestID || posts.Load() != 2 {
					t.Fatalf("retry replay %+v %v posts=%d", replay, err, posts.Load())
				}
				return
			}
			wantMatched := len(pictures)
			if scenario.partial {
				wantMatched = 1
			}
			if scenario.lost {
				wantMatched = 0
			}
			if got.err != nil || got.result.RequestID != duplicate.RequestID ||
				len(got.result.Variants) != wantMatched || len(got.result.Pending) != len(pictures)-wantMatched {
				t.Fatalf("readback=%+v err=%v", got.result, got.err)
			}
			page, e := s.ListPublished(ctx, owner, store, ListingScope{Site: "MLB", Logistic: "remote"}, 0)
			wantIDs := map[string]bool{}
			if scenario.name == "published_snapshot_import" {
				wantIDs["MLB999"] = true
			}
			for _, v := range got.result.Variants {
				wantIDs[v.Listing.ItemID] = true
			}
			if e != nil || len(page.Items) != len(wantIDs) || page.SyncedAt != nil {
				t.Fatalf("published cache before manual sync: %d want %v %v", len(page.Items), wantIDs, e)
			}
			for _, raw := range page.Items {
				var item struct{ ID string }
				if json.Unmarshal(raw, &item) != nil || !wantIDs[item.ID] {
					t.Fatal("unexpected listing", item.ID)
				}
				delete(wantIDs, item.ID)
			}
			for _, v := range got.result.Variants {
				if (v.Listing.SKU == "RED" && (v.Listing.ItemID != "MLB1" || (scenario.family && v.Key != red))) ||
					(v.Listing.SKU == "BLUE" && (v.Listing.ItemID != "MLB2" || v.Key != blue)) ||
					v.Listing.SitelessFamilyID != globalFamily || v.Listing.SiteFamilyID != siteFamily ||
					v.TitleVerified != (scenario.mode == publication.PlatformAuto) {
					t.Fatalf("incorrect variant association %+v", v)
				}
			}
			again, err := s.SubmitPublication(ctx, owner, p, in)
			if err != nil || again.State != got.result.State || again.RequestID != duplicate.RequestID || posts.Load() != 1 {
				t.Fatalf("duplicate=%+v err=%v", again, err)
			}
			if scenario.family {
				_, err := db.Exec(ctx, `UPDATE app.own_products SET listing_fields=jsonb_set(listing_fields,'{variants}', (listing_fields->'variants')-0) WHERE id=$1::uuid`, product)
				var check *pgconn.PgError
				if !errors.As(err, &check) || check.ConstraintName != "cbt_publication_variant_identity" {
					t.Fatalf("identity deletion allowed: %v", err)
				}
			}
			resolved.Store(true)
			read, err := s.VerifyPublication(ctx, owner, product, store, "MLB")
			if err != nil || read.RequestID != duplicate.RequestID || posts.Load() != 1 {
				t.Fatalf("verify=%+v err=%v", read, err)
			}
			if scenario.lost {
				if read.State != "pending_verify" || len(read.Pending) != len(pictures) {
					t.Fatalf("unknown result was resolved without evidence: %+v", read)
				}
				if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET active_request_deadline=now()-interval '1 second' WHERE request_id=$1::uuid`, read.RequestID); err != nil {
					t.Fatal(err)
				}
				if scenario.name == "lost_response" || scenario.transient != 0 {
					if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET verify_after=now()-interval '1 second',checked_at=now()-interval '3 minutes' WHERE request_id=$1`, read.RequestID); err != nil {
						t.Fatal(err)
					}
					if err := s.verifyDuePublication(ctx); err != nil {
						t.Fatal(err)
					}
					filter, want := "failed", "missing"
					if scenario.transient == 429 {
						filter, want = "failed", "limited"
					}
					if scenario.transient == 500 {
						want = "timeout"
					}
					records, e := s.PublicationHistory(ctx, owner, "", filter, 0)
					if scenario.transient != 0 && len(records) == 1 && records[0].Checks != 0 {
						t.Fatalf("failed query automatically retried: %+v", records)
					}
					if e != nil || len(records) != 1 || records[0].Verification != want || records[0].Guidance != "verify_only" || posts.Load() != 1 {
						t.Fatalf("readback %v %+v", e, records)
					}
				}
				if scenario.name == "lost_response" {
					if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET verify_count=5,verification='empty' WHERE request_id=$1`, read.RequestID); err != nil {
						t.Fatal(err)
					}
					for _, filter := range []string{"publishing", "failed"} {
						rows, err := s.PublicationHistory(ctx, owner, "", filter, 0)
						if err != nil || filter == "publishing" && len(rows) != 0 || filter == "failed" && (len(rows) != 1 || rows[0].State != "failed_locked" || rows[0].Guidance != "verify_only") {
							t.Fatalf("exhausted %s %+v %v", filter, rows, err)
						}
					}
				}
				recoverAttempt := func(up *string) error {
					_, err := db.Exec(ctx, `SELECT app.cbt_recover_publication($1,$2,$3,$4,'case-123',$5)`, read.RequestID, owner, product, store, up)
					return err
				}
				if scenario.timedOut {
					var noReceipt, active bool
					if err := db.QueryRow(ctx, `SELECT platform_http_status IS NULL AND platform_error_code IS NULL, released_at IS NULL
 FROM app.cbt_publication_attempts WHERE request_id=$1::uuid`, read.RequestID).Scan(&noReceipt, &active); err != nil || !noReceipt || !active {
						t.Fatalf("timed-out attempt lost its active reservation: receiptAbsent=%t active=%t err=%v", noReceipt, active, err)
					}
					targets, err := s.PublicationTargets(ctx, owner, p)
					if err != nil || len(targets) != 1 || targets[0].Site != "MLB" || targets[0].State != "pending_verify" {
						t.Fatalf("reopened target should offer readback only: %+v, %v", targets, err)
					}
					reopened, err := s.SubmitPublication(ctx, owner, p, in)
					if err != nil || reopened.RequestID != read.RequestID || reopened.State != "pending_verify" || posts.Load() != 1 {
						t.Fatalf("timeout should not permit resend even after deadline: %+v, %v; posts=%d", reopened, err, posts.Load())
					}
					return
				}
				if scenario.name == "confirmed_absent" || scenario.rejectedRetry {
					expected := 400
					wantCode := "item.price.below_minimum"
					if scenario.transient != 0 {
						wantCode = "validation_error"
						expected = scenario.transient
					}
					var status int
					var code string
					if err := db.QueryRow(ctx, `SELECT platform_http_status,platform_error_code FROM app.cbt_publication_attempts WHERE request_id=$1::uuid`, read.RequestID).Scan(&status, &code); err != nil || status != expected || code != wantCode {
						t.Fatalf("official error evidence: %d %q %v", status, code, err)
					}
					if read.PlatformHTTPStatus != expected || read.PlatformErrorCode != wantCode {
						t.Fatalf("readback lost rejection evidence: %+v", read)
					}
					// Even an explicit 400 does not independently prove no creation.
					// The fixture's operator has that evidence; the service does not.
					beforeRecovery, err := s.SubmitPublication(ctx, owner, p, in)
					if err != nil || beforeRecovery.RequestID != read.RequestID || posts.Load() != 1 {
						t.Fatalf("rejection was blindly resent: %+v %v posts=%d", beforeRecovery, err, posts.Load())
					}
					if err := recoverAttempt(nil); err != nil {
						t.Fatal(err)
					}
					next, err := box.GetOwnProduct(ctx, owner, product)
					if err != nil || next.Revision != 2 {
						t.Fatalf("release product revision: %d %v", next.Revision, err)
					}
					if _, err := s.SubmitPublication(ctx, owner, next, in); !errors.Is(err, ErrPublicationConflict) {
						t.Fatalf("old confirmation accepted: %v", err)
					}
				} else {
					up := "U1"
					if err := recoverAttempt(&up); err != nil {
						t.Fatal(err)
					}
					recovered, err := s.VerifyPublication(ctx, owner, product, store, "MLB")
					if err != nil || len(recovered.Variants) != 1 || len(recovered.Pending) != 1 || recovered.Variants[0].Key != red {
						t.Fatalf("recovered=%+v err=%v", recovered, err)
					}
					if err := recoverAttempt(nil); err == nil {
						t.Fatal("released a partially verified attempt")
					}
				}
				var action string
				if err := db.QueryRow(ctx, `SELECT recovery_audit->0->>'action' FROM app.cbt_publication_attempts WHERE request_id=$1::uuid`, read.RequestID).Scan(&action); err != nil || action == "" || posts.Load() != 1 {
					t.Fatalf("recovery audit=%q posts=%d err=%v", action, posts.Load(), err)
				}
				if scenario.rejectedRetry {
					// Only this fixture knows no creation occurred (its first POST
					// returned before creating anything). A 400/code alone did not
					// release the real reservation. Simulate the documented operator
					// recovery and issue a new approval for the new product revision.
					next, err := box.GetOwnProduct(ctx, owner, product)
					if err != nil {
						t.Fatal(err)
					}
					in.Revision = next.Revision
					if _, err := s.SubmitPublication(ctx, owner, next, in); !errors.Is(err, ErrPublicationNotReady) || posts.Load() != 1 {
						t.Fatalf("recovery reused stale approval: %v; posts=%d", err, posts.Load())
					}
					if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_inputs SET product_revision=$2
 WHERE own_product_id=$1::uuid AND store_id=$3::uuid AND site_id='MLB'`, product, next.Revision, store); err != nil {
						t.Fatal(err)
					}
					retryApproved.Store(true)
					var retried PublicationResult
					if scenario.transient == 0 {
						retried, err = s.SubmitPublication(ctx, owner, next, in)
					} else {
						now := time.Now()
						job := recoveryJob{product: product, request: read.RequestID, logistic: "remote", originalRevision: 1, confirmation: in, retryAfter: receipt.deadline}
						if receipt.id != read.RequestID || !receipt.deadline.After(now.Add(90*time.Second)) {
							t.Fatal("Retry-After lost or wrong original request")
						}
						sibling, e := s.addMockSibling(ctx, owner, product, "MLM", "success")
						if e != nil {
							t.Fatal(e)
						}
						unknown, e := s.addMockSibling(ctx, owner, product, "MLC", "pending_verify")
						if e != nil {
							t.Fatal(e)
						}
						run := func(at time.Time, j recoveryJob, want string) PublicationResult {
							t.Helper()
							out, e := s.runMockRecovery(ctx, server, owner, at, now.Add(-time.Minute), now.Add(time.Hour), []recoveryJob{sibling, j, unknown})
							if e != nil || len(out) != 3 || out[0].decision != "do_not_resend" || out[2].decision != "verify_only" || out[1].decision != want {
								t.Fatalf("night pass %+v %v want %s", out, e, want)
							}
							return out[1].result
						}
						run(now.Add(90*time.Second), job, "wait")
						run(now.Add(time.Hour), job, "wait")
						bad := job
						bad.confirmation.Revision++
						run(now.Add(3*time.Minute), bad, "new_approval_required")
						if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET publication_enabled=false WHERE id=$1", store); err != nil {
							t.Fatal(err)
						}
						run(now.Add(3*time.Minute), job, "new_approval_required")
						if _, err = db.Exec(ctx, "UPDATE app.meli_store_connections SET publication_enabled=true WHERE id=$1", store); err != nil {
							t.Fatal(err)
						}
						s.listingWorkerRequests.cooldownFor(time.Minute)
						run(now.Add(3*time.Minute), job, "wait")
						// Advance the isolated gate clock without sleeping a minute.
						s.listingWorkerRequests.mu.Lock()
						s.listingWorkerRequests.cooldownUntil = time.Now().Add(-time.Second)
						s.listingWorkerRequests.mu.Unlock()
						retried = run(now.Add(3*time.Minute), job, "success")
						run(now.Add(4*time.Minute), job, "do_not_resend")
					}

					if err != nil || retried.RequestID == read.RequestID || retried.Site != "MLB" || retried.State != "success" ||
						len(retried.Variants) != 1 || retried.Variants[0].Listing.ItemID != "MLB1" || len(retried.Pending) != 0 || posts.Load() != 2 {
						t.Fatalf("new approval did not produce one verified retry: %+v, %v; posts=%d", retried, err, posts.Load())
					}
					replay, err := s.SubmitPublication(ctx, owner, next, in)
					if err != nil || replay.RequestID != retried.RequestID || replay.State != "success" || posts.Load() != 2 {
						t.Fatalf("successful retry was not idempotent: %+v, %v; posts=%d", replay, err, posts.Load())
					}
				}
				return
			}
			if read.State != "success" || len(read.Variants) != len(pictures) || len(read.Pending) != 0 {
				t.Fatalf("verified=%+v", read)
			}
			if scenario.name == "published_snapshot_import" {
				var sourceTitle string
				if err = db.QueryRow(ctx, `SELECT details->>'title' FROM app.meli_published_listings WHERE store_id=$1::uuid AND listing_id='MLB999'`, store).Scan(&sourceTitle); err != nil || sourceTitle != "Existing site title" || read.Variants[0].Listing.ItemID != "MLB1" || posts.Load() != 1 {
					t.Fatalf("source changed or new listing not verified: %q %+v %v posts=%d", sourceTitle, read, err, posts.Load())
				}
			}
			if scenario.name == "family_auto" {
				s.cfg.ListingActionsEnabled = true
				defer db.Exec(ctx, "DELETE FROM app.meli_listing_actions WHERE store_id=$1", store)
				var puts atomic.Int32
				mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/marketplace/items/MLB1":
						fmt.Fprint(w, `{"id":"MLB1","seller_id":987654,"site_id":"MLB","user_logistic_type":"remote","user_product_id":"MLBU1","family_id":555,"status":"active","attributes":[{"id":"PACKAGE_WEIGHT","value_name":"0.45 kg"}]}`)
					case "/marketplace/user-products/U1/mapping":
						fmt.Fprintf(w, `[{"owner_id":%s,"site_id":"CBT","siteless_user_product_id":"U1","site_items":[{"item_id":"MLB1","site_id":"MLB","logistic_type":"remote"}]}]`, parent)
					case "/global/user-products/U1":
						puts.Add(1)
						var body map[string]json.RawMessage
						if r.Method != "PUT" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || string(body["attributes"]) != `[{"id":"PACKAGE_WEIGHT","values":[{"name":"450 g"}]}]` {
							t.Error("unexpected package body", body)
						}
						fmt.Fprint(w, `{"id":"U1","success":true}`)
					default:
						t.Error(r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer mock.Close()
				s.apiURL = mock.URL
				change := ListingAction{Site: "MLB", Logistic: "remote", Request: "12345678-1234-4000-8000-123456789012", Kind: "package", Confirm: "shared", Package: map[string]string{"weight_g": "450"}}
				for range 2 {
					if result := s.ApplyListingAction(ctx, owner, store, "MLB1", change); result.State != "verified" || result.Message != "" {
						t.Fatalf("package %+v", result)
					}
				}
				var valid bool
				if err = db.QueryRow(ctx, `SELECT listing_fields#>>'{variants,0,weight_g}'='450' AND listing_fields#>>'{variants,1,weight_g}' IS NULL FROM app.own_products WHERE id=$1`, product).Scan(&valid); err != nil || !valid || puts.Load() != 1 {
					t.Fatalf("package write %v %v %v", valid, puts.Load(), err)
				}
			}
			for _, v := range read.Variants {
				if !v.TitleVerified {
					t.Fatalf("title readback not confirmed: %+v", v)
				}
			}
		})
	}
}

func TestPublicationRulesOriginalPreserved(t *testing.T) {
	stock, override, brand := 9, 0, "Updated"
	original := collections.ListingFields{CategoryID: "CBT1", Titles: collections.LocalizedTitles{English: "A+B A+B"}, Descriptions: &collections.LocalizedDescriptions{English: "A+B", Spanish: "Texto"},
		CategoryAttributes: &[]collections.ListingCategoryAttribute{{CategoryID: "CBT1", ID: "BRAND", ValueID: "old"}},
		Variants:           &[]collections.ListingVariant{{AvailableQuantity: &stock}, {}}}
	rules := PublicationCopyRules{Replace: true, Find: "A+B", With: "$1", TitleOnly: true, Title: PublicationAffixes{PrefixOn: true, Prefix: "A+B"}, Spanish: PublicationAffixes{SuffixOn: true, Suffix: "Fin"}, Portuguese: PublicationAffixes{PrefixOn: true, Prefix: "Do not fabricate"}}
	before, _ := json.Marshal(original)
	for i := 0; i < 2; i++ {
		got, err := rules.apply(original, PublicationConfirmation{Brand: &brand, Stock: &override})
		if err != nil || got.Titles.English != "A+B $1 $1" || got.Descriptions.English != "A+B" || got.Descriptions.Spanish != "Texto\nFin" || got.Descriptions.Portuguese != "" ||
			*(*got.Variants)[0].AvailableQuantity != 0 || *(*got.Variants)[1].AvailableQuantity != 0 || (*got.CategoryAttributes)[0].ValueID != "" {
			t.Fatalf("override failed %+v %v", got, err)
		}
	}
	after, _ := json.Marshal(original)
	if !bytes.Equal(before, after) {
		t.Fatal("source mutated")
	}
	override = -1
	if _, err := rules.apply(original, PublicationConfirmation{Stock: &override}); err == nil {
		t.Fatal("negative stock")
	}
	brand = " "
	if _, err := rules.apply(original, PublicationConfirmation{Brand: &brand}); err == nil {
		t.Fatal("blank brand")
	}
}

func TestPublicationDraftMissingFields(t *testing.T) {
	f0 := collections.ListingFields{Variants: &[]collections.ListingVariant{{SellerSKU: "RED"}, {SellerSKU: "BLUE"}}}
	issues := strings.Join(PublicationDraftIssues(f0), "；")
	if !strings.Contains(issues, "规格 2：缺少库存") || !strings.Contains(issues, "规格 1：缺少目标净回款") || strings.Contains(issues, "站点标题") {
		t.Fatal(issues)
	}
	f := collections.ListingFields{}
	in := PublicationConfirmation{Site: "MLB", TitleMode: publication.Localized}
	var invalid PublicationInputError
	err := validatePublicationDraft(f, in)
	if !errors.As(err, &invalid) {
		t.Fatalf("expected explicit missing-field error, got %v", err)
	}
	for _, want := range []string{"缺少英文商品标题", "缺少英文商品描述", "缺少葡语站点标题", "缺少类目", "缺少 SKU", "缺少库存", "缺少目标净回款"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("missing reason %s in %v", want, err)
		}
	}
	in.Site = "MLM"
	if err = validatePublicationDraft(f, in); !strings.Contains(err.Error(), "缺少西语站点标题") || strings.Contains(err.Error(), "缺少葡语站点标题") {
		t.Fatalf("wrong target reason: %v", err)
	}
}
