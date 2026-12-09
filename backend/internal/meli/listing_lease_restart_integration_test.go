package meli

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A held listing lease and its cursor checkpoint survive a real PostgreSQL
// restart. Shutdown cleanup must then discard the uncertain cursor while
// retaining discovered IDs; stale lease tokens must remain fenced.
func TestListingWorkerLeaseRestartPostgres(t *testing.T) {
	phase := os.Getenv("TEST_RESTART_PHASE")
	if phase == "" {
		t.Skip("executed separately with a real PostgreSQL restart")
	}
	if phase != "before" && phase != "after" {
		t.Fatalf("invalid TEST_RESTART_PHASE %q", phase)
	}
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("TEST_DATABASE_URL is required for PostgreSQL restart test")
	}
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service, err := NewService(db, Config{ClientID: "synthetic", ClientSecret: "synthetic",
		RedirectURI:        "https://example.invalid" + CallbackPath,
		TokenEncryptionKey: base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "3b1c0000-0000-4000-8000-0000000000d1"
	const store = "3b1c0000-0000-4000-8000-0000000000d2"
	clean := func() {
		for _, query := range []string{
			"DELETE FROM app.meli_listing_tasks WHERE store_id=$1::uuid",
			"DELETE FROM app.meli_store_connections WHERE id=$1::uuid",
			"DELETE FROM app.users WHERE id=$1::uuid",
		} {
			arg := store
			if query == "DELETE FROM app.users WHERE id=$1::uuid" {
				arg = owner
			}
			if _, err := db.Exec(ctx, query, arg); err != nil {
				t.Errorf("restart fixture cleanup: %v", err)
			}
		}
	}

	if phase == "before" {
		if err := migrations.Apply(ctx, db); err != nil {
			t.Fatal(err)
		}
		clean()
		access, err := service.cipher.Seal("synthetic_restart_access", tokenAAD(owner, "900888", "access"))
		if err != nil {
			t.Fatal(err)
		}
		refresh, err := service.cipher.Seal("synthetic_restart_refresh", tokenAAD(owner, "900888", "refresh"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1::uuid)`, owner); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO app.meli_store_connections
 (id,owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 VALUES ($1::uuid,$2::uuid,'900888',$3,$4,now()+interval '1 hour','[]','verified')`, store, owner, access, refresh); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO app.meli_listing_tasks
 (store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,next_due_at)
 VALUES ($1::uuid,$2::uuid,'900888','CBT','','900888','-infinity')`, store, owner); err != nil {
			t.Fatal(err)
		}
		claim, err := service.claimListingTask(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if claim.Store != store {
			t.Fatalf("claimed foreign task %s instead of the restart fixture", claim.ID)
		}
		// Keep the lease live across the outage and persist cursor progress.
		if _, err = db.Exec(ctx, `UPDATE app.meli_listing_tasks SET scroll_id='restart-scroll',scroll_id_updated_at=clock_timestamp(),
 reported_total=1,incomplete_scan_retries=1,consecutive_failures=2,cursor_expiry_restarts=2,
 lease_until=now()+interval '10 minutes' WHERE id=$1::uuid`,
			claim.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO app.meli_listing_task_items(task_id,listing_id)
			VALUES($1::uuid,'CBT101')`, claim.ID); err != nil {
			t.Fatal(err)
		}
		return
	}

	defer clean()
	var id, state, scrollID string
	var token *string
	var scanComplete, cursorTimestampNull bool
	if err := db.QueryRow(ctx, `SELECT id::text,state,scroll_id,scroll_id_updated_at IS NULL,lease_token::text,scan_complete
 FROM app.meli_listing_tasks WHERE store_id=$1::uuid`, store).
		Scan(&id, &state, &scrollID, &cursorTimestampNull, &token, &scanComplete); err != nil {
		t.Fatal(err)
	}
	if state != "running" || token == nil || scrollID != "restart-scroll" || cursorTimestampNull || scanComplete {
		t.Fatalf("lease/cursor checkpoint did not survive the restart: state=%s token=%v scroll=%q cursor_time_null=%t complete=%v",
			state, token, scrollID, cursorTimestampNull, scanComplete)
	}
	held := listingTaskClaim{ID: id, LeaseToken: *token}
	if err := service.releaseListingTaskLeaseForShutdown(ctx, held); err != nil {
		t.Fatal(err)
	}
	var errorCode, clearedCursor string
	var released *string
	var cursorTimeNull, totalNull bool
	var restarts, expiryRestarts, items int
	if err := db.QueryRow(ctx, `SELECT state,error_code,scroll_id,scroll_id_updated_at IS NULL,
		reported_total IS NULL,scan_restarts,cursor_expiry_restarts,lease_token::text,
		(SELECT count(*) FROM app.meli_listing_task_items WHERE task_id=$1::uuid)
		FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).
		Scan(&state, &errorCode, &clearedCursor, &cursorTimeNull, &totalNull, &restarts, &expiryRestarts, &released, &items); err != nil {
		t.Fatal(err)
	}
	if state != "retry_wait" || errorCode != "listing_worker_shutdown" || released != nil ||
		clearedCursor != "" || !cursorTimeNull || !totalNull || restarts != 1 || expiryRestarts != 2 || items != 1 {
		t.Fatalf("restart cleanup did not safely reset cursor and release lease: state=%s code=%s cursor=%q cursor_null=%t total_null=%t restarts=%d expiry_restarts=%d token=%v items=%d",
			state, errorCode, clearedCursor, cursorTimeNull, totalNull, restarts, expiryRestarts, released, items)
	}

	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET next_due_at='-infinity' WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	claimed, err := service.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.ID != id || claimed.LeaseToken == *token || claimed.ScrollID != "" {
		t.Fatalf("reclaim after restart did not start a fresh scan: id=%s token=%s scroll=%q",
			claimed.ID, claimed.LeaseToken, claimed.ScrollID)
	}
	if _, err := service.claimListingTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("a second worker duplicated the running lease: %v", err)
	}
	// The pre-restart token must not release the lease owned by the new claim.
	if err := service.releaseListingTaskLeaseForShutdown(ctx, held); err != nil {
		t.Fatal(err)
	}
	var currentToken *string
	if err := db.QueryRow(ctx, `SELECT lease_token::text FROM app.meli_listing_tasks WHERE id=$1::uuid`, id).Scan(&currentToken); err != nil {
		t.Fatal(err)
	}
	if currentToken == nil || *currentToken != claimed.LeaseToken {
		t.Fatalf("stale restart token touched the new lease: got=%v want=%s", currentToken, claimed.LeaseToken)
	}

	// A crashed worker's expired lease is reclaimed once, not executed twice.
	if _, err := db.Exec(ctx, `UPDATE app.meli_listing_tasks SET lease_until=now()-interval '1 second'
 WHERE id=$1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := service.claimListingTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reclaimed.ID != id || !reclaimed.Reclaimed || reclaimed.LeaseToken == claimed.LeaseToken {
		t.Fatalf("expired lease was not reclaimed safely: %+v", reclaimed)
	}
	var tasks int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM app.meli_listing_tasks WHERE store_id=$1::uuid`, store).Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if tasks != 1 {
		t.Fatalf("restart produced %d task rows for one scope, want 1", tasks)
	}
}
