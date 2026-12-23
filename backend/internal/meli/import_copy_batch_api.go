package meli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrCopyBatchesDisabled        = errors.New("copy batch APIs disabled")
	ErrCopyBatchNotFound          = errors.New("copy batch not found")
	ErrCopyBatchRequestConflict   = errors.New("copy batch request id payload conflict")
	ErrCopyBatchAnchorUnavailable = errors.New("copy batch has no authorized coordinator anchor")
	ErrCopyBatchTerminal          = errors.New("copy batch already terminal")
	ErrCopyBatchCompletionPending = errors.New("copy batch work is complete and awaits final settlement")
	ErrCopyBatchInvalid           = errors.New("invalid copy batch request")
	ErrCopyBatchIDUnavailable     = errors.New("unable to allocate an isolated copy batch task id")
	ErrCopyBatchSelectionTooSmall = errors.New("normalized copy batch must contain at least two selections")
	ErrCopyBatchVersionConflict   = errors.New("copy batch control version conflict")
	ErrCopyBatchPausePending      = errors.New("copy batch pause has not converged")
)

type CopyBatchSelectionInput struct {
	StoreID  string `json:"store_id"`
	Site     string `json:"site_id"`
	Logistic string `json:"logistic_type"`
	ItemID   string `json:"item_id"`
}

type CopyBatchInput struct {
	RequestID  string                    `json:"request_id"`
	Selections []CopyBatchSelectionInput `json:"selections"`
}

type CopyBatchSelectionTooSmallError struct {
	Selection CopyBatchSelectionInput
}

func (e *CopyBatchSelectionTooSmallError) Error() string {
	return ErrCopyBatchSelectionTooSmall.Error()
}
func (e *CopyBatchSelectionTooSmallError) Is(target error) bool {
	return target == ErrCopyBatchSelectionTooSmall
}

type CopyBatchStats struct {
	SelectionCount    int `json:"selection_count"`
	CompletedRows     int `json:"completed_rows"`
	CompletedProducts int `json:"completed_products"`
	DeduplicatedRows  int `json:"deduplicated_rows"`
	ActiveRows        int `json:"active_rows"`
	NeedsReviewRows   int `json:"needs_review_rows"`
	RejectedRows      int `json:"rejected_rows"`
	CancelledRows     int `json:"cancelled_rows"`
	ActiveGroups      int `json:"active_groups"`
	NeedsReviewGroups int `json:"needs_review_groups"`
}

type CopyBatchSelectionStatus struct {
	Ordinal              int     `json:"ordinal"`
	StoreID              string  `json:"store_id"`
	Site                 string  `json:"site_id"`
	Logistic             string  `json:"logistic_type"`
	ItemID               string  `json:"item_id"`
	State                string  `json:"state"`
	ReasonCode           string  `json:"reason_code,omitempty"`
	ReasonMessage        string  `json:"reason_message,omitempty"`
	SuggestedAction      string  `json:"suggested_action,omitempty"`
	ContinuationEligible bool    `json:"continuation_eligible"`
	GroupID              *string `json:"group_id,omitempty"`
	GroupState           *string `json:"group_state,omitempty"`
	TaskState            *string `json:"task_state,omitempty"`
	ProductID            *string `json:"product_id,omitempty"`
}

type CopyBatchStatus struct {
	NextDueAt              *time.Time                 `json:"next_due_at"`
	ExecutionBlock         string                     `json:"execution_block,omitempty"`
	RunningTasks           int                        `json:"-"`
	WaitingTasks           int                        `json:"-"`
	ActiveTasks            int                        `json:"-"`
	Actions                []string                   `json:"actions"`
	ContinuationCandidates int                        `json:"continuation_candidates"`
	ID                     string                     `json:"id"`
	ParentBatchID          *string                    `json:"parent_batch_id"`
	SuccessorID            *string                    `json:"successor_id"`
	DisplayState           string                     `json:"display_state"`
	RequestID              string                     `json:"request_id"`
	State                  string                     `json:"state"`
	PlanRevision           int                        `json:"plan_revision"`
	CoordinatorState       string                     `json:"coordinator_state"`
	Stats                  CopyBatchStats             `json:"stats"`
	Selections             []CopyBatchSelectionStatus `json:"selections"`
	ControlVersion         int64                      `json:"control_version"`
	PausedAt               *time.Time                 `json:"paused_at"`
	CreatedAt              time.Time                  `json:"created_at"`
	UpdatedAt              time.Time                  `json:"updated_at"`
	FinishedAt             *time.Time                 `json:"finished_at,omitempty"`
	CancelledAt            *time.Time                 `json:"cancelled_at,omitempty"`
}

// A configured process without a live dispatcher cannot accept new work.
func (s *Service) CopyBatchAPIsEnabled() bool {
	if s != nil && s.copyWorkerAccess != nil {
		return true // per-action policy/health checks run inside each transaction
	}
	if !s.CopyBatchCoordinatorEnabled() {
		return false
	}
	worker := s.batchWorker.Load()
	return worker != nil && (*worker).Err() == nil
}

func (s *Service) StartCopyBatch(ctx context.Context, owner string, in CopyBatchInput) (CopyBatchStatus, error) {
	if !s.CopyBatchAPIsEnabled() {
		return CopyBatchStatus{}, ErrCopyBatchesDisabled
	}
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		return CopyBatchStatus{}, err
	}
	return s.getCopyBatch(ctx, owner, id)
}

func (s *Service) GetCopyBatch(ctx context.Context, owner, id string) (CopyBatchStatus, error) {
	if !s.CopyBatchAPIsEnabled() {
		return CopyBatchStatus{}, ErrCopyBatchesDisabled
	}
	return s.getCopyBatch(ctx, owner, id)
}

func (s *Service) CancelCopyBatch(ctx context.Context, owner, id string) (CopyBatchStatus, error) {
	return s.CancelCopyBatchVersioned(ctx, owner, id, nil)
}

func (s *Service) CancelCopyBatchVersioned(ctx context.Context, owner, id string, expectedVersion *int64) (CopyBatchStatus, error) {
	if !s.CopyBatchAPIsEnabled() {
		return CopyBatchStatus{}, ErrCopyBatchesDisabled
	}
	if err := s.cancelCopyBatchRecordVersioned(ctx, owner, id, expectedVersion); err != nil {
		return CopyBatchStatus{}, err
	}
	return s.getCopyBatch(context.WithoutCancel(ctx), owner, id)
}

func (s *Service) PauseCopyBatch(ctx context.Context, owner, id string, expectedVersion int64) (CopyBatchStatus, error) {
	if !s.CopyBatchAPIsEnabled() {
		return CopyBatchStatus{}, ErrCopyBatchesDisabled
	}
	if err := s.controlCopyBatchRecord(ctx, owner, id, expectedVersion, "pause"); err != nil {
		return CopyBatchStatus{}, err
	}
	return s.getCopyBatch(context.WithoutCancel(ctx), owner, id)
}

func (s *Service) ResumeCopyBatch(ctx context.Context, owner, id string, expectedVersion int64) (CopyBatchStatus, error) {
	if !s.CopyBatchAPIsEnabled() || s.copyBatchUnavailable.Load() {
		return CopyBatchStatus{}, ErrCopyBatchesDisabled
	}
	if err := s.controlCopyBatchRecord(ctx, owner, id, expectedVersion, "resume"); err != nil {
		return CopyBatchStatus{}, err
	}
	return s.getCopyBatch(context.WithoutCancel(ctx), owner, id)
}

type copyBatchLocalStore struct {
	operationsPaused bool
	sellerID         string
	status           string
	marketsJSON      []byte
	marketsStatus    string
}

type copyBatchSelectionAdmission struct {
	merchant string
	child    string
	reason   string
	valid    bool
}

func copyBatchSelectionChild(marketsJSON []byte, selection copyBatchSelection) (string, string) {
	var markets []Marketplace
	if err := json.Unmarshal(marketsJSON, &markets); err != nil || markets == nil || len(markets) > 32 {
		return "", "marketplace_mapping_invalid"
	}
	seen := make(map[[2]string]bool, len(markets))
	child := ""
	matches := 0
	for _, market := range markets {
		site, mode, userID := market.SiteID, market.LogisticType, market.UserID.String()
		key := [2]string{site, mode}
		if len(site) < 3 || len(site) > 8 || strings.ToUpper(site) != site ||
			strings.TrimSpace(site) != site || !sellerID.MatchString(userID) || userID == "0" ||
			len(userID) > 64 || mode == "" || mode != strings.TrimSpace(mode) ||
			len(mode) > 40 || seen[key] {
			return "", "marketplace_mapping_invalid"
		}
		seen[key] = true
		if site == selection.Site && mode == selection.Logistic {
			matches++
			child = userID
		}
	}
	if matches == 0 {
		return "", "site_not_authorized"
	}
	if matches != 1 {
		return "", "marketplace_mapping_invalid"
	}
	return child, ""
}

type copyBatchIDGenerator func(context.Context, pgx.Tx) (string, error)

func randomCopyBatchID(ctx context.Context, tx pgx.Tx) (string, error) {
	var id string
	err := tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id)
	return id, err
}

func (s *Service) createCopyBatchRecord(ctx context.Context, owner string, in CopyBatchInput) (string, error) {
	return s.createCopyBatchRecordWithID(ctx, owner, in, randomCopyBatchID)
}

func (s *Service) createCopyBatchRecordWithID(ctx context.Context, owner string, in CopyBatchInput, newID copyBatchIDGenerator) (string, error) {
	if s == nil || s.db == nil || !validUUID(owner) || !validUUID(in.RequestID) ||
		len(in.Selections) < 2 || len(in.Selections) > maxCopyBatchSelections || newID == nil {
		return "", ErrCopyBatchInvalid
	}
	requestID := strings.ToLower(in.RequestID)
	raw := make([]copyBatchSelection, 0, len(in.Selections))
	for _, selection := range in.Selections {
		raw = append(raw, copyBatchSelection{
			StoreID: selection.StoreID, Site: selection.Site,
			Logistic: selection.Logistic, ItemID: selection.ItemID,
		})
	}
	normalized, digest, err := normalizeCopyBatchSelections(raw)
	if err != nil {
		return "", ErrCopyBatchInvalid
	}
	// One 5-second deadline bounds the entire create operation, including all
	// collision retries. Attempts deliberately do not each receive a fresh
	// 5 seconds: retry amplification must not extend the frozen DB budget.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if s.copyWorkerAccess != nil && len(s.copyWorkerAccess.keys) == 0 {
		return "", ErrCopyBatchesDisabled
	}

	for attempt := 0; attempt < 5; attempt++ {
		tx, err := s.db.BeginTx(writeCtx, pgx.TxOptions{})
		if err != nil {
			return "", err
		}
		rollback := func() { _ = tx.Rollback(writeCtx) }
		if p := s.copyWorkerAccess; p != nil {
			// Replay must remain readable while intake is OFF/DRAIN. New
			// admission is checked separately after the replay lookup.
			if err := p.lock(writeCtx, tx, false, ErrCopyBatchesDisabled); err != nil {
				rollback()
				return "", err
			}
		}

		// Replay precedes current authorization checks: an old request remains
		// discoverable even if a store was disconnected after the first POST.
		var existingID, existingDigest string
		var existingParent *string
		err = tx.QueryRow(writeCtx, `SELECT id::text,payload_digest,parent_batch_id::text
 FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`,
			owner, requestID).Scan(&existingID, &existingDigest, &existingParent)
		if err == nil {
			if p := s.copyWorkerAccess; p != nil {
				if err := p.lockBatch(writeCtx, tx, owner, existingID); err != nil {
					rollback()
					return "", err
				}
			}
			rollback()
			if existingParent != nil || existingDigest != digest {
				return "", ErrCopyBatchRequestConflict
			}
			return existingID, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			rollback()
			return "", err
		}
		if p := s.copyWorkerAccess; p != nil {
			if s.copyBatchUnavailable.Load() {
				rollback()
				return "", ErrCopyBatchesDisabled
			}
			if err := p.lock(writeCtx, tx, true, ErrCopyBatchesDisabled); err != nil {
				rollback()
				return "", err
			}
		}
		if len(normalized) < 2 {
			rollback()
			return "", &CopyBatchSelectionTooSmallError{Selection: CopyBatchSelectionInput{
				StoreID: normalized[0].StoreID, Site: normalized[0].Site,
				Logistic: normalized[0].Logistic, ItemID: normalized[0].ItemID,
			}}
		}

		storeIDs := make([]string, 0, len(normalized))
		seenStores := make(map[string]bool, len(normalized))
		for _, selection := range normalized {
			if !seenStores[selection.StoreID] {
				seenStores[selection.StoreID] = true
				storeIDs = append(storeIDs, selection.StoreID)
			}
		}
		slices.Sort(storeIDs)
		if p := s.copyWorkerAccess; p != nil {
			if err := p.lockStores(writeCtx, tx, owner, storeIDs, ErrCopyBatchNotFound); err != nil {
				rollback()
				return "", err
			}
		}
		stores := make(map[string]copyBatchLocalStore, len(storeIDs))
		// Keep the deterministic store lock order while sending all bounded
		// lookups in one PostgreSQL round trip (at most 100 stores).
		storeBatch := &pgx.Batch{}
		for _, storeID := range storeIDs {
			storeBatch.Queue(`SELECT seller_id,status,marketplaces,marketplaces_status,NOT operations_enabled
 FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id=$2::uuid
 FOR SHARE`, owner, storeID)
		}
		storeResults := tx.SendBatch(writeCtx, storeBatch)
		for _, storeID := range storeIDs {
			var row copyBatchLocalStore
			err = storeResults.QueryRow().Scan(&row.sellerID, &row.status, &row.marketsJSON, &row.marketsStatus, &row.operationsPaused)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				_ = storeResults.Close()
				rollback()
				return "", err
			}
			stores[storeID] = row
		}
		if err := storeResults.Close(); err != nil {
			rollback()
			return "", err
		}

		// Preserve replay-first semantics even if another identical request
		// committed immediately before suspension acquired its store lock.
		for _, row := range stores {
			if row.operationsPaused {
				rollback()
				id, priorDigest, readErr := s.copyBatchIDByRequest(writeCtx, owner, requestID)
				if readErr == nil {
					if priorDigest != digest {
						return "", ErrCopyBatchRequestConflict
					}
					return id, nil
				}
				if !errors.Is(readErr, pgx.ErrNoRows) {
					return "", readErr
				}
				return "", ErrStoreOperationsPaused
			}
		}
		admissions := make([]copyBatchSelectionAdmission, len(normalized))
		anchor := -1
		for i, selection := range normalized {
			admission := copyBatchSelectionAdmission{}
			row, exists := stores[selection.StoreID]
			switch {
			case !exists:
				admission.reason = "store_not_found"
			case row.status != "connected":
				admission.reason = "authorization_unavailable"
			case !sellerID.MatchString(row.sellerID):
				admission.reason = "merchant_identity_invalid"
			case row.marketsStatus != "verified":
				admission.reason = "marketplace_mapping_unverified"
			default:
				admission.merchant = row.sellerID
				admission.child, admission.reason = copyBatchSelectionChild(row.marketsJSON, selection)
				admission.valid = admission.reason == ""
			}
			admissions[i] = admission
			if anchor < 0 && admission.valid {
				anchor = i
			}
		}
		if anchor < 0 {
			rollback()
			id, priorDigest, readErr := s.copyBatchIDByRequest(writeCtx, owner, requestID)
			if readErr == nil {
				if priorDigest != digest {
					return "", ErrCopyBatchRequestConflict
				}
				return id, nil
			}
			if !errors.Is(readErr, pgx.ErrNoRows) {
				return "", readErr
			}
			return "", ErrCopyBatchAnchorUnavailable
		}

		batchID, err := newID(writeCtx, tx)
		if err != nil {
			rollback()
			return "", err
		}
		if !validUUID(batchID) {
			rollback()
			return "", ErrCopyBatchIDUnavailable
		}
		batchID = strings.ToLower(batchID)
		err = tx.QueryRow(writeCtx, `INSERT INTO app.meli_copy_batches
 (id,owner_user_id,request_id,payload_digest)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4)
 ON CONFLICT DO NOTHING
 RETURNING id::text`, batchID, owner, requestID, digest).Scan(&existingID)
		if errors.Is(err, pgx.ErrNoRows) {
			rollback()
			id, priorDigest, readErr := s.copyBatchIDByRequest(writeCtx, owner, requestID)
			if readErr == nil {
				if priorDigest != digest {
					return "", ErrCopyBatchRequestConflict
				}
				return id, nil
			}
			if errors.Is(readErr, pgx.ErrNoRows) {
				// The generated Batch UUID collided with another Batch primary
				// key. No owner/request row exists, so retry with a new UUID.
				continue
			}
			return "", errors.Join(err, readErr)
		}
		if err != nil {
			rollback()
			return "", err
		}

		if err := insertCopyBatchSelectionsAndCoordinator(writeCtx, tx, owner, batchID, normalized, admissions, anchor); err != nil {
			rollback()
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			return "", err
		}

		if s.cfg.BatchCopyTasksEnabled && !s.CopyBatchAPIsEnabled() {
			rollback()
			return "", ErrCopyBatchesDisabled
		}
		if err := tx.Commit(writeCtx); err != nil {
			// COMMIT can succeed even when its response is lost. Read back the
			// owner/request/digest tuple before reporting a durable success.
			readCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			id, priorDigest, readErr := s.copyBatchIDByRequest(readCtx, owner, requestID)
			stop()
			if readErr == nil {
				if priorDigest != digest {
					return "", ErrCopyBatchRequestConflict
				}
				return id, nil
			}
			return "", errors.Join(err, readErr)
		}
		return batchID, nil
	}
	return "", ErrCopyBatchIDUnavailable
}

func insertCopyBatchSelectionsAndCoordinator(ctx context.Context, tx pgx.Tx, owner, batchID string, normalized []copyBatchSelection, admissions []copyBatchSelectionAdmission, anchor int) error {
	selectionBatch := &pgx.Batch{}
	for i, selection := range normalized {
		admission := admissions[i]
		state := "pending_identity"
		if !admission.valid {
			state = "rejected"
		}
		selectionBatch.Queue(`INSERT INTO app.meli_copy_batch_selections
 (owner_user_id,batch_id,ordinal,store_id,site_id,logistic_type,item_id,state,merchant_id,reason_code)
 VALUES($1::uuid,$2::uuid,$3,$4::uuid,$5,$6,$7,$8,NULLIF($9,''),$10)`,
			owner, batchID, i+1, selection.StoreID, selection.Site, selection.Logistic, selection.ItemID, state, admission.merchant, admission.reason)
	}
	results := tx.SendBatch(ctx, selectionBatch)
	for range normalized {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return err
		}
	}
	if err := results.Close(); err != nil {
		return err
	}
	selection, admission := normalized[anchor], admissions[anchor]
	var coordinatorID string
	return tx.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7,$8,'batch_resolve',$2::uuid)
 ON CONFLICT DO NOTHING RETURNING id::text`, owner, batchID, selection.StoreID, admission.merchant, admission.child, selection.Site, selection.Logistic, selection.ItemID).Scan(&coordinatorID)
}

func (s *Service) copyBatchIDByRequest(ctx context.Context, owner, requestID string) (string, string, error) {
	var id, digest string
	var parent *string
	q := copyTaskReader(s.db)
	var tx pgx.Tx
	if p := s.copyWorkerAccess; p != nil {
		var err error
		tx, err = s.db.Begin(ctx)
		if err != nil {
			return "", "", err
		}
		defer tx.Rollback(ctx)
		if err := p.lock(ctx, tx, false, ErrCopyBatchesDisabled); err != nil {
			return "", "", err
		}
		q = tx
	}
	err := q.QueryRow(ctx, `SELECT id::text,payload_digest,parent_batch_id::text FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`, owner, requestID).Scan(&id, &digest, &parent)
	if err == nil && tx != nil {
		if err := s.copyWorkerAccess.lockBatch(ctx, tx, owner, id); err != nil {
			return "", "", err
		}
	}
	if err == nil && parent != nil {
		return "", "", ErrCopyBatchRequestConflict
	}
	return id, digest, err
}

const copyBatchStatusQuery = `WITH batch AS (
 SELECT b.id,b.request_id,b.state,b.plan_revision,b.control_version,b.paused_at,
        b.created_at,b.updated_at,b.finished_at,b.cancelled_at,
        coordinator.state AS coordinator_state
 FROM app.meli_copy_batches b
 LEFT JOIN LATERAL (
   SELECT t.state FROM app.meli_copy_tasks t
   WHERE t.owner_user_id=b.owner_user_id AND t.batch_id=b.id AND t.task_kind='batch_resolve'
   LIMIT 1
 ) coordinator ON true
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid
), selection_bucket AS (
 SELECT s.ordinal,
   CASE
     WHEN g.state='completed' THEN 'completed'
     WHEN s.state='rejected' THEN 'rejected'
     WHEN s.state='cancelled' THEN 'cancelled'
     WHEN s.state IN ('unresolved','needs_review') OR g.state IN ('blocked','needs_review') THEN 'needs_review'
     WHEN (s.state IN ('pending_identity','resolved') AND b.coordinator_state IN ('queued','running','retry_wait'))
       OR (s.state='grouped' AND child.state IN ('queued','running','retry_wait')) THEN 'active'
     ELSE 'needs_review'
   END AS bucket
 FROM batch b
 JOIN app.meli_copy_batch_selections s
   ON s.owner_user_id=$1::uuid AND s.batch_id=b.id
 LEFT JOIN app.meli_copy_batch_groups g
   ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
 LEFT JOIN app.meli_copy_tasks child
   ON child.owner_user_id=s.owner_user_id AND child.batch_id=s.batch_id
  AND child.batch_group_id=s.group_id AND child.task_kind='batch_group_copy'
), stats AS (
 SELECT count(*)::integer AS selection_count,
        count(*) FILTER (WHERE bucket='completed')::integer AS completed_rows,
        count(*) FILTER (WHERE bucket='active')::integer AS active_rows,
        count(*) FILTER (WHERE bucket='needs_review')::integer AS needs_review_rows,
        count(*) FILTER (WHERE bucket='rejected')::integer AS rejected_rows,
        count(*) FILTER (WHERE bucket='cancelled')::integer AS cancelled_rows
 FROM selection_bucket
), group_stats AS (
 SELECT count(*) FILTER (WHERE state='completed')::integer AS completed_groups,
        count(*) FILTER (WHERE state='released')::integer AS active_groups,
        count(*) FILTER (WHERE state IN ('blocked','needs_review'))::integer AS needs_review_groups
 FROM app.meli_copy_batch_groups
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
)
SELECT b.id::text,b.request_id::text,b.state,b.plan_revision,COALESCE(b.coordinator_state,''),
       b.control_version,b.paused_at,
       b.created_at,b.updated_at,b.finished_at,b.cancelled_at,
       stats.selection_count,stats.completed_rows,group_stats.completed_groups,
       stats.active_rows,stats.needs_review_rows,stats.rejected_rows,stats.cancelled_rows,
       group_stats.active_groups,group_stats.needs_review_groups
FROM batch b CROSS JOIN stats CROSS JOIN group_stats`

func (s *Service) getCopyBatch(ctx context.Context, owner, id string) (CopyBatchStatus, error) {
	if s == nil || s.copyWorkerAccess == nil {
		return s.getCopyBatchOnce(ctx, owner, id)
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// The policy row can change while a repeatable-read snapshot waits
	// for its share lock. Retry the whole authorized snapshot, never an
	// individual query that would mix snapshots or reuse a stale policy.
	var status CopyBatchStatus
	var err error
	for i := 0; i < 3; i++ {
		status, err = s.getCopyBatchOnce(bounded, owner, id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40001" {
			return status, err
		}
	}
	return CopyBatchStatus{}, err
}

func (s *Service) getCopyBatchOnce(ctx context.Context, owner, id string) (CopyBatchStatus, error) {
	if s == nil || s.db == nil || !validUUID(owner) || !validUUID(id) {
		return CopyBatchStatus{}, ErrCopyBatchNotFound
	}
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	options := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if s.copyWorkerAccess != nil {
		options.AccessMode = pgx.ReadWrite
	}
	tx, err := s.db.BeginTx(readCtx, options)
	if err != nil {
		return CopyBatchStatus{}, err
	}
	defer tx.Rollback(readCtx)
	if p := s.copyWorkerAccess; p != nil {
		if err := p.lock(readCtx, tx, false, ErrCopyBatchesDisabled); err != nil {
			return CopyBatchStatus{}, err
		}
		if err := p.lockBatch(readCtx, tx, owner, id); err != nil {
			return CopyBatchStatus{}, err
		}
	}

	var out CopyBatchStatus
	err = tx.QueryRow(readCtx, copyBatchStatusQuery, owner, id).Scan(
		&out.ID, &out.RequestID, &out.State, &out.PlanRevision, &out.CoordinatorState,
		&out.ControlVersion, &out.PausedAt,
		&out.CreatedAt, &out.UpdatedAt, &out.FinishedAt, &out.CancelledAt,
		&out.Stats.SelectionCount, &out.Stats.CompletedRows, &out.Stats.CompletedProducts,
		&out.Stats.ActiveRows, &out.Stats.NeedsReviewRows, &out.Stats.RejectedRows, &out.Stats.CancelledRows,
		&out.Stats.ActiveGroups, &out.Stats.NeedsReviewGroups)
	if errors.Is(err, pgx.ErrNoRows) {
		return CopyBatchStatus{}, ErrCopyBatchNotFound
	}
	if err != nil {
		return CopyBatchStatus{}, err
	}
	// Reconcile the joined aggregate against the Selection base table through
	// an independent query. This detects JOIN fan-out and duplicate ordinals;
	// the bucket sum below is only a partition-arithmetic check, not proof
	// that the CASE classification itself is semantically correct.
	var rawSelectionCount, distinctOrdinalCount int
	if err := tx.QueryRow(readCtx, `SELECT count(*)::integer,count(DISTINCT ordinal)::integer
 FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, id).Scan(
		&rawSelectionCount, &distinctOrdinalCount); err != nil {
		return CopyBatchStatus{}, err
	}
	bucketTotal := out.Stats.CompletedRows + out.Stats.ActiveRows + out.Stats.NeedsReviewRows +
		out.Stats.RejectedRows + out.Stats.CancelledRows
	if out.CoordinatorState == "" || rawSelectionCount != distinctOrdinalCount ||
		out.Stats.SelectionCount != rawSelectionCount || bucketTotal != rawSelectionCount {
		return CopyBatchStatus{}, errors.New("copy batch persisted state/statistics are inconsistent")
	}
	out.Stats.DeduplicatedRows = out.Stats.CompletedRows - out.Stats.CompletedProducts
	if out.Stats.DeduplicatedRows < 0 || out.Stats.CompletedProducts > out.Stats.CompletedRows {
		return CopyBatchStatus{}, errors.New("copy batch persisted statistics are inconsistent")
	}

	rows, err := tx.Query(readCtx, `SELECT s.ordinal,s.store_id::text,s.site_id,s.logistic_type,s.item_id,
 s.state,COALESCE(NULLIF(s.reason_code,''),NULLIF(g.reason_code,''),NULLIF(child.error_code,''),''),s.group_id::text,g.state,child.state,child.product_id::text
 FROM app.meli_copy_batch_selections s
 LEFT JOIN app.meli_copy_batch_groups g
   ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
 LEFT JOIN app.meli_copy_tasks child
   ON child.owner_user_id=s.owner_user_id AND child.batch_id=s.batch_id
  AND child.batch_group_id=s.group_id AND child.task_kind='batch_group_copy'
 WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid
 ORDER BY s.ordinal`, owner, id)
	if err != nil {
		return CopyBatchStatus{}, err
	}
	out.Selections = make([]CopyBatchSelectionStatus, 0, out.Stats.SelectionCount)
	for rows.Next() {
		var selection CopyBatchSelectionStatus
		if err := rows.Scan(&selection.Ordinal, &selection.StoreID, &selection.Site, &selection.Logistic,
			&selection.ItemID, &selection.State, &selection.ReasonCode, &selection.GroupID,
			&selection.GroupState, &selection.TaskState, &selection.ProductID); err != nil {
			rows.Close()
			return CopyBatchStatus{}, err
		}
		selection.ReasonMessage, selection.SuggestedAction = copyBatchReason(selection.ReasonCode)
		out.Selections = append(out.Selections, selection)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return CopyBatchStatus{}, err
	}
	rows.Close()
	if len(out.Selections) != distinctOrdinalCount {
		return CopyBatchStatus{}, errors.New("copy batch selection snapshot is incomplete")
	}
	if err := tx.QueryRow(readCtx, `SELECT parent_batch_id::text,(SELECT id::text FROM app.meli_copy_batches child WHERE child.owner_user_id=b.owner_user_id AND child.parent_batch_id=b.id) FROM app.meli_copy_batches b WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, id).Scan(&out.ParentBatchID, &out.SuccessorID); err != nil {
		return CopyBatchStatus{}, err
	}
	if err := tx.QueryRow(readCtx, `SELECT count(*) FILTER(WHERE state='running' AND lease_until>clock_timestamp())::int,
 count(*) FILTER(WHERE state='retry_wait' AND next_due_at>clock_timestamp() AND COALESCE(error_code,'')<>'segment_pending')::int,
 count(*) FILTER(WHERE state IN ('queued','running','retry_wait'))::int,
 min(next_due_at) FILTER(WHERE state='retry_wait' AND next_due_at>clock_timestamp() AND COALESCE(error_code,'')<>'segment_pending')
 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, id).Scan(&out.RunningTasks, &out.WaitingTasks, &out.ActiveTasks, &out.NextDueAt); err != nil {
		return CopyBatchStatus{}, err
	}
	out.DisplayState = copyBatchDisplay(out)
	out.Actions = []string{}
	if s.copyWorkerAccess != nil {
		if out.FinishedAt == nil {
			if s.copyBatchUnavailable.Load() || s.copyWorkerAccess.lockExecution(readCtx, tx, true, ErrCopyBatchesDisabled) != nil {
				out.ExecutionBlock = "copy_batch_execution_unavailable"
			}
			out.Actions = append(out.Actions, "cancel")
			if out.PausedAt == nil {
				out.Actions = append(out.Actions, "pause")
			} else if !s.copyBatchUnavailable.Load() && s.copyWorkerAccess.lockExecution(readCtx, tx, true, ErrCopyBatchesDisabled) == nil {
				var active bool
				if err := tx.QueryRow(readCtx, `SELECT EXISTS(SELECT 1 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND state='running' AND lease_until>clock_timestamp())`, owner, id).Scan(&active); err != nil {
					return CopyBatchStatus{}, err
				}
				if !active {
					out.Actions = append(out.Actions, "resume")
				}
			}
		} else if out.SuccessorID == nil && out.Stats.CancelledRows > 0 && out.Stats.NeedsReviewRows == 0 && out.Stats.RejectedRows == 0 {
			chain, err := copyBatchAncestors(readCtx, tx, owner, id)
			if err != nil {
				return CopyBatchStatus{}, err
			}
			if len(chain) < 4 {
				anchors, err := readContinuationAnchors(readCtx, tx, owner, id)
				if err == nil && len(anchors) == len(out.Selections) {
					candidates := map[copyBatchSelection]bool{}
					for _, a := range anchors {
						if !a.completed {
							candidates[a.anchor.Selection] = true
						}
					}
					for i := range out.Selections {
						row := &out.Selections[i]
						row.ContinuationEligible = candidates[copyBatchSelection{row.StoreID, row.Site, row.Logistic, row.ItemID}]
						if row.ContinuationEligible {
							out.ContinuationCandidates++
						}
					}
					if out.ContinuationCandidates > 0 && !s.copyBatchUnavailable.Load() && s.copyWorkerAccess.lock(readCtx, tx, true, ErrCopyBatchesDisabled) == nil {
						out.Actions = append(out.Actions, "continue")
					}
				}
			}
		}
	}
	// This is a read-only snapshot. Rollback via the deferred cleanup rather
	// than paying for an unnecessary COMMIT round trip.
	return out, nil
}

func (s *Service) cancelCopyBatchRecord(ctx context.Context, owner, id string) error {
	return s.cancelCopyBatchRecordVersioned(ctx, owner, id, nil)
}

func (s *Service) cancelCopyBatchRecordVersioned(ctx context.Context, owner, id string, expectedVersion *int64) error {
	if s == nil || s.db == nil || !validUUID(owner) || !validUUID(id) {
		return ErrCopyBatchNotFound
	}
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(cancelCtx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(cancelCtx)
	if p := s.copyWorkerAccess; p != nil {
		if err := p.lock(cancelCtx, tx, false, ErrCopyBatchesDisabled); err != nil {
			return err
		}
		if err := p.lockBatch(cancelCtx, tx, owner, id); err != nil {
			return err
		}
	}

	var state string
	var cancelledAt *time.Time
	var controlVersion int64
	err = tx.QueryRow(cancelCtx, `SELECT state,cancelled_at,control_version FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, owner, id).Scan(&state, &cancelledAt, &controlVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCopyBatchNotFound
	}
	if err != nil {
		return err
	}
	if expectedVersion != nil && *expectedVersion != controlVersion {
		return ErrCopyBatchVersionConflict
	}
	if cancelledAt != nil {
		if state != "cancelled" && state != "partial" {
			return errors.New("copy batch cancellation marker conflicts with its state")
		}
		return tx.Commit(cancelCtx)
	}
	switch state {
	case "resolving", "copying":
	case "completed", "partial", "needs_review", "cancelled":
		// A terminal Batch is an idempotent no-op. Return its persisted result
		// without manufacturing a cancellation timestamp or rewriting finish.
		return tx.Commit(cancelCtx)
	default:
		return errors.New("copy batch has an unsupported persisted state")
	}

	// Fixed lock order: Batch -> all Groups -> all batch Tasks -> all Selections.
	// These short locks never span provider/network operations.
	groupRows, err := tx.Query(cancelCtx, `SELECT id::text FROM app.meli_copy_batch_groups
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`, owner, id)
	if err != nil {
		return err
	}
	for groupRows.Next() {
		var groupID string
		if err := groupRows.Scan(&groupID); err != nil {
			groupRows.Close()
			return err
		}
	}
	if err := groupRows.Err(); err != nil {
		groupRows.Close()
		return err
	}
	groupRows.Close()

	taskRows, err := tx.Query(cancelCtx, `SELECT id::text FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
   AND task_kind IN ('batch_resolve','batch_group_copy')
 ORDER BY id FOR UPDATE`, owner, id)
	if err != nil {
		return err
	}
	for taskRows.Next() {
		var taskID string
		if err := taskRows.Scan(&taskID); err != nil {
			taskRows.Close()
			return err
		}
	}
	if err := taskRows.Err(); err != nil {
		taskRows.Close()
		return err
	}
	taskRows.Close()

	selectionRows, err := tx.Query(cancelCtx, `SELECT id::text FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY ordinal FOR UPDATE`, owner, id)
	if err != nil {
		return err
	}
	for selectionRows.Next() {
		var selectionID string
		if err := selectionRows.Scan(&selectionID); err != nil {
			selectionRows.Close()
			return err
		}
	}
	if err := selectionRows.Err(); err != nil {
		selectionRows.Close()
		return err
	}
	selectionRows.Close()
	if err := releaseCoordinatorBytes(cancelCtx, tx, owner, id); err != nil {
		return err
	}

	var completedRows, outsideCompletedRows int
	if err := tx.QueryRow(cancelCtx, `SELECT
 count(*) FILTER (WHERE g.state='completed'),
 count(*) FILTER (WHERE g.state IS DISTINCT FROM 'completed')
 FROM app.meli_copy_batch_selections s
 LEFT JOIN app.meli_copy_batch_groups g
   ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
 WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid`, owner, id).Scan(&completedRows, &outsideCompletedRows); err != nil {
		return err
	}
	if completedRows > 0 && outsideCompletedRows == 0 {
		return ErrCopyBatchCompletionPending
	}

	var now time.Time
	if err := tx.QueryRow(cancelCtx, "SELECT clock_timestamp()::timestamptz").Scan(&now); err != nil {
		return err
	}
	if _, err := tx.Exec(cancelCtx, `UPDATE app.meli_copy_batch_groups
 SET state='cancelled',reason_code='user_cancelled',finished_at=$3,updated_at=$3
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND state='released'`, owner, id, now); err != nil {
		return err
	}
	if _, err := tx.Exec(cancelCtx, `UPDATE app.meli_copy_tasks
 SET state='cancelled',checkpoint=NULL,lease_token=NULL,lease_until=NULL,
     settlement_reason=NULL,identity_recovery_state=NULL,
     finished_at=$3,updated_at=$3
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
   AND task_kind IN ('batch_resolve','batch_group_copy')
   AND state IN ('queued','running','retry_wait')`, owner, id, now); err != nil {
		return err
	}
	if _, err := tx.Exec(cancelCtx, `UPDATE app.meli_copy_batch_selections s
 SET state='cancelled',reason_code='user_cancelled',updated_at=$3
 WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid
   AND s.state IN ('pending_identity','resolved','grouped')
   AND NOT EXISTS (
     SELECT 1 FROM app.meli_copy_batch_groups g
     WHERE g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id
       AND g.id=s.group_id AND g.state='completed'
   )`, owner, id, now); err != nil {
		return err
	}

	nextState := "cancelled"
	if completedRows > 0 {
		nextState = "partial"
	}
	if _, err := tx.Exec(cancelCtx, `UPDATE app.meli_copy_batches
 SET state=$3,cancelled_at=COALESCE(cancelled_at,$4),finished_at=$4,updated_at=$4,
     paused_at=NULL,control_version=control_version+1
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, id, nextState, now); err != nil {
		return err
	}
	if err := tx.Commit(cancelCtx); err != nil {
		status, readErr := s.getCopyBatch(context.WithoutCancel(ctx), owner, id)
		if readErr == nil && status.CancelledAt != nil &&
			(status.State == "cancelled" || status.State == "partial") {
			return nil
		}
		return errors.Join(err, readErr)
	}
	return nil
}

func (s *Service) controlCopyBatchRecord(ctx context.Context, owner, id string, expectedVersion int64, action string) error {
	if s == nil || s.db == nil || !validUUID(owner) || !validUUID(id) || expectedVersion < 0 || (action != "pause" && action != "resume") {
		return ErrCopyBatchInvalid
	}
	controlCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(controlCtx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(controlCtx)
	if p := s.copyWorkerAccess; p != nil {
		if action == "resume" {
			if err := p.lockExecution(controlCtx, tx, true, ErrCopyBatchesDisabled); err != nil {
				return err
			}
		} else if err := p.lock(controlCtx, tx, false, ErrCopyBatchesDisabled); err != nil {
			return err
		}
		if err := p.lockBatch(controlCtx, tx, owner, id); err != nil {
			return err
		}
	} else if action == "resume" {
		if err := s.lockCopyBatchOperationStores(controlCtx, tx, owner, id); err != nil {
			return err
		}
	}
	var state string
	var pausedAt *time.Time
	var controlVersion int64
	err = tx.QueryRow(controlCtx, `SELECT state,paused_at,control_version FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, owner, id).Scan(&state, &pausedAt, &controlVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCopyBatchNotFound
	}
	if err != nil {
		return err
	}
	switch state {
	case "resolving", "copying":
	case "completed", "partial", "needs_review", "cancelled":
		return ErrCopyBatchTerminal
	default:
		return errors.New("copy batch has an unsupported persisted state")
	}
	if expectedVersion != controlVersion {
		return ErrCopyBatchVersionConflict
	}
	if action == "pause" {
		if pausedAt != nil {
			return tx.Commit(controlCtx)
		}
		tag, err := tx.Exec(controlCtx, `UPDATE app.meli_copy_batches
 SET paused_at=clock_timestamp(),control_version=control_version+1
 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND control_version=$3 AND paused_at IS NULL`,
			owner, id, controlVersion)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCopyBatchVersionConflict
		}
		return tx.Commit(controlCtx)
	}
	if pausedAt == nil {
		return tx.Commit(controlCtx)
	}
	if err := requireLockedCopyBatchOperations(controlCtx, tx, owner, id); err != nil {
		return err
	}
	var active bool
	if err := tx.QueryRow(controlCtx, `SELECT EXISTS (SELECT 1 FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
   AND task_kind IN ('batch_resolve','batch_group_copy')
   AND state='running' AND lease_until>clock_timestamp())`, owner, id).Scan(&active); err != nil {
		return err
	}
	if active {
		return ErrCopyBatchPausePending
	}
	tag, err := tx.Exec(controlCtx, `UPDATE app.meli_copy_batches
 SET paused_at=NULL,control_version=control_version+1
 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND control_version=$3 AND paused_at IS NOT NULL`,
		owner, id, controlVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrCopyBatchVersionConflict
	}
	return tx.Commit(controlCtx)
}
