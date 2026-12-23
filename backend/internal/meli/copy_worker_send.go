package meli

import (
	"context"
	"errors"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Read immutable store coordinates without holding Batch or Task locks, then
// lock all the store rows in UUID order, then revalidate the candidate Batch.
// Never wait for a Store while holding a Batch/Group/Task lock.
func lockCopyWorkerBatchStores(ctx context.Context, tx pgx.Tx, owner, batch string) (map[string]tokenSnapshot, error) {
	ids, err := copyBatchChainStoreIDs(ctx, tx, owner, batch)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, ErrListingAuthorizationChanged
	}
	for _, id := range ids {
		if err := checkWorkerAccess(ctx, owner, id); err != nil {
			return nil, err
		}
	}
	stores, err := lockCopyBatchPartitionStores(ctx, tx, owner, ids)
	if err != nil {
		return nil, err
	}
	if len(stores) != len(ids) {
		return nil, ErrListingAuthorizationChanged
	}
	return stores, nil
}

func lockCopyWorkerClaimCandidate(ctx context.Context, q copyTaskReader, kind string) (*string, error) {
	if copyWorkerEpochFromContext(ctx) == nil {
		// Preserve legacy claim query behavior (no candidate restriction).
		return nil, nil
	}
	tx, ok := q.(pgx.Tx)
	if !ok {
		return nil, copycontrol.ErrWorkerContractClosed
	}
	var keys []string
	if p := workerAccess(ctx); p != nil {
		keys = p.keys
	}
	var id, owner, batch string
	err := tx.QueryRow(ctx, `SELECT t.id::text,b.owner_user_id::text,b.id::text
 FROM app.meli_copy_batches b JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE t.task_kind=$1 AND b.state IN ('resolving','copying')
 AND b.cancelled_at IS NULL AND b.paused_at IS NULL AND `+copyBatchStoresEnabledSQL+`
 AND ($2::text[] IS NULL OR NOT EXISTS (
 WITH RECURSIVE chain AS (
 SELECT b.id,b.parent_batch_id,0 depth
 UNION ALL SELECT ancestor.id,ancestor.parent_batch_id,ch.depth+1 FROM chain ch
 JOIN app.meli_copy_batches ancestor ON ancestor.id=ch.parent_batch_id AND ancestor.owner_user_id=b.owner_user_id WHERE ch.depth<4
 ) SELECT 1 FROM app.meli_copy_batch_selections s JOIN chain ch ON ch.id=s.batch_id
 LEFT JOIN app.meli_store_connections c ON c.id=s.store_id AND c.owner_user_id=s.owner_user_id
 WHERE s.owner_user_id=b.owner_user_id
 AND (c.id IS NULL OR NOT ((s.owner_user_id::text||'/'||s.store_id::text)=ANY($2::text[])))))
 AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
      OR (t.state='running' AND t.lease_until<=clock_timestamp()))
 ORDER BY CASE WHEN t.state='running' THEN t.lease_until ELSE t.next_due_at END,t.id LIMIT 1`, kind, keys).Scan(&id, &owner, &batch)
	if err != nil {
		return nil, err
	}
	if _, err := lockCopyWorkerBatchStores(ctx, tx, owner, batch); err != nil {
		return nil, err
	}
	var locked string
	err = tx.QueryRow(ctx, `SELECT b.id::text FROM app.meli_copy_batches b
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid AND b.state IN ('resolving','copying')
 AND b.cancelled_at IS NULL AND b.paused_at IS NULL AND `+copyBatchStoresEnabledSQL+` FOR UPDATE SKIP LOCKED`, owner, batch).Scan(&locked)
	if err != nil {
		return nil, err
	}
	// Original CTE locks Group/Task and rechecks due state; it may only
	// claim THIS candidate and cannot substitute one with unlocked stores.
	return &id, nil
}

// All three helpers below are isolation-only reservation adapters. They
// charge the original budget (where there is one) and bind the precise
// claimed task to the shared slot. Only the private one-shot GET mode
// may use their committed permits.
func (s *Service) reserveCopyWorkerSend(ctx context.Context, lane, task string, prepare func(context.Context, pgx.Tx) error) (copycontrol.SendAttempt, error) {
	run := copyWorkerEpochFromContext(ctx)
	if run == nil || run.session == nil || run.policy == nil {
		return copycontrol.SendAttempt{}, errCopyWorkerSendClosed
	}
	if err := context.Cause(run.ctx); err != nil {
		return copycontrol.SendAttempt{}, err
	}
	attempt, err := copycontrol.ReserveSendWithCommit(ctx, s.db, run.session.Epoch(), *run.policy, lane, task, prepare, run.reserveCommit)
	if err != nil && (errors.Is(err, copycontrol.ErrWorkerPolicyStale) || errors.Is(err, copycontrol.ErrWorkerEpochStale) ||
		errors.Is(err, copycontrol.ErrWorkerLockLost) || errors.Is(err, copycontrol.ErrSendUnknown)) {
		run.stop(err)
	}
	// No permit is returned after the run retires. Preserve a committed
	// pending slot, even if no request could have been dispatched.
	if err == nil {
		if cause := context.Cause(run.ctx); cause != nil {
			return copycontrol.SendAttempt{}, cause
		}
	}
	return attempt, err
}

func (s *Service) reserveCopyWorkerSingleSend(ctx context.Context, c copyTask, row tokenSnapshot) (copycontrol.SendAttempt, error) {
	return s.reserveCopyWorkerSend(ctx, "single", c.ID, func(ctx context.Context, tx pgx.Tx) error {
		if c.Merchant != row.sellerID {
			return ErrListingAuthorizationChanged
		}
		if err := lockCopyStore(ctx, tx, c.Owner, c.Store, row, time.Second); err != nil {
			return err
		}
		if err := checkLockedStoreOperations(ctx, tx, c.Owner, c.Store); err != nil {
			return err
		}
		return lockCopyLease(ctx, tx, c)
	})
}

func (s *Service) reserveCopyWorkerCoordinatorSend(ctx context.Context, task copyBatchCoordinatorTask, selection copyBatchSelection, row tokenSnapshot) (copycontrol.SendAttempt, error) {
	return s.reserveCopyWorkerSend(ctx, "coordinator", task.ID, func(ctx context.Context, tx pgx.Tx) error {
		stores, err := lockCopyWorkerBatchStores(ctx, tx, task.Owner, task.BatchID)
		if err != nil {
			return err
		}
		if _, ok := stores[selection.StoreID]; !ok {
			return ErrListingAuthorizationChanged
		}
		if err := lockCopyStore(ctx, tx, task.Owner, selection.StoreID, row, time.Second); err != nil {
			return err
		}
		if err := requireLockedCopyBatchOperations(ctx, tx, task.Owner, task.BatchID); err != nil {
			return err
		}
		// Bind actual selected coordinate before reserving the original
		// Batch GET budget. Selection coordinates are immutable in 0043.
		var selected bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND store_id=$3::uuid
 AND site_id=$4 AND logistic_type=$5 AND item_id=$6 AND state='pending_identity')`,
			task.Owner, task.BatchID, selection.StoreID, selection.Site, selection.Logistic, selection.ItemID).Scan(&selected); err != nil {
			return err
		}
		if !selected {
			return ErrListingIdentity
		}
		_, err = reserveCopyBatchCoordinatorGETTx(ctx, tx, task)
		return err
	})
}

func (s *Service) reserveCopyWorkerChildSend(ctx context.Context, c *copyBatchChild, row tokenSnapshot) (copycontrol.SendAttempt, error) {
	if c.Reserved >= copyBatchCoordinatorMaxGET {
		return copycontrol.SendAttempt{}, errCopyBatchGETCapacity
	}
	a, err := s.reserveCopyWorkerSend(ctx, "child", c.ID, func(ctx context.Context, tx pgx.Tx) error {
		stores, err := lockCopyWorkerBatchStores(ctx, tx, c.Owner, c.Batch)
		if err != nil {
			return err
		}
		if _, ok := stores[c.Store]; !ok || row.sellerID != c.Merchant {
			return ErrListingAuthorizationChanged
		}
		if err := lockCopyStore(ctx, tx, c.Owner, c.Store, row, time.Second); err != nil {
			return err
		}
		if err := requireLockedCopyBatchOperations(ctx, tx, c.Owner, c.Batch); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, copyBatchChildGETReservationSQL,
			c.Owner, c.Batch, c.Group, c.ID, c.Lease, c.Reserved, c.Digest)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCopyBatchCoordinatorStepYield
		}
		var exact bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND task_kind='batch_group_copy'
 AND store_id=$3::uuid AND merchant_id=$4 AND child_seller_id=$5
 AND site_id=$6 AND logistic_type=$7 AND item_id=$8 AND lease_until>clock_timestamp())`,
			c.ID, c.Owner, c.Store, c.Merchant, c.Child, c.Scope.Site, c.Scope.Logistic, c.Item).Scan(&exact)
		if err != nil {
			return err
		}
		if !exact {
			return errCopyLeaseLost
		}
		return nil
	})
	if err == nil {
		c.Reserved++
		c.Recovery = "pending"
	}
	return a, err
}

// Keep the old isolated epoch-only test path fenced and ordered too. The
// legacy runtime still executes its original single autocommit statement.
func (s *Service) copyWorkerChildMutationExec(ctx context.Context, c *copyBatchChild, sql string, args ...any) (pgconn.CommandTag, error) {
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
	if _, err := lockCopyWorkerBatchStores(ctx, tx, c.Owner, c.Batch); err != nil {
		return pgconn.CommandTag{}, err
	}
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return pgconn.CommandTag{}, err
	}
	return tag, nil
}

func lockCopyWorkerSingleStore(ctx context.Context, tx pgx.Tx, c copyTask) error {
	if err := checkWorkerAccess(ctx, c.Owner, c.Store); err != nil {
		return err
	}
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, c.Owner, c.Store).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrListingAuthorizationChanged
	}
	return err
}

func (s *Service) copyWorkerSingleMutationExec(ctx context.Context, c copyTask, sql string, args ...any) (pgconn.CommandTag, error) {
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
	if err := lockCopyWorkerSingleStore(ctx, tx, c); err != nil {
		return pgconn.CommandTag{}, err
	}
	tag, err := tx.Exec(ctx, sql, args...)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return pgconn.CommandTag{}, err
	}
	return tag, nil
}
