package notifications

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Isolated stage-3 background writers (replay, discovery, compensation).
// Every entrypoint declares one physical lock plan, runs one synchronous
// transaction and takes the App32 exclusive guard before applying any A delta.
// None of these functions is called from production startup.

type d1ReplayBinding struct {
	StoreID, OwnerID, ParentID string
	AuthRevision               int64
	Aliases                    []string
}

func d1LoadBinding(ctx context.Context, p PostgresInbox, storeID string) (d1ReplayBinding, error) {
	var b d1ReplayBinding
	if !b1bValidUUID(storeID) {
		return b, ErrB1BInvalidInput
	}
	var ready bool
	err := p.DB.QueryRow(ctx, `SELECT owner_user_id::text,seller_id,wh_b1b_auth_revision,
		(status='connected' AND marketplaces_status='verified'),
		COALESCE((SELECT array_agg(m.value->>'user_id') FROM jsonb_array_elements(marketplaces) m(value)
			WHERE m.value->>'user_id' IS NOT NULL),'{}')
		FROM app.meli_store_connections WHERE id=$1`, storeID).
		Scan(&b.OwnerID, &b.ParentID, &b.AuthRevision, &ready, &b.Aliases)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrScope
	}
	if err != nil {
		return b, err
	}
	if !ready {
		return b, ErrScopeUnavailable
	}
	b.StoreID = storeID
	b.Aliases = append([]string{b.ParentID}, b.Aliases...)
	return b, nil
}

func d1AddAliasScopePlan(plan *d1LockPlan, aliases []string, storeID string, mode d1LockMode) error {
	for _, alias := range aliases {
		if alias == "" {
			return ErrB1BInvalidInput
		}
		plan.add(b1bRankScope, "alias:"+alias, mode)
	}
	if storeID != "" {
		plan.add(b1bRankScope, "scope:store:"+storeID, mode)
	}
	return nil
}

func d1ValidateEventIdentity(appID, topic string, events []Event, binding d1ReplayBinding) error {
	if !ValidReplayTopic(topic) {
		return ErrB1BInvalidInput
	}
	for _, e := range events {
		if e.ApplicationID != appID || e.Topic != topic || len(e.Key) != 64 ||
			!idPattern.MatchString(e.UserID) || !ValidResourceID(topic, e.ResourceID) || e.ReceivedAt.IsZero() {
			return ErrB1BInvalidInput
		}
		// The page is bound to the credential store snapshot: every routed
		// alias must belong to the bound store's parent/child alias set.
		found := false
		for _, alias := range binding.Aliases {
			if alias == e.UserID {
				found = true
				break
			}
		}
		if !found {
			return ErrScope
		}
	}
	return nil
}

// D1ReplayMissedFeedPage is the isolated replay writer. It binds the credential
// store, authorization generation, app, topic, offset and revision before the
// external fetch, revalidates the full page (including empty and all-duplicate
// pages) under the lock plan, checks pre-page A + raw page length <= 32 under
// the exclusive App32 guard, and commits receipts/jobs/ledger/checkpoint
// atomically. A failed or stale page never advances the cursor.
func (p PostgresInbox) D1ReplayMissedFeedPage(ctx context.Context, appID, topic, credentialStoreID string, fetch MissedFeedFetch) (ReplayProgress, error) {
	var result ReplayProgress
	if !idPattern.MatchString(appID) || !ValidReplayTopic(topic) || fetch == nil || !b1bValidUUID(credentialStoreID) {
		return result, ErrB1BInvalidInput
	}
	binding, err := d1LoadBinding(ctx, p, credentialStoreID)
	if err != nil {
		return result, err
	}
	var revision int64
	err = p.DB.QueryRow(ctx, `SELECT next_offset,revision FROM app.meli_missed_feed_replay
		WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid`, appID, topic, credentialStoreID).
		Scan(&result.Offset, &revision)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return result, err
	}
	raw, err := fetch(ctx, topic, result.Offset)
	if err != nil {
		return result, err
	}
	events, err := decodeMissedFeedPage(raw, appID, topic)
	if err != nil {
		return result, err
	}
	if err := d1ValidateEventIdentity(appID, topic, events, binding); err != nil {
		return result, err
	}
	next := 0
	complete := len(events) < MissedFeedPageSize
	if !complete {
		next = result.Offset + MissedFeedPageSize - 2
		if next > 100000 {
			return result, errors.New("missed feed offset requires operator review")
		}
	}
	pageKey := fmt.Sprintf("%s:%d:%d:%d:%x", topic, result.Offset, revision, binding.AuthRevision, sha256.Sum256(raw))
	intent, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: appID, Owner: "replay",
		Operation: "replay:" + topic + ":" + credentialStoreID, PageKey: pageKey, Window: 2 * time.Second})
	if err != nil {
		return result, err
	}
	aliases := append([]string{}, binding.Aliases...)
	for _, e := range events {
		aliases = append(aliases, e.UserID)
	}
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL synchronous_commit=on`); err != nil {
			return err
		}
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		plan := newD1LockPlan()
		plan.add(b1bRankOperation, "replay:"+appID+":"+topic+":"+credentialStoreID, d1LockExclusive)
		if err := d1AddAliasScopePlan(plan, aliases, binding.StoreID, d1LockShared); err != nil {
			return err
		}
		if ok, err := plan.apply(ctx, tx); err != nil {
			return err
		} else if !ok {
			return ErrScopeUnavailable
		}
		if err := b1bLockStoreShared(ctx, tx, binding.StoreID, binding.OwnerID); err != nil {
			return err
		}
		// Revalidate credential store identity and authorization generation
		// after the shared alias guard, including empty pages.
		var owner, parent string
		var auth int64
		var ready bool
		if err := tx.QueryRow(ctx, `SELECT owner_user_id::text,seller_id,wh_b1b_auth_revision,
			(status='connected' AND marketplaces_status='verified')
			FROM app.meli_store_connections WHERE id=$1 FOR SHARE`, credentialStoreID).
			Scan(&owner, &parent, &auth, &ready); err != nil {
			return err
		}
		if owner != binding.OwnerID || parent != binding.ParentID || !ready {
			return ErrScopeUnavailable
		}
		if auth != binding.AuthRevision {
			return ErrB1BAuthChanged
		}
		var currentAuth int64
		if err := tx.QueryRow(ctx, `SELECT wh_b1b_auth_revision FROM app.meli_store_connections
			WHERE id=$1 FOR SHARE`, credentialStoreID).Scan(&currentAuth); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_missed_feed_replay(application_id,topic,credential_store_id)
			VALUES($1,$2,$3::uuid) ON CONFLICT DO NOTHING`, appID, topic, credentialStoreID); err != nil {
			return err
		}
		var offset int
		var current int64
		if err := tx.QueryRow(ctx, `SELECT next_offset,revision FROM app.meli_missed_feed_replay
			WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid FOR UPDATE`,
			appID, topic, credentialStoreID).Scan(&offset, &current); err != nil {
			return err
		}
		if offset != result.Offset || current != revision {
			return errors.New("missed feed checkpoint changed")
		}
		admissions := make([]B1BAdmission, 0, len(events))
		resourcePlan := newD1LockPlan()
		for _, e := range events {
			scope, err := resolveScope(ctx, tx, e.UserID)
			if err != nil {
				return err
			}
			full := B1BScope{StoreID: scope.storeID, OwnerID: scope.ownerID, ParentID: scope.parentID,
				ChildID: e.UserID, ApplicationID: appID}
			if full.StoreID != binding.StoreID || full.OwnerID != binding.OwnerID || full.ParentID != binding.ParentID {
				return ErrScope
			}
			d1AddResourcePlan(resourcePlan, full, e.Topic, e.ResourceID)
			admissions = append(admissions, B1BAdmission{
				Scope: full, Topic: e.Topic, ResourceID: e.ResourceID,
				EventKey: e.Key, Source: "missed_feed", ReceivedAt: e.ReceivedAt,
				ExpectedAuthRevision: binding.AuthRevision,
			})
		}
		if ok, err := resourcePlan.apply(ctx, tx); err != nil {
			return err
		} else if !ok {
			return ErrD1AppGuardBusy
		}
		prepared, err := d1PrepareBatch(ctx, tx, admissions)
		if err != nil {
			return err
		}
		water, err := b1bAcquireAppExclusive(ctx, tx, appID, intent.Token, intent.Epoch)
		if err != nil {
			return err
		}
		if water.PreActive+len(events) > water.ActiveLimit {
			return ErrD1Water
		}
		if err := d1ChargeBatch(ctx, tx, prepared, b1bAdmitAppMode{Exclusive: true, IntentToken: intent.Token, IntentEpoch: intent.Epoch}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE app.meli_missed_feed_replay SET next_offset=$4,
			revision=revision+1,updated_at=clock_timestamp()
			WHERE application_id=$1 AND topic=$2 AND credential_store_id=$3::uuid AND revision=$5`,
			appID, topic, credentialStoreID, next, revision); err != nil {
			return err
		}
		return b1bFinalizeIntentTx(ctx, tx, appID, intent.Token, intent.Epoch, "DONE")
	})
	if err := d1PageExecutionError(exec, func() error {
		return p.D1IntentAbort(ctx, appID, intent.Token, intent.Epoch)
	}); err != nil {
		return result, err
	}
	result.NextOffset, result.Records, result.CycleComplete = next, len(events), complete
	return result, nil
}

// d1DiscoveryKey is the physical rank-1 key of one discovery checkpoint.
func d1DiscoveryKey(c discoveryCursor) string {
	return "discovery:" + c.StoreID + ":" + c.Site + ":" + c.Logistic + ":" + c.ChildID
}

func d1LockDiscoveryScope(ctx context.Context, tx pgx.Tx, c discoveryCursor, page bool) error {
	plan := newD1LockPlan()
	if page {
		plan.add(b1bRankOperation, d1DiscoveryKey(c), d1LockExclusive)
	}
	if err := d1AddAliasScopePlan(plan, []string{c.ParentID, c.ChildID}, c.StoreID, d1LockShared); err != nil {
		return err
	}
	if ok, err := plan.apply(ctx, tx); err != nil {
		return err
	} else if !ok {
		return ErrScopeUnavailable
	}
	return b1bLockStoreShared(ctx, tx, c.StoreID, c.OwnerID)
}

// d1ReserveDiscovery selects one due checkpoint without holding locks across
// the external search, then reserves it under the writer fence and rank order.
type d1DiscoveryCursor struct {
	discoveryCursor
	authRevision int64
}

// d1CheckDiscoveryAuth binds a fetched or persisted page to its original
// authority, including the empty-page and rewind paths.
func d1CheckDiscoveryAuth(ctx context.Context, tx pgx.Tx, appID string, c d1DiscoveryCursor) error {
	if err := checkDiscoveryMapping(ctx, tx, c.DiscoveryScope); err != nil {
		return err
	}
	scope := B1BScope{StoreID: c.StoreID, OwnerID: c.OwnerID, ParentID: c.ParentID,
		ChildID: c.ChildID, ApplicationID: appID}
	_, _, err := b1bStoreReady(ctx, tx, scope, c.authRevision)
	return err
}

// d1InitializeDiscovery creates missing checkpoints only for verified mappings
// with an active candidate bucket. Take the complete bounded lock plan before writes.
func (p PostgresInbox) d1InitializeDiscovery(ctx context.Context, appID string) error {
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT DISTINCT c.id::text,c.owner_user_id::text,c.seller_id,
			m.value->>'user_id',m.value->>'site_id',m.value->>'logistic_type'
			FROM app.meli_store_connections c
			JOIN app.wh_b1b_bucket b ON b.store_id=c.id AND b.owner_user_id=c.owner_user_id
			 AND b.application_id=$1 AND b.status='active'
			CROSS JOIN LATERAL jsonb_array_elements(c.marketplaces) m(value)
			WHERE c.status='connected' AND c.marketplaces_status='verified'
			  AND c.seller_id ~ '^[1-9][0-9]{0,29}$'
			  AND m.value->>'user_id' ~ '^[1-9][0-9]{0,29}$'
			  AND m.value->>'site_id' ~ '^[A-Z]{3,8}$' AND m.value->>'site_id'<>'CBT'
			  AND m.value->>'logistic_type' ~ '^[a-z_]{1,40}$'
			  AND NOT EXISTS (SELECT 1 FROM app.meli_order_discovery d
			    WHERE d.store_id=c.id AND d.owner_user_id=c.owner_user_id AND d.parent_seller_id=c.seller_id
			      AND d.application_id=$1 AND d.site_id=m.value->>'site_id'
			      AND d.logistic_type=m.value->>'logistic_type' AND d.seller_id=m.value->>'user_id')
			ORDER BY 1,2,3,4,5,6 LIMIT 64`, appID)
		if err != nil {
			return err
		}
		var scopes []discoveryCursor
		plan := newD1LockPlan()
		for rows.Next() {
			var c discoveryCursor
			if err := rows.Scan(&c.StoreID, &c.OwnerID, &c.ParentID, &c.ChildID, &c.Site, &c.Logistic); err != nil {
				rows.Close()
				return err
			}
			scopes = append(scopes, c)
			plan.add(b1bRankOperation, d1DiscoveryKey(c), d1LockExclusive)
			if err := d1AddAliasScopePlan(plan, []string{c.ParentID, c.ChildID}, c.StoreID, d1LockShared); err != nil {
				rows.Close()
				return err
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if ok, err := plan.apply(ctx, tx); err != nil {
			return err
		} else if !ok {
			return ErrScopeUnavailable
		}
		for _, c := range scopes {
			if err := checkDiscoveryMapping(ctx, tx, c.DiscoveryScope); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO app.meli_order_discovery
				(store_id,owner_user_id,parent_seller_id,application_id,site_id,logistic_type,seller_id)
				VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
				c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID); err != nil {
				return err
			}
		}
		return nil
	})
	return d1ExecutionError(exec)
}

func (p PostgresInbox) d1ReserveDiscovery(ctx context.Context, appID string) (d1DiscoveryCursor, error) {
	var c d1DiscoveryCursor
	if err := p.d1InitializeDiscovery(ctx, appID); err != nil {
		return c, err
	}
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT d.store_id::text,d.owner_user_id::text,d.parent_seller_id,d.seller_id,
			d.site_id,d.logistic_type,d.revision
			FROM app.meli_order_discovery d JOIN app.meli_store_connections c ON c.id=d.store_id
			WHERE d.application_id=$1 AND d.next_due_at<=clock_timestamp()
			  AND c.owner_user_id=d.owner_user_id AND c.seller_id=d.parent_seller_id
			  AND c.status='connected' AND c.marketplaces_status='verified'
			  AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m(value)
			    WHERE m.value->>'site_id'=d.site_id AND m.value->>'logistic_type'=d.logistic_type
			      AND m.value->>'user_id'=d.seller_id)
			  AND NOT EXISTS (SELECT 1 FROM app.meli_order_read_coordination
			    WHERE application_id=$1 AND retry_until>clock_timestamp())
			  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_cooldowns x
			    WHERE x.store_id=d.store_id AND x.owner_user_id=d.owner_user_id
			      AND x.parent_seller_id=d.parent_seller_id AND x.application_id=$1
			      AND x.available_at>clock_timestamp())
			  AND (SELECT count(*) FROM app.meli_notification_jobs
			        WHERE application_id=$1 AND dead_at IS NULL)<32
			  AND (d.window_to IS NOT NULL OR d.completed_to<date_trunc('second',clock_timestamp())-interval '2 minutes')
			ORDER BY d.next_due_at,d.store_id,d.site_id,d.logistic_type,d.seller_id LIMIT 1`, appID).
			Scan(&c.StoreID, &c.OwnerID, &c.ParentID, &c.ChildID, &c.Site, &c.Logistic, &c.revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return pgx.ErrNoRows
		}
		if err != nil {
			return err
		}
		if err := d1LockDiscoveryScope(ctx, tx, c.discoveryCursor, true); err != nil {
			return err
		}
		if err := checkDiscoveryMapping(ctx, tx, c.DiscoveryScope); err != nil {
			return err
		}
		scope := B1BScope{StoreID: c.StoreID, OwnerID: c.OwnerID, ParentID: c.ParentID, ChildID: c.ChildID, ApplicationID: appID}
		auth, _, err := b1bStoreReady(ctx, tx, scope, 0)
		if err != nil {
			return err
		}
		c.authRevision = auth
		return tx.QueryRow(ctx, `UPDATE app.meli_order_discovery d SET
			window_from=COALESCE(d.window_from,d.completed_to-interval '30 minutes'),
			window_to=COALESCE(d.window_to,least(d.completed_to+interval '24 hours',
			  date_trunc('second',clock_timestamp())-interval '2 minutes')),
			next_due_at=clock_timestamp()+interval '2 minutes',revision=d.revision+1,
			next_offset=CASE WHEN d.wh_d1_auth_revision IS DISTINCT FROM $9::bigint THEN 0 ELSE d.next_offset END,
			pending_ids=CASE WHEN d.wh_d1_auth_revision IS DISTINCT FROM $9::bigint THEN '{}' ELSE d.pending_ids END,
			pending_count=CASE WHEN d.wh_d1_auth_revision IS DISTINCT FROM $9::bigint THEN 0 ELSE d.pending_count END,
			pending_more=CASE WHEN d.wh_d1_auth_revision IS DISTINCT FROM $9::bigint THEN false ELSE d.pending_more END,
			wh_d1_auth_revision=$9
			WHERE d.store_id=$1 AND d.owner_user_id=$2 AND d.parent_seller_id=$3 AND d.application_id=$4
			  AND d.site_id=$5 AND d.logistic_type=$6 AND d.seller_id=$7 AND d.revision=$8
			RETURNING d.window_from,d.window_to,d.next_offset,d.pending_ids,d.pending_count,
			  d.pending_more,d.revision`,
			c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID, c.revision, auth).
			Scan(&c.from, &c.to, &c.offset, &c.ids, &c.count, &c.more, &c.revision)
	})
	if err := d1ExecutionError(exec); err != nil {
		return d1DiscoveryCursor{}, err
	}
	return c, nil
}

// d1DiscoveryAdvance updates the checkpoint only for an already durable prefix
// under the same rank order; any concurrent revision change fails closed.
func (p PostgresInbox) d1DiscoveryAdvance(ctx context.Context, appID string, c d1DiscoveryCursor, n int, pageOnly bool) error {
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		if err := d1LockDiscoveryScope(ctx, tx, c.discoveryCursor, true); err != nil {
			return err
		}
		if err := d1CheckDiscoveryAuth(ctx, tx, appID, c); err != nil {
			return err
		}
		remaining := c.ids[n:]
		if remaining == nil {
			remaining = []string{}
		}
		pageDone := len(remaining) == 0
		windowDone := pageDone && !c.more
		var tag pgconnTag
		var err error
		if pageOnly {
			tag, err = tx.Exec(ctx, `UPDATE app.meli_order_discovery
				SET pending_ids=$9,pending_count=$10,pending_more=$11
				WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
				  AND site_id=$5 AND logistic_type=$6 AND seller_id=$7 AND revision=$8
				  AND cardinality(pending_ids)=0`,
				c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID, c.revision,
				c.ids, c.count, c.more)
		} else {
			tag, err = tx.Exec(ctx, `UPDATE app.meli_order_discovery SET
				pending_ids=$9,pending_count=CASE WHEN $10 THEN 0 ELSE pending_count END,
				pending_more=CASE WHEN $10 THEN false ELSE pending_more END,
				next_offset=CASE WHEN $11 THEN 0 WHEN $10 THEN next_offset+$12 ELSE next_offset END,
				completed_to=CASE WHEN $11 THEN window_to ELSE completed_to END,
				window_from=CASE WHEN $11 THEN NULL ELSE window_from END,
				window_to=CASE WHEN $11 THEN NULL ELSE window_to END,
				last_completed_at=CASE WHEN $11 THEN clock_timestamp() ELSE last_completed_at END,
				next_due_at=clock_timestamp()+CASE WHEN $11 AND window_to>=clock_timestamp()-interval '32 minutes'
				  THEN interval '30 minutes' ELSE interval '1 minute' END,
				revision=revision+1
				WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
				  AND site_id=$5 AND logistic_type=$6 AND seller_id=$7 AND revision=$8`,
				c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID, c.revision,
				remaining, pageDone, windowDone, c.count)
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrScopeUnavailable
		}
		return nil
	})
	return d1ExecutionError(exec)
}

// D1DiscoverySweep is the isolated discovery writer. Uncovered IDs are admitted
// under the exclusive App32 guard only when pre-page A + candidate count <= 32;
// any failure rolls back the whole batch and leaves the cursor unchanged.
func (p PostgresInbox) D1DiscoverySweep(ctx context.Context, appID string, search DiscoverySearch) error {
	if !idPattern.MatchString(appID) || search == nil {
		return ErrB1BInvalidInput
	}
	c, err := p.d1ReserveDiscovery(ctx, appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(c.ids) == 0 {
		page, err := search(ctx, c.DiscoveryScope, c.from, c.to, c.offset)
		if errors.Is(err, ErrDiscoveryPageChanged) {
			return p.d1DiscoveryRewind(ctx, appID, c)
		}
		if err != nil {
			return err
		}
		if err := validateDiscoveryPage(page, c.offset); err != nil {
			return err
		}
		c.ids, c.count, c.more = page.IDs, page.Count, c.offset+page.Count < page.Total
		if len(c.ids) == 0 {
			return p.d1DiscoveryAdvance(ctx, appID, c, 0, false)
		}
		if err := p.d1DiscoveryAdvance(ctx, appID, c, 0, true); err != nil {
			return err
		}
	}
	batch := c.ids[:min(len(c.ids), 8)]
	key := sha256.Sum256([]byte("discovery:" + c.Site + ":" + c.Logistic + ":" + c.to.UTC().Format(time.RFC3339Nano)))
	eventKey := hex.EncodeToString(key[:])
	intent, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: appID, Owner: "discovery",
		Operation: d1DiscoveryKey(c.discoveryCursor), PageKey: fmt.Sprintf("%s:%d:%d:%d", d1DiscoveryKey(c.discoveryCursor), c.offset, c.revision, c.authRevision), Window: 2 * time.Second})
	if err != nil {
		return err
	}
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		if err := d1LockDiscoveryScope(ctx, tx, c.discoveryCursor, true); err != nil {
			return err
		}
		if err := d1CheckDiscoveryAuth(ctx, tx, appID, c); err != nil {
			return err
		}
		var currentRevision int64
		if err := tx.QueryRow(ctx, `SELECT revision FROM app.meli_order_discovery
			WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
			  AND site_id=$5 AND logistic_type=$6 AND seller_id=$7 FOR UPDATE`,
			c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID).Scan(&currentRevision); err != nil {
			return err
		}
		if currentRevision != c.revision {
			return ErrScopeUnavailable
		}
		scope := B1BScope{StoreID: c.StoreID, OwnerID: c.OwnerID, ParentID: c.ParentID,
			ChildID: c.ChildID, ApplicationID: appID}
		resourcePlan := newD1LockPlan()
		for _, id := range batch {
			d1AddResourcePlan(resourcePlan, scope, "marketplace_orders", id)
		}
		if ok, err := resourcePlan.apply(ctx, tx); err != nil {
			return err
		} else if !ok {
			return ErrD1AppGuardBusy
		}
		var uncovered []string
		for _, id := range batch {
			var covered bool
			if err := tx.QueryRow(ctx, `SELECT
				EXISTS (SELECT 1 FROM app.meli_orders WHERE store_id=$1 AND site_id=$7
				  AND logistic_type=$8 AND seller_id=$9 AND order_id=$6)
				OR EXISTS (SELECT 1 FROM app.meli_notification_jobs
				  WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
				    AND application_id=$4 AND topic=$5 AND resource_id=$6
				    AND notification_user_id IN ($3,$9)
				    AND (dead_at IS NULL OR dead_at>clock_timestamp()-interval '24 hours'))`,
				c.StoreID, c.OwnerID, c.ParentID, appID, "marketplace_orders", id,
				c.Site, c.Logistic, c.ChildID).Scan(&covered); err != nil {
				return err
			}
			if covered {
				continue
			}
			uncovered = append(uncovered, id)
		}
		auth, ready, err := b1bStoreReady(ctx, tx, scope, c.authRevision)
		if err != nil {
			return err
		}
		if !ready {
			return ErrScopeUnavailable
		}
		if len(uncovered) > 0 {
			if err := d1LockReadCoordination(ctx, tx); err != nil {
				return err
			}
			if err := d1LockCooldown(ctx, tx, scope.StoreID, scope.OwnerID, scope.ParentID, appID); err != nil {
				return err
			}
			var blocked bool
			if err := tx.QueryRow(ctx, `SELECT
				EXISTS (SELECT 1 FROM app.meli_order_read_coordination WHERE application_id=$1 AND retry_until>clock_timestamp())
				OR EXISTS (SELECT 1 FROM app.meli_notification_cooldowns WHERE store_id=$2 AND owner_user_id=$3
					AND parent_seller_id=$4 AND application_id=$1 AND available_at>clock_timestamp())`,
				appID, scope.StoreID, scope.OwnerID, scope.ParentID).Scan(&blocked); err != nil {
				return err
			}
			if blocked {
				return ErrCapacity
			}
		}
		admissions := make([]B1BAdmission, 0, len(uncovered))
		now := time.Now().UTC()
		for _, id := range uncovered {
			admissions = append(admissions, B1BAdmission{
				Scope: scope, Topic: "marketplace_orders", ResourceID: id, EventKey: eventKey,
				Source: "compensation", ReceivedAt: now, ExpectedAuthRevision: auth,
			})
		}
		prepared, err := d1PrepareBatch(ctx, tx, admissions)
		if err != nil {
			return err
		}
		water, err := b1bAcquireAppExclusive(ctx, tx, appID, intent.Token, intent.Epoch)
		if err != nil {
			return err
		}
		if water.PreActive+len(uncovered) > water.ActiveLimit {
			return ErrD1Water
		}
		if err := d1ChargeBatch(ctx, tx, prepared, b1bAdmitAppMode{Exclusive: true, IntentToken: intent.Token, IntentEpoch: intent.Epoch}); err != nil {
			return err
		}
		remaining := c.ids[len(batch):]
		if remaining == nil {
			remaining = []string{}
		}
		pageDone := len(remaining) == 0
		windowDone := pageDone && !c.more
		if _, err := tx.Exec(ctx, `UPDATE app.meli_order_discovery SET
			pending_ids=$9,pending_count=CASE WHEN $10 THEN 0 ELSE pending_count END,
			pending_more=CASE WHEN $10 THEN false ELSE pending_more END,
			next_offset=CASE WHEN $11 THEN 0 WHEN $10 THEN next_offset+$12 ELSE next_offset END,
			completed_to=CASE WHEN $11 THEN window_to ELSE completed_to END,
			window_from=CASE WHEN $11 THEN NULL ELSE window_from END,
			window_to=CASE WHEN $11 THEN NULL ELSE window_to END,
			last_completed_at=CASE WHEN $11 THEN clock_timestamp() ELSE last_completed_at END,
			next_due_at=clock_timestamp()+CASE WHEN $11 AND window_to>=clock_timestamp()-interval '32 minutes'
			  THEN interval '30 minutes' ELSE interval '1 minute' END,
			revision=revision+1
			WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
			  AND site_id=$5 AND logistic_type=$6 AND seller_id=$7 AND revision=$8`,
			c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID, c.revision,
			remaining, pageDone, windowDone, c.count); err != nil {
			return err
		}
		return b1bFinalizeIntentTx(ctx, tx, appID, intent.Token, intent.Epoch, "DONE")
	})
	if err := d1PageExecutionError(exec, func() error {
		return p.D1IntentAbort(ctx, appID, intent.Token, intent.Epoch)
	}); err != nil {
		return err
	}
	return nil
}

func (p PostgresInbox) d1DiscoveryRewind(ctx context.Context, appID string, c d1DiscoveryCursor) error {
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		if err := d1LockDiscoveryScope(ctx, tx, c.discoveryCursor, true); err != nil {
			return err
		}
		if err := d1CheckDiscoveryAuth(ctx, tx, appID, c); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE app.meli_order_discovery
			SET next_offset=0,next_due_at=clock_timestamp()+interval '2 minutes',revision=revision+1
			WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4
			  AND site_id=$5 AND logistic_type=$6 AND seller_id=$7 AND revision=$8
			  AND cardinality(pending_ids)=0 AND next_offset>0`,
			c.StoreID, c.OwnerID, c.ParentID, appID, c.Site, c.Logistic, c.ChildID, c.revision)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrScopeUnavailable
		}
		return nil
	})
	return d1ExecutionError(exec)
}

// D1CompensationSweep admits known-resource compensation through the same
// scoped admission and App32 guard. Legitimate suppression returns nil without
// fabricating a receipt; capacity/water conflicts roll the whole item back.
func (p PostgresInbox) D1CompensationSweep(ctx context.Context, appID string) error {
	if !idPattern.MatchString(appID) {
		return ErrB1BInvalidInput
	}
	rows, err := p.DB.Query(ctx, `WITH eligible AS (
		SELECT c.id AS store_id,c.owner_user_id,c.seller_id AS parent_id,
		       o.seller_id AS child_id,o.order_id,o.shipment_id,o.updated_at,o.shipment_snapshot,o.status,o.logistic_type,
		       CASE WHEN sla.shipment_id=o.shipment_id THEN sla.checked_at END AS sla_checked,
		       CASE WHEN sla.shipment_id=o.shipment_id THEN sla.sla_status END AS sla_status
		FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
		LEFT JOIN app.meli_order_dispatch_sla sla ON
		  (sla.store_id,sla.site_id,sla.logistic_type,sla.seller_id,sla.order_id)=
		  (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)
		WHERE c.status='connected' AND c.marketplaces_status='verified' AND o.status IN ('paid','payment_required','payment_in_process','confirmed')
		  AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m(value)
		    WHERE m.value->>'user_id'=o.seller_id AND m.value->>'site_id'=o.site_id
		      AND m.value->>'logistic_type'=o.logistic_type)
	), candidates AS (
		SELECT store_id,owner_user_id,parent_id,child_id,'marketplace_orders' AS topic,
		       order_id AS resource,
		       CASE WHEN status='paid' AND logistic_type='remote'
		         AND shipment_id ~ '^[1-9][0-9]{0,29}$' AND shipment_snapshot->>'shipment_id'=shipment_id
		         AND shipment_snapshot->>'status' IN ('pending','handling','ready_to_ship')
		         AND COALESCE(shipment_snapshot->>'shipped_at','')=''
		         THEN CASE WHEN sla_status='unavailable' AND sla_checked>=clock_timestamp()-interval '24 hours'
		           THEN updated_at ELSE least(updated_at,COALESCE(sla_checked,updated_at)) END
		         ELSE updated_at END AS checked,interval '30 minutes' AS cadence FROM eligible
		UNION ALL
		SELECT store_id,owner_user_id,parent_id,child_id,'marketplace_shipments',shipment_id,
		       CASE WHEN shipment_snapshot->>'shipment_id'=shipment_id
		         THEN (shipment_snapshot->>'checked_at')::timestamptz END,interval '60 minutes'
		FROM eligible WHERE status='paid' AND shipment_id ~ '^[1-9][0-9]{0,29}$'
		  AND (shipment_snapshot->>'shipment_id' IS DISTINCT FROM shipment_id
		    OR COALESCE(shipment_snapshot->>'status','') NOT IN ('delivered','cancelled'))
	), due AS (
		SELECT DISTINCT ON (store_id,owner_user_id,parent_id,topic,resource)
		  store_id,owner_user_id,parent_id,child_id,topic,resource,checked
		FROM candidates x WHERE (checked IS NULL OR checked<clock_timestamp()-cadence)
		  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_inbox i
		    WHERE i.store_id=x.store_id AND i.owner_user_id=x.owner_user_id
		      AND i.parent_seller_id=x.parent_id AND i.application_id=$1 AND i.topic=x.topic
		      AND i.resource_id=x.resource AND i.enqueued_at>clock_timestamp()-x.cadence)
		  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_jobs j
		    WHERE j.store_id=x.store_id AND j.owner_user_id=x.owner_user_id
		      AND j.parent_seller_id=x.parent_id AND j.application_id=$1 AND j.topic=x.topic
		      AND j.resource_id=x.resource AND (j.dead_at IS NULL OR j.dead_at>clock_timestamp()-interval '24 hours'))
		  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_cooldowns c
		    WHERE c.store_id=x.store_id AND c.owner_user_id=x.owner_user_id
		      AND c.parent_seller_id=x.parent_id AND c.application_id=$1 AND c.available_at>clock_timestamp())
		ORDER BY store_id,owner_user_id,parent_id,topic,resource,checked ASC NULLS FIRST,child_id
	)
	SELECT store_id::text,owner_user_id::text,parent_id,child_id,topic,resource FROM due
	WHERE NOT EXISTS (SELECT 1 FROM app.meli_order_read_coordination WHERE application_id=$1 AND retry_until>clock_timestamp())
	  AND (SELECT count(*) FROM app.meli_notification_jobs WHERE application_id=$1 AND dead_at IS NULL)<32
	ORDER BY checked ASC NULLS FIRST,store_id,topic,resource LIMIT 8`, appID)
	if err != nil {
		return err
	}
	var candidates []compensationCandidate
	for rows.Next() {
		var c compensationCandidate
		if err := rows.Scan(&c.scope.storeID, &c.scope.ownerID, &c.scope.parentID,
			&c.user, &c.topic, &c.resource); err != nil {
			rows.Close()
			return err
		}
		candidates = append(candidates, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, c := range candidates {
		if !ValidResourceID(c.topic, c.resource) || !idPattern.MatchString(c.user) {
			continue
		}
		interval := 30 * time.Minute
		if c.topic == "marketplace_shipments" {
			interval = time.Hour
		}
		key := sha256.Sum256([]byte("compensation:" + now.Truncate(interval).Format(time.RFC3339)))
		event := Event{ApplicationID: appID, UserID: c.user, Topic: c.topic, ResourceID: c.resource,
			Key: hex.EncodeToString(key[:]), ReceivedAt: now}
		intent, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: appID, Owner: "compensation",
			Operation: "compensation:" + c.scope.storeID + ":" + c.topic + ":" + c.resource, PageKey: event.Key,
			Window: 2 * time.Second})
		if err != nil {
			if errors.Is(err, ErrD1IntentBusy) || errors.Is(err, ErrD1IntentConflict) {
				return nil
			}
			return err
		}
		exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
			if err := b1bLockWriter(ctx, tx); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
				return err
			}
			scope, auth, err := d1ResolveScopeGuarded(ctx, tx, c.user, appID)
			if err != nil {
				if errors.Is(err, ErrScope) || errors.Is(err, ErrScopeUnavailable) {
					return err
				}
				return err
			}
			if scope.StoreID != c.scope.storeID || scope.OwnerID != c.scope.ownerID || scope.ParentID != c.scope.parentID {
				return ErrScope
			}
			if err := d1LockResource(ctx, tx, scope, c.topic, c.resource); err != nil {
				return err
			}
			if err := d1LockReadCoordination(ctx, tx); err != nil {
				return err
			}
			if err := d1LockCooldown(ctx, tx, scope.StoreID, scope.OwnerID, scope.ParentID, appID); err != nil {
				return err
			}
			var suppress bool
			if err := tx.QueryRow(ctx, `SELECT
				EXISTS (SELECT 1 FROM app.meli_notification_jobs
				  WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
				    AND application_id=$4 AND topic=$5 AND resource_id=$6
				    AND (dead_at IS NULL OR dead_at>clock_timestamp()-interval '24 hours'))
				OR EXISTS (SELECT 1 FROM app.meli_notification_inbox
				  WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
				    AND application_id=$4 AND topic=$5 AND resource_id=$6
				    AND enqueued_at>clock_timestamp()-CASE WHEN $5='marketplace_orders'
				      THEN interval '30 minutes' ELSE interval '60 minutes' END)
				OR EXISTS (SELECT 1 FROM app.meli_order_read_coordination
				  WHERE application_id=$4 AND retry_until>clock_timestamp())
				OR EXISTS (SELECT 1 FROM app.meli_notification_cooldowns
				  WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
				    AND application_id=$4 AND available_at>clock_timestamp())`,
				scope.StoreID, scope.OwnerID, scope.ParentID, appID, c.topic, c.resource).Scan(&suppress); err != nil {
				return err
			}
			var prepared []d1PreparedAdmission
			if !suppress {
				prepared, err = d1PrepareBatch(ctx, tx, []B1BAdmission{{
					Scope: scope, Topic: c.topic, ResourceID: c.resource, EventKey: event.Key,
					Source: "compensation", ReceivedAt: event.ReceivedAt, ExpectedAuthRevision: auth,
				}})
				if err != nil {
					return err
				}
			}
			water, err := b1bAcquireAppExclusive(ctx, tx, appID, intent.Token, intent.Epoch)
			if err != nil {
				return err
			}
			if !suppress {
				if water.PreActive+1 > water.ActiveLimit {
					return ErrD1Water
				}
				if err := d1ChargeBatch(ctx, tx, prepared, b1bAdmitAppMode{Exclusive: true, IntentToken: intent.Token, IntentEpoch: intent.Epoch}); err != nil {
					return err
				}
			}
			return b1bFinalizeIntentTx(ctx, tx, appID, intent.Token, intent.Epoch, "DONE")
		})
		if err := d1PageExecutionError(exec, func() error {
			return p.D1IntentAbort(ctx, appID, intent.Token, intent.Epoch)
		}); err != nil {
			if errors.Is(err, ErrScope) || errors.Is(err, ErrScopeUnavailable) {
				continue
			}
			if errors.Is(err, ErrCapacity) || errors.Is(err, ErrD1Water) {
				return nil
			}
			return err
		}
	}
	return nil
}

// pgconnTag is a tiny alias so the file keeps its imports stable.
type pgconnTag = interface{ RowsAffected() int64 }
