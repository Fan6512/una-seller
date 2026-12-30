package meli

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrBindingChanged = errors.New("store binding changed or busy")

// The seller key comes only from /users/me or the owner's live database row.
// Serialize release and grant even when there is no live row to lock.
func lockSeller(ctx context.Context, tx pgx.Tx, seller string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 60417))`, seller)
	return err
}

func prepareStoreBinding(ctx context.Context, tx pgx.Tx, owner, seller string, issued time.Time, enabled bool) error {
	if err := lockSeller(ctx, tx, seller); err != nil {
		return err
	}
	var stale, live, archived bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_store_connections WHERE (archived_seller_id=$1 OR seller_id=$1) AND last_unbound_at >= $2),
 EXISTS(SELECT 1 FROM app.meli_store_connections WHERE seller_id=$1),
 EXISTS(SELECT 1 FROM app.meli_store_connections WHERE archived_seller_id=$1 AND unbound_at IS NOT NULL)`, seller, issued).Scan(&stale, &live, &archived)
	if err != nil {
		return err
	}
	if stale {
		return ErrInvalidState
	}
	if live || !archived {
		return nil
	} // The existing owner-only upsert arbitrates conflicts.
	if !enabled {
		return ErrInvalidState
	}
	// No former owner has priority over another. With no live binding, a fresh
	// grant can recover only the requesting owner's eligible archive. Never revive
	// old credentials, worker permissions or an archive past its recovery window.
	_, err = tx.Exec(ctx, `UPDATE app.meli_store_connections SET seller_id=$1,archived_seller_id=NULL,unbound_at=NULL
 WHERE owner_user_id=$2::uuid AND archived_seller_id=$1 AND unbound_at>clock_timestamp()-interval '720 hours'`, seller, owner)
	return err
}

func (s *Service) Unbind(ctx context.Context, owner, id string, version time.Time) error {
	if !s.cfg.StoreUnbindEnabled || !validUUID(id) || version.IsZero() {
		return ErrStoreNotFound
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var seller string
	err = tx.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1 AND owner_user_id=$2 AND unbound_at IS NULL`, id, owner).Scan(&seller)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStoreNotFound
	}
	if err != nil {
		return err
	}
	if err = lockSeller(ctx, tx, seller); err != nil {
		return err
	}
	var locked string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections WHERE id=$1 AND owner_user_id=$2 AND seller_id=$3
 AND updated_at=$4 AND refresh_lock IS NULL AND unbound_at IS NULL FOR UPDATE`, id, owner, seller, version).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrBindingChanged
	}
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_store_connections SET archived_seller_id=seller_id,seller_id='archive:'||id::text,
 unbound_at=statement_timestamp(),last_unbound_at=statement_timestamp(),updated_at=statement_timestamp(),status='disconnected',access_token_ciphertext=NULL,
 refresh_token_ciphertext=NULL,access_token_expires_at=NULL,refresh_lease_until=NULL,marketplaces='[]',marketplaces_status='unverified',
 marketplaces_checked_at=NULL,operations_enabled=false,messages_enabled=false,read_only_protection=true,publication_enabled=false
 WHERE id=$1 AND owner_user_id=$2 AND NOT EXISTS(SELECT 1 FROM app.cbt_publication_attempts WHERE store_id=$1
 AND released_at IS NULL AND state IN ('submitting','pending_verify'))
 AND NOT EXISTS(SELECT FROM app.meli_listing_actions WHERE store_id=$1 AND state='pending' AND input->>'kind'<>'upload')`, id, owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrBindingChanged
	}
	return tx.Commit(ctx)
}

// One archive only. No scheduler or live caller. Keep restrictive publication
// references intact until a separate audit-retention policy is approved.
func (s *Service) purgeStoreArchive(ctx context.Context, owner, id string, at time.Time) (bool, error) {
	if !s.cfg.StoreUnbindEnabled {
		return false, ErrStoreNotFound
	}
	tag, err := s.db.Exec(ctx, `DELETE FROM app.meli_store_connections WHERE id=$1 AND owner_user_id=$2 AND unbound_at=$3
 AND unbound_at<=clock_timestamp()-interval '720 hours'
 AND NOT EXISTS(SELECT 1 FROM app.cbt_publication_attempts WHERE store_id=$1)
 AND NOT EXISTS(SELECT 1 FROM app.cbt_publication_inputs WHERE store_id=$1)
 AND NOT EXISTS(SELECT FROM app.meli_published_listings WHERE store_id=$1)
 AND NOT EXISTS(SELECT FROM app.meli_listing_tasks WHERE store_id=$1)
 AND NOT EXISTS(SELECT FROM app.meli_listing_syncs WHERE store_id=$1)
 AND NOT EXISTS(SELECT FROM app.meli_listing_variant_archive WHERE store_id=$1)`, id, owner, at)
	return tag.RowsAffected() == 1, err
}
