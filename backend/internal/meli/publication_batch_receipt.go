package meli

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

type PublicationBatchReceipt struct {
	ID       string           `json:"batch_id"`
	Status   string           `json:"status"`
	StoreID  string           `json:"store_id,omitempty"`
	Admitted []string         `json:"admitted_product_ids"`
	Jobs     []PublicationJob `json:"jobs"`
}

// This exact lock also protects new admission and the database INSERT trigger.
func lockPublicationBatch(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(($1::uuid)::text,0))`, id)
	return err
}

// A seal is useful only while the matching database INSERT fence is active.
var ErrPublicationReceiptFence = errors.New("publication batch fence unavailable")

func checkPublicationBatchFence(ctx context.Context, tx pgx.Tx) error {
	var ready bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (
 SELECT FROM pg_catalog.pg_class
 WHERE oid='app.cbt_publication_batch_seals'::regclass AND relrowsecurity
 ) AND EXISTS (
 SELECT FROM pg_catalog.pg_trigger
 WHERE tgrelid='app.cbt_publication_jobs'::regclass AND tgname='cbt_publication_reject_sealed_batch'
 AND tgenabled IN ('O','A') AND tgfoid='app.reject_sealed_publication_batch()'::regprocedure
 AND tgtype=7 AND tgqual IS NULL AND NOT tgisinternal
 )`).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return ErrPublicationReceiptFence
	}
	return nil
}

func (s *Service) checkPublicationBatchSealSchema(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return err
	}
	if err = checkPublicationBatchFence(ctx, tx); err != nil {
		return err
	}
	var ready bool
	err = tx.QueryRow(ctx, `SELECT has_table_privilege('app.cbt_publication_batch_seals'::regclass,'SELECT')
 AND has_table_privilege('app.cbt_publication_batch_seals'::regclass,'INSERT')`).Scan(&ready)
	if err != nil {
		return err
	}
	if !ready {
		return errors.New("publication batch seal schema or privilege unavailable")
	}
	if _, err = tx.Exec(ctx, `SELECT owner_user_id,batch_id,sealed_at FROM app.cbt_publication_batch_seals LIMIT 0`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT owner_user_id,batch_id FROM app.cbt_publication_jobs LIMIT 0`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// A GET may report not_registered but that alone is never proof of no future
// admission. An explicit close atomically seals an absent UUID under the same
// advisory lock as QueuePublication. Registered batches are never cancelled.
// A failed/unknown commit cannot return sealed.
func (s *Service) PublicationBatchReceipt(ctx context.Context, owner, id string, closeUnregistered bool) (PublicationBatchReceipt, error) {
	if !validUUID(owner) || !validUUID(id) {
		return PublicationBatchReceipt{}, ErrPublicationConflict
	}
	id = strings.ToLower(id)
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if closeUnregistered {
		// Establish the fence BEFORE observing current rows. A repeatable read
		// snapshot obtained while waiting for the lock would be too old.
		opts = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}
	}
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return PublicationBatchReceipt{}, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return PublicationBatchReceipt{}, err
	}
	if closeUnregistered {
		if err = lockPublicationBatch(ctx, tx, id); err != nil {
			return PublicationBatchReceipt{}, err
		}
	}
	receipt, err := readPublicationBatch(ctx, tx, owner, id)
	if err != nil {
		return PublicationBatchReceipt{}, err
	}
	// Neither a new seal nor an earlier seal is a releasable receipt if the
	// database boundary is absent or attached to the wrong trigger event.
	// This also covers HTTP recovery when the publication worker is disabled.
	if receipt.Status == "sealed" || (closeUnregistered && receipt.Status == "not_registered") {
		if err = checkPublicationBatchFence(ctx, tx); err != nil {
			return PublicationBatchReceipt{}, err
		}
	}
	if closeUnregistered && receipt.Status == "not_registered" {
		if _, err = tx.Exec(ctx, `INSERT INTO app.cbt_publication_batch_seals(owner_user_id,batch_id)
 VALUES($1,$2) ON CONFLICT DO NOTHING`, owner, id); err != nil {
			return PublicationBatchReceipt{}, err
		}
		receipt.Status = "sealed"
	}
	if err = tx.Commit(ctx); err != nil {
		return PublicationBatchReceipt{}, err
	}
	return receipt, nil
}

func readPublicationBatch(ctx context.Context, tx pgx.Tx, owner, id string) (PublicationBatchReceipt, error) {
	receipt := PublicationBatchReceipt{ID: id, Status: "not_registered", Admitted: []string{}, Jobs: []PublicationJob{}}
	var sealed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM app.cbt_publication_batch_seals WHERE owner_user_id=$1 AND batch_id=$2)`, owner, id).Scan(&sealed); err != nil {
		return PublicationBatchReceipt{}, err
	}
	type admittedProduct struct {
		Store   string
		Product string
		Sites   []string
	}
	raw, err := tx.Query(ctx, `SELECT store_id::text,own_product_id::text,ARRAY(SELECT jsonb_array_elements_text(settings->'site_ids'))
 FROM app.cbt_publication_jobs WHERE owner_user_id=$1 AND batch_id=$2 ORDER BY position,own_product_id`, owner, id)
	if err != nil {
		return PublicationBatchReceipt{}, err
	}
	admitted, err := pgx.CollectRows(raw, pgx.RowToStructByPos[admittedProduct])
	if err != nil {
		return PublicationBatchReceipt{}, err
	}
	if len(admitted) == 0 {
		if sealed {
			receipt.Status = "sealed"
		}
		return receipt, nil
	}
	// Do not produce a misleading no-job receipt from partially joined or
	// damaged historical rows, or from a contradictory seal and registration.
	if sealed || len(admitted) > 100 {
		return PublicationBatchReceipt{}, ErrPublicationConflict
	}
	expected := make(map[string]map[string]bool, len(admitted))
	for _, row := range admitted {
		if receipt.StoreID == "" {
			receipt.StoreID = row.Store
		}
		if receipt.StoreID != row.Store || len(row.Sites) == 0 || expected[row.Product] != nil {
			return PublicationBatchReceipt{}, ErrPublicationConflict
		}
		sites := make(map[string]bool, len(row.Sites))
		for _, site := range row.Sites {
			if site == "" || sites[site] {
				return PublicationBatchReceipt{}, ErrPublicationConflict
			}
			sites[site] = true
		}
		expected[row.Product] = sites
		receipt.Admitted = append(receipt.Admitted, row.Product)
	}
	rows, err := tx.Query(ctx, publicationJobProjection+`
 WHERE j.owner_user_id=$1 AND j.batch_id=$2 ORDER BY j.position,d.ord`, owner, id)
	if err != nil {
		return PublicationBatchReceipt{}, err
	}
	receipt.Jobs, err = pgx.CollectRows(rows, pgx.RowToStructByPos[PublicationJob])
	if err != nil {
		return PublicationBatchReceipt{}, err
	}
	for _, job := range receipt.Jobs {
		if job.ID != id || job.StoreID != receipt.StoreID || !expected[job.Product][job.Site] {
			return PublicationBatchReceipt{}, ErrPublicationConflict
		}
		delete(expected[job.Product], job.Site)
	}
	for _, missing := range expected {
		if len(missing) != 0 {
			return PublicationBatchReceipt{}, ErrPublicationConflict
		}
	}
	receipt.Status = "registered"
	return receipt, nil
}
