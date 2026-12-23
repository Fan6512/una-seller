package copycontrol

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrSendPending  = errors.New("copy worker has an unresolved request")
	ErrSendCooling  = errors.New("copy worker shared cooldown has not elapsed")
	ErrSendUnknown  = errors.New("copy worker send commit is not confirmed")
	ErrSendMismatch = errors.New("copy worker send evidence does not match pending request")
)

// SendAttempt identifies one committed reservation, never a reusable token.
// The caller must still check its captured run lifetime just before a single
// dispatch. An uncertain reservation never grants an attempt.
type SendAttempt struct {
	ID     string
	Epoch  int64
	Lane   string
	TaskID string
}

// ReserveSend is the persistence boundary for all three copy lanes. The
// prepare callback must lock stores before Batch/Group/Task and revalidate
// authorization, due time, lease and budget in THIS transaction. It must not
// send HTTP, acquire another runtime lock, or perform external work.
func ReserveSend(ctx context.Context, pool *pgxpool.Pool, epoch Epoch, policy ExecutionPolicy, lane, taskID string, prepare func(context.Context, pgx.Tx) error) (SendAttempt, error) {
	return ReserveSendWithCommit(ctx, pool, epoch, policy, lane, taskID, prepare, nil)
}

// ReserveSendWithCommit exposes an internal fault-injection seam. Nil uses
// the real transaction commit; a returned error never grants a permit.
func ReserveSendWithCommit(ctx context.Context, pool *pgxpool.Pool, epoch Epoch, policy ExecutionPolicy, lane, taskID string, prepare func(context.Context, pgx.Tx) error, commit func(context.Context, pgx.Tx) error) (SendAttempt, error) {
	if pool == nil || prepare == nil || taskID == "" ||
		(lane != "single" && lane != "coordinator" && lane != "child") {
		return SendAttempt{}, ErrSendMismatch
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return SendAttempt{}, err
	}
	defer rollbackSend(tx)
	if err := LockExecution(ctx, tx, epoch, policy, true); err != nil {
		return SendAttempt{}, err
	}
	var pending, cooling bool
	if err := tx.QueryRow(ctx, `SELECT pending_attempt_id IS NOT NULL,
 cooldown_until>clock_timestamp() FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&pending, &cooling); err != nil {
		return SendAttempt{}, err
	}
	if pending {
		return SendAttempt{}, ErrSendPending
	}
	if cooling {
		return SendAttempt{}, ErrSendCooling
	}
	if err := prepare(ctx, tx); err != nil {
		return SendAttempt{}, err
	}
	// The store/lease checks may have waited on locks. Check health again
	// before creating a reservation; never extend the old heartbeat here.
	if err := LockExecution(ctx, tx, epoch, policy, true); err != nil {
		return SendAttempt{}, err
	}
	attempt := SendAttempt{Epoch: epoch.Number, Lane: lane, TaskID: taskID}
	err = tx.QueryRow(ctx, `UPDATE app.meli_copy_worker_epoch SET
 pending_attempt_id=gen_random_uuid(),pending_epoch=epoch,pending_lane=$1,
 pending_task_id=$2::uuid,pending_started_at=clock_timestamp()
 WHERE singleton AND pending_attempt_id IS NULL AND cooldown_until<=clock_timestamp()
 RETURNING pending_attempt_id::text`, lane, taskID).Scan(&attempt.ID)
	if err != nil {
		return SendAttempt{}, err
	}
	if commit == nil {
		commit = func(ctx context.Context, tx pgx.Tx) error { return tx.Commit(ctx) }
	}
	if err := commit(ctx, tx); err != nil {
		// Do not infer a send permit from a readback or budget increment.
		// A committed pending slot is discovered during recovery.
		return SendAttempt{}, errors.Join(ErrSendUnknown, err)
	}
	return attempt, nil
}

func rollbackSend(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

// AcknowledgeSend records the final HTTP status and clears exactly this
// attempt in one transaction. A known response may update safety watermarks
// even after policy/health revocation, but never after epoch takeover.
// No body, token, URL or provider response content is persisted here.
func AcknowledgeSend(ctx context.Context, pool *pgxpool.Pool, epoch Epoch, attempt SendAttempt, status int, retryAfter string) error {
	return AcknowledgeSendWithCommit(ctx, pool, epoch, attempt, status, retryAfter, nil)
}

// AcknowledgeSendWithCommit is the corresponding isolation fault seam.
func AcknowledgeSendWithCommit(ctx context.Context, pool *pgxpool.Pool, epoch Epoch, attempt SendAttempt, status int, retryAfter string, commit func(context.Context, pgx.Tx) error) error {
	if pool == nil || attempt.Epoch != epoch.Number || status < 200 || status > 599 {
		return ErrSendMismatch
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackSend(tx)
	if err := LockEpochExclusive(ctx, tx, epoch); err != nil {
		return err
	}
	if err := settleSend(ctx, tx, epoch, attempt, "response", status, retryAfter, ""); err != nil {
		return err
	}
	if commit == nil {
		commit = func(ctx context.Context, tx pgx.Tx) error { return tx.Commit(ctx) }
	}
	if err := commit(ctx, tx); err != nil {
		return errors.Join(ErrSendUnknown, err)
	}
	return nil
}

// RecoverVerifiedSend is deliberately not an automatic timeout/retry path.
// Its operator must first independently prove that the old process cannot
// send, and that this exact request was never sent or its final response is
// known. evidenceRef identifies that external audited proof, not a guess.
// Only the current dedicated session can perform this recovery. No public
// endpoint or worker loop invokes it. A missing proof means leave pending.
func (s *WorkerSession) RecoverVerifiedSend(ctx context.Context, attempt SendAttempt, status int, retryAfter, evidenceRef string) error {
	if evidenceRef == "" || (status != 0 && (status < 200 || status > 599)) {
		return ErrSendMismatch
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrWorkerLockLost
	}
	if err := VerifyWorkerLock(ctx, s.conn, s.epoch.Identity); err != nil {
		s.closed = true
		closeWorkerConnection(s.conn)
		return err
	}
	tx, err := s.conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackSend(tx)
	if err := LockEpochExclusive(ctx, tx, s.epoch); err != nil {
		return err
	}
	outcome := "verified_response"
	if status == 0 {
		outcome = "verified_unsent"
	}
	if err := settleSend(ctx, tx, s.epoch, attempt, outcome, status, retryAfter, evidenceRef); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.Join(ErrSendUnknown, err)
	}
	return nil
}

// retryAfterParts separates a delta from an absolute HTTP-date. An enormous
// valid delta is an indefinite freeze, not a silently capped short cooldown.
// Invalid/missing values fall back to the mandatory five seconds on 429.
func retryAfterParts(value string) (seconds int64, absolute *time.Time, indefinite bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil, false
	}
	digits := true
	for _, c := range value {
		if c < '0' || c > '9' {
			digits = false
			break
		}
	}
	if digits {
		n, err := strconv.ParseUint(value, 10, 64)
		// Bound conversion to an exact, representable interval. Larger
		// requests retain a safe permanent watermark for manual review.
		if err != nil || n > uint64(1<<31-1) {
			return 0, nil, true
		}
		return int64(n), nil, false
	}
	if when, err := http.ParseTime(value); err == nil {
		return 0, &when, false
	}
	return 0, nil, false
}

func settleSend(ctx context.Context, tx pgx.Tx, epoch Epoch, attempt SendAttempt, outcome string, status int, retryAfter, evidenceRef string) error {
	if attempt.ID == "" || attempt.Epoch <= 0 || attempt.TaskID == "" {
		return ErrSendMismatch
	}
	var seconds int64
	var absolute *time.Time
	var indefinite bool
	if status == http.StatusTooManyRequests {
		seconds, absolute, indefinite = retryAfterParts(retryAfter)
	}
	// Derive cooldown from the primary DB clock at settlement. The receipt
	// and exact pending clear must commit together; the SQL guard rejects a
	// raw clear without a matching durable receipt.
	tag, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_worker_send_receipts
 (attempt_id,pending_epoch,lane,task_id,started_at,resolved_epoch,outcome,http_status,evidence_ref,cooldown_until)
 SELECT pending_attempt_id,pending_epoch,pending_lane,pending_task_id,pending_started_at,
 epoch,$6,NULLIF($7::int,0),NULLIF($8,'')::uuid,
 CASE WHEN $7::int=429 THEN
  CASE WHEN $9::boolean THEN 'infinity'::timestamptz ELSE
   GREATEST(cooldown_until,clock_timestamp()+interval '5 seconds',
    clock_timestamp()+$10::bigint*interval '1 second',COALESCE($11::timestamptz,'-infinity'::timestamptz)) END
 ELSE cooldown_until END
 FROM app.meli_copy_worker_epoch WHERE singleton AND epoch=$1
 AND pending_attempt_id=$2::uuid AND pending_epoch=$3 AND pending_lane=$4 AND pending_task_id=$5::uuid`,
		epoch.Number, attempt.ID, attempt.Epoch, attempt.Lane, attempt.TaskID, outcome, status, evidenceRef,
		indefinite, seconds, absolute)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrSendMismatch
	}
	tag, err = tx.Exec(ctx, `UPDATE app.meli_copy_worker_epoch w SET
 cooldown_until=GREATEST(w.cooldown_until,r.cooldown_until),
 pending_attempt_id=NULL,pending_epoch=NULL,pending_lane=NULL,pending_task_id=NULL,pending_started_at=NULL
 FROM app.meli_copy_worker_send_receipts r WHERE w.singleton AND w.epoch=$1
 AND w.pending_attempt_id=r.attempt_id AND r.attempt_id=$2::uuid`, epoch.Number, attempt.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrSendMismatch
	}
	return nil
}

// SendReceipt records authoritative readback after a lost settlement
// acknowledgement. It is not authorization to dispatch a new request.
type SendReceipt struct {
	Attempt       SendAttempt
	ResolvedEpoch int64
	Outcome       string
	Status        int
	EvidenceRef   string
}

// ReadSendReceipt only succeeds for the exact original attempt. Callers must
// keep sending frozen if the authoritative readback fails or is absent.
func ReadSendReceipt(ctx context.Context, pool *pgxpool.Pool, attempt SendAttempt) (SendReceipt, error) {
	var receipt SendReceipt
	receipt.Attempt = attempt
	if pool == nil || attempt.ID == "" || attempt.TaskID == "" {
		return SendReceipt{}, ErrSendMismatch
	}
	err := pool.QueryRow(ctx, `SELECT resolved_epoch,outcome,COALESCE(http_status,0),COALESCE(evidence_ref::text,'')
 FROM app.meli_copy_worker_send_receipts
 WHERE attempt_id=$1::uuid AND pending_epoch=$2 AND lane=$3 AND task_id=$4::uuid`,
		attempt.ID, attempt.Epoch, attempt.Lane, attempt.TaskID).Scan(
		&receipt.ResolvedEpoch, &receipt.Outcome, &receipt.Status, &receipt.EvidenceRef)
	if err != nil {
		return SendReceipt{}, err
	}
	return receipt, nil
}

// ReadPendingSend discovers the committed slot after an uncertain reservation
// or restart. It never converts the row into a send permit.
func ReadPendingSend(ctx context.Context, pool *pgxpool.Pool) (SendAttempt, bool, error) {
	if pool == nil {
		return SendAttempt{}, false, ErrSendMismatch
	}
	var a SendAttempt
	var pending bool
	err := pool.QueryRow(ctx, `SELECT pending_attempt_id IS NOT NULL,
 COALESCE(pending_attempt_id::text,''),COALESCE(pending_epoch,0),
 COALESCE(pending_lane,''),COALESCE(pending_task_id::text,'')
 FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&pending, &a.ID, &a.Epoch, &a.Lane, &a.TaskID)
	if err != nil {
		return SendAttempt{}, false, err
	}
	return a, pending, nil
}

// CheckSendPermit rechecks the exact committed attempt and active policy
// immediately before dispatch. It cannot create or replace a permit.
func CheckSendPermit(ctx context.Context, pool *pgxpool.Pool, epoch Epoch, policy ExecutionPolicy, attempt SendAttempt, lease string) error {
	return CheckSendPermitWithAccess(ctx, pool, epoch, policy, attempt, lease, nil)
}

// CheckSendPermitWithAccess rechecks scope under the same shared epoch lock.
// The additional check must use the runtime -> Store -> Task lock order.
func CheckSendPermitWithAccess(ctx context.Context, pool *pgxpool.Pool, epoch Epoch, policy ExecutionPolicy, attempt SendAttempt, lease string, access func(context.Context, pgx.Tx) error) error {
	if pool == nil || attempt.Epoch != epoch.Number || attempt.ID == "" || lease == "" {
		return ErrSendMismatch
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollbackSend(tx)
	if err := LockExecution(ctx, tx, epoch, policy, false); err != nil {
		return err
	}
	if access != nil {
		if err := access(ctx, tx); err != nil {
			return err
		}
	}
	var matched bool
	err = tx.QueryRow(ctx, `SELECT COALESCE(pending_attempt_id=$1::uuid AND pending_epoch=$2
 AND pending_lane=$3 AND pending_task_id=$4::uuid,false)
 AND EXISTS (SELECT 1 FROM app.meli_copy_tasks WHERE id=$4::uuid AND state='running'
 AND lease_token=$5::uuid AND lease_until>clock_timestamp())
 FROM app.meli_copy_worker_epoch WHERE singleton`,
		attempt.ID, attempt.Epoch, attempt.Lane, attempt.TaskID, lease).Scan(&matched)
	if err != nil {
		return err
	}
	if !matched {
		return ErrSendMismatch
	}
	return tx.Commit(ctx)
}

// ReadSendCooldown provides a scheduling hint only. The authoritative
// cooldown check remains inside the exclusive reservation transaction.
func ReadSendCooldown(ctx context.Context, pool *pgxpool.Pool) (time.Time, error) {
	var until pgtype.Timestamptz
	err := pool.QueryRow(ctx, "SELECT cooldown_until FROM app.meli_copy_worker_epoch WHERE singleton").Scan(&until)
	if err != nil {
		return time.Time{}, err
	}
	if until.InfinityModifier == pgtype.Infinity {
		return time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC), nil
	}
	return until.Time, nil
}
