package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	copyBatchCoordinatorStepTimeout = 90 * time.Second
	copyBatchCoordinatorMaxStepGET  = 200
	copyBatchCoordinatorMaxGET      = 4096
	copyBatchMaxEvidenceBytes       = 16 << 20
)

var (
	ErrCopyBatchCapacityExceeded     = errors.New("copy batch capacity exceeded")
	ErrCopyBatchCoordinatorStepYield = errors.New("copy batch coordinator step budget yielded")
	errCopyBatchCoordinatorLeaseLost = errors.New("copy batch coordinator lease lost")
)

// A coordinator lease is distinct from the single-copy task lease. The
// public batch API and coordinator worker switch remain independently closed.
type copyBatchCoordinatorTask struct {
	ID, Owner, BatchID, Lease   string
	Checkpoint                  []byte
	PayloadDigest               string
	PlanRevision, EvidenceBytes int
	Failures, Attempts          int
	ErrorCode                   string
	State                       string
}

func (s *Service) CopyBatchCoordinatorEnabled() bool {
	return false
}

// claimCopyBatchCoordinatorTask is intentionally not wired into RunCopyWorker
// until the complete resolver/checkpoint/release handler is ready. It claims
// only batch_resolve, never batch_group_copy or single_copy.
func (s *Service) claimCopyBatchCoordinatorTask(ctx context.Context) (copyBatchCoordinatorTask, error) {
	var task copyBatchCoordinatorTask
	err := s.db.QueryRow(ctx, `WITH candidate_batch AS MATERIALIZED (
 SELECT b.owner_user_id,b.id,t.id AS task_id,b.state AS batch_state,
        b.payload_digest,b.plan_revision,b.identity_evidence_bytes
 FROM app.meli_copy_batches b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE t.task_kind='batch_resolve'
   AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
     OR (t.state='running' AND t.lease_until<=clock_timestamp()))
   AND b.state IN ('resolving','copying') AND b.cancelled_at IS NULL
 ORDER BY CASE WHEN t.state='running' THEN t.lease_until ELSE t.next_due_at END,t.id
 LIMIT 1 FOR UPDATE OF b SKIP LOCKED
), candidate_task AS MATERIALIZED (
 SELECT t.id,b.owner_user_id,b.id AS batch_id,b.batch_state,
        b.payload_digest,b.plan_revision,b.identity_evidence_bytes,
        COALESCE(octet_length(t.checkpoint),0) AS checkpoint_bytes,
        (t.state='running') AS expired,
        (t.state='running' AND t.failures+1 >= $1) AS exhausted
 FROM app.meli_copy_tasks t
 JOIN candidate_batch b ON b.owner_user_id=t.owner_user_id AND b.id=t.batch_id AND b.task_id=t.id
 WHERE t.task_kind='batch_resolve'
   AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
     OR (t.state='running' AND t.lease_until<=clock_timestamp()))
 FOR UPDATE OF t SKIP LOCKED
)
 , settled_selections AS (
 UPDATE app.meli_copy_batch_selections s
 SET state='needs_review',reason_code='retry_exhausted',updated_at=clock_timestamp()
 FROM candidate_task c
 WHERE c.exhausted AND c.batch_state='resolving'
   AND s.owner_user_id=c.owner_user_id AND s.batch_id=c.batch_id
   AND s.state IN ('pending_identity','resolved','unresolved')
 RETURNING s.id
), exhausted_copying AS (
 UPDATE app.meli_copy_batches b
 SET identity_evidence_bytes=b.identity_evidence_bytes-c.checkpoint_bytes,updated_at=clock_timestamp()
 FROM candidate_task c
 WHERE c.exhausted AND c.batch_state='copying' AND c.checkpoint_bytes>0
   AND b.owner_user_id=c.owner_user_id AND b.id=c.batch_id
 RETURNING b.id
), settled_batch AS (
 UPDATE app.meli_copy_batches b
 SET state='needs_review',finished_at=clock_timestamp(),updated_at=clock_timestamp(),
     identity_evidence_bytes=b.identity_evidence_bytes-c.checkpoint_bytes
 FROM candidate_task c
 WHERE c.exhausted AND c.batch_state='resolving'
   AND b.owner_user_id=c.owner_user_id AND b.id=c.batch_id
   AND b.state='resolving' AND b.cancelled_at IS NULL
 RETURNING b.id
)
UPDATE app.meli_copy_tasks t SET
 state=CASE WHEN c.exhausted THEN 'needs_review' ELSE 'running' END,
 lease_token=CASE WHEN c.exhausted THEN NULL ELSE gen_random_uuid() END,
 lease_until=CASE WHEN c.exhausted THEN NULL ELSE clock_timestamp()+interval '120 seconds' END,
 attempts=attempts+CASE WHEN c.exhausted THEN 0 ELSE 1 END,
 failures=failures+CASE WHEN c.expired THEN 1 ELSE 0 END,
 checkpoint=CASE WHEN c.exhausted THEN NULL ELSE t.checkpoint END,
 error_code=CASE WHEN c.exhausted THEN 'retry_exhausted' ELSE t.error_code END,
 finished_at=CASE WHEN c.exhausted THEN clock_timestamp() ELSE NULL END,
 updated_at=clock_timestamp()
FROM candidate_task c
WHERE t.id=c.id AND t.task_kind='batch_resolve'
RETURNING t.id::text,t.owner_user_id::text,t.batch_id::text,
 COALESCE(t.lease_token::text,''),t.checkpoint,t.failures,t.attempts,t.error_code,t.state,
 c.payload_digest,c.plan_revision,c.identity_evidence_bytes`, maxCopyFailures).Scan(
		&task.ID, &task.Owner, &task.BatchID, &task.Lease, &task.Checkpoint,
		&task.Failures, &task.Attempts, &task.ErrorCode, &task.State,
		&task.PayloadDigest, &task.PlanRevision, &task.EvidenceBytes)
	if err == nil && task.State == "needs_review" {
		return copyBatchCoordinatorTask{}, pgx.ErrNoRows
	}
	return task, err
}

// This checkpoint is only for the initial resolving phase, before any
// Selection evidence or Group proof exists outside the checkpoint.
type copyBatchFamilyCheckpoint struct {
	Version       int                     `json:"version"`
	Owner         string                  `json:"owner_id"`
	Batch         string                  `json:"batch_id"`
	PayloadDigest string                  `json:"payload_digest"`
	Revision      int                     `json:"plan_revision"`
	Ordinal       int                     `json:"next_selection_ordinal"`
	Progress      copyBatchFamilyProgress `json:"family"`
	Bytes         int                     `json:"identity_evidence_bytes_snapshot"`
}

func (c copyBatchFamilyCheckpoint) encode(task copyBatchCoordinatorTask) ([]byte, error) {
	p := c.Progress
	if c.Version != 1 || c.Owner != task.Owner || c.Batch != task.BatchID || c.PayloadDigest != task.PayloadDigest ||
		c.Revision != 1 || c.Revision != task.PlanRevision || c.Ordinal < 1 || c.Ordinal > maxCopyBatchSelections ||
		p.Prefix == nil || p.Prefix.OwnerID != c.Owner || !slices.Contains(p.Prefix.MemberIDs, p.SelectedUP) ||
		!strings.HasPrefix(p.Parent, "CBT") || !listingID.MatchString(p.Parent) ||
		p.AccessHash == [32]byte{} || p.MarketsHash == [32]byte{} {
		return nil, ErrListingIdentity
	}
	rows, _, err := normalizeCopyBatchSelections([]copyBatchSelection{p.Selection})
	if err != nil || rows[0] != p.Selection {
		return nil, errCopyBatchSelection
	}
	prefix := *p.Prefix
	if err := sealCopyBatchMappingCoverage(&prefix, false); err != nil {
		return nil, err
	}
	if prefix.Digest != p.Prefix.Digest {
		return nil, ErrListingIdentity
	}
	// Include the decimal snapshot's own width in the canonical UTF-8 count.
	c.Bytes = 0
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	base := len(raw) - 1
	c.Bytes = len(raw)
	for base+len(strconv.Itoa(c.Bytes)) != c.Bytes {
		c.Bytes = base + len(strconv.Itoa(c.Bytes))
	}
	if c.Bytes > copyBatchMaxEvidenceBytes {
		return nil, ErrCopyBatchCapacityExceeded
	}
	return json.Marshal(c)
}

func (task copyBatchCoordinatorTask) restoreFamilyCheckpoint() (copyBatchFamilyCheckpoint, error) {
	var c copyBatchFamilyCheckpoint
	if len(task.Checkpoint) == 0 || len(task.Checkpoint) > copyBatchMaxEvidenceBytes || len(task.Checkpoint) != task.EvidenceBytes {
		return c, ErrImportSourceIncomplete
	}
	if err := json.Unmarshal(task.Checkpoint, &c); err != nil {
		return copyBatchFamilyCheckpoint{}, ErrImportSourceIncomplete
	}
	raw, err := c.encode(task)
	if err != nil {
		return copyBatchFamilyCheckpoint{}, err
	}
	if !bytes.Equal(raw, task.Checkpoint) {
		return copyBatchFamilyCheckpoint{}, ErrImportSourceIncomplete
	}
	return c, nil
}

func (s *Service) yieldCopyBatchFamily(ctx context.Context, task copyBatchCoordinatorTask, ordinal int, progress copyBatchFamilyProgress, elapsed time.Duration) error {
	return s.yieldCopyBatchFamilyWithCommit(ctx, task, ordinal, progress, elapsed, func(ctx context.Context, tx pgx.Tx) error {
		return tx.Commit(ctx)
	})
}

func (s *Service) yieldCopyBatchFamilyWithCommit(ctx context.Context, task copyBatchCoordinatorTask, ordinal int, progress copyBatchFamilyProgress, elapsed time.Duration, commit func(context.Context, pgx.Tx) error) error {
	if !validUUID(task.Owner) || !validUUID(task.BatchID) || !validUUID(task.ID) || !validUUID(task.Lease) ||
		task.Attempts < 1 || elapsed < 0 || progress.Prefix == nil || commit == nil {
		return errCopyBatchCoordinatorLeaseLost
	}
	if task.Checkpoint != nil {
		previous, err := task.restoreFamilyCheckpoint()
		if err != nil {
			return err
		}
		old, current := previous.Progress.Prefix, progress.Prefix
		previous.Progress.Prefix = current
		if previous.Ordinal != ordinal || previous.Progress != progress || old.MerchantID != current.MerchantID ||
			old.FamilyID != current.FamilyID || !old.ObservedAt.Equal(current.ObservedAt) ||
			!slices.Equal(old.MemberIDs, current.MemberIDs) || len(current.Mappings) < len(old.Mappings) ||
			!reflect.DeepEqual(old.Mappings, current.Mappings[:len(old.Mappings)]) {
			return ErrListingIdentity
		}
	}
	c := copyBatchFamilyCheckpoint{Version: 1, Owner: task.Owner, Batch: task.BatchID, PayloadDigest: task.PayloadDigest,
		Revision: task.PlanRevision, Ordinal: ordinal, Progress: progress}
	raw, err := c.encode(task)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var oldBytes int
	err = tx.QueryRow(ctx, `SELECT identity_evidence_bytes FROM app.meli_copy_batches
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND payload_digest=$3 AND plan_revision=$4
 AND state='resolving' AND cancelled_at IS NULL FOR UPDATE`, task.BatchID, task.Owner, task.PayloadDigest, task.PlanRevision).Scan(&oldBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return err
	}
	if oldBytes != len(task.Checkpoint) || oldBytes != task.EvidenceBytes {
		return ErrImportSourceIncomplete
	}
	row := progress.Selection
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks t
 SET state='retry_wait',checkpoint=$5,lease_token=NULL,lease_until=NULL,
 next_due_at=GREATEST(next_due_at,clock_timestamp()+GREATEST(1,$6::float8)*interval '1 second'),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND batch_id=$3::uuid AND task_kind='batch_resolve'
 AND state='running' AND lease_token=$4::uuid AND lease_until>clock_timestamp() AND settlement_reason IS NULL
 AND checkpoint IS NOT DISTINCT FROM $7::bytea AND attempts=$13
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_groups WHERE batch_id=t.batch_id)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections WHERE batch_id=t.batch_id AND identity_evidence IS NOT NULL)
 AND EXISTS (SELECT 1 FROM app.meli_copy_batch_selections WHERE batch_id=t.batch_id AND owner_user_id=t.owner_user_id
 AND ordinal=$8 AND state='pending_identity' AND store_id=$9::uuid AND site_id=$10 AND logistic_type=$11 AND item_id=$12)`,
		task.ID, task.Owner, task.BatchID, task.Lease, raw, elapsed.Seconds(), task.Checkpoint,
		ordinal, row.StoreID, row.Site, row.Logistic, row.ItemID, task.Attempts)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyBatchCoordinatorLeaseLost
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$3,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid`, task.BatchID, task.Owner, len(raw)); err != nil {
		return err
	}
	if err := commit(ctx, tx); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var saved bool
		readErr := s.db.QueryRow(readCtx, `SELECT EXISTS (SELECT 1 FROM app.meli_copy_tasks t
 JOIN app.meli_copy_batches b ON b.id=t.batch_id AND b.owner_user_id=t.owner_user_id
 WHERE t.id=$1::uuid AND t.owner_user_id=$2::uuid AND t.batch_id=$3::uuid AND t.task_kind='batch_resolve'
 AND t.state='retry_wait' AND t.attempts=$4 AND t.checkpoint=$5 AND b.identity_evidence_bytes=$6
 AND b.state='resolving' AND b.cancelled_at IS NULL)`, task.ID, task.Owner, task.BatchID, task.Attempts, raw, len(raw)).Scan(&saved)
		if readErr != nil || !saved {
			return errors.Join(err, readErr)
		}
	}
	return nil
}

// reserveCopyBatchCoordinatorGET durably charges one outbound provider GET
// before network I/O. Lock order is Batch -> coordinator Task. A lost COMMIT
// response is accepted only when the exact +1 reservation and the same live
// lease are visible on authoritative readback.
func (s *Service) reserveCopyBatchCoordinatorGET(ctx context.Context, task copyBatchCoordinatorTask) error {
	return s.reserveCopyBatchCoordinatorGETWithCommit(ctx, task, func(ctx context.Context, tx pgx.Tx) error {
		return tx.Commit(ctx)
	})
}

// The commit function is an internal fault-injection seam for the ambiguous
// COMMIT acknowledgement path. Production always supplies pgx.Tx.Commit.
func (s *Service) reserveCopyBatchCoordinatorGETWithCommit(ctx context.Context, task copyBatchCoordinatorTask, commit func(context.Context, pgx.Tx) error) error {
	if !validUUID(task.ID) || !validUUID(task.Owner) || !validUUID(task.BatchID) || !validUUID(task.Lease) || commit == nil {
		return errCopyBatchCoordinatorLeaseLost
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var batchState string
	var reserved int
	var cancelledAt *time.Time
	err = tx.QueryRow(ctx, `SELECT state,provider_get_attempts_reserved,cancelled_at
 FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid
 FOR UPDATE`, task.Owner, task.BatchID).Scan(&batchState, &reserved, &cancelledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return err
	}
	if (batchState != "resolving" && batchState != "copying") || cancelledAt != nil {
		return errCopyBatchCoordinatorLeaseLost
	}

	var taskState, lease, batchID string
	var leaseActive bool
	var settlement *string
	err = tx.QueryRow(ctx, `SELECT state,COALESCE(lease_token::text,''),COALESCE(lease_until>clock_timestamp(),false),batch_id::text,
 settlement_reason
 FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='batch_resolve'
   AND batch_id=$3::uuid
 FOR UPDATE`, task.ID, task.Owner, task.BatchID).Scan(
		&taskState, &lease, &leaseActive, &batchID, &settlement)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return err
	}
	if taskState != "running" || lease != task.Lease || batchID != task.BatchID ||
		!leaseActive || settlement != nil {
		return errCopyBatchCoordinatorLeaseLost
	}
	if reserved >= copyBatchCoordinatorMaxGET {
		return ErrCopyBatchCapacityExceeded
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET provider_get_attempts_reserved=provider_get_attempts_reserved+1,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid
   AND provider_get_attempts_reserved=$3 AND provider_get_attempts_reserved<$4`,
		task.Owner, task.BatchID, reserved, copyBatchCoordinatorMaxGET)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrCopyBatchCapacityExceeded
	}
	if err := commit(ctx, tx); err != nil {
		// A failed acknowledgement may still mean COMMIT succeeded. Close any
		// still-open transaction before authoritative readback; after a real
		// successful COMMIT this rollback is harmless.
		_ = tx.Rollback(context.WithoutCancel(ctx))
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var readReserved int
		var readState, readLease, readBatchState string
		var readLeaseActive bool
		var readSettlement *string
		var readCancelledAt *time.Time
		readErr := s.db.QueryRow(readCtx, `SELECT b.provider_get_attempts_reserved,t.state,
 COALESCE(t.lease_token::text,''),COALESCE(t.lease_until>clock_timestamp(),false),b.state,t.settlement_reason,b.cancelled_at
 FROM app.meli_copy_batches b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid
   AND t.id=$3::uuid AND t.task_kind='batch_resolve'`,
			task.Owner, task.BatchID, task.ID).Scan(
			&readReserved, &readState, &readLease, &readLeaseActive, &readBatchState,
			&readSettlement, &readCancelledAt)
		if readErr == nil && readReserved == reserved+1 && readState == "running" &&
			readLease == task.Lease && readLeaseActive &&
			(readBatchState == "resolving" || readBatchState == "copying") &&
			readCancelledAt == nil && readSettlement == nil {
			return nil
		}
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		return errors.Join(err, errCopyBatchCoordinatorLeaseLost)
	}
	return nil
}

type copyBatchCoordinatorGETBudget struct {
	task     copyBatchCoordinatorTask
	reserve  func(context.Context, copyBatchCoordinatorTask) error
	started  time.Time
	attempts int
}

func (budget *copyBatchCoordinatorGETBudget) wrap(ctx context.Context, base importGetter) importGetter {
	return func(path string, target any) error {
		if budget == nil || base == nil || budget.reserve == nil {
			return ErrImportSourceIncomplete
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if budget.attempts >= copyBatchCoordinatorMaxStepGET || time.Since(budget.started) >= copyBatchCoordinatorStepTimeout {
			return ErrCopyBatchCoordinatorStepYield
		}
		reservation, cancel := context.WithDeadline(ctx, budget.started.Add(copyBatchCoordinatorStepTimeout))
		err := budget.reserve(reservation, budget.task)
		cancel()
		if err != nil {
			return err
		}
		// A committed reservation remains charged even if no GET can now start.
		budget.attempts++
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Since(budget.started) >= copyBatchCoordinatorStepTimeout {
			return ErrCopyBatchCoordinatorStepYield
		}
		return base(path, target)
	}
}

func (s *Service) newCopyBatchCoordinatorGETBudget(task copyBatchCoordinatorTask) *copyBatchCoordinatorGETBudget {
	return &copyBatchCoordinatorGETBudget{
		task: task, reserve: s.reserveCopyBatchCoordinatorGET, started: time.Now(),
	}
}
