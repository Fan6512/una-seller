package meli

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

// All three C0 entrypoints acquire this durable store lease before the first
// provider GET. No database transaction or connection is held during reads.
func (s *Service) claimCBTReadLease(ctx context.Context, owner, storeID string, auth AuthorizedStore, seconds int) (string, error) {
	var lease string
	err := s.db.QueryRow(ctx, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND access_token_ciphertext=$4 AND marketplaces_status='verified' AND marketplaces=$5::jsonb
 AND refresh_lock IS NULL AND access_token_expires_at>clock_timestamp()
 FOR UPDATE
 )
 INSERT INTO app.meli_cbt_read_leases AS l(store_id,owner_user_id,lease_id,lease_until)
 SELECT id,owner_user_id,gen_random_uuid(),clock_timestamp()+make_interval(secs=>$6::double precision) FROM current_store
 ON CONFLICT(store_id) DO UPDATE SET lease_id=EXCLUDED.lease_id,lease_until=EXCLUDED.lease_until
 WHERE l.owner_user_id=EXCLUDED.owner_user_id AND l.lease_until<=clock_timestamp()
 RETURNING lease_id::text`, storeID, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON), float64(seconds)).Scan(&lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCBTProbeCooldown
	}
	if err != nil {
		return "", errors.New("CBT read admission unavailable")
	}
	return lease, nil
}

func (s *Service) releaseCBTReadLease(ctx context.Context, owner, storeID, lease string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := s.db.Exec(cleanup, `DELETE FROM app.meli_cbt_read_leases
 WHERE store_id=$1::uuid AND owner_user_id=$2::uuid AND lease_id=$3::uuid`, storeID, owner, lease); err != nil {
		log.Print("CBT read lease release unavailable; expiry will recover")
	}
}
