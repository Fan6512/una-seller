package meli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// This runs against the existing isolated copy fixture and intentionally does
// not alter D3.5B's historical counted evidence set.
func TestStorePauseCopyAdmissionPostgres(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The refresh fixture deliberately seeds an expired token; copy admission
	// needs a fresh local credential and never calls the provider.
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '1 hour' WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, store); err != nil {
		t.Fatal(err)
	}
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	req := "db000000-0000-4000-8000-000000000001"
	single, err := s.enqueueCopyTask(ctx, owner, store, req, scope, "MLB900701")
	if err != nil {
		t.Fatal(err)
	}
	batchIn := wb06D35BInput("db000000-0000-4000-8000-000000000002", store, "MLB900702", "MLB900703")
	batch, err := s.createCopyBatchRecord(ctx, owner, batchIn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.updateStoreOperationPreference(ctx, owner, store, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("paused single claimed: %v", err)
	}
	if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("paused coordinator claimed: %v", err)
	}
	again, err := s.enqueueCopyTask(ctx, owner, store, req, scope, "MLB900701")
	if err != nil || again.ID != single.ID {
		t.Fatalf("paused single replay: %v", err)
	}
	againBatch, err := s.createCopyBatchRecord(ctx, owner, batchIn)
	if err != nil || againBatch != batch {
		t.Fatalf("paused batch replay: %v", err)
	}
	if _, err = s.enqueueCopyTask(ctx, owner, store, "db000000-0000-4000-8000-000000000003", scope, "MLB900704"); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatalf("new single: %v", err)
	}
	if _, err = s.createCopyBatchRecord(ctx, owner, wb06D35BInput("db000000-0000-4000-8000-000000000004", store, "MLB900705", "MLB900706")); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatalf("new batch: %v", err)
	}
	var tasks, batches int
	if err := db.QueryRow(ctx, `SELECT (SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND task_kind='single_copy'),(SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid)`, owner).Scan(&tasks, &batches); err != nil || tasks != 1 || batches != 1 {
		t.Fatalf("paused admission changed history counts: %d/%d %v", tasks, batches, err)
	}
	if _, err = s.updateStoreOperationPreference(ctx, owner, store, false, true); err != nil {
		t.Fatal(err)
	}
	coordinator, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil || coordinator.BatchID != batch {
		t.Fatalf("resumed coordinator: %+v %v", coordinator, err)
	}
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.reserveCopyBatchCoordinatorGET(ctx, coordinator); !errors.Is(err, ErrStoreOperationsPaused) {
		t.Fatalf("paused claimed coordinator reserved: %v", err)
	}
	var reserved int
	if err := db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, batch).Scan(&reserved); err != nil || reserved != 0 {
		t.Fatalf("paused reservation charged: %d %v", reserved, err)
	}
	if _, err := s.updateStoreOperationPreference(ctx, owner, store, false, true); err != nil {
		t.Fatal(err)
	}
	if err := s.reserveCopyBatchCoordinatorGET(ctx, coordinator); err != nil {
		t.Fatalf("resumed claim reservation: %v", err)
	}
	if _, err = s.enqueueCopyTask(ctx, owner, store, "db000000-0000-4000-8000-000000000003", scope, "MLB900704"); err != nil {
		t.Fatalf("resumed single: %v", err)
	}
}
