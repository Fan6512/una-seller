package meli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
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
// MissingImageGroups counts current gallery/SKU groups without a main slot;
// nil means no current product. Completed may lose ProductID if deleted.
type CopyTaskStatus struct {
	ID                 string     `json:"id"`
	State              string     `json:"state"`
	ProductID          *string    `json:"product_id"`
	ErrorCode          string     `json:"error_code,omitempty"`
	PublicationBlocked bool       `json:"publication_blocked"`
	ImageCount         int        `json:"image_count"`
	PendingImages      int        `json:"pending_images"`
	ReadyImages        int        `json:"ready_images"`
	FailedImages       int        `json:"failed_images"`
	UnresolvedImages   int        `json:"unresolved_images"`
	ReviewCount        int        `json:"review_count"`
	MissingImageGroups *int       `json:"missing_image_groups"`
	UpdatedAt          time.Time  `json:"updated_at"`
	FinishedAt         *time.Time `json:"finished_at,omitempty"`
}

func (s *Service) CopyTasksEnabled() bool { return s != nil && s.cfg.CopyTasksEnabled }

// CopyTaskLocalAPIsEnabled is independent of dispatch readiness only for
// the controlled candidate; each read/control rechecks DB access policy.
func (s *Service) CopyTaskLocalAPIsEnabled() bool {
	return s.CopyTasksEnabled() || (s != nil && s.copyWorkerAccess != nil)
}

// DisableCopyTasks is a startup-only, monotonic downgrade. Call before the
// HTTP handler serves requests or either copy worker is started.
func (s *Service) DisableCopyTasks() {
	if s != nil {
		s.cfg.CopyTasksEnabled = false
	}
}

var ErrCopyTaskSchemaUnavailable = errors.New("copy task schema unavailable: 0043 task_kind default, validated kind constraints, or batch guard trigger missing")

func (s *Service) CheckCopyTaskSchema(ctx context.Context) error {
	var ready bool
	err := s.db.QueryRow(ctx, `SELECT to_regclass('app.meli_copy_tasks') IS NOT NULL
 AND to_regclass('app.media_refs') IS NOT NULL AND to_regclass('app.media_assets') IS NOT NULL
 AND (SELECT count(*) FROM information_schema.columns WHERE table_schema='app' AND table_name='meli_copy_tasks'
 AND column_name IN ('copy_reviewed_revision','task_kind'))=2
 AND EXISTS (
  SELECT 1 FROM pg_attribute a JOIN pg_attrdef d ON d.adrelid=a.attrelid AND d.adnum=a.attnum
  WHERE a.attrelid=to_regclass('app.meli_copy_tasks') AND a.attname='task_kind'
    AND NOT a.attisdropped AND a.attnotnull
    AND pg_get_expr(d.adbin,d.adrelid)='''single_copy''::text'
 )
 AND (SELECT count(*) FROM pg_constraint
  WHERE conrelid=to_regclass('app.meli_copy_tasks')
    AND conname IN ('meli_copy_tasks_kind_state_check','meli_copy_tasks_kind_association_check')
    AND contype='c' AND convalidated)=2
 AND EXISTS (SELECT 1 FROM pg_trigger
  WHERE tgrelid=to_regclass('app.meli_copy_tasks')
    AND tgname='meli_copy_tasks_batch_guard' AND NOT tgisinternal AND tgenabled IN ('O','A'))`).Scan(&ready)
	if err != nil {
		return fmt.Errorf("copy task schema preflight query failed: %w", err)
	}
	if !ready {
		return ErrCopyTaskSchemaUnavailable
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
	if !s.CopyTaskLocalAPIsEnabled() {
		return CopyTaskStatus{}, ErrCopyTasksDisabled
	}
	if !validUUID(owner) || !validUUID(id) {
		return CopyTaskStatus{}, ErrCopyTaskNotFound
	}
	q := copyTaskReader(s.db)
	if p := s.copyWorkerAccess; p != nil {
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return CopyTaskStatus{}, err
		}
		defer tx.Rollback(ctx)
		if err := p.lock(ctx, tx, false, ErrCopyTasksDisabled); err != nil {
			return CopyTaskStatus{}, err
		}
		if err := p.lockSingle(ctx, tx, owner, id); err != nil {
			return CopyTaskStatus{}, err
		}
		q = tx
	}
	return scanSingleCopyStatus(ctx, q, owner, id)
}

func scanSingleCopyStatus(ctx context.Context, q copyTaskReader, owner, id string) (CopyTaskStatus, error) {
	var out CopyTaskStatus
	err := q.QueryRow(ctx, `SELECT t.id::text,t.state,t.product_id::text,t.error_code,t.publication_blocked,
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.state='pending'),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.state='ready'),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.state='failed' AND r.copy_error_code<>'source_missing'),
 (SELECT count(*) FROM app.media_refs r WHERE r.owner_user_id=t.owner_user_id AND r.own_product_id=t.product_id AND r.copy_error_code='source_missing'),
 jsonb_array_length(t.review),
 (SELECT (SELECT count(*) FROM (
  SELECT ''::text AS variant_key
  UNION ALL SELECT v->>'variant_id' FROM jsonb_array_elements(
   CASE WHEN jsonb_typeof(p.listing_fields->'variants')='array' THEN p.listing_fields->'variants' ELSE '[]'::jsonb END) v
 ) g WHERE NOT EXISTS (SELECT 1 FROM app.media_refs r
  WHERE r.owner_user_id=p.owner_user_id AND r.own_product_id=p.id AND r.variant_key=g.variant_key AND r.position=0))
 FROM app.own_products p WHERE p.owner_user_id=t.owner_user_id AND p.id=t.product_id),
 t.updated_at,t.finished_at
 FROM app.meli_copy_tasks t WHERE t.id=$1::uuid AND t.owner_user_id=$2::uuid AND t.task_kind='single_copy'`, id, owner).Scan(
		&out.ID, &out.State, &out.ProductID, &out.ErrorCode, &out.PublicationBlocked,
		&out.ImageCount, &out.PendingImages, &out.ReadyImages, &out.FailedImages, &out.UnresolvedImages, &out.ReviewCount, &out.MissingImageGroups, &out.UpdatedAt, &out.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return CopyTaskStatus{}, ErrCopyTaskNotFound
	}
	return out, err
}

func (s *Service) CancelCopyTask(ctx context.Context, owner, id string) (CopyTaskStatus, error) {
	if !s.CopyTaskLocalAPIsEnabled() {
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

// A partial 0043 installation must not disable the independent single queue.
func (s *Service) checkBatchWorkerSchema(ctx context.Context) error {
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		return err
	}
	var ready bool
	err := s.db.QueryRow(ctx, `WITH required(rel,guard,integrity) AS (VALUES
 ('app.meli_copy_batches','meli_copy_batches_guard','meli_copy_batches_integrity_deferred'),
 ('app.meli_copy_batch_selections','meli_copy_batch_selections_guard','meli_copy_batch_selections_integrity_deferred'),
 ('app.meli_copy_batch_groups','meli_copy_batch_groups_guard','meli_copy_batch_groups_integrity_deferred'),
 ('app.meli_copy_batch_group_evidence','meli_copy_batch_group_evidence_immutable','meli_copy_batch_group_evidence_integrity_deferred'),
 ('app.meli_copy_tasks','meli_copy_tasks_batch_guard','meli_copy_tasks_batch_integrity_deferred'))
 SELECT count(*)=5 FROM required r
 JOIN pg_trigger g ON g.tgrelid=to_regclass(r.rel) AND g.tgname=r.guard
 JOIN pg_trigger d ON d.tgrelid=g.tgrelid AND d.tgname=r.integrity
 WHERE g.tgenabled IN ('O','A') AND d.tgenabled IN ('O','A') AND d.tgdeferrable AND d.tginitdeferred
 AND EXISTS (SELECT 1 FROM pg_index i WHERE i.indexrelid=to_regclass('app.meli_copy_tasks_one_coordinator_idx') AND i.indisvalid AND i.indisunique)
 AND EXISTS (SELECT 1 FROM pg_index i WHERE i.indexrelid=to_regclass('app.meli_copy_tasks_one_group_child_idx') AND i.indisvalid AND i.indisunique)
 AND EXISTS (SELECT 1 FROM pg_index i WHERE i.indexrelid=to_regclass('app.meli_copy_batch_one_successor_idx') AND i.indisvalid AND i.indisunique)
 AND EXISTS (SELECT 1 FROM pg_trigger g WHERE g.tgrelid=to_regclass('app.meli_copy_batches') AND g.tgname='meli_copy_batch_parent_immutable' AND g.tgenabled IN ('O','A'))`).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return errors.New("missing batch integrity guards or unique task indexes")
	}
	return nil
}

func (s *Service) runCopyBatchCoordinatorStep(parent context.Context) (bool, error) {
	ctx, cancel := copyWorkerStepContext(parent)
	defer cancel()
	ctx = withImportSourceLane(ctx, importSourceLaneCoordinator)
	task, err := s.claimCopyBatchCoordinatorTask(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.runCopyBatchCoordinator(ctx, task)
}

func (s *Service) runCopyBatchChildStep(parent context.Context) (bool, error) {
	return s.processCopyBatchChild(withImportSourceLane(parent, importSourceLaneChild))
}

func (s *Service) runCopyWorkerLane(ctx context.Context, logger *log.Logger, idlePoll time.Duration, step func(context.Context) (bool, error)) {
	for ctx.Err() == nil {
		worked, err := step(ctx)
		if err != nil && ctx.Err() == nil {
			// Never log provider bodies, URLs, checkpoint data or credentials.
			logger.Print("product copy worker step deferred or failed")
		}
		if worked && err == nil {
			continue
		}
		timer := time.NewTimer(idlePoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// A batch-enabled process runs one poller for each task kind. The shared
// request gate, not sequential task-step polling, arbitrates provider GETs.
func (s *Service) RunCopyWorker(ctx context.Context, logger *log.Logger) {
	if !s.CopyTasksEnabled() {
		return
	}
	if logger == nil {
		logger = log.Default()
	}
	// Formal deployment configuration selects the controlled runtime. It
	// never falls through to the legacy worker on policy, schema or lock
	// failure; batch-only schema failures keep the single lane running.
	if s.copyControl != nil {
		if s.copyControl.mode == "off" {
			return
		}
		if err := superviseCopyWorker(ctx, logger, s.runCopyWorkerFormal, waitForCopyRetry); err != nil && ctx.Err() == nil {
			logger.Printf("controlled copy worker stopped or unavailable reason=%s", copyWorkerStopReason(err))
		}
		return
	}
	// Only internal isolated callers can put this unexported mode key in
	// the root context. No deployment configuration opens the new contract.
	if mode, isolated := ctx.Value(copyWorkerEpochModeKey{}).(copycontrol.SessionMode); isolated {
		if err := s.runCopyWorkerWithEpoch(ctx, logger, mode); err != nil && ctx.Err() == nil {
			logger.Printf("controlled copy worker stopped or unavailable reason=%s", copyWorkerStopReason(err))
		}
		return
	}
	if s.copyWorkerAccess != nil {
		return // controlled policy must never fall through to the old worker
	}
	batch := s.CopyBatchCoordinatorEnabled()
	if batch {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := s.checkBatchWorkerSchema(check)
		cancel()
		if err != nil {
			logger.Printf("batch copy disabled: worker schema preflight failed: %v", err)
			batch = false
		}
	}
	if !batch {
		s.runCopyWorkerLane(ctx, logger, 250*time.Millisecond, s.runCopyTaskStep)
		return
	}
	if !s.batchWorker.CompareAndSwap(nil, &ctx) {
		return
	}
	defer s.batchWorker.Store(nil)

	var workers sync.WaitGroup
	workers.Add(3)
	go func() {
		defer workers.Done()
		s.runCopyWorkerLane(ctx, logger, 250*time.Millisecond, s.runCopyTaskStep)
	}()
	go func() {
		defer workers.Done()
		s.runCopyWorkerLane(ctx, logger, 500*time.Millisecond, s.runCopyBatchCoordinatorStep)
	}()
	go func() {
		defer workers.Done()
		s.runCopyWorkerLane(ctx, logger, 500*time.Millisecond, s.runCopyBatchChildStep)
	}()
	workers.Wait()
}
