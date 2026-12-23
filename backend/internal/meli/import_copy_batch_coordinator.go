package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	ErrCopyBatchCapacityExceeded      = errors.New("copy batch capacity exceeded")
	errCopyBatchCheckpointCapacity    = fmt.Errorf("%w: checkpoint and retained evidence exceed %d bytes", ErrCopyBatchCapacityExceeded, copyBatchMaxEvidenceBytes)
	errCopyBatchEvidenceCount         = errors.New("copy batch evidence byte count mismatch")
	errCopyBatchCheckpointVersion     = errors.New("unsupported copy batch checkpoint version")
	errCopyBatchCursor                = errors.New("copy batch selection cursor mismatch")
	errCopyBatchGETCapacity           = fmt.Errorf("%w: provider GET limit %d", ErrCopyBatchCapacityExceeded, copyBatchCoordinatorMaxGET)
	errCopyBatchProofCapacity         = fmt.Errorf("%w: Family proof exceeds %d bytes", ErrCopyBatchCapacityExceeded, copyBatchMaxEvidenceBytes)
	errCopyBatchGETConfiguration      = errors.New("copy batch GET budget is not configured")
	errCopyBatchGETReservationUnknown = errors.New("copy batch GET reservation outcome unconfirmed")
	ErrCopyBatchCoordinatorStepYield  = errors.New("copy batch coordinator step budget yielded")
	errCopyBatchCoordinatorLeaseLost  = errors.New("copy batch coordinator lease lost")
)

// A coordinator lease is distinct from the single-copy task lease. The
// batch worker is always gated separately from single-copy support.
type copyBatchCoordinatorTask struct {
	ID, Owner, BatchID, Lease   string
	Checkpoint                  []byte
	PayloadDigest               string
	PlanRevision, EvidenceBytes int
	Failures, Attempts          int
	ErrorCode, SettlementReason string
	State                       string
}

func (s *Service) CopyBatchCoordinatorEnabled() bool {
	return s.CopyTasksEnabled() && (s.cfg.BatchCopyTasksEnabled || (s.copyControl != nil && s.copyControl.mode != "off"))
}

// Claim only batch_resolve, never batch_group_copy or single_copy.
func (s *Service) claimCopyBatchCoordinatorTask(ctx context.Context) (copyBatchCoordinatorTask, error) {
	task, err := s.claimCopyBatchCoordinatorLease(ctx)
	if err != nil || task.SettlementReason == "" {
		return task, err
	}
	// Commit the marker first. A crash during local settlement only renews
	// this lease on the next claim, never the provider work.
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return copyBatchCoordinatorTask{}, err
	}
	defer tx.Rollback(ctx)
	if copyWorkerEpochFromContext(ctx) != nil {
		if _, err := lockCopyWorkerBatchStores(ctx, tx, task.Owner, task.BatchID); err != nil {
			return copyBatchCoordinatorTask{}, err
		}
	}
	if err := settleExhaustedCoordinator(ctx, tx, task); err != nil {
		return copyBatchCoordinatorTask{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return copyBatchCoordinatorTask{}, err
	}
	return copyBatchCoordinatorTask{}, pgx.ErrNoRows
}

func (s *Service) claimCopyBatchCoordinatorLease(ctx context.Context) (copyBatchCoordinatorTask, error) {
	var task copyBatchCoordinatorTask
	err := s.copyWorkerMutationRow(ctx, func(q copyTaskReader) error {
		candidate, err := lockCopyWorkerClaimCandidate(ctx, q, "batch_resolve")
		if err != nil {
			return err
		}
		return q.QueryRow(ctx, `WITH candidate_batch AS MATERIALIZED (
 SELECT b.owner_user_id,b.id,t.id AS task_id,b.payload_digest,b.plan_revision,b.identity_evidence_bytes
 FROM app.meli_copy_batches b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE t.task_kind='batch_resolve'
   AND ($2::uuid IS NULL OR t.id=$2::uuid)
   AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
     OR (t.state='running' AND t.lease_until<=clock_timestamp()))
   AND b.state IN ('resolving','copying') AND b.cancelled_at IS NULL AND b.paused_at IS NULL AND `+copyBatchStoresEnabledSQL+`
 ORDER BY CASE WHEN t.state='running' THEN t.lease_until ELSE t.next_due_at END,t.id
 LIMIT 1 FOR UPDATE OF b SKIP LOCKED
), candidate_task AS MATERIALIZED (
 SELECT t.id,b.payload_digest,b.plan_revision,b.identity_evidence_bytes,
        (t.state='running' AND t.settlement_reason IS NULL) AS expired,
        (t.settlement_reason IS NOT NULL OR (t.state='running' AND t.failures+1 >= $1)) AS exhausted
 FROM app.meli_copy_tasks t
 JOIN candidate_batch b ON b.owner_user_id=t.owner_user_id AND b.id=t.batch_id AND b.task_id=t.id
 WHERE t.task_kind='batch_resolve'
   AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
     OR (t.state='running' AND t.lease_until<=clock_timestamp()))
 FOR UPDATE OF t SKIP LOCKED
)
UPDATE app.meli_copy_tasks t SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '120 seconds',
 attempts=attempts+CASE WHEN c.exhausted THEN 0 ELSE 1 END,
 failures=failures+CASE WHEN c.expired THEN 1 ELSE 0 END,
 settlement_reason=CASE WHEN c.exhausted THEN 'retry_exhausted' END,
 updated_at=clock_timestamp()
FROM candidate_task c WHERE t.id=c.id AND t.task_kind='batch_resolve'
RETURNING t.id::text,t.owner_user_id::text,t.batch_id::text,t.lease_token::text,
 t.checkpoint,t.failures,t.attempts,t.error_code,t.state,COALESCE(t.settlement_reason,''),
 c.payload_digest,c.plan_revision,c.identity_evidence_bytes`, maxCopyFailures, candidate).Scan(
			&task.ID, &task.Owner, &task.BatchID, &task.Lease, &task.Checkpoint, &task.Failures, &task.Attempts, &task.ErrorCode, &task.State, &task.SettlementReason,
			&task.PayloadDigest, &task.PlanRevision, &task.EvidenceBytes)
	})
	return task, err
}

// Selection JSONB does not retain its original whitespace or key order.
// Count the canonical V1 object only after checking its recorded digest.
func copyBatchAnchorBytes(ctx context.Context, tx pgx.Tx, owner, batch string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT evidence_version,identity_evidence,evidence_digest
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
 AND identity_evidence IS NOT NULL ORDER BY ordinal`, owner, batch)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var version int
		var raw []byte
		var digest string
		if err := rows.Scan(&version, &raw, &digest); err != nil {
			return 0, err
		}
		if version != 1 {
			return 0, errCopyBatchCheckpointVersion
		}
		var anchor map[string]any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&anchor); err != nil || len(anchor) == 0 {
			return 0, ErrImportSourceIncomplete
		}
		canonical, err := json.Marshal(anchor)
		if err != nil {
			return 0, err
		}
		sum := sha256.Sum256(canonical)
		if hex.EncodeToString(sum[:]) != digest {
			return 0, ErrListingIdentity
		}
		total += len(canonical)
		if total > copyBatchMaxEvidenceBytes {
			return 0, errCopyBatchCheckpointCapacity
		}
	}
	return total, rows.Err()
}

// Only a real transient failure is charged here. Yield, cancellation, UPTIN
// and rate limits retain their own scheduling and checkpoint contracts.
func (s *Service) retryCopyBatchCoordinatorFailure(ctx context.Context, task copyBatchCoordinatorTask, cause error, elapsed time.Duration) error {
	if cause == nil || elapsed < 0 || !validUUID(task.ID) || !validUUID(task.Owner) ||
		!validUUID(task.BatchID) || !validUUID(task.Lease) {
		return errCopyBatchCoordinatorLeaseLost
	}
	var remote ListingPlatformError
	if !errors.Is(cause, ErrListingTransport) && !errors.Is(cause, context.DeadlineExceeded) &&
		!(errors.As(cause, &remote) && remote >= 500 && remote < 600) {
		return cause
	}
	ctx, cancel := copyWorkerLocalCleanupContext(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if copyWorkerEpochFromContext(ctx) != nil {
		if _, err := lockCopyWorkerBatchStores(ctx, tx, task.Owner, task.BatchID); err != nil {
			return err
		}
	}
	var failures int
	err = tx.QueryRow(ctx, `SELECT t.failures FROM app.meli_copy_batches b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE b.id=$1::uuid AND b.owner_user_id=$2::uuid AND b.state IN ('resolving','copying') AND b.cancelled_at IS NULL
 AND t.id=$3::uuid AND t.task_kind='batch_resolve' AND t.state='running'
 AND t.lease_token=$4::uuid AND t.lease_until>clock_timestamp() AND t.settlement_reason IS NULL FOR UPDATE OF b`,
		task.BatchID, task.Owner, task.ID, task.Lease).Scan(&failures)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return err
	}
	if failures+1 >= maxCopyFailures {
		if err := settleExhaustedCoordinator(ctx, tx, task); err != nil {
			return err
		}
	} else {
		tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET failures=failures+1,state='retry_wait',
 error_code='transient',lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp(),
 next_due_at=GREATEST(next_due_at,clock_timestamp()+$6::float8*interval '1 second')
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND batch_id=$3::uuid AND task_kind='batch_resolve'
 AND state='running' AND lease_token=$4::uuid AND lease_until>clock_timestamp() AND failures=$5 AND settlement_reason IS NULL`,
			task.ID, task.Owner, task.BatchID, task.Lease, failures, max(time.Minute, elapsed).Seconds())
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errCopyBatchCoordinatorLeaseLost
		}
	}
	return tx.Commit(ctx)
}

// Batch, groups, tasks and selections are already locked. Only the coordinator
// checkpoint is billed here. Child checkpoints have their own budget.
func releaseCoordinatorBytes(ctx context.Context, tx pgx.Tx, owner, batch string) error {
	var count, size int
	err := tx.QueryRow(ctx, `SELECT b.identity_evidence_bytes,octet_length(t.checkpoint)
 FROM app.meli_copy_batches b JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid AND t.task_kind='batch_resolve' AND t.checkpoint IS NOT NULL`, owner, batch).Scan(&count, &size)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// The persisted counter is authoritative when releasing a coordinator
	// checkpoint. Resume remains strict (copyBatchPersistedBytes re-decodes and
	// verifies every anchor), but cancellation/exhaustion must not revalidate
	// retained evidence: a bad digest or unknown evidence version must never
	// make the task impossible to cancel or settle.
	remaining := count - size
	if remaining < 0 {
		// Terminal cleanup must not be blocked by stale/corrupt byte accounting.
		// The evidence remains stored for audit; this counter only budgets future
		// coordinator work, and no new coordinator work follows cancellation or
		// exhausted settlement.
		remaining = 0
	}
	_, err = tx.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$3 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, batch, remaining)
	return err
}

// Lock all related rows in the same order as cancel.
// A completed child is authoritative even if the coordinator crashed last.
func settleExhaustedCoordinator(ctx context.Context, tx pgx.Tx, task copyBatchCoordinatorTask) error {
	locked, err := tx.Exec(ctx, `SELECT id FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid
 AND state IN ('resolving','copying') AND cancelled_at IS NULL FOR UPDATE`, task.Owner, task.BatchID)
	if err != nil {
		return err
	}
	if locked.RowsAffected() != 1 {
		return errCopyBatchCoordinatorLeaseLost
	}
	for _, query := range []string{
		`SELECT id FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`,
		`SELECT id FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`,
		`SELECT id FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND group_id IS NULL ORDER BY ordinal FOR UPDATE`,
	} {
		if _, err := tx.Exec(ctx, query, task.Owner, task.BatchID); err != nil {
			return err
		}
	}
	if err := releaseCoordinatorBytes(ctx, tx, task.Owner, task.BatchID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='needs_review',reason_code='retry_exhausted',updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND group_id IS NULL
 AND state IN ('pending_identity','resolved','unresolved')`, task.Owner, task.BatchID); err != nil {
		return err
	}
	var outcome string
	err = tx.QueryRow(ctx, `SELECT CASE
 WHEN EXISTS (SELECT 1 FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
    AND task_kind='batch_group_copy' AND state IN ('queued','running','retry_wait')) THEN 'copying'
 WHEN NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
    AND state='completed') THEN 'needs_review'
 WHEN EXISTS (SELECT 1 FROM app.meli_copy_batch_selections s LEFT JOIN app.meli_copy_batch_groups g
    ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
    WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid AND g.state IS DISTINCT FROM 'completed') THEN 'partial'
 ELSE 'completed' END`, task.Owner, task.BatchID).Scan(&outcome)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET
 state=CASE WHEN $5='completed' THEN 'resolved' ELSE 'needs_review' END,
 error_code=CASE WHEN $5='completed' THEN '' ELSE 'retry_exhausted' END,
 failures=$6,lease_token=NULL,lease_until=NULL,checkpoint=NULL,settlement_reason=NULL,
 finished_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND batch_id=$3::uuid AND task_kind='batch_resolve'
 AND state='running' AND lease_token=$4::uuid AND lease_until>clock_timestamp()
 AND COALESCE(settlement_reason,'')=$7 AND (settlement_reason='retry_exhausted' OR failures+1>=$6)`, task.ID, task.Owner, task.BatchID, task.Lease, outcome, maxCopyFailures, task.SettlementReason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyBatchCoordinatorLeaseLost
	}
	_, err = tx.Exec(ctx, `UPDATE app.meli_copy_batches SET state=$3,updated_at=clock_timestamp(),
 finished_at=CASE WHEN $3='copying' THEN NULL ELSE clock_timestamp() END,
 paused_at=CASE WHEN $3='copying' THEN paused_at ELSE NULL END,
 control_version=control_version+CASE WHEN $3<>'copying' AND paused_at IS NOT NULL THEN 1 ELSE 0 END
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, task.Owner, task.BatchID, outcome)
	return err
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
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if err := s.lockCopyBatchOperationStores(ctx, tx, task.Owner, task.BatchID); err != nil {
		return err
	}
	if err := requireLockedCopyBatchOperations(ctx, tx, task.Owner, task.BatchID); err != nil {
		return err
	}
	reserved, err := reserveCopyBatchCoordinatorGETTx(ctx, tx, task)
	if err != nil {
		return err
	}
	if err := commit(ctx, tx); err != nil {
		// A failed acknowledgement may still mean COMMIT succeeded. Close any
		// still-open transaction before authoritative readback; after a real
		// successful COMMIT this rollback is harmless.
		rollbackCtx, stop := copyWorkerCleanupContext(ctx, 5*time.Second)
		_ = tx.Rollback(rollbackCtx)
		stop()
		readCtx, cancel := copyWorkerCleanupContext(ctx, 5*time.Second)
		defer cancel()
		var readReserved int
		var readState, readLease, readBatchState string
		var readLeaseActive bool
		var readSettlement *string
		var readCancelledAt *time.Time
		readErr := s.db.QueryRow(readCtx, `WITH locked_batch AS MATERIALIZED (
 SELECT id,owner_user_id,provider_get_attempts_reserved,state,cancelled_at
 FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE
)
 SELECT b.provider_get_attempts_reserved,t.state,
 COALESCE(t.lease_token::text,''),COALESCE(t.lease_until>clock_timestamp(),false),b.state,t.settlement_reason,b.cancelled_at
 FROM locked_batch b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE t.id=$3::uuid AND t.task_kind='batch_resolve' FOR UPDATE OF t`,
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
			return errors.Join(errCopyBatchGETReservationUnknown, err, readErr)
		}
		return errors.Join(errCopyBatchGETReservationUnknown, err, errCopyBatchCoordinatorLeaseLost)
	}
	return nil
}

type copyBatchCoordinatorGETBudget struct {
	task     copyBatchCoordinatorTask
	reserve  func(context.Context, copyBatchCoordinatorTask) error
	started  time.Time
	attempts int
}

func copyBatchCoordinatorReservationError(err, cause error) error {
	if err == nil || errors.Is(err, errCopyBatchGETReservationUnknown) ||
		errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(cause, ErrCopyBatchCoordinatorStepYield) {
		// A wrapped deadline is still a normal step yield, but joined errors
		// may carry an ambiguous COMMIT/readback or lease failure and stay fatal.
		var joined interface{ Unwrap() []error }
		if !errors.As(err, &joined) {
			return ErrCopyBatchCoordinatorStepYield
		}
	}
	return err
}

func (budget *copyBatchCoordinatorGETBudget) wrap(ctx context.Context, base importGetter) importGetter {
	return func(path string, target any) error {
		if err := checkCopyWorkerSend(ctx); err != nil {
			return err
		}
		if budget == nil || base == nil || budget.reserve == nil {
			return errCopyBatchGETConfiguration
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if budget.attempts >= copyBatchCoordinatorMaxStepGET || time.Since(budget.started) >= copyBatchCoordinatorStepTimeout {
			return ErrCopyBatchCoordinatorStepYield
		}
		if copyWorkerEpochFromContext(ctx) != nil {
			binding := copyWorkerSendBindingFromContext(ctx)
			if binding == nil || binding.budget != budget {
				return errCopyWorkerSendClosed
			}
			// The actual GET gate owner charges the budget together with
			// its durable send slot. Do not charge the legacy budget twice.
			return base(path, target)
		}
		reservation, cancel := copyWorkerReadContext(ctx, budget.started.Add(copyBatchCoordinatorStepTimeout), ErrCopyBatchCoordinatorStepYield)
		err := budget.reserve(reservation, budget.task)
		cause := context.Cause(reservation)
		cancel()
		if err != nil {
			return copyBatchCoordinatorReservationError(err, cause)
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

// The controlled send reservation shares this exact charge transaction body.
// Its caller must hold the exclusive runtime and sorted store locks first.
func reserveCopyBatchCoordinatorGETTx(ctx context.Context, tx pgx.Tx, task copyBatchCoordinatorTask) (int, error) {
	var batchState string
	var reserved int
	var cancelledAt *time.Time
	err := tx.QueryRow(ctx, `SELECT state,provider_get_attempts_reserved,cancelled_at
 FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid
 FOR UPDATE`, task.Owner, task.BatchID).Scan(&batchState, &reserved, &cancelledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return 0, err
	}
	if (batchState != "resolving" && batchState != "copying") || cancelledAt != nil {
		return 0, errCopyBatchCoordinatorLeaseLost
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
		return 0, errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return 0, err
	}
	if taskState != "running" || lease != task.Lease || batchID != task.BatchID ||
		!leaseActive || settlement != nil {
		return 0, errCopyBatchCoordinatorLeaseLost
	}
	if reserved >= copyBatchCoordinatorMaxGET {
		return 0, errCopyBatchGETCapacity
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches
 SET provider_get_attempts_reserved=provider_get_attempts_reserved+1,updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid
   AND provider_get_attempts_reserved=$3 AND provider_get_attempts_reserved<$4`,
		task.Owner, task.BatchID, reserved, copyBatchCoordinatorMaxGET)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() != 1 {
		return 0, errCopyBatchGETCapacity
	}
	return reserved, nil
}
