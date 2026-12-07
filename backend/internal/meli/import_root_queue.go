package meli

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const importRootLeaseDuration = 2 * time.Minute

var errImportRootLeaseLost = errors.New("import root reconciliation lease lost")

type importRootLease struct {
	owner, merchant, store, root, queueID string
	generation                            int64
}

// Seed only existing canonical Legacy identities; no network and no product
// mutation. Run when starting reconciliation for an authorized merchant.
func (s *Service) seedImportRootChecks(ctx context.Context, owner, store string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO app.meli_import_root_checks(owner_user_id,merchant_id,root_item_id)
 SELECT l.owner_user_id,l.merchant_id,l.identity_value
 FROM app.meli_import_identities l
 JOIN app.meli_store_connections st ON st.owner_user_id=l.owner_user_id AND st.seller_id=l.merchant_id
 WHERE st.id=$2::uuid AND st.owner_user_id=$1::uuid AND st.status='connected'
 AND st.marketplaces_status='verified' AND st.access_token_expires_at>clock_timestamp()
 AND l.identity_kind='legacy' AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_identities f WHERE f.owner_user_id=l.owner_user_id
 AND f.merchant_id=l.merchant_id AND f.own_product_id=l.own_product_id AND f.identity_kind='family')
 ON CONFLICT DO NOTHING`, owner, store)
	return err
}

// Claim one due root. Atomic SKIP LOCKED and a monotonic fencing generation
// allow separate process instances to resume expired work without reusing a
// stale completion token. No remote request is made under a DB lock.
func (s *Service) claimImportRootCheck(ctx context.Context, owner, store string) (*importRootLease, error) {
	lease := importRootLease{owner: owner, store: store}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Serialize root admissions per merchant using the existing store lock.
	// The second statement sees the preceding admission at READ COMMITTED.
	var merchant string
	err = tx.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections
 WHERE id=$2::uuid AND owner_user_id=$1::uuid AND status='connected'
 AND marketplaces_status='verified' AND access_token_expires_at>clock_timestamp()+interval '2 minutes'
 FOR UPDATE SKIP LOCKED`, owner, store).Scan(&merchant)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = tx.QueryRow(ctx, `WITH candidate AS (
 SELECT c.owner_user_id,c.merchant_id,c.root_item_id
 FROM app.meli_import_root_checks c
 JOIN app.meli_store_connections st ON st.owner_user_id=c.owner_user_id AND st.seller_id=c.merchant_id
 WHERE st.id=$2::uuid AND st.owner_user_id=$1::uuid AND st.status='connected'
 AND st.marketplaces_status='verified' AND st.access_token_expires_at>clock_timestamp()
 AND ((c.state IN ('pending','not_started') AND c.next_check_at<=clock_timestamp())
 OR (c.state='checking' AND c.lease_until<=clock_timestamp()))
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_root_checks active
 WHERE active.owner_user_id=c.owner_user_id AND active.merchant_id=c.merchant_id
 AND active.state='checking' AND active.lease_until>clock_timestamp())
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_root_checks cooldown
 WHERE cooldown.owner_user_id=c.owner_user_id AND cooldown.merchant_id=c.merchant_id
 AND cooldown.state='pending' AND cooldown.last_error='rate_limited'
 AND cooldown.next_check_at>clock_timestamp())
 AND NOT EXISTS (
 SELECT 1 FROM app.meli_import_identities l JOIN app.meli_import_identities f
 ON f.owner_user_id=l.owner_user_id AND f.merchant_id=l.merchant_id AND f.own_product_id=l.own_product_id
 WHERE l.owner_user_id=c.owner_user_id AND l.merchant_id=c.merchant_id AND l.identity_kind='legacy'
 AND l.identity_value=c.root_item_id AND f.identity_kind='family')
 ORDER BY c.next_check_at,c.root_item_id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
 ) UPDATE app.meli_import_root_checks c SET state='checking',
 lease_until=clock_timestamp()+make_interval(secs=>$3::double precision),
 lease_generation=c.lease_generation+1,attempts=c.attempts+1
 FROM candidate x WHERE c.owner_user_id=x.owner_user_id AND c.merchant_id=x.merchant_id AND c.root_item_id=x.root_item_id
 RETURNING c.merchant_id,c.root_item_id,c.queue_id::text,c.lease_generation`, owner, store, importRootLeaseDuration.Seconds()).Scan(&lease.merchant, &lease.root, &lease.queueID, &lease.generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if lease.merchant != merchant {
		return nil, ErrListingAuthorizationChanged
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &lease, nil
}

// Defer a claim after a retryable failure or cooldown. Caller passes a
// sanitized reason code, never a raw upstream response or access credential.
// A previous worker cannot release the new worker's lease.
func (s *Service) deferImportRootCheck(ctx context.Context, lease importRootLease, delay time.Duration, reason string) error {
	switch reason {
	case "rate_limited", "transient", "interrupted", "budget_exhausted", "authorization_changed", "evidence_incomplete", "fresh_evidence_required":
	default:
		return errors.New("invalid import root defer reason")
	}
	if delay < 0 {
		return errors.New("invalid import root retry delay")
	}
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_import_root_checks SET state='pending',lease_until=NULL,
 next_check_at=clock_timestamp()+make_interval(secs=>$5::double precision),last_error=$6
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id=$3
 AND lease_generation=$4 AND state='checking' AND lease_until>clock_timestamp() AND queue_id=$7::uuid`,
		lease.owner, lease.merchant, lease.root, lease.generation, delay.Seconds(), reason, lease.queueID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errImportRootLeaseLost
	}
	return nil
}
