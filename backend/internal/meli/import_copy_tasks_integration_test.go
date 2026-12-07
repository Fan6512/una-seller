package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestWB06CopyTaskAtomicInsert(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, sql := range []string{
			"DELETE FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid",
		} {
			if _, err := db.Exec(c, sql, owner); err != nil {
				t.Error(err)
			}
		}
	})
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	const request = "aa000000-0000-4000-8000-000000000001"
	first, err := s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB12")
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB12")
	if err != nil || again.ID != first.ID {
		t.Fatalf("request not idempotent: %+v %v", again, err)
	}
	if _, err := s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB13"); !errors.Is(err, ErrCopyRequestConflict) {
		t.Fatalf("request key reused for different input: %v", err)
	}
	c, err := s.claimCopyTask(ctx)
	if err != nil || c.ID != first.ID {
		t.Fatalf("claim: %+v %v", c, err)
	}
	row, _, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	source := wb06CopyUPFixture(owner, merchant, "500")
	for i := range source.Variants {
		v := &source.Variants[i]
		v.UP.Category = "CBT123"
		v.Aliases[0].Item.Title = "Independent copy"
		v.UP.Pictures = json.RawMessage(`[{"id":"source-picture","secure_url":"https://http2.mlstatic.com/image.jpg"}]`)
	}
	source.Variants[0].Aliases[0].Item.Permalink = "https://articulo.mercadolibre.com.mx/MLM11"
	source.Variants[1].Aliases[0].Item.Permalink = "https://produto.mercadolivre.com.br/MLB12"
	candidate, err := projectImportProduct(source)
	if err != nil {
		t.Fatal(err)
	}
	// Fail after the product INSERT: malformed slot must roll back the
	// product together with its task outcome.
	invalid := candidate
	invalid.Images = append([]importImageSlot{}, candidate.Images...)
	invalid.Images = append(invalid.Images, importImageSlot{Variant: 999, Position: 0})
	if _, err := s.completeCopyTask(ctx, c, row, invalid); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("bad slot accepted: %v", err)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial product leaked: %d %v", count, err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.media_refs WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial image refs leaked: %d %v", count, err)
	}
	duplicate := candidate
	duplicate.Images = append([]importImageSlot{}, candidate.Images...)
	duplicate.Images = append(duplicate.Images, duplicate.Images[0])
	if _, err := s.completeCopyTask(ctx, c, row, duplicate); !errors.Is(err, ErrImportConversionReview) {
		t.Fatalf("duplicate slot accepted: %v", err)
	}
	// Projection is used by value but its variant slice is mutable; rebuild
	// it after the failed attempt, as a fresh worker would.
	candidate, err = projectImportProduct(source)
	if err != nil {
		t.Fatal(err)
	}
	product, err := s.completeCopyTask(ctx, c, row, candidate)
	if err != nil || product == "" {
		t.Fatalf("complete: %q %v", product, err)
	}
	if _, err := s.completeCopyTask(ctx, c, row, candidate); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("stale lease could repeat insert: %v", err)
	}
	var state string
	var blocked bool
	var plan, listing []byte
	if err := db.QueryRow(ctx, `SELECT t.state,t.publication_blocked,t.image_plan,p.listing_fields
 FROM app.meli_copy_tasks t JOIN app.own_products p ON p.id=t.product_id AND p.owner_user_id=t.owner_user_id
 WHERE t.id=$1::uuid`, c.ID).Scan(&state, &blocked, &plan, &listing); err != nil {
		t.Fatal(err)
	}
	var slots []copyPendingImage
	var f struct {
		Variants []struct {
			ID       string `json:"variant_id"`
			Quantity *int   `json:"available_quantity"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(plan, &slots); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(listing, &f); err != nil {
		t.Fatal(err)
	}
	if state != "completed" || !blocked || len(f.Variants) != 2 || len(slots) != 3 ||
		len(f.Variants[0].ID) != 32 || f.Variants[0].ID == f.Variants[1].ID ||
		f.Variants[0].Quantity == nil || *f.Variants[0].Quantity != 99 ||
		slots[1].VariantID != f.Variants[0].ID || slots[2].VariantID != f.Variants[1].ID {
		t.Fatalf("invalid atomic result: %s %t %+v %+v", state, blocked, slots, f)
	}
	for _, slot := range slots {
		var state, url string
		var unassigned bool
		if err := db.QueryRow(ctx, `SELECT state,source_url,asset_id IS NULL FROM app.media_refs
 WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND variant_key=$3 AND position=$4`,
			owner, product, slot.VariantID, slot.Position).Scan(&state, &url, &unassigned); err != nil || state != "pending" || url != slot.URL || !unassigned {
			t.Fatalf("image handoff not pending: %+v %s %t %v", slot, state, unassigned, err)
		}
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.media_refs WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != len(slots) {
		t.Fatalf("unexpected refs: %d %v", count, err)
	}
	again, err = s.enqueueCopyTask(ctx, owner, store, request, scope, "MLB12")
	if err != nil || again.ProductID == nil || *again.ProductID != product || again.State != "completed" {
		t.Fatalf("completed replay: %+v %v", again, err)
	}
	const secondRequest = "aa000000-0000-4000-8000-000000000002"
	second, err := s.enqueueCopyTask(ctx, owner, store, secondRequest, scope, "MLB12")
	if err != nil || second.ID == first.ID {
		t.Fatalf("new explicit copy blocked: %+v %v", second, err)
	}
	c2, err := s.claimCopyTask(ctx)
	if err != nil || c2.ID != second.ID {
		t.Fatal(err)
	}
	if ok, err := s.cancelCopyTask(ctx, owner, c2.ID); err != nil || !ok {
		t.Fatalf("cancel: %t %v", ok, err)
	}
	if _, err := s.completeCopyTask(ctx, c2, row, candidate); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("cancelled claim committed: %v", err)
	}
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("terminal task reclaimed: %v", err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid`, owner).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unexpected products: %d %v", count, err)
	}
	third, err := s.enqueueCopyTask(ctx, owner, store, "aa000000-0000-4000-8000-000000000004", scope, "MLB12")
	if err != nil {
		t.Fatal(err)
	}
	c3, err := s.claimCopyTask(ctx)
	if err != nil || c3.ID != third.ID {
		t.Fatalf("third claim: %+v %v", c3, err)
	}
	missing, err := projectImportProduct(source)
	if err != nil {
		t.Fatal(err)
	}
	missing.Images[0].URL = ""
	missing.Review = append(missing.Review, importConversionIssue{Code: "image_url_missing", Field: "pictures", Variant: -1})
	product3, err := s.completeCopyTask(ctx, c3, row, missing)
	if err != nil {
		t.Fatal(err)
	}
	var missingPlan, missingReview bool
	if err := db.QueryRow(ctx, `SELECT publication_blocked,
 EXISTS (SELECT 1 FROM jsonb_array_elements(image_plan) AS x WHERE x->>'URL'=''),
 EXISTS (SELECT 1 FROM jsonb_array_elements(review) AS x WHERE x->>'Code'='image_url_missing')
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, third.ID).Scan(&blocked, &missingPlan, &missingReview); err != nil || !blocked || !missingPlan || !missingReview {
		t.Fatalf("unresolved slot lost: %t %t %t %v", blocked, missingPlan, missingReview, err)
	}
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.media_refs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid`, owner, product3).Scan(&count); err != nil || count != len(missing.Images)-1 {
		t.Fatalf("unresolved slot fabricated as ref: %d %v", count, err)
	}
}

func TestWB06CopyTaskPersistedRetryAndRecovery(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, sql := range []string{
			"DELETE FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid",
		} {
			if _, err := db.Exec(c, sql, owner); err != nil {
				t.Error(err)
			}
		}
	})
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	var calls, descriptions atomic.Int32
	var limited atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected copy request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			fmt.Fprint(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Source product","permalink":"https://produto.mercadolivre.com.br/MLB1"}`)
		case "/marketplace/items/CBT1":
			fmt.Fprintf(w, `{"id":"CBT1","site_id":"CBT","seller_id":%s,"category_id":"CBT123","variations":[]}`, merchant)
		case "/marketplace/items/CBT1/migration_live_listing":
			fmt.Fprint(w, `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
		case "/items/CBT1/marketplace_items":
			if limited.CompareAndSwap(false, true) {
				w.Header().Set("Retry-After", "600")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			fmt.Fprint(w, `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLB1","site_id":"MLB"}]}`)
		case "/marketplace/items/CBT1/description":
			descriptions.Add(1)
			fmt.Fprint(w, `{"plain_text":"Source description"}`)
		default:
			t.Errorf("unexpected copy path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.apiURL, s.client = server.URL, server.Client()
	s.importSourceRequests.interval = time.Nanosecond
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	result, err := s.enqueueCopyTask(ctx, owner, store, "aa000000-0000-4000-8000-000000000003", scope, "MLB1")
	if err != nil {
		t.Fatal(err)
	}
	var remote ListingPlatformError
	if worked, err := s.runCopyTaskStep(ctx); !worked || !errors.As(err, &remote) || int(remote) != 429 {
		t.Fatalf("first step: %t %v", worked, err)
	}
	var state, code string
	var checkpoint []byte
	var deferred bool
	if err := db.QueryRow(ctx, `SELECT state,error_code,checkpoint,next_due_at>clock_timestamp()+interval '500 seconds'
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, result.ID).Scan(&state, &code, &checkpoint, &deferred); err != nil ||
		state != "retry_wait" || code != "rate_limited" || !deferred || len(checkpoint) == 0 {
		t.Fatalf("retry state not persisted: %s %s %t %v", state, code, deferred, err)
	}
	next, err := NewService(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	next.apiURL, next.client = server.URL, server.Client()
	next.importSourceRequests.interval = time.Nanosecond
	before := calls.Load()
	if worked, err := next.runCopyTaskStep(ctx); worked || err != nil || calls.Load() != before {
		t.Fatalf("restarted service ignored cooldown: %t %v", worked, err)
	}
	// Simulate passage of the cooldown in a deterministic test, not a
	// claim that ten real minutes elapsed.
	var p importSelectedCheckpoint
	if err := json.Unmarshal(checkpoint, &p); err != nil || len(p.Reads) != 3 {
		t.Fatalf("invalid retained checkpoint: %v", err)
	}
	p.RetryUntil = time.Now().Add(-time.Second)
	checkpoint, err = p.encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET checkpoint=$2,next_due_at=clock_timestamp()-interval '1 second'
 WHERE id=$1::uuid`, result.ID, checkpoint); err != nil {
		t.Fatal(err)
	}
	// Claim once, simulate the process exiting, and reclaim the expired
	// lease from a new Service without dropping the checkpoint.
	stale, err := next.claimCopyTask(ctx)
	if err != nil || stale.ID != result.ID {
		t.Fatalf("reclaim fixture: %+v %v", stale, err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()-interval '1 second'
 WHERE id=$1::uuid`, result.ID); err != nil {
		t.Fatal(err)
	}
	row, _, err := next.listingScope(ctx, owner, store, scope)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.finishCopyStep(ctx, stale, row, checkpoint, context.Canceled); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("expired worker altered task: %v", err)
	}
	if worked, err := next.runCopyTaskStep(ctx); !worked || err != nil {
		t.Fatalf("resumed step: %t %v", worked, err)
	}
	var products, identities int
	var cleared, blocked bool
	if err := db.QueryRow(ctx, `SELECT state,checkpoint IS NULL,publication_blocked,
 (SELECT count(*) FROM app.own_products WHERE owner_user_id=$2::uuid),
 (SELECT count(*) FROM app.meli_import_identities WHERE owner_user_id=$2::uuid)
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, result.ID, owner).Scan(&state, &cleared, &blocked, &products, &identities); err != nil ||
		state != "completed" || !cleared || !blocked || products != 1 || identities != 0 || descriptions.Load() != 1 {
		t.Fatalf("bad resumed result: %s cleared=%t blocked=%t products=%d identities=%d descriptions=%d %v",
			state, cleared, blocked, products, identities, descriptions.Load(), err)
	}
}


func TestWB06CopyTaskAPIAndWorker(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, sql := range []string{
			"DELETE FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.own_products WHERE owner_user_id=$1::uuid",
		} {
			if _, err := db.Exec(c, sql, owner); err != nil {
				t.Error(err)
			}
		}
	})
	in := CopyTaskInput{RequestID: "aa000000-0000-4000-8000-000000000005", StoreID: store, Site: "MLB", Logistic: "remote", ItemID: "MLB1"}
	if _, err := s.StartCopyTask(ctx, owner, in); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("default-off gate: %v", err)
	}
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		t.Fatal(err)
	}
	s.cfg.CopyTasksEnabled = true
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '30 minutes'
 WHERE id=$1::uuid RETURNING seller_id`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	var pause atomic.Bool
	pause.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected copy request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/marketplace/items/MLB1":
			if pause.Load() {
				select {
				case entered <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			fmt.Fprint(w, `{"id":"MLB1","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","cbt_item_id":"CBT1","title":"Source product","permalink":"https://produto.mercadolivre.com.br/MLB1"}`)
		case "/marketplace/items/CBT1":
			fmt.Fprintf(w, `{"id":"CBT1","site_id":"CBT","seller_id":%s,"category_id":"CBT123","variations":[],"pictures":[{"id":"one","secure_url":"https://http2.mlstatic.com/image.jpg"}]}`, merchant)
		case "/marketplace/items/CBT1/migration_live_listing":
			fmt.Fprint(w, `{"item_id":"CBT1","site_id":"CBT","migration_completed":null,"activation_completed":null,"new_items":[]}`)
		case "/items/CBT1/marketplace_items":
			fmt.Fprint(w, `{"item_id":"CBT1","marketplace_items":[{"item_id":"MLB1","site_id":"MLB"}]}`)
		case "/marketplace/items/CBT1/description":
			fmt.Fprint(w, `{"plain_text":"Source description"}`)
		default:
			t.Errorf("unexpected copy path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	s.apiURL, s.client = server.URL, server.Client()
	s.importSourceRequests.interval = time.Nanosecond

	// Two concurrent explicit retries of one request create one task.
	var wg sync.WaitGroup
	results := make(chan CopyTaskStatus, 2)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := s.StartCopyTask(ctx, owner, in)
			results <- out
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var id string
	for result := range results {
		if result.State != "queued" || result.ID == "" || (id != "" && result.ID != id) {
			t.Fatalf("not idempotent: %+v", result)
		}
		id = result.ID
	}
	if calls.Load() != 0 {
		t.Fatal("enqueue contacted provider")
	}
	const stranger = "bb000000-0000-4000-8000-000000000001"
	if _, err := s.GetCopyTask(ctx, stranger, id); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatalf("cross-owner status: %v", err)
	}
	if _, err := s.CancelCopyTask(ctx, stranger, id); !errors.Is(err, ErrCopyTaskNotFound) {
		t.Fatalf("cross-owner cancellation: %v", err)
	}
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.RunCopyWorker(workerCtx, nil)
	}()
	defer stop()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("worker never contacted fixture")
	}
	// A second process cannot claim the active task.
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("active lease reclaimed: %v", err)
	}
	stop()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("worker did not shut down")
	}
	var released bool
	if err := db.QueryRow(ctx, `SELECT state='retry_wait' AND lease_token IS NULL AND lease_until IS NULL
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, id).Scan(&released); err != nil || !released {
		t.Fatalf("shutdown did not release lease: %t %v", released, err)
	}
	pause.Store(false)
	next, err := NewService(db, s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	next.apiURL, next.client = server.URL, server.Client()
	next.importSourceRequests.interval = time.Nanosecond
	nextCtx, stopNext := context.WithCancel(ctx)
	nextDone := make(chan struct{})
	go func() {
		defer close(nextDone)
		next.RunCopyWorker(nextCtx, nil)
	}()
	defer func() {
		stopNext()
		<-nextDone
	}()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		out, err := next.GetCopyTask(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if out.State == "completed" {
			if out.ProductID == nil || !out.PublicationBlocked || out.ImageCount != 1 || out.PendingImages != 1 {
				t.Fatalf("invalid completed data-only status: %+v", out)
			}
			break
		}
		if out.State == "needs_review" || out.State == "cancelled" {
			t.Fatalf("unexpected terminal state: %+v", out)
		}
		select {
		case <-ctx.Done():
			t.Fatal("restarted worker did not finish")
		case <-ticker.C:
		}
	}
	if _, err := next.CancelCopyTask(ctx, owner, id); !errors.Is(err, ErrCopyTaskTerminal) {
		t.Fatalf("completed cancellation accepted: %v", err)
	}
	stopNext()
	<-nextDone
	in.RequestID = "aa000000-0000-4000-8000-000000000006"
	out, err := next.StartCopyTask(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		cancelled, err := next.CancelCopyTask(ctx, owner, out.ID)
		if err != nil || cancelled.State != "cancelled" {
			t.Fatalf("cancel replay: %+v %v", cancelled, err)
		}
	}
}
