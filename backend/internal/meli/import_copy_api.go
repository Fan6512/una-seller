package meli

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrCopyTasksDisabled = errors.New("copy tasks disabled")
	ErrCopyTaskNotFound  = errors.New("copy task not found")
	ErrCopyTaskTerminal  = errors.New("copy task already terminal")
)

// CopyTaskInput is a single explicit source selection; no credentials,
// source URLs, owner or target shop are accepted from the client.
type CopyTaskInput struct {
	RequestID string `json:"request_id"`
	StoreID   string `json:"store_id"`
	Site      string `json:"site_id"`
	Logistic  string `json:"logistic_type"`
	ItemID    string `json:"item_id"`
}

// Completed means product data and current refs committed, not images ready.
// Counts describe current slots, not the immutable source image plan:
// image_count = pending + ready + failed (excluding source_missing) + unresolved.
// ReviewCount remains the historical conversion review count.
type CopyTaskStatus struct {
	ID                 string     `json:"id"`
	State              string     `json:"state"`
	ProductID          *string    `json:"product_id"`
	ErrorCode          string     `json:"error_code,omitempty"`
	PublicationBlocked bool       `json:"publication_blocked"`
	SlotsInitialized   bool       `json:"slots_initialized"`
	ImageCount         int        `json:"image_count"`
	PendingImages      int        `json:"pending_images"`
	ReadyImages        int        `json:"ready_images"`
	FailedImages       int        `json:"failed_images"`
	UnresolvedImages   int        `json:"unresolved_images"`
	ReviewCount        int        `json:"review_count"`
	UpdatedAt          time.Time  `json:"updated_at"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
}

func (s *Service) CopyTasksEnabled() bool { return s != nil && s.cfg.CopyTasksEnabled }

func (s *Service) CheckCopyTaskSchema(ctx context.Context) error {
	var ready bool
	err := s.db.QueryRow(ctx, `SELECT to_regclass('app.meli_copy_tasks') IS NOT NULL
 AND to_regclass('app.media_refs') IS NOT NULL AND to_regclass('app.media_assets') IS NOT NULL
 AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='app' AND table_name='meli_copy_tasks'
 AND column_name IN ('copy_slots_initialized','copy_reviewed_revision'))=2`).Scan(&ready)
	if err != nil || !ready {
		return errors.New("copy task schema unavailable")
	}
	return nil
}

func (s *Service) StartCopyTask(ctx context.Context, owner string, in CopyTaskInput) (CopyTaskStatus, error) {
	if !s.CopyTasksEnabled() {
		return CopyTaskStatus{}, ErrCopyTasksDisabled
	}
	result, err := s.enqueueCopyTask(ctx, owner, in.StoreID, in.RequestID, ListingScope{Site: in.Site, Logistic: in.Logistic}, in.ItemID)
	if err != nil {
		return CopyTaskStatus{}, err
	}
	// The request UUID is durable even if this separate readback fails.
	return s.GetCopyTask(ctx, owner, result.ID)
}

func (s *Service) GetCopyTask(ctx context.Context, owner, id string) (CopyTaskStatus, error) {
	if !s.CopyTasksEnabled() {
		return CopyTaskStatus{}, ErrCopyTasksDisabled
	}
	if !validUUID(owner) || !validUUID(id) {
		return CopyTaskStatus{}, ErrCopyTaskNotFound
	}
	var out CopyTaskStatus
	err := s.db.QueryRow(ctx, `SELECT t.id::text,t.state,t.product_id::text,t.error_code,t.publication_blocked,t.copy_slots_initialized,
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.state='pending'),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.state='ready'),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.state='failed' AND r.copy_error_code<>'source_missing'),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.copy_error_code='source_missing'),
 jsonb_array_length(t.review),t.updated_at,t.finished_at
 FROM app.meli_copy_tasks t WHERE t.id=$1::uuid AND t.owner_user_id=$2::uuid`, id, owner).Scan(
		&out.ID, &out.State, &out.ProductID, &out.ErrorCode, &out.PublicationBlocked, &out.SlotsInitialized,
		&out.ImageCount, &out.PendingImages, &out.ReadyImages, &out.FailedImages, &out.UnresolvedImages, &out.ReviewCount, &out.UpdatedAt, &out.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return CopyTaskStatus{}, ErrCopyTaskNotFound
	}
	return out, err
}

func (s *Service) CancelCopyTask(ctx context.Context, owner, id string) (CopyTaskStatus, error) {
	if !s.CopyTasksEnabled() {
		return CopyTaskStatus{}, ErrCopyTasksDisabled
	}
	current, err := s.GetCopyTask(ctx, owner, id)
	if err != nil || current.State == "cancelled" {
		return current, err
	}
	if _, err := s.cancelCopyTask(ctx, owner, id); err != nil {
		return CopyTaskStatus{}, err
	}
	current, err = s.GetCopyTask(ctx, owner, id)
	if err == nil && current.State != "cancelled" {
		return current, ErrCopyTaskTerminal
	}
	return current, err
}

// One worker per service process. SKIP LOCKED and lease fencing coordinate
// independent processes. No scan or task creation occurs on startup.
func (s *Service) RunCopyWorker(ctx context.Context, logger *log.Logger) {
	if !s.CopyTasksEnabled() {
		return
	}
	if logger == nil {
		logger = log.Default()
	}
	for ctx.Err() == nil {
		worked, err := s.runCopyTaskStep(ctx)
		if err != nil && ctx.Err() == nil {
			// Never log provider bodies, URLs, checkpoint data or credentials.
			logger.Print("product copy worker step deferred or failed")
		}
		if worked && err == nil {
			continue
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
