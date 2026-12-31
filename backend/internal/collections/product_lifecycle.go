package collections

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrProductArchived = errors.New("product is archived")
var ErrProductBusy = errors.New("product has unfinished work")
var ErrLifecycleInput = errors.New("invalid product lifecycle request")

type ProductSelection struct {
	ID       string `json:"id"`
	Revision int64  `json:"expected_revision"`
}

// All selected products are locked in canonical UUID order. No partial batch.
// Look up task state after acquiring product locks, on a fresh READ COMMITTED
// snapshot. Publication reservation and managed-image writes take the same lock.
func (s *Store) SetProductArchive(ctx context.Context, owner string, selection []ProductSelection, archive bool) error {
	if !ValidUserID(owner) || len(selection) == 0 || len(selection) > 100 {
		return ErrLifecycleInput
	}
	rows := slices.Clone(selection)
	for i, v := range rows {
		if !ValidUserID(v.ID) || v.Revision < 1 {
			return ErrLifecycleInput
		}
		rows[i].ID = strings.ToLower(v.ID)
	}
	slices.SortFunc(rows, func(a, b ProductSelection) int { return strings.Compare(a.ID, b.ID) })
	for i := 1; i < len(rows); i++ {
		if rows[i].ID == rows[i-1].ID {
			return ErrLifecycleInput
		}
	}
	// Bound pool acquisition and all locks/statements/commit in one budget.
	// pgx does not auto-rollback a cancelled transaction.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer func() {
		rollbackCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		_ = tx.Rollback(rollbackCtx)
	}()
	if archive {
		// A filtered-out job or attempt cannot prove that a product is idle.
		if _, err = tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
			return err
		}
	}
	for _, v := range rows {
		var revision int64
		var archived bool
		err = tx.QueryRow(ctx, `SELECT revision,archived_at IS NOT NULL FROM app.own_products WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, owner, v.ID).Scan(&revision, &archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if revision != v.Revision || archive == archived {
			return ErrDraftConflict
		}
		if archive {
			var busy bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_attempts WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND released_at IS NULL AND state<>'success')
 OR EXISTS(SELECT FROM app.cbt_publication_jobs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND NOT done)
 OR EXISTS(SELECT FROM app.media_refs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND state='pending')
 OR EXISTS(SELECT FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND product_id=$2::uuid AND state NOT IN ('completed','cancelled'))`, owner, v.ID).Scan(&busy)
			if err != nil {
				return err
			}
			if busy {
				return ErrProductBusy
			}
		}
		_, err = tx.Exec(ctx, `UPDATE app.own_products SET archived_at=CASE WHEN $3::bool THEN clock_timestamp() ELSE NULL END,revision=revision+1,updated_at=clock_timestamp() WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, v.ID, archive)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
