package meli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The epoch runtime is a private isolation seam. No production configuration
// can select it yet; publishing the execution contract and switching every
// production entry point require the remaining B1/F2 gates.
type copyWorkerEpochModeKey struct{}
type copyWorkerEpochRunKey struct{}
type copyWorkerEpochPolicyKey struct{}

var errCopyWorkerSendClosed = errors.New("copy worker durable send contract is closed")
var errCopyWorkerEpochSchema = errors.New("copy worker epoch schema or privileges unavailable")

type copyWorkerEpochRun struct {
	session *copycontrol.WorkerSession
	policy  *copycontrol.ExecutionPolicy
	access  *copyAccessPolicy
	ctx     context.Context
	stop    context.CancelCauseFunc

	client *http.Client

	reserveCommit func(context.Context, pgx.Tx) error
	ackCommit     func(context.Context, pgx.Tx) error
}

func newCopyWorkerEpochRun(parent context.Context, session *copycontrol.WorkerSession) (*copyWorkerEpochRun, context.Context) {
	ctx, stop := context.WithCancelCause(parent)
	run := &copyWorkerEpochRun{session: session, ctx: ctx, stop: stop}
	return run, context.WithValue(ctx, copyWorkerEpochRunKey{}, run)
}

// Used only by the isolated policy/send contract tests until the three-lane
// readiness and policy admission orchestration is complete.
func newCopyWorkerEpochPolicyRun(parent context.Context, session *copycontrol.WorkerSession, policy copycontrol.ExecutionPolicy) (*copyWorkerEpochRun, context.Context) {
	run, ctx := newCopyWorkerEpochRun(parent, session)
	run.policy = &policy
	return run, ctx
}

func copyWorkerEpochFromContext(ctx context.Context) *copyWorkerEpochRun {
	run, _ := ctx.Value(copyWorkerEpochRunKey{}).(*copyWorkerEpochRun)
	return run
}

// Do not rely on the immediate caller's context for retirement: existing
// recovery paths use WithoutCancel to resolve leases or unknown commits.
// The captured run lifetime is still authoritative for new writes.
func (s *Service) beginCopyWorkerTx(ctx context.Context) (pgx.Tx, error) {
	run := copyWorkerEpochFromContext(ctx)
	if run == nil {
		if s.copyWorkerAccess != nil {
			return nil, copycontrol.ErrWorkerContractClosed
		}
		return s.db.Begin(ctx)
	}
	cleanupOnly := copyWorkerDeadlineCleanup(ctx, run)
	if err := context.Cause(run.ctx); err != nil && !cleanupOnly {
		return nil, err
	}
	if run.session == nil || (s.copyWorkerAccess != nil && run.access != s.copyWorkerAccess) {
		run.stop(copycontrol.ErrWorkerContractClosed)
		return nil, copycontrol.ErrWorkerContractClosed
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		stopCopyWorkerTxError(ctx, run, err)
		return nil, err
	}
	if cleanupOnly {
		err = copycontrol.LockExecutionCleanup(ctx, tx, run.session.Epoch(), *run.policy)
	} else if run.policy != nil {
		err = copycontrol.LockExecution(ctx, tx, run.session.Epoch(), *run.policy, false)
	} else {
		err = copycontrol.LockEpoch(ctx, tx, run.session.Epoch())
	}
	if err == nil && !cleanupOnly {
		err = context.Cause(run.ctx)
	}
	if err != nil {
		stopCopyWorkerTxError(ctx, run, err)
		cleanup, cancel := copyWorkerCleanupContext(ctx, 5*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
		return nil, err
	}
	return tx, nil
}

// A task deadline can race the wrapper's AfterFunc. Preserve the explicit
// timeout reason for bounded local settlement, but never convert lock,
// policy or other database errors into cleanup authorization.
func stopCopyWorkerTxError(ctx context.Context, run *copyWorkerEpochRun, err error) {
	if start, ok := ctx.Value(copyWorkerStepStartKey{}).(time.Time); ok &&
		errors.Is(err, context.DeadlineExceeded) && !time.Now().Before(start.Add(copyWorkerStepLimit)) {
		run.stop(errCopyWorkerStepDeadline)
		return
	}
	run.stop(err)
}

// Existing single-statement claims return a row after performing a write.
// In the isolation runtime the row lock, mutation and commit must be in one
// transaction. A successful Scan is not a confirmed claim until Commit succeeds.
func (s *Service) copyWorkerMutationRow(ctx context.Context, scan func(copyTaskReader) error) error {
	if copyWorkerEpochFromContext(ctx) == nil {
		if s.copyWorkerAccess != nil {
			return copycontrol.ErrWorkerContractClosed
		}
		return scan(s.db)
	}
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := scan(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Keep the legacy SQL and unknown-commit semantics. Only the controlled
// runtime wraps existing autocommit writes in a fenced transaction.
func (s *Service) copyWorkerMutationExec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if copyWorkerEpochFromContext(ctx) == nil {
		if s.copyWorkerAccess != nil {
			return pgconn.CommandTag{}, copycontrol.ErrWorkerContractClosed
		}
		return s.db.Exec(ctx, sql, args...)
	}
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return pgconn.CommandTag{}, err
	}
	return tag, nil
}

// An isolated run without an explicit, task-bound durable GET configuration
// must never fall through to the legacy provider transport.
func checkCopyWorkerSend(ctx context.Context) error {
	run := copyWorkerEpochFromContext(ctx)
	if run == nil {
		return nil
	}
	if err := context.Cause(run.ctx); err != nil {
		return err
	}
	binding := copyWorkerSendBindingFromContext(ctx)
	if run.policy == nil || run.session == nil || run.client == nil || binding == nil || binding.reserve == nil {
		run.stop(errCopyWorkerSendClosed)
		return errCopyWorkerSendClosed
	}
	return nil
}

// This is a foundation preflight, not the final F1 role/function-fingerprint
// or session-affinity proof. Missing relations or privileges fail closed.
func (s *Service) checkCopyWorkerEpochSchema(ctx context.Context) error {
	var ready bool
	err := s.db.QueryRow(ctx, `SELECT COALESCE(
 EXISTS (SELECT 1 FROM pg_class WHERE oid=to_regclass('app.meli_copy_worker_epoch') AND relrowsecurity)
 AND EXISTS (SELECT 1 FROM pg_class WHERE oid=to_regclass('app.meli_copy_worker_send_receipts') AND relrowsecurity)
 AND has_table_privilege(to_regclass('app.meli_copy_worker_send_receipts'),'SELECT')
 AND has_table_privilege(to_regclass('app.meli_copy_worker_send_receipts'),'INSERT')
 AND (SELECT count(*)=2 FROM pg_trigger WHERE tgrelid=to_regclass('app.meli_copy_worker_send_receipts')
  AND tgname IN ('meli_copy_worker_send_receipt_guard','meli_copy_worker_send_receipt_no_truncate')
  AND NOT tgisinternal AND tgenabled IN ('O','A'))
 AND has_schema_privilege('app','USAGE')
 AND has_table_privilege(to_regclass('app.meli_copy_worker_epoch'),'SELECT')
 AND has_table_privilege(to_regclass('app.meli_copy_worker_epoch'),'UPDATE')
 AND (SELECT count(*)=2 FROM pg_trigger WHERE tgrelid=to_regclass('app.meli_copy_worker_epoch')
  AND tgname IN ('meli_copy_worker_epoch_guard','meli_copy_worker_epoch_no_truncate')
  AND NOT tgisinternal AND tgenabled IN ('O','A'))
 AND EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid=to_regclass('app.meli_copy_batches')
  AND tgname='meli_copy_batches_control_guard' AND NOT tgisinternal AND tgenabled IN ('O','A'))
 AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid=to_regclass('app.meli_copy_batches')
  AND conname='meli_copy_batches_control_shape' AND contype='c' AND convalidated),false)`).Scan(&ready)
	return copyWorkerEpochPreflightResult(ready, err)
}

func copyWorkerEpochPreflightResult(ready bool, err error) error {
	if err != nil {
		return fmt.Errorf("copy worker epoch schema preflight query failed: %w", err)
	}
	if !ready {
		return errCopyWorkerEpochSchema
	}
	return nil
}

func (s *Service) runCopyWorkerFormal(parent context.Context, logger *log.Logger, previous int64, ready func(int64)) error {
	ctrl := s.copyControl
	if ctrl == nil || ctrl.mode == "off" {
		return nil
	}
	if s.copyWorkerAccess == nil || s.copyWorkerAccess != ctrl.access || !s.copyWorkerAccess.matches(copycontrol.ExecutionPolicy{
		Version: ctrl.access.version, Digest: ctrl.access.digest, Mode: ctrl.mode,
	}) {
		return copycontrol.ErrWorkerPolicyStale
	}
	start, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := s.CheckCopyTaskSchema(start); err != nil {
		return err
	}
	if err := s.checkCopyWorkerEpochSchema(start); err != nil {
		return err
	}
	batchErr := s.checkBatchWorkerSchema(start)
	// A transient failure during recovery must not permanently drop two lanes.
	if previous > 0 && batchErr != nil && retryCopySession(batchErr) {
		return batchErr
	}
	batch := batchErr == nil
	s.copyBatchUnavailable.Store(!batch)
	policy := copycontrol.ExecutionPolicy{Version: ctrl.access.version, Digest: ctrl.access.digest, Mode: ctrl.mode}
	var session *copycontrol.WorkerSession
	var err error
	if previous == 0 {
		session, err = copycontrol.AcquireWorkerSession(start, s.db, ctrl.sessionMode)
	} else {
		session, err = copycontrol.RecoverWorkerSession(start, s.db, ctrl.sessionMode, previous, policy)
	}
	if err != nil {
		return err
	}
	defer session.Close()
	if previous == 0 {
		if err := session.InstallPolicyVersion(start, policy.Version, policy.Digest); err != nil {
			return err
		}
	}
	cancel()
	return s.runCopyWorkerPolicyLanesReady(parent, logger, session, policy, batch, ready)
}

func (s *Service) runCopyWorkerWithEpoch(parent context.Context, logger *log.Logger, mode copycontrol.SessionMode) error {
	if s.copyWorkerAccess != nil {
		policy, armed := parent.Value(copyWorkerEpochPolicyKey{}).(copycontrol.ExecutionPolicy)
		if !armed || !s.copyWorkerAccess.matches(policy) {
			return copycontrol.ErrWorkerPolicyStale
		}
	}
	start, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	if err := s.CheckCopyTaskSchema(start); err != nil {
		return err
	}
	if err := s.checkCopyWorkerEpochSchema(start); err != nil {
		return err
	}
	batch := s.CopyBatchCoordinatorEnabled() && s.checkBatchWorkerSchema(start) == nil
	session, err := copycontrol.AcquireWorkerSession(start, s.db, mode)
	if err != nil {
		return err
	}
	defer session.Close()
	cancel()
	if policy, armed := parent.Value(copyWorkerEpochPolicyKey{}).(copycontrol.ExecutionPolicy); armed {
		// A batch-only schema failure may keep a healthy controlled instance
		// running the single-copy lane under the shared lock/epoch. Never
		// fall back to the legacy unfenced worker.
		return s.runCopyWorkerPolicyLanes(parent, logger, session, policy, batch)
	}
	run, ctx := newCopyWorkerEpochRun(parent, session)
	defer run.stop(context.Canceled)

	// All three lanes share one immutable reservation; a failed acquisition
	// never falls back to the unfenced single-copy loop. Do not publish the
	// old batchWorker readiness pointer in this unfinished runtime.
	var workers sync.WaitGroup
	startLane := func(poll time.Duration, step func(context.Context) (bool, error)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer run.stop(context.Canceled)
			s.runCopyWorkerLane(ctx, logger, poll, step)
		}()
	}
	startLane(250*time.Millisecond, s.runCopyTaskStep)
	if batch {
		startLane(500*time.Millisecond, s.runCopyBatchCoordinatorStep)
		startLane(500*time.Millisecond, s.runCopyBatchChildStep)
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				probe, stop := context.WithTimeout(ctx, 3*time.Second)
				err := session.VerifyWithRetirement(probe, run.stop)
				stop()
				if err != nil {
					run.stop(err)
					return
				}
			}
		}
	}()
	workers.Wait()
	return context.Cause(ctx)
}
