package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
)

type storeModeQueryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readStoreModeRecord(ctx context.Context, db storeModeQueryRower, owner, storeID string) (storeModeRecord, error) {
	var rec storeModeRecord
	err := db.QueryRow(ctx, `SELECT scope_key,evidence_version,state,attempt_count,lease_until,retry_at,checked_at,sites
 FROM app.meli_store_mode_checks WHERE store_id=$1::uuid AND owner_user_id=$2::uuid`,
		storeID, owner).Scan(&rec.scopeKey, &rec.version, &rec.state, &rec.attemptCount, &rec.leaseUntil, &rec.retryAt, &rec.checkedAt, &rec.sitesJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return storeModeRecord{}, nil
	}
	return rec, err
}

// Reserve a short durable lease in the same database as the authorization.
// No connection, row lock or transaction is retained during provider GETs.
func claimStoreMode(ctx context.Context, db storeModeQueryRower, owner, storeID string, auth AuthorizedStore, invalidAt *time.Time) (string, error) {
	scope := storeModeScope(owner, storeID, auth.SellerID, auth.Markets)
	if !auth.Verified || scope == "" {
		return "", ErrSiteNotAuthorized
	}
	var lease string
	err := db.QueryRow(ctx, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND access_token_ciphertext=$4 AND marketplaces_status='verified' AND marketplaces=$5::jsonb
 AND refresh_lock IS NULL AND access_token_expires_at>clock_timestamp()+interval '8 seconds'
 FOR UPDATE
 )
 INSERT INTO app.meli_store_mode_checks AS m
 (store_id,owner_user_id,scope_key,evidence_version,state,attempt_count,lease_id,lease_until)
 SELECT id,owner_user_id,$6,$7,'verifying',1,gen_random_uuid(),clock_timestamp()+interval '30 seconds' FROM current_store
 ON CONFLICT(store_id) DO UPDATE SET
 scope_key=EXCLUDED.scope_key,evidence_version=EXCLUDED.evidence_version,state='verifying',
 attempt_count=CASE WHEN m.scope_key=EXCLUDED.scope_key AND m.evidence_version=EXCLUDED.evidence_version
                    AND m.state<>'verified' THEN m.attempt_count+1 ELSE 1 END,
 lease_id=EXCLUDED.lease_id,lease_until=EXCLUDED.lease_until,retry_at=NULL,checked_at=NULL,sites=NULL
 WHERE m.owner_user_id=EXCLUDED.owner_user_id
 AND (m.state<>'verifying' OR m.lease_until<=clock_timestamp())
 AND (m.scope_key<>EXCLUDED.scope_key OR m.evidence_version<>EXCLUDED.evidence_version
      OR (m.state IN ('failed','verifying') AND m.attempt_count<5
          AND (m.retry_at IS NULL OR m.retry_at<=clock_timestamp()))
      -- Only a caller that observed a specific invalid verified record may replace it.
      OR (m.state='verified' AND $8::timestamptz IS NOT NULL AND m.checked_at=$8::timestamptz))
 RETURNING lease_id::text`, storeID, owner, auth.SellerID, auth.accessCipher,
		string(auth.marketsJSON), scope, storeModeEvidenceVersion, invalidAt).Scan(&lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return lease, err
}

// Automatic admission snapshots the exact preclaim record under the same store
// lock used by claim/finish/reauthorization. No transaction survives dispatch.
func (s *Service) claimAutomaticStoreMode(ctx context.Context, owner, storeID string, auth AuthorizedStore) (string, storeModeRecord, error) {
	return s.claimStoreModeWithPrior(ctx, owner, storeID, auth, true)
}

// Capture the predecessor with the lease under the same lock. Explicit
// post-authorization probes retain their original claim rule, while automatic
// reads additionally require a pending display state.
func (s *Service) claimStoreModeWithPrior(ctx context.Context, owner, storeID string, auth AuthorizedStore, automatic bool) (string, storeModeRecord, error) {
	var prior storeModeRecord
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", prior, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}()
	var enabled bool
	if err = tx.QueryRow(ctx, `SELECT operations_enabled FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, storeID, owner).Scan(&enabled); err != nil {
		return "", prior, err
	}
	if automatic && !enabled {
		return "", prior, ErrStoreOperationsPaused
	}
	prior, err = readStoreModeRecord(ctx, tx, owner, storeID)
	if err != nil {
		return "", prior, err
	}
	current := Store{ID: storeID, SellerID: auth.SellerID, Status: "connected", MarketsStatus: "verified", Marketplaces: auth.Markets}
	applyStoreModes(&current, owner, prior)
	if automatic && current.OperationModeStatus != "pending" {
		return "", prior, nil
	}
	var invalidAt *time.Time
	if automatic && prior.state == "verified" {
		invalidAt = prior.checkedAt
	}
	lease, err := claimStoreMode(ctx, tx, owner, storeID, auth, invalidAt)
	if err != nil || lease == "" {
		return lease, prior, err
	}
	// Return the known lease even if COMMIT acknowledgement is uncertain, so
	// the caller can safely try exact neutral cleanup under an independent context.
	return lease, prior, tx.Commit(ctx)
}

// Undo only this automatic reservation. No token comparison: a token refresh
// is one reason the attempt is neutral. The immutable lease/scope/version
// fence prevents changing a newer attempt, another owner's row, or verified data.
func (s *Service) abandonStoreMode(ctx context.Context, owner, storeID string, auth AuthorizedStore, lease string, prior storeModeRecord) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	scope := storeModeScope(owner, storeID, auth.SellerID, auth.Markets)
	count := prior.attemptCount
	restore := prior.scopeKey == scope && prior.version == storeModeEvidenceVersion && count >= 1 && count <= 4 && (prior.state == "verifying" || (prior.state == "failed" && prior.retryAt != nil))
	var affected int64
	var err error
	if restore {
		// A prior expired verifying attempt may already have reached the
		// provider: retain its count and a conservative original-tier backoff.
		// Never restore its old lease ID, which could revive a stale claimant.
		command, e := s.db.Exec(cleanup, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE
 )
 UPDATE app.meli_store_mode_checks m SET state='failed',attempt_count=$6::integer,lease_id=NULL,lease_until=NULL,
 retry_at=COALESCE($7::timestamptz,clock_timestamp()+CASE $6::integer WHEN 1 THEN interval '5 minutes' WHEN 2 THEN interval '15 minutes' WHEN 3 THEN interval '30 minutes' ELSE interval '60 minutes' END),checked_at=NULL,sites=NULL
 FROM current_store c WHERE m.store_id=c.id AND m.owner_user_id=c.owner_user_id AND m.lease_id=$3::uuid AND m.scope_key=$4 AND m.evidence_version=$5 AND m.state='verifying'`, storeID, owner, lease, scope, storeModeEvidenceVersion, count, prior.retryAt)
		affected, err = command.RowsAffected(), e
	} else {
		command, e := s.db.Exec(cleanup, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE
 )
 DELETE FROM app.meli_store_mode_checks m USING current_store c WHERE m.store_id=c.id AND m.owner_user_id=c.owner_user_id AND m.lease_id=$3::uuid AND m.scope_key=$4 AND m.evidence_version=$5 AND m.state='verifying'`, storeID, owner, lease, scope, storeModeEvidenceVersion)
		affected, err = command.RowsAffected(), e
	}
	if err != nil {
		log.Print("independent store mode neutral cleanup unavailable; lease expiry will recover")
		return errors.New("could not clear independent store mode reservation")
	}
	if affected != 1 {
		return ErrCBTProbeStale
	}
	return nil
}

// A post-grant C0 read can reserve a version-2 lease over a version-1
// observation. A strictly additive mapping is neutral, not grounds to delete
// that older verified scope or its historical retry budget.
func (s *Service) abandonPostGrantStoreMode(ctx context.Context, owner, storeID string, auth AuthorizedStore, lease string, prior storeModeRecord) error {
	scope := storeModeScope(owner, storeID, auth.SellerID, auth.Markets)
	if prior.version != 1 || prior.scopeKey != scope {
		return s.abandonStoreMode(ctx, owner, storeID, auth, lease, prior)
	}
	state := prior.state
	var sites *string
	if state == "verified" {
		// Reuse the existing display validity contract. Restoring the old
		// row is not a new verification and must not promote its version.
		store := Store{ID: storeID, SellerID: auth.SellerID, Status: "connected", MarketsStatus: "verified", Marketplaces: auth.Markets}
		applyStoreModes(&store, owner, prior)
		if store.OperationModeStatus != "verified" {
			return s.abandonStoreMode(ctx, owner, storeID, auth, lease, prior)
		}
		raw := string(prior.sitesJSON)
		sites = &raw
	} else if state == "verifying" {
		// An expired predecessor may have dispatched. Never revive its
		// lease; keep the old attempt count and its conservative retry tier.
		if prior.attemptCount >= 5 {
			state = "paused"
		} else {
			state = "failed"
		}
	} else if state != "failed" && state != "paused" {
		return s.abandonStoreMode(ctx, owner, storeID, auth, lease, prior)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	command, err := s.db.Exec(cleanup, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$11 AND status='connected'
 AND marketplaces_status='verified' AND marketplaces=$12::jsonb FOR UPDATE
 )
 UPDATE app.meli_store_mode_checks m
 SET evidence_version=1,state=$6,attempt_count=$7,lease_id=NULL,lease_until=NULL,
 retry_at=CASE WHEN $6='failed' THEN COALESCE($8::timestamptz,clock_timestamp()+
    CASE $7::integer WHEN 1 THEN interval '5 minutes' WHEN 2 THEN interval '15 minutes'
         WHEN 3 THEN interval '30 minutes' ELSE interval '60 minutes' END) ELSE NULL END,
 checked_at=$9,sites=$10::jsonb
 FROM current_store c WHERE m.store_id=c.id AND m.owner_user_id=c.owner_user_id AND m.lease_id=$3::uuid
 AND m.scope_key=$4 AND m.evidence_version=$5 AND m.state='verifying'`,
		storeID, owner, lease, scope, storeModeEvidenceVersion, state, prior.attemptCount,
		prior.retryAt, prior.checkedAt, sites, auth.SellerID, string(auth.marketsJSON))
	if err != nil {
		return errors.New("could not restore pre-grant independent store mode observation")
	}
	if command.RowsAffected() != 1 {
		// Changed scope or lease cannot authorize restoration. The ordinary
		// exact cleanup can only clear our still-current abandoned claim.
		return s.abandonStoreMode(ctx, owner, storeID, auth, lease, prior)
	}
	return nil
}

// Only a typed failure from a dispatched provider read (or validation of
// its actual response) spends an attempt. The caller's own cancellation and
// local permit/snapshot errors are neutral, including local deadline expiry.
func storeModeProviderFailure(parent context.Context, err error) bool {
	var failure cbtReadFailure
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.category {
	case "http_rejected", "identity_mismatch", "invalid_response_size", "invalid_response_shape":
		// A response was actually observed. A later page exit does not erase it.
		return true
	case "deadline", "unavailable":
		return parent.Err() == nil
	default:
		return false
	}
}

// The lease is also a CAS fence. Changed authorization/mapping and expired or
// superseded attempts cannot persist a success. A failed read leaves no fake evidence.
func (s *Service) finishStoreMode(ctx context.Context, owner, storeID string, auth AuthorizedStore, lease string, proof PublicationEvidence, probeErr error) error {
	if lease == "" && probeErr != nil {
		return nil
	}
	var packed *string
	var checkedAt *time.Time
	state := "failed"
	if probeErr == nil {
		sites := make([]storeModeSite, 0, len(proof.Sites))
		for _, site := range proof.Sites {
			sites = append(sites, storeModeSite{site.SiteID, site.LogisticType, site.OfficialBusinessModel, site.UserProduct})
		}
		if validStoreModeSites(auth.Markets, sites) && !proof.CheckedAt.IsZero() {
			raw, err := json.Marshal(sites)
			if err == nil {
				value := string(raw)
				packed, checkedAt, state = &value, &proof.CheckedAt, "verified"
			}
		}
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	// A reauthorization always retains the original publication probe. If
	// it returned fresh evidence for an already verified scope, use that
	// observation without initiating another operating-mode request.
	if lease == "" {
		if state != "verified" {
			return nil
		}
		_, err := s.db.Exec(finishCtx, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND access_token_ciphertext=$4 AND marketplaces_status='verified' AND marketplaces=$5::jsonb
 FOR UPDATE
 )
 UPDATE app.meli_store_mode_checks m
 SET state='verified',attempt_count=0,lease_id=NULL,lease_until=NULL,retry_at=NULL,checked_at=$8,sites=$9::jsonb
 FROM current_store c
 WHERE m.store_id=c.id AND m.owner_user_id=c.owner_user_id AND m.scope_key=$6
 AND m.evidence_version=$7 AND m.state IN ('verified','failed')
 AND (m.checked_at IS NULL OR m.checked_at<=$8)`,
			storeID, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON),
			storeModeScope(owner, storeID, auth.SellerID, auth.Markets), storeModeEvidenceVersion, checkedAt, packed)
		if err != nil {
			return errors.New("could not refresh independent store mode evidence")
		}
		return nil
	}
	command, err := s.db.Exec(finishCtx, `WITH current_store AS (
 SELECT id,owner_user_id FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND access_token_ciphertext=$4 AND marketplaces_status='verified' AND marketplaces=$5::jsonb
 FOR UPDATE
 )
 UPDATE app.meli_store_mode_checks m
 SET state=CASE WHEN $8='verified' THEN 'verified' WHEN m.attempt_count>=5 THEN 'paused' ELSE 'failed' END,
 attempt_count=CASE WHEN $8='verified' THEN 0 ELSE m.attempt_count END,
 lease_id=NULL,lease_until=NULL,
 retry_at=CASE WHEN $8='failed' AND m.attempt_count<5 THEN clock_timestamp()+
    CASE m.attempt_count WHEN 1 THEN interval '5 minutes' WHEN 2 THEN interval '15 minutes'
         WHEN 3 THEN interval '30 minutes' ELSE interval '60 minutes' END ELSE NULL END,
 checked_at=$9,sites=$10::jsonb
 FROM current_store c
 WHERE m.store_id=c.id AND m.owner_user_id=c.owner_user_id AND m.lease_id=$6::uuid
 AND m.scope_key=$7 AND m.evidence_version=$11 AND m.state='verifying' AND m.lease_until>clock_timestamp()`,
		storeID, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON),
		lease, storeModeScope(owner, storeID, auth.SellerID, auth.Markets), state, checkedAt, packed, storeModeEvidenceVersion)
	if err != nil {
		return errors.New("could not save independent store mode evidence")
	}
	if command.RowsAffected() != 1 {
		return ErrCBTProbeStale
	}
	return nil
}

// EnsureStoreMode is called only for the store management screen, not generic
// store-list reads. It does not rotate credentials, invoke a platform POST,
// or update the original publication route/evidence.
func (s *Service) EnsureStoreMode(ctx context.Context, owner, storeID string) (string, error) {
	ctx = withStoreOperationScope(ctx, owner, storeID, false)
	row, err := s.snapshot(ctx, owner, storeID)
	if err != nil {
		return "", err
	}
	if row.operationsPaused {
		return "", ErrStoreOperationsPaused
	}
	if err := tokenStatusError(row.status); err != nil {
		return "", err
	}
	if row.lock != nil || row.expires == nil || !row.expires.After(time.Now().Add(10*time.Second)) {
		return "unavailable", nil
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return "", err
	}
	if !auth.Verified || storeModeScope(owner, storeID, auth.SellerID, auth.Markets) == "" {
		return "unavailable", nil
	}
	rec, err := readStoreModeRecord(ctx, s.db, owner, storeID)
	if err != nil {
		return "", err
	}
	st := Store{ID: storeID, SellerID: auth.SellerID, Status: "connected", MarketsStatus: "verified", Marketplaces: auth.Markets}
	applyStoreModes(&st, owner, rec)
	if st.OperationModeStatus != "pending" {
		return st.OperationModeStatus, nil
	}
	select {
	case s.modeAutoSlots <- struct{}{}:
		defer func() { <-s.modeAutoSlots }()
	default:
		return "pending", nil
	}
	// Busy shared admission does not consume the operating retry budget.
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	readLease, err := s.claimCBTReadLease(probeCtx, owner, storeID, auth, 30)
	if errors.Is(err, ErrCBTProbeCooldown) {
		return "pending", nil
	}
	if err != nil {
		return "", err
	}
	keepReadLease := false
	defer func() {
		if !keepReadLease {
			s.releaseCBTReadLease(ctx, owner, storeID, readLease)
		}
	}()
	lease, prior, err := s.claimAutomaticStoreMode(probeCtx, owner, storeID, auth)
	if err != nil {
		keepReadLease = true
		if lease != "" {
			if cleanupErr := s.abandonStoreMode(ctx, owner, storeID, auth, lease, prior); cleanupErr != nil {
				return "", cleanupErr
			}
		}
		return "", err
	}
	if lease == "" {
		rec, err = readStoreModeRecord(ctx, s.db, owner, storeID)
		if err != nil {
			return "", err
		}
		applyStoreModes(&st, owner, rec)
		return st.OperationModeStatus, nil
	}
	proof, probeErr := s.collectStoreModeEvidence(probeCtx, auth, func() error {
		return s.verifyStoreModeReadScope(probeCtx, owner, storeID, auth)
	})
	// Do not cancel probeCtx before checking the parent; the internal 8s
	// deadline after an actual HTTP dispatch is still a provider failure.
	abandon := func() (string, error) {
		// Keep the shared 30s admission lease until natural expiry. Repeated
		// local cancel/leave events cannot create an unbounded GET loop.
		keepReadLease = true
		if err := s.abandonStoreMode(ctx, owner, storeID, auth, lease, prior); err != nil {
			return "", err
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if errors.Is(probeErr, ErrStoreOperationsPaused) {
			return "", probeErr
		}
		return "pending", nil
	}
	if (probeErr == nil && ctx.Err() != nil) || (probeErr != nil && !storeModeProviderFailure(ctx, probeErr)) {
		return abandon()
	}
	cancel()
	if err := s.finishStoreMode(ctx, owner, storeID, auth, lease, proof, probeErr); err != nil {
		if errors.Is(err, ErrCBTProbeStale) {
			return abandon()
		}
		return "", err
	}
	rec, err = readStoreModeRecord(ctx, s.db, owner, storeID)
	if err != nil {
		return "", err
	}
	applyStoreModes(&st, owner, rec)
	return st.OperationModeStatus, nil
}

// Recheck the same durable authorization snapshot between GETs; a pause,
// revoke, token or mapping change cannot authorize a later request.
func (s *Service) verifyStoreModeReadScope(ctx context.Context, owner, storeID string, auth AuthorizedStore) error {
	row, err := s.snapshot(ctx, owner, storeID)
	if err != nil {
		return err
	}
	if row.operationsPaused {
		return ErrStoreOperationsPaused
	}
	if row.status != "connected" || row.sellerID != auth.SellerID || row.marketsStatus != "verified" || row.lock != nil || row.expires == nil || !row.expires.After(time.Now()) || !bytes.Equal(row.accessCipher, auth.accessCipher) || !bytes.Equal(row.marketsJSON, auth.marketsJSON) {
		return ErrCBTProbeStale
	}
	return nil
}

// Display-only observations do not require parent product tags. They cannot
// become C0 route evidence or authorize publication. The full C0 path remains
// a separate three-GET probe and may still reuse its successful mapping.
func (s *Service) collectStoreModeEvidence(ctx context.Context, auth AuthorizedStore, verify func() error) (PublicationEvidence, error) {
	failed := func(phase string, err error) (PublicationEvidence, error) {
		var failure cbtReadFailure
		if errors.As(err, &failure) && failure.status != 0 {
			log.Printf("independent store mode read failed: phase=%s category=%s http_status=%d", phase, cbtReadCategory(err), failure.status)
		} else {
			log.Printf("independent store mode read failed: phase=%s category=%s", phase, cbtReadCategory(err))
		}
		return PublicationEvidence{}, err
	}
	if err := verify(); err != nil {
		return failed("users_me", err)
	}
	if _, err := s.readCBTAccountSelf(ctx, auth); err != nil {
		return failed("users_me", err)
	}
	if err := verify(); err != nil {
		return failed("marketplace_mapping", err)
	}
	mapping, err := s.readCBTMarketplaceMapping(ctx, auth)
	if err != nil {
		return failed("marketplace_mapping", err)
	}
	return PublicationEvidence{Mode: publicationUnverified, Sites: mapping.existingSites, CheckedAt: time.Now().UTC()}, nil
}
