package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Preserve the existing platform-error classification while carrying a
// Retry-After deadline to the durable root scheduler.
type importRootRateLimit struct {
	cause error
	until time.Time
}

func (e importRootRateLimit) Error() string { return e.cause.Error() }
func (e importRootRateLimit) Unwrap() error { return e.cause }

type importRootObservation struct {
	lease                   importRootLease
	started, expires        time.Time
	accessHash, marketsHash [32]byte
	source                  *ImportSource
	negative                *ImportSourceItem
	digest                  [32]byte
}

func (o *importRootObservation) evidenceDigest() ([32]byte, error) {
	raw, err := json.Marshal(struct {
		Source   *ImportSource
		Negative *ImportSourceItem
	}{o.source, o.negative})
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func (o *importRootObservation) verify(row tokenSnapshot, now time.Time) error {
	if o == nil || o.started.IsZero() || now.Before(o.started) ||
		now.Sub(o.started) >= importObservationLifetime || !o.expires.After(now) {
		return ErrImportEvidenceExpired
	}
	if row.status != "connected" || row.marketsStatus != "verified" || row.sellerID != o.lease.merchant ||
		row.expires == nil || !row.expires.Equal(o.expires) ||
		sha256.Sum256(row.accessCipher) != o.accessHash || sha256.Sum256(row.marketsJSON) != o.marketsHash {
		return ErrListingAuthorizationChanged
	}
	digest, err := o.evidenceDigest()
	if err != nil || digest != o.digest || (o.source == nil) == (o.negative == nil) {
		return ErrImportHistoryRequired
	}
	if o.negative != nil {
		p := o.negative
		if p.ID != o.lease.root || p.Site != "CBT" || p.Seller.String() != o.lease.merchant || importUPHint(*p) {
			return ErrImportHistoryRequired
		}
		return nil
	}
	var markets []Marketplace
	if err := json.Unmarshal(row.marketsJSON, &markets); err != nil {
		return ErrListingAuthorizationChanged
	}
	if !importSourceAuthorized(*o.source, o.lease.owner, o.lease.merchant, markets) {
		return ErrSiteNotAuthorized
	}
	if o.source.Migration == nil || o.source.Migration.LegacyParent != o.lease.root ||
		!importMigrationMatches(*o.source, o.source.Migration) {
		return ErrImportHistoryRequired
	}
	return nil
}

func (s *Service) readImportRootObservation(ctx context.Context, lease importRootLease, scope ListingScope) (*importRootObservation, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	// Scheduled reconciliation has no user-selected site. Choose a stable,
	// explicitly authorized scope from the current verified store snapshot.
	if scope == (ListingScope{}) {
		snapshot, err := s.snapshot(ctx, lease.owner, lease.store)
		if err != nil {
			return nil, err
		}
		scope, err = importRootPreferredScope(snapshot)
		if err != nil {
			return nil, err
		}
	}
	row, _, err := s.listingScope(ctx, lease.owner, lease.store, scope)
	if err != nil {
		return nil, err
	}
	if row.sellerID != lease.merchant || row.marketsStatus != "verified" || scope.Site == "CBT" || scope.Logistic == "" {
		return nil, ErrSiteNotAuthorized
	}
	if row.expires == nil || !row.expires.After(started.Add(importObservationLifetime)) {
		return nil, ErrListingTokenExpired
	}
	auth, err := s.accessFromSnapshot(lease.owner, row)
	if err != nil {
		return nil, err
	}
	// Reserve a fresh request budget for this pass. Replay only validated,
	// ordered successful GET responses from the same scope/auth snapshot.
	fresh := s.importSourceGetter(ctx, auth.AccessToken)
	checkpoint, err := s.loadImportRootCheckpoint(ctx, lease, row, scope)
	if err != nil {
		return nil, err
	}
	if checkpoint == nil {
		checkpoint = newImportRootCheckpoint(row, scope, started)
	}
	get := checkpoint.getter(fresh)
	// Persist only completed reads on interruption; no stale checkpoint can
	// be committed as identity evidence. A lost lease fences this write.
	saveOnStop := func(cause error) error {
		if errors.Is(cause, ErrImportSourceBudgetExceeded) || errors.Is(cause, context.DeadlineExceeded) ||
			errors.Is(cause, context.Canceled) || isImportRootRateLimited(cause) {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if err := s.saveImportRootCheckpoint(cleanup, lease, checkpoint); err != nil {
				return errors.Join(cause, err)
			}
		} else if errors.Is(cause, errImportCheckpointChanged) || errors.Is(cause, errImportCheckpointLimit) {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if err := s.clearImportRootCheckpoint(cleanup, lease); err != nil {
				return errors.Join(cause, err)
			}
		}
		return cause
	}
	var parent ImportSourceItem
	if err := get("/marketplace/items/"+lease.root+"?include_attributes=all", &parent); err != nil {
		return nil, saveOnStop(err)
	}
	if parent.ID != lease.root || parent.Site != "CBT" || parent.Seller.String() != lease.merchant {
		return nil, ErrListingIdentity
	}
	migration, err := readImportMigration(parent, get)
	if err != nil {
		return nil, saveOnStop(err)
	}
	o := &importRootObservation{
		lease: lease, started: checkpoint.Started, expires: *row.expires,
		accessHash: sha256.Sum256(row.accessCipher), marketsHash: sha256.Sum256(row.marketsJSON),
	}
	if migration == nil {
		if importUPHint(parent) {
			return nil, ErrImportMigrationPending
		}
		// Only readImportMigration's verified HTTP 200/null/null/[] result
		// reaches this branch. Persist it as a scheduling observation only.
		o.negative = &parent
	} else {
		source, err := resolveMigratedImport(lease.owner, lease.merchant, auth.Markets, scope, *migration, get)
		if err != nil {
			return nil, saveOnStop(err)
		}
		if checkpoint.replayed {
			// Re-read the complete membership manifest and old migration.
			// This detects membership/mapping changes, not arbitrary field
			// changes or a remote atomic snapshot.
			if err := checkpoint.verifyCompletion(source, parent, fresh); err != nil {
				return nil, saveOnStop(err)
			}
		}
		o.source = &source
	}
	if checkpoint.replayed && o.source == nil {
		// A previously cached negative must never become a new observation.
		return nil, saveOnStop(errImportCheckpointChanged)
	}
	if time.Since(checkpoint.Started) >= importObservationLifetime {
		// Collection may span multiple windows. Do not convert that into
		// a fresh commit token by resetting the observation clock.
		if err := s.clearImportRootCheckpoint(ctx, lease); err != nil {
			return nil, err
		}
		return nil, ErrImportFreshEvidenceRequired
	}
	o.digest, err = o.evidenceDigest()
	if err != nil {
		return nil, err
	}
	if err := o.verify(row, time.Now()); err != nil {
		return nil, err
	}
	return o, nil
}

// Shared by positive identity commit and non-identity observations. Expired,
// deleted/recreated or superseded leases cannot publish their results.
func finishImportRootCheck(ctx context.Context, tx pgx.Tx, lease importRootLease, state, family, evidence, reason string) error {
	tag, err := tx.Exec(ctx, `UPDATE app.meli_import_root_checks SET state=$5,
 family_id=NULLIF($6,''),evidence=$7::jsonb,observed_at=clock_timestamp(),lease_until=NULL,
 read_checkpoint=NULL,checkpoint_at=NULL,
 next_check_at=CASE WHEN $5='not_started' THEN clock_timestamp()+interval '1 hour' ELSE clock_timestamp() END,
 last_error=$8
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id=$3 AND lease_generation=$4
 AND state='checking' AND lease_until>clock_timestamp() AND queue_id=$9::uuid`,
		lease.owner, lease.merchant, lease.root, lease.generation, state, family, evidence, reason, lease.queueID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errImportRootLeaseLost
	}
	return nil
}

func (s *Service) recordImportRootObservation(ctx context.Context, o *importRootObservation, conflict bool) error {
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var row tokenSnapshot
	err = tx.QueryRow(ctx, `SELECT seller_id,status,access_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status
 FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`,
		o.lease.store, o.lease.owner).Scan(&row.sellerID, &row.status, &row.accessCipher, &row.expires, &row.marketsJSON, &row.marketsStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStoreNotFound
	}
	if err != nil {
		return err
	}
	if err := o.verify(row, time.Now()); err != nil {
		return err
	}
	state, family, reason := "not_started", "", ""
	var evidence []byte
	if conflict && o.source != nil {
		state, family, reason = "conflict", o.source.Key.ID, "identity_conflict"
		evidence, err = json.Marshal(o.source.Migration)
	} else if !conflict && o.negative != nil {
		evidence, err = json.Marshal(map[string]any{
			"item_id": o.lease.root, "site_id": "CBT",
			"migration_completed": nil, "activation_completed": nil, "new_items": []any{},
		})
	} else {
		return ErrImportHistoryRequired
	}
	if err != nil {
		return err
	}
	if err := finishImportRootCheck(ctx, tx, o.lease, state, family, string(evidence), reason); err != nil {
		return err
	}
	if err := o.verify(row, time.Now()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// A caller can schedule a bounded pass. Seeding happens once per pass, not
// once for every root; each committed root is durable even if the pass stops.
const maxImportRootPass = 8

func (s *Service) reconcileImportRootBatch(ctx context.Context, owner, store string, scope ListingScope) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
		return 0, err
	}
	for n := 0; n < maxImportRootPass; n++ {
		worked, err := s.reconcileClaimedImportRoot(ctx, owner, store, scope)
		if err != nil || !worked {
			return n, err
		}
	}
	return maxImportRootPass, nil
}

func (s *Service) reconcileImportRootOnce(ctx context.Context, owner, store string, scope ListingScope) (bool, error) {
	if err := s.seedImportRootChecks(ctx, owner, store); err != nil {
		return false, err
	}
	return s.reconcileClaimedImportRoot(ctx, owner, store, scope)
}

func (s *Service) reconcileClaimedImportRoot(ctx context.Context, owner, store string, scope ListingScope) (bool, error) {
	lease, err := s.claimImportRootCheck(ctx, owner, store)
	if err != nil || lease == nil {
		return false, err
	}
	o, err := s.readImportRootObservation(ctx, *lease, scope)
	if err == nil {
		if o.source == nil {
			err = s.recordImportRootObservation(ctx, o, false)
		} else {
			_, err = s.commitImportIdentityWithRoot(ctx, owner, store, *o.source, nil, nil,
				func(row tokenSnapshot) error { return o.verify(row, time.Now()) }, false, lease)
			if errors.Is(err, ErrImportIdentityConflict) {
				// Identity transaction has rolled back; record only the
				// conflict, not any partial claims or product modifications.
				err = s.recordImportRootObservation(ctx, o, true)
			}
		}
	}
	if err == nil || errors.Is(err, errImportRootLeaseLost) {
		return true, err
	}
	delay, reason := time.Minute, "transient"
	var rate importRootRateLimit
	var remote ListingPlatformError
	switch {
	case errors.As(err, &rate):
		delay, reason = max(importSourceDefaultCooldown, time.Until(rate.until)), "rate_limited"
	case errors.As(err, &remote) && int(remote) == http.StatusTooManyRequests:
		delay, reason = importSourceDefaultCooldown, "rate_limited"
	case ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		delay, reason = time.Second, "interrupted"
	case errors.Is(err, ErrImportFreshEvidenceRequired), errors.Is(err, errImportCheckpointLimit):
		delay, reason = 24*time.Hour, "fresh_evidence_required"
	case errors.Is(err, ErrImportSourceBudgetExceeded):
		// The next bounded pass resumes the durable transcript.
		delay, reason = time.Second, "budget_exhausted"
	case errors.Is(err, ErrListingAuthorizationChanged), errors.Is(err, ErrSiteNotAuthorized), errors.Is(err, ErrListingTokenExpired), errors.Is(err, ErrStoreNotFound):
		delay, reason = time.Minute, "authorization_changed"
	case errors.Is(err, ErrImportMigrationPending), errors.Is(err, ErrImportSourceIncomplete), errors.Is(err, ErrListingIdentity), errors.Is(err, ErrImportHistoryRequired):
		delay, reason = time.Hour, "evidence_incomplete"
	}
	// Match listing worker shutdown semantics: a bounded detached cleanup
	// releases only this live lease, including when the pass context expired.
	// Never turn a received 429 into an immediate retry on shutdown.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if deferErr := s.deferImportRootCheck(cleanup, *lease, delay, reason); deferErr != nil {
		return true, errors.Join(err, deferErr)
	}
	return true, err
}

func importRootPreferredScope(row tokenSnapshot) (ListingScope, error) {
	if row.status != "connected" || row.marketsStatus != "verified" {
		return ListingScope{}, ErrListingAuthorizationChanged
	}
	var markets []Marketplace
	if err := json.Unmarshal(row.marketsJSON, &markets); err != nil {
		return ListingScope{}, ErrSiteNotAuthorized
	}
	slices.SortFunc(markets, func(a, b Marketplace) int {
		if c := strings.Compare(a.SiteID, b.SiteID); c != 0 {
			return c
		}
		return strings.Compare(a.LogisticType, b.LogisticType)
	})
	for i, market := range markets {
		if market.SiteID == "CBT" || !listingID.MatchString(market.SiteID+"1") ||
			market.LogisticType == "" || !sellerID.MatchString(market.UserID.String()) {
			continue
		}
		same := func(other Marketplace) bool {
			return other.SiteID == market.SiteID && other.LogisticType == market.LogisticType
		}
		if (i > 0 && same(markets[i-1])) || (i+1 < len(markets) && same(markets[i+1])) {
			continue
		}
		return ListingScope{Site: market.SiteID, Logistic: market.LogisticType}, nil
	}
	return ListingScope{}, ErrSiteNotAuthorized
}
