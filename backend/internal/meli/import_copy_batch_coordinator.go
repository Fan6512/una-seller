package meli

import (
	"context"
	"errors"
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
	ID, Owner, BatchID, Lease string
	Checkpoint                []byte
	Failures, Attempts        int
	ErrorCode                 string
	State                     string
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
 SELECT b.owner_user_id,b.id,t.id AS task_id,b.state AS batch_state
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
), settled_batch AS (
 UPDATE app.meli_copy_batches b
 SET state='needs_review',finished_at=clock_timestamp(),updated_at=clock_timestamp()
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
 COALESCE(t.lease_token::text,''),t.checkpoint,t.failures,t.attempts,t.error_code,t.state`, maxCopyFailures).Scan(
		&task.ID, &task.Owner, &task.BatchID, &task.Lease, &task.Checkpoint,
		&task.Failures, &task.Attempts, &task.ErrorCode, &task.State)
	if err == nil && task.State == "needs_review" {
		return copyBatchCoordinatorTask{}, pgx.ErrNoRows
	}
	return task, err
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
	err = tx.QueryRow(ctx, `SELECT state,COALESCE(lease_token::text,''),lease_until>clock_timestamp(),batch_id::text,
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
 COALESCE(t.lease_token::text,''),t.lease_until>clock_timestamp(),b.state,t.settlement_reason,b.cancelled_at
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
		if err := budget.reserve(ctx, budget.task); err != nil {
			return err
		}
		budget.attempts++
		return base(path, target)
	}
}

func (s *Service) newCopyBatchCoordinatorGETBudget(task copyBatchCoordinatorTask) *copyBatchCoordinatorGETBudget {
	return &copyBatchCoordinatorGETBudget{
		task: task, reserve: s.reserveCopyBatchCoordinatorGET, started: time.Now(),
	}
}
