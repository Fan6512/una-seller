package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	return s.CopyTasksEnabled() && s.cfg.BatchCopyTasksEnabled
}

// Claim only batch_resolve, never batch_group_copy or single_copy.
func (s *Service) claimCopyBatchCoordinatorTask(ctx context.Context) (copyBatchCoordinatorTask, error) {
	task, err := s.claimCopyBatchCoordinatorLease(ctx)
	if err != nil || task.SettlementReason == "" {
		return task, err
	}
	// Commit the marker first. A crash during local settlement only renews
	// this lease on the next claim, never the provider work.
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return copyBatchCoordinatorTask{}, err
	}
	defer tx.Rollback(ctx)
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
	err := s.db.QueryRow(ctx, `WITH candidate_batch AS MATERIALIZED (
 SELECT b.owner_user_id,b.id,t.id AS task_id,b.payload_digest,b.plan_revision,b.identity_evidence_bytes
 FROM app.meli_copy_batches b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE t.task_kind='batch_resolve'
   AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
     OR (t.state='running' AND t.lease_until<=clock_timestamp()))
   AND b.state IN ('resolving','copying') AND b.cancelled_at IS NULL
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
 c.payload_digest,c.plan_revision,c.identity_evidence_bytes`, maxCopyFailures).Scan(
		&task.ID, &task.Owner, &task.BatchID, &task.Lease, &task.Checkpoint, &task.Failures, &task.Attempts, &task.ErrorCode, &task.State, &task.SettlementReason,
		&task.PayloadDigest, &task.PlanRevision, &task.EvidenceBytes)
	return task, err
}

// A direct-UP cursor before partition release. Completed rows retain their
// separate anchor evidence. The envelope digest also binds the row ordinal.
type copyBatchFamilyCheckpoint struct {
	Version       int                     `json:"version"`
	Owner         string                  `json:"owner_id"`
	Batch         string                  `json:"batch_id"`
	PayloadDigest string                  `json:"payload_digest"`
	Revision      int                     `json:"plan_revision"`
	Ordinal       int                     `json:"next_selection_ordinal"`
	Progress      copyBatchFamilyProgress `json:"family"`
	Bytes         int                     `json:"identity_evidence_bytes_snapshot"`
	Digest        string                  `json:"digest"`
}

func (c copyBatchFamilyCheckpoint) encode(task copyBatchCoordinatorTask) ([]byte, error) {
	p := c.Progress
	if c.Version != 1 {
		return nil, errCopyBatchCheckpointVersion
	}
	if c.Owner != task.Owner || c.Batch != task.BatchID || c.PayloadDigest != task.PayloadDigest ||
		c.Revision != 1 || c.Revision != task.PlanRevision || c.Ordinal < 1 || c.Ordinal > maxCopyBatchSelections ||
		p.Prefix == nil || p.Prefix.OwnerID != c.Owner || !slices.Contains(p.Prefix.MemberIDs, p.SelectedUP) ||
		!strings.HasPrefix(p.Parent, "CBT") || !listingID.MatchString(p.Parent) ||
		p.AccessHash == [32]byte{} || p.MarketsHash == [32]byte{} || len(p.SelectedDigest) != 64 {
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
	// Include retained anchors, the fixed-width digest and the snapshot itself.
	c.Digest = ""
	c.Bytes = 0
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	base := len(raw) - 1 + 2*sha256.Size + task.EvidenceBytes - len(task.Checkpoint)
	c.Bytes = len(raw)
	for base+len(strconv.Itoa(c.Bytes)) != c.Bytes {
		c.Bytes = base + len(strconv.Itoa(c.Bytes))
	}
	if c.Bytes > copyBatchMaxEvidenceBytes {
		return nil, errCopyBatchCheckpointCapacity
	}
	raw, err = json.Marshal(c)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	c.Digest = hex.EncodeToString(digest[:])
	return json.Marshal(c)
}

func (task copyBatchCoordinatorTask) decodeFamilyCheckpoint() (copyBatchFamilyCheckpoint, error) {
	var c copyBatchFamilyCheckpoint
	if len(task.Checkpoint) == 0 || len(task.Checkpoint) > task.EvidenceBytes || task.EvidenceBytes > copyBatchMaxEvidenceBytes {
		return c, errCopyBatchEvidenceCount
	}
	if err := json.Unmarshal(task.Checkpoint, &c); err != nil {
		return copyBatchFamilyCheckpoint{}, ErrImportSourceIncomplete
	}
	if c.Bytes != task.EvidenceBytes {
		return copyBatchFamilyCheckpoint{}, errCopyBatchEvidenceCount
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

// Hold Batch before Task. Earlier rows must be accounted for before this
// cursor can replace another row's checkpoint. No group transfer happens here.
func lockCopyBatchCursor(ctx context.Context, tx pgx.Tx, task copyBatchCoordinatorTask, ordinal int, row copyBatchSelection) (int, error) {
	var count int
	err := tx.QueryRow(ctx, `SELECT identity_evidence_bytes FROM app.meli_copy_batches
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND payload_digest=$3 AND plan_revision=$4
 AND state='resolving' AND cancelled_at IS NULL FOR UPDATE`, task.BatchID, task.Owner, task.PayloadDigest, task.PlanRevision).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, `SELECT id FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND batch_id=$3::uuid AND task_kind='batch_resolve'
 AND state='running' AND lease_token=$4::uuid AND lease_until>clock_timestamp() AND settlement_reason IS NULL
 AND checkpoint IS NOT DISTINCT FROM $5::bytea AND attempts=$6 FOR UPDATE`,
		task.ID, task.Owner, task.BatchID, task.Lease, task.Checkpoint, task.Attempts)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() != 1 {
		return 0, errCopyBatchCoordinatorLeaseLost
	}
	var valid bool
	err = tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid)
 AND NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
 AND ordinal<$3 AND NOT (state IN ('rejected','needs_review','cancelled') OR
 (state='resolved' AND identity_evidence IS NOT NULL AND (identity_model='legacy' OR family_proof_digest IS NOT NULL) AND identity_model IS NOT NULL)))
 AND EXISTS (SELECT 1 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid
 AND ordinal=$3 AND state='pending_identity' AND identity_evidence IS NULL
 AND ($4='' OR (store_id::text=$4 AND site_id=$5 AND logistic_type=$6 AND item_id=$7)))`,
		task.Owner, task.BatchID, ordinal, row.StoreID, row.Site, row.Logistic, row.ItemID).Scan(&valid)
	if err != nil {
		return 0, err
	}
	if !valid {
		return 0, errCopyBatchCursor
	}
	anchors, err := copyBatchAnchorBytes(ctx, tx, task.Owner, task.BatchID)
	if err != nil {
		return 0, err
	}
	if count != anchors+len(task.Checkpoint) {
		return 0, errCopyBatchEvidenceCount
	}
	return anchors, nil
}

func (s *Service) restoreFamilyCheckpoint(ctx context.Context, task copyBatchCoordinatorTask) (copyBatchFamilyCheckpoint, error) {
	c, err := task.decodeFamilyCheckpoint()
	if err != nil {
		return copyBatchFamilyCheckpoint{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return copyBatchFamilyCheckpoint{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := lockCopyBatchCursor(ctx, tx, task, c.Ordinal, c.Progress.Selection); err != nil {
		return copyBatchFamilyCheckpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return copyBatchFamilyCheckpoint{}, err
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
		task.Attempts < 1 || elapsed < 0 || commit == nil {
		return errCopyBatchCoordinatorLeaseLost
	}
	if task.Checkpoint != nil {
		previous, err := task.decodeFamilyCheckpoint()
		if err != nil {
			return err
		}
		if ordinal < previous.Ordinal {
			return errCopyBatchCursor
		}
		if ordinal == previous.Ordinal {
			if progress.Prefix == nil {
				if progress.Selection != (copyBatchSelection{}) && progress.Selection != previous.Progress.Selection {
					return errCopyBatchCursor
				}
				progress = previous.Progress
			}
			old, current := previous.Progress.Prefix, progress.Prefix
			previous.Progress.Prefix = current
			if previous.Progress != progress || old.MerchantID != current.MerchantID || old.FamilyID != current.FamilyID ||
				!old.ObservedAt.Equal(current.ObservedAt) || !slices.Equal(old.MemberIDs, current.MemberIDs) ||
				len(current.Mappings) < len(old.Mappings) || !reflect.DeepEqual(old.Mappings, current.Mappings[:len(old.Mappings)]) {
				return ErrListingIdentity
			}
		}
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	anchors, err := lockCopyBatchCursor(ctx, tx, task, ordinal, progress.Selection)
	if err != nil {
		return err
	}
	// Yield before the first mapping is a normal release with no stored prefix.
	var raw []byte
	if progress.Prefix != nil {
		task.EvidenceBytes = anchors + len(task.Checkpoint)
		c := copyBatchFamilyCheckpoint{Version: 1, Owner: task.Owner, Batch: task.BatchID, PayloadDigest: task.PayloadDigest,
			Revision: task.PlanRevision, Ordinal: ordinal, Progress: progress}
		raw, err = c.encode(task)
		if err != nil {
			return err
		}
	}
	total := anchors + len(raw)
	if total > copyBatchMaxEvidenceBytes {
		return errCopyBatchCheckpointCapacity
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='retry_wait',checkpoint=$5,lease_token=NULL,lease_until=NULL,
 next_due_at=GREATEST(next_due_at,clock_timestamp()+GREATEST(1,$6::float8)*interval '1 second'),updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND batch_id=$3::uuid AND task_kind='batch_resolve'
 AND state='running' AND lease_token=$4::uuid AND lease_until>clock_timestamp() AND settlement_reason IS NULL
 AND checkpoint IS NOT DISTINCT FROM $7::bytea AND attempts=$8`,
		task.ID, task.Owner, task.BatchID, task.Lease, raw, elapsed.Seconds(), task.Checkpoint, task.Attempts)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyBatchCoordinatorLeaseLost
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$3,updated_at=clock_timestamp()
 WHERE id=$1::uuid AND owner_user_id=$2::uuid`, task.BatchID, task.Owner, total); err != nil {
		return err
	}

	if err := commit(ctx, tx); err != nil {
		rollbackCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = tx.Rollback(rollbackCtx)
		stop()
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var saved bool
		readErr := s.db.QueryRow(readCtx, `SELECT EXISTS (SELECT 1 FROM app.meli_copy_tasks t
 JOIN app.meli_copy_batches b ON b.id=t.batch_id AND b.owner_user_id=t.owner_user_id
 WHERE t.id=$1::uuid AND t.owner_user_id=$2::uuid AND t.batch_id=$3::uuid AND t.task_kind='batch_resolve'
 AND t.state='retry_wait' AND t.attempts=$4 AND t.checkpoint IS NOT DISTINCT FROM $5::bytea AND b.identity_evidence_bytes=$6
 AND b.state='resolving' AND b.cancelled_at IS NULL)`, task.ID, task.Owner, task.BatchID, task.Attempts, raw, total).Scan(&saved)
		if readErr != nil || !saved {
			return errors.Join(err, readErr)
		}
	}
	return nil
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
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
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
	// checkpoint. Resume remains strict (lockCopyBatchCursor re-decodes and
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
 finished_at=CASE WHEN $3='copying' THEN NULL ELSE clock_timestamp() END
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
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var batchState string
	var reserved int
	var cancelledAt *time.Time
	var singleDue bool
	err = tx.QueryRow(ctx, `SELECT state,provider_get_attempts_reserved,cancelled_at,
 EXISTS(SELECT 1 FROM app.meli_copy_tasks WHERE task_kind='single_copy' AND
 ((state IN ('queued','retry_wait') AND next_due_at<=clock_timestamp()) OR (state='running' AND lease_until<=clock_timestamp())))
 FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid
 FOR UPDATE`, task.Owner, task.BatchID).Scan(&batchState, &reserved, &cancelledAt, &singleDue)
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
		return errCopyBatchGETCapacity
	}
	if singleDue {
		return ErrCopyBatchCoordinatorStepYield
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
		return errCopyBatchGETCapacity
	}
	if err := commit(ctx, tx); err != nil {
		// A failed acknowledgement may still mean COMMIT succeeded. Close any
		// still-open transaction before authoritative readback; after a real
		// successful COMMIT this rollback is harmless.
		rollbackCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = tx.Rollback(rollbackCtx)
		stop()
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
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
		if budget == nil || base == nil || budget.reserve == nil {
			return errCopyBatchGETConfiguration
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if budget.attempts >= copyBatchCoordinatorMaxStepGET || time.Since(budget.started) >= copyBatchCoordinatorStepTimeout {
			return ErrCopyBatchCoordinatorStepYield
		}
		reservation, cancel := context.WithDeadlineCause(ctx, budget.started.Add(copyBatchCoordinatorStepTimeout), ErrCopyBatchCoordinatorStepYield)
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
