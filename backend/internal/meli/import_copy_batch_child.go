package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
)

type copyBatchChild struct {
	copyTask
	Batch, Group, Digest, Recovery, Settlement string
	Reserved, EvidenceBytes, PlanRevision      int
	Created, Started                           time.Time
	Rep                                        copyBatchAnchor
	Proof                                      *copyBatchFamilyProofV1
	Check                                      importSelectedCheckpoint
	FinalDigest, CandidateDigest               string
	Candidate                                  importProductCandidate
}

// Expiry after a reservation means a process may have seen identity drift
// without classifying it. Such claims perform local settlement only.
func (s *Service) claimCopyBatchChild(ctx context.Context) (copyBatchChild, error) {
	var c copyBatchChild
	c.Started = time.Now()
	err := s.copyWorkerMutationRow(ctx, func(q copyTaskReader) error {
		candidate, err := lockCopyWorkerClaimCandidate(ctx, q, "batch_group_copy")
		if err != nil {
			return err
		}
		return q.QueryRow(ctx, `WITH batch AS MATERIALIZED (
 SELECT b.id,b.owner_user_id,t.id AS task,t.batch_group_id AS gid,b.plan_revision
 FROM app.meli_copy_batches b JOIN app.meli_copy_tasks t ON t.batch_id=b.id AND t.owner_user_id=b.owner_user_id
 WHERE b.state IN ('resolving','copying') AND b.cancelled_at IS NULL AND b.paused_at IS NULL AND t.task_kind='batch_group_copy'
 AND ($2::uuid IS NULL OR t.id=$2::uuid) AND `+copyBatchStoresEnabledSQL+`
 AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp()) OR
      (t.state='running' AND t.lease_until<=clock_timestamp()))
 ORDER BY CASE WHEN t.state='running' THEN t.lease_until ELSE t.next_due_at END,t.id LIMIT 1 FOR UPDATE OF b SKIP LOCKED
), grp AS MATERIALIZED (
 SELECT g.*,b.task,b.plan_revision AS batch_plan_revision FROM batch b JOIN app.meli_copy_batch_groups g ON g.batch_id=b.id AND g.owner_user_id=b.owner_user_id AND g.id=b.gid
 WHERE g.state='released' AND app.meli_copy_batch_partition_is_active(g.owner_user_id,g.batch_id,g.merchant_id)
 FOR UPDATE OF g SKIP LOCKED
), picked AS MATERIALIZED (
 SELECT t.id,g.evidence_digest,g.batch_plan_revision AS plan_revision,
 t.state='running' AND t.settlement_reason IS NULL AND t.identity_recovery_state IS DISTINCT FROM 'block_required' AS expired,
 COALESCE(t.settlement_reason, CASE
 WHEN t.error_code='uptin_migrating' AND t.created_at+interval '24 hours'<=clock_timestamp() THEN 'uptin_migration_deadline'
 WHEN t.failures+CASE WHEN t.state='running' THEN 1 ELSE 0 END >= $1 THEN 'retry_exhausted' END) AS reason
 FROM grp g JOIN app.meli_copy_tasks t ON t.id=g.task AND t.batch_group_id=g.id AND t.owner_user_id=g.owner_user_id
 WHERE t.task_kind='batch_group_copy' AND ((t.state IN ('queued','retry_wait') AND t.next_due_at<=clock_timestamp())
 OR (t.state='running' AND t.lease_until<=clock_timestamp())) FOR UPDATE OF t SKIP LOCKED
)
UPDATE app.meli_copy_tasks t SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '120 seconds',
 attempts=attempts+CASE WHEN p.reason IS NOT NULL OR identity_recovery_state='block_required' OR
 (p.expired AND identity_recovery_state='pending') THEN 0 ELSE 1 END,
 failures=failures+CASE WHEN p.expired THEN 1 ELSE 0 END, settlement_reason=p.reason,
 identity_recovery_state=CASE WHEN identity_recovery_state='pending' AND (p.expired OR p.reason IS NOT NULL
 OR provider_get_attempts_reserved>=4096) THEN 'block_required' ELSE identity_recovery_state END, updated_at=clock_timestamp()
 FROM picked p WHERE t.id=p.id RETURNING t.id::text,t.owner_user_id::text,t.batch_id::text,t.batch_group_id::text,
 t.store_id::text,t.merchant_id,t.child_seller_id,t.item_id,t.site_id,t.logistic_type,t.lease_token::text,
 t.failures,t.attempts,t.created_at,t.checkpoint,t.error_code,t.provider_get_attempts_reserved,
 COALESCE(t.identity_recovery_state,''),COALESCE(t.settlement_reason,''),p.evidence_digest,p.plan_revision`, maxCopyFailures, candidate).Scan(
			&c.ID, &c.Owner, &c.Batch, &c.Group, &c.Store, &c.Merchant, &c.Child, &c.Item, &c.Scope.Site, &c.Scope.Logistic, &c.Lease,
			&c.Failures, &c.Attempts, &c.Created, &c.Checkpoint, &c.ErrorCode, &c.Reserved, &c.Recovery, &c.Settlement, &c.Digest, &c.PlanRevision)
	})
	return c, err
}

// A single autocommit statement takes compatible parent guards, then
// increments exactly once on this lease. An uncertain result never sends HTTP.
const copyBatchChildGETReservationSQL = `WITH b AS MATERIALIZED (
 SELECT id,owner_user_id,sealed_merchant_partitions FROM app.meli_copy_batches WHERE owner_user_id=$1 AND id=$2
 AND state IN ('resolving','copying') AND cancelled_at IS NULL FOR SHARE
 ), g AS MATERIALIZED (
 SELECT g.id FROM b JOIN app.meli_copy_batch_groups g ON g.batch_id=b.id AND g.owner_user_id=b.owner_user_id
 WHERE g.id=$3 AND g.state='released' AND g.evidence_digest=$7 AND EXISTS
 (SELECT FROM jsonb_array_elements(b.sealed_merchant_partitions->'partitions') p
 WHERE p->>'merchant_id'=g.merchant_id AND p->>'authorization_state'='active') FOR SHARE OF g
 )
 UPDATE app.meli_copy_tasks t SET identity_recovery_state='pending',provider_get_attempts_reserved=provider_get_attempts_reserved+1
 FROM g WHERE t.owner_user_id=$1 AND t.batch_id=$2 AND t.batch_group_id=g.id AND t.id=$4 AND t.lease_token=$5
 AND t.state='running' AND t.lease_until>clock_timestamp() AND t.task_kind='batch_group_copy' AND t.settlement_reason IS NULL
 AND t.identity_recovery_state IS DISTINCT FROM 'block_required' AND t.provider_get_attempts_reserved=$6`

// Legacy reservation remains separate; the isolated controlled primitive
// reuses this statement within its exclusive slot transaction.
func (s *Service) reserveCopyBatchChildGET(ctx context.Context, c *copyBatchChild) error {
	if c.Reserved >= copyBatchCoordinatorMaxGET {
		return errCopyBatchGETCapacity
	}
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := s.lockCopyBatchOperationStores(ctx, tx, c.Owner, c.Batch); err != nil {
		return err
	}
	if err := requireLockedCopyBatchOperations(ctx, tx, c.Owner, c.Batch); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, copyBatchChildGETReservationSQL, c.Owner, c.Batch, c.Group, c.ID, c.Lease, c.Reserved, c.Digest)
	if err != nil {
		return errors.Join(errCopyBatchGETReservationUnknown, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.Join(errCopyBatchGETReservationUnknown, err)
	}
	if tag.RowsAffected() != 1 {
		return ErrCopyBatchCoordinatorStepYield
	}
	c.Reserved++
	c.Recovery = "pending"
	return nil
}

func copyBatchProofMappings(proof copyBatchFamilyProofV1) map[string][]importUPMapping {
	mappings := make(map[string][]importUPMapping, len(proof.Mappings))
	value := copyBatchProofOptionalValue
	for _, m := range proof.Mappings {
		indexes := map[string]int{}
		rows := make([]importUPMapping, len(m.Roots))
		for i, root := range m.Roots {
			indexes[root] = i
			rows[i] = importUPMapping{Item: root, Site: "CBT", Owner: json.Number(proof.MerchantID), Siteless: m.UPID, UP: expectedCBTParentUPID(m.UPID)}
		}
		for _, a := range m.Aliases {
			row := &rows[indexes[a.Root]]
			row.Links = append(row.Links, importLink{Item: a.ItemID, Site: a.SiteID, Logistic: a.LogisticType,
				Seller: json.Number(value(a.UserID)), SellerID: json.Number(value(a.SellerID)), UP: value(a.UserProductID),
				Parent: value(a.ParentID), ParentSeller: json.Number(value(a.ParentUserID)), ParentUP: value(a.ParentUserProductID),
				Siteless: value(a.SitelessUserProductID)})
		}
		mappings[m.UPID] = rows
	}
	return mappings
}

var errCopyBatchChildLocalRead = errors.New("copy batch child local read unavailable")

func copyBatchChildLocalReadError(ctx context.Context, cause error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("%w: %w", errCopyBatchChildLocalRead, cause)
}

func (s *Service) readCopyBatchChild(ctx context.Context, c *copyBatchChild) error {
	var raw, anchor []byte
	var digest string
	if err := s.db.QueryRow(ctx, `SELECT g.planning_identity_evidence,r.identity_evidence,r.evidence_digest
 FROM app.meli_copy_batch_groups g JOIN app.meli_copy_batch_selections r ON r.owner_user_id=g.owner_user_id
 AND r.group_id=g.id AND r.batch_id=g.batch_id AND r.ordinal=g.representative_ordinal
 WHERE g.owner_user_id=$1 AND g.batch_id=$2 AND g.id=$3 AND g.evidence_digest=$4 AND g.state='released'
 AND g.planning_evidence_version=1 AND r.evidence_version=1 AND r.state='grouped'`, c.Owner, c.Batch, c.Group, c.Digest).Scan(&raw, &anchor, &digest); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrListingIdentity
		}
		return copyBatchChildLocalReadError(ctx, err)
	}
	var plan copyBatchGroupEvidence
	hash, n, err := copyBatchEvidenceDigest(raw)
	ah, _, ae := copyBatchEvidenceDigest(anchor)
	if err != nil || ae != nil || hash != c.Digest || ah != digest || json.Unmarshal(raw, &plan) != nil || json.Unmarshal(anchor, &c.Rep) != nil ||
		c.Rep.Selection != (copyBatchSelection{c.Store, c.Scope.Site, c.Scope.Logistic, c.Item}) || c.Rep.Child != c.Child ||
		len(plan.Digests) == 0 || plan.Digests[0] != digest {
		return ErrListingIdentity
	}
	c.Proof = plan.FamilyProof
	c.EvidenceBytes = n
	if (c.Rep.Identity.Key.Model == "up") != (c.Proof != nil) || c.Proof != nil && validateCopyBatchFamilyProof(*c.Proof) != nil {
		return ErrListingIdentity
	}
	if n+len(c.Checkpoint) > copyBatchMaxEvidenceBytes {
		return errCopyBatchCheckpointCapacity
	}
	row, child, err := s.listingScope(ctx, c.Owner, c.Store, c.Scope)
	if err != nil {
		if copyBatchScopeAuthorizationError(err) {
			return err
		}
		return copyBatchChildLocalReadError(ctx, err)
	}
	if row.operationsPaused {
		return ErrStoreOperationsPaused
	}
	if child != c.Child || row.sellerID != c.Merchant || row.marketsStatus != "verified" {
		return ErrListingAuthorizationChanged
	}
	now := time.Now()
	if row.expires == nil || !row.expires.After(now.Add(importSegmentMinTokenLifetime)) {
		return ErrListingTokenExpired
	}
	if len(c.Checkpoint) > 0 {
		if json.Unmarshal(c.Checkpoint, &c.Check) != nil || len(c.Check.Reads) > importSegmentReads ||
			!c.Check.matches(c.Owner, c.Store, c.Item, c.Child, c.Scope, row, now) {
			return ErrImportCheckpointExpired
		}
		if c.Check.RetryUntil.After(now) {
			return ListingPlatformError(http.StatusTooManyRequests)
		}
	} else {
		c.Check = importSelectedCheckpoint{Version: importSegmentVersion, Owner: c.Owner, Store: c.Store, Merchant: c.Merchant, Child: c.Child,
			Item: c.Item, Scope: c.Scope, Started: now, Expires: *row.expires, AccessHash: sha256.Sum256(row.accessCipher), MarketsHash: sha256.Sum256(row.marketsJSON)}
	}
	auth, err := s.accessFromSnapshot(c.Owner, row)
	if err != nil {
		if errors.Is(err, ErrRefreshUnknown) {
			return copyBatchChildLocalReadError(ctx, err)
		}
		return err
	}
	budget := copyBatchCoordinatorGETBudget{started: c.Started, reserve: func(ctx context.Context, _ copyBatchCoordinatorTask) error { return s.reserveCopyBatchChildGET(ctx, c) }}
	if copyWorkerEpochFromContext(ctx) != nil {
		ctx = withCopyWorkerSendBinding(ctx, &copyWorkerSendBinding{
			reserve: func(sendCtx context.Context) (copycontrol.SendAttempt, error) {
				return s.reserveCopyWorkerChildSend(sendCtx, c, row)
			},
			budget: &budget,
			lease:  c.Lease,
		})
	}
	fresh := retryIncompleteImportItem(budget.wrap(ctx, s.importSourceGetterWithRetry(ctx, auth.AccessToken, &c.Check.RetryUntil)))
	return c.readAndProve(auth.Markets, fresh, &budget)
}

// Feed only the frozen mapping and historical migration to the complete
// product reader. All details still go through its ordinary validation.
func (c *copyBatchChild) readAndProve(markets []Marketplace, fresh importGetter, budget *copyBatchCoordinatorGETBudget) error {
	p := &c.Check
	cursor := 0
	get := p.getterWithLimit(fresh, &cursor, copyBatchCoordinatorMaxStepGET)
	reserve := importSegmentReserve
	var mappings map[string][]importUPMapping
	if c.Proof != nil {
		mappings = copyBatchProofMappings(*c.Proof)
		reserve += 100
	}
	source, err := readBatchImportSource(c.Owner, c.Merchant, markets, c.Scope, c.Child, c.Item, func(path string, target any) error {
		switch dst := target.(type) {
		case *ImportSourceDescription:
			err := get(path, dst)
			if err == nil && (dst.Plain != nil || dst.Translated != nil || dst.Text != nil) {
				return nil
			}
			if err != nil && (errors.Is(err, ErrStoreOperationsPaused) || importSegmentRetryable(err) || errors.Is(err, ErrCopyBatchCoordinatorStepYield) || errors.Is(err, errCopyBatchGETReservationUnknown) || errors.Is(err, ErrCopyBatchCapacityExceeded) || errors.Is(err, ErrImportCheckpointLimit)) {
				return err
			}
			// A broken description changes no identity links.
			return ErrImportConversionReview
		case *[]importUPMapping:
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/marketplace/user-products/"), "/mapping")
			if len(mappings[id]) == 0 {
				return ErrListingIdentity
			}
			*dst = mappings[id]
			return nil
		case *ImportSourceMigration:
			if m := c.Rep.Migration; m != nil {
				if path != "/marketplace/items/"+m.LegacyParent+"/migration_live_listing" {
					return ErrListingIdentity
				}
				*dst = *m
				dst.Variants = slices.Clone(m.Variants)
				return nil
			}
		}
		return get(path, target)
	})
	if err != nil {
		return err
	}
	if cursor != len(p.Reads) || source.Key != c.Rep.Identity.Key {
		return ErrListingIdentity
	}
	var projected copyBatchFamilyProofV1
	if c.Proof != nil {
		projected, err = copyBatchFamilyProofFromImportSource(c.Owner, c.Merchant, source, time.Now())
		if err != nil {
			return err
		}
		if !copyBatchFamilyProofSemanticEqual(projected, *c.Proof) || !reflect.DeepEqual(source.Migration, c.Rep.Migration) {
			return ErrListingIdentity
		}
	} else {
		links := make([]importLink, len(source.Aliases))
		for i, a := range source.Aliases {
			links[i] = a.identityLink
		}
		if !sameCopyBatchLinks(c.Rep.LegacyLinks, links) {
			return ErrListingIdentity
		}
		var ids []struct {
			ID json.Number `json:"id"`
		}
		if json.Unmarshal(source.Legacy.Variations, &ids) != nil || ids == nil || len(ids) != len(c.Rep.Identity.Variations) {
			return ErrListingIdentity
		}
		variations := make([]string, len(ids))
		for i, v := range ids {
			variations[i] = v.ID.String()
		}
		slices.Sort(variations)
		if !slices.Equal(variations, c.Rep.Identity.Variations) {
			return ErrListingIdentity
		}
	}
	if budget.attempts+reserve > copyBatchCoordinatorMaxStepGET {
		return ErrCopyBatchCoordinatorStepYield
	}
	if err := p.verifyAnchors(fresh); err != nil {
		return err
	}
	if c.Rep.Migration != nil {
		migration := c.Rep.Migration
		var oldParent ImportSourceItem
		if json.Unmarshal(p.body("/marketplace/items/"+migration.LegacyParent+"?include_attributes=all"), &oldParent) != nil {
			return ErrListingIdentity
		}
		current, err := readImportMigration(oldParent, fresh)
		if err != nil {
			return err
		}
		if len(migration.Variants) == 0 || !reflect.DeepEqual(current, migration) {
			return ErrListingIdentity
		}
		// The historical selected ID may be closed. The first migrated root
		// supplies the current alias, independently of the old listing ID.
		first := migration.Variants[0]
		var target ImportSourceItem
		for _, variant := range source.Variants {
			if variant.UP.ID != first.UP {
				continue
			}
			for _, alias := range variant.Aliases {
				item := alias.Item
				if root, _ := importParent(item); root != first.Parent {
					continue
				}
				if target.ID == "" || item.Site == c.Scope.Site && item.Logistic == c.Scope.Logistic {
					target = item
				}
				if item.Site == c.Scope.Site && item.Logistic == c.Scope.Logistic {
					break
				}
			}
		}
		if target.ID == "" {
			return ErrListingIdentity
		}
		currentCheck := *p
		currentCheck.Item, currentCheck.Child, currentCheck.Scope = target.ID, target.Seller.String(), ListingScope{target.Site, target.Logistic}
		// The Family membership was just checked using the historical selection.
		currentCheck.Reads = nil
		for _, r := range p.Reads {
			if !strings.HasPrefix(r.Path, "/sites/CBT/user-products-families/") {
				currentCheck.Reads = append(currentCheck.Reads, r)
			}
		}
		if err := currentCheck.verifyAnchors(fresh); err != nil {
			return err
		}
	}
	if c.Proof != nil {
		// Compare each response before the next GET. A later deadline must
		// never disguise an already observed mapping change as a clean yield.
		observed := time.Now().UTC()
		proof := *c.Proof
		proof.ObservedAt = observed
		proof.Mappings = make([]copyBatchFamilyMappingV1, len(c.Proof.MemberIDs))
		for i, member := range proof.MemberIDs {
			var rows []importUPMapping
			if err := fresh("/marketplace/user-products/"+member+"/mapping", &rows); err != nil {
				return err
			}
			one, err := copyBatchFamilyProofFromMappings(c.Owner, c.Merchant, proof.FamilyID, []string{member}, map[string][]importUPMapping{member: rows}, observed)
			if err != nil {
				return err
			}
			proof.Mappings[i] = one.Mappings[0]
			if !reflect.DeepEqual(proof.Mappings[i], projected.Mappings[i]) {
				return ErrListingIdentity
			}
		}
		if err := sealCopyBatchFamilyProof(&proof); err != nil {
			return err
		}
		if !copyBatchFamilyProofSemanticEqual(proof, *c.Proof) || !copyBatchFamilyProofSemanticEqual(proof, projected) {
			return ErrListingIdentity
		}
		c.FinalDigest = proof.Digest
	} else {
		var mapping struct {
			Item  string       `json:"item_id"`
			Links []importLink `json:"marketplace_items"`
		}
		if err := fresh("/items/"+source.Key.ID+"/marketplace_items", &mapping); err != nil {
			return err
		}
		if mapping.Item != source.Key.ID || !sameCopyBatchLinks(c.Rep.LegacyLinks, mapping.Links) {
			return ErrListingIdentity
		}
		raw, err := json.Marshal(mapping)
		if err != nil {
			return err
		}
		c.FinalDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	c.Candidate, err = projectImportProduct(source)
	if err != nil {
		return err
	}
	key, err := copyBatchVerifiedKey(c.Candidate, c.Owner, c.Merchant)
	if err != nil || key != source.Key {
		return ErrListingIdentity
	}
	raw, err := json.Marshal(c.Candidate)
	if err != nil {
		return err
	}
	c.CandidateDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
	return nil
}

func sameCopyBatchLinks(a, b []importLink) bool {
	byID := func(x, y importLink) int { return strings.Compare(x.Item, y.Item) }
	a = slices.Clone(a)
	slices.SortFunc(a, byID)
	slices.SortFunc(b, byID)
	return len(a) > 0 && slices.Equal(a, b)
}

// Bind every frozen selection to the verified proof, including historical
// migration targets that have no current listing with the old item ID.
func validChildAnchor(a copyBatchAnchor, proof *copyBatchFamilyProofV1) bool {
	id := a.Identity
	if proof != nil {
		id.FamilyProof = proof
		id.Mappings = copyBatchFamilyProofIdentityMappings(*proof)
	}
	if !validCopyBatchIdentity(id.Key.Owner, id.Key.Merchant, id) {
		return false
	}
	sel := a.Selection
	if id.MigratedFrom != "" {
		m := a.Migration
		if m == nil || m.LegacyParent != id.Parent || m.Site != "CBT" || len(m.Variants) != len(id.Migration) {
			return false
		}
		for i, v := range m.Variants {
			if v.Status != "completed" || v.Completed == nil || v.Completed.IsZero() || id.Migration[i] != (importMigrationAnchor{v.Variation.String(), v.Parent, v.UP}) {
				return false
			}
		}
		for _, stamp := range []json.RawMessage{m.Completed, m.Activated} {
			var at time.Time
			if json.Unmarshal(stamp, &at) != nil || at.IsZero() {
				return false
			}
		}
		return len(a.LegacyLinks) == 0 || slices.ContainsFunc(a.LegacyLinks, func(l importLink) bool {
			return l.Item == sel.ItemID && l.Site == sel.Site && (l.Logistic == "" || l.Logistic == sel.Logistic)
		})
	}
	if a.Migration != nil {
		return false
	}
	for _, m := range id.Mappings {
		if m.UP != id.Siteless {
			continue
		}
		for _, alias := range m.Aliases {
			if alias.Item == sel.ItemID && alias.Root == id.Parent && alias.Site == sel.Site && (alias.Logistic == sel.Logistic || proof == nil && alias.Logistic == "") {
				return true
			}
		}
	}
	return false
}

type childGroupPlan struct {
	key       ImportSourceKey
	plan      copyBatchGroupEvidence
	rep, seen int
}

// Store locks precede Batch, Group, Task and Selection locks even during
// crash recovery. No remote operation is permitted within this transaction.
func (c *copyBatchChild) lockPartition(ctx context.Context, tx pgx.Tx) (string, int, int, error) {
	var stores []string
	if err := tx.QueryRow(ctx, `SELECT array_agg(DISTINCT store_id::text ORDER BY store_id::text)
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1 AND batch_id=$2 AND merchant_id=$3 AND state<>'rejected'`,
		c.Owner, c.Batch, c.Merchant).Scan(&stores); err != nil {
		return "", 0, 0, err
	}
	locked, err := lockCopyBatchPartitionStores(ctx, tx, c.Owner, stores)
	if err != nil {
		return "", 0, 0, err
	}
	var parts copyBatchPartitions
	var total int
	if c.PlanRevision <= 0 {
		return "", 0, 0, errCopyLeaseLost
	}
	if err = tx.QueryRow(ctx, `SELECT sealed_merchant_partitions,identity_evidence_bytes FROM app.meli_copy_batches
 WHERE owner_user_id=$1 AND id=$2 AND state IN ('resolving','copying') AND cancelled_at IS NULL AND plan_revision=$3 FOR UPDATE`, c.Owner, c.Batch, c.PlanRevision).Scan(&parts, &total); err != nil {
		return "", 0, 0, err
	}
	index := slices.IndexFunc(parts.Partitions, func(p copyBatchPartition) bool { return p.Merchant == c.Merchant && p.AuthorizationState == "active" })
	if index < 0 {
		return "", 0, 0, errCopyLeaseLost
	}
	partition := parts.Partitions[index]
	rows, err := tx.Query(ctx, `SELECT g.id::text,g.state,g.identity_model,g.identity_key,g.representative_ordinal,
 COALESCE(g.planning_identity_evidence,e.identity_evidence),COALESCE(g.evidence_digest,''),COALESCE(g.planning_evidence_version,e.evidence_version,0)
 FROM app.meli_copy_batch_groups g LEFT JOIN app.meli_copy_batch_group_evidence e ON e.owner_user_id=g.owner_user_id AND e.batch_id=g.batch_id AND e.group_id=g.id
 WHERE g.owner_user_id=$1 AND g.batch_id=$2 AND g.merchant_id=$3 AND g.plan_revision=$4
 ORDER BY g.id FOR UPDATE OF g`, c.Owner, c.Batch, c.Merchant, c.PlanRevision)
	if err != nil {
		return "", 0, 0, err
	}
	defer rows.Close()
	groups := map[string]*childGroupPlan{}
	conflict := false
	for rows.Next() {
		var id, state, digest string
		var raw []byte
		var version int
		g := &childGroupPlan{key: ImportSourceKey{Owner: c.Owner, Merchant: c.Merchant}}
		if err = rows.Scan(&id, &state, &g.key.Model, &g.key.ID, &g.rep, &raw, &digest, &version); err != nil {
			return "", 0, 0, err
		}
		if id == c.Group && (state != "released" || digest != c.Digest) {
			return "", 0, 0, errCopyLeaseLost
		}
		hash, _, e := copyBatchEvidenceDigest(raw)
		if version != 1 || e != nil || hash != digest || json.Unmarshal(raw, &g.plan) != nil || len(g.plan.Ordinals) == 0 ||
			len(g.plan.Digests) != len(g.plan.Ordinals) || g.plan.Ordinals[0] != g.rep || (g.plan.FamilyProof != nil) != (g.key.Model == "up") {
			conflict = true
		}
		groups[id] = g
	}
	if rows.Err() != nil {
		return "", 0, 0, rows.Err()
	}
	if groups[c.Group] == nil {
		return "", 0, 0, errCopyLeaseLost
	}
	if _, err = tx.Exec(ctx, `SELECT id FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND batch_id=$2
 AND merchant_id=$3 AND task_kind='batch_group_copy' ORDER BY id FOR UPDATE`, c.Owner, c.Batch, c.Merchant); err != nil {
		return "", 0, 0, err
	}
	var ok bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND batch_id=$2 AND id=$3
 AND batch_group_id=$4 AND task_kind='batch_group_copy' AND state='running' AND lease_token=$5 AND lease_until>clock_timestamp()
 AND COALESCE(identity_recovery_state,'')=$6 AND COALESCE(settlement_reason,'')=$7 AND merchant_id=$8
 AND store_id=$9 AND child_seller_id=$10 AND item_id=$11 AND site_id=$12 AND logistic_type=$13)`,
		c.Owner, c.Batch, c.ID, c.Group, c.Lease, c.Recovery, c.Settlement, c.Merchant, c.Store, c.Child, c.Item, c.Scope.Site, c.Scope.Logistic).Scan(&ok); err != nil {
		return "", 0, 0, err
	}
	if !ok {
		return "", 0, 0, errCopyLeaseLost
	}
	rows, err = tx.Query(ctx, `SELECT ordinal,store_id::text,site_id,logistic_type,item_id,state,COALESCE(group_id::text,''),
 identity_evidence,COALESCE(evidence_digest,''),COALESCE(markets_hash,''),COALESCE(identity_model,''),COALESCE(identity_key,''),
 COALESCE(family_proof_digest,''),COALESCE(observed_at>clock_timestamp()-interval '24 hours',false)
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1 AND batch_id=$2
 AND (merchant_id=$3 OR ordinal=ANY($4::int[])) ORDER BY ordinal FOR UPDATE`, c.Owner, c.Batch, c.Merchant, partition.Ordinals)
	if err != nil {
		return "", 0, 0, err
	}
	defer rows.Close()
	var ordinals []int
	var digests []string
	var others []importIdentityCandidate
	var current importIdentityCandidate
	unauthorized := len(stores) != len(locked)
	for rows.Next() {
		var n int
		var sel copyBatchSelection
		var state, id, digest, markets, model, key, family string
		var raw []byte
		var fresh bool
		if err = rows.Scan(&n, &sel.StoreID, &sel.Site, &sel.Logistic, &sel.ItemID, &state, &id, &raw, &digest, &markets, &model, &key, &family, &fresh); err != nil {
			return "", 0, 0, err
		}
		ordinals = append(ordinals, n)
		digests = append(digests, digest)
		if state == "rejected" {
			continue
		}
		g := groups[id]
		var a copyBatchAnchor
		h, _, e := copyBatchEvidenceDigest(raw)
		if e != nil || h != digest || json.Unmarshal(raw, &a) != nil || a.Selection != sel || a.Identity.Key.Merchant != c.Merchant || g == nil {
			conflict = true
			continue
		}
		row := locked[sel.StoreID]
		child, reason := copyBatchSelectionChild(row.marketsJSON, sel)
		if row.status != "connected" || row.sellerID != c.Merchant || row.marketsStatus != "verified" || row.expires == nil ||
			!row.expires.After(time.Now()) || len(row.accessCipher) == 0 || a.MarketsHash != sha256.Sum256(row.marketsJSON) || fmt.Sprintf("%x", a.MarketsHash) != markets || reason != "" || child != a.Child {
			unauthorized = true
		}
		if g.seen >= len(g.plan.Ordinals) || g.seen >= len(g.plan.Digests) || g.plan.Ordinals[g.seen] != n || g.plan.Digests[g.seen] != digest ||
			a.Identity.Key != g.key || model != g.key.Model || key != g.key.ID || !validChildAnchor(a, g.plan.FamilyProof) {
			conflict = true
			continue
		}
		g.seen++
		if proof := g.plan.FamilyProof; proof != nil {
			if family != proof.Digest {
				conflict = true
			}
			a.Identity.Mappings = copyBatchFamilyProofIdentityMappings(*proof)
		}
		if id == c.Group {
			if !fresh || state != "grouped" {
				conflict = true
			}
			if n == g.rep {
				current = a.Identity
			} else if copyBatchIdentityConflict(current, a.Identity) || !sameLegacyGroupLinks(c.Rep, a) {
				conflict = true
			}
		} else {
			others = append(others, a.Identity)
		}
	}
	if rows.Err() != nil {
		return "", 0, 0, rows.Err()
	}
	if unauthorized || !slices.Equal(partition.Ordinals, ordinals) || partition.Digest != copyBatchPartitionDigest(ordinals, digests) {
		return "authorization_changed", index, total, nil
	}
	for _, g := range groups {
		if g.seen != len(g.plan.Ordinals) {
			conflict = true
		}
	}
	for _, other := range others {
		if copyBatchIdentityConflict(current, other) {
			conflict = true
		}
	}
	if conflict || c.Recovery == "block_required" {
		return "identity_conflict", index, total, nil
	}
	if c.CandidateDigest != "" && !c.Check.matches(c.Owner, c.Store, c.Item, c.Child, c.Scope, locked[c.Store], time.Now()) {
		return "", 0, 0, ErrImportCheckpointExpired
	}
	return "", index, total, nil
}

func sameLegacyGroupLinks(a, b copyBatchAnchor) bool {
	return b.Identity.Key.Model != "legacy" || sameCopyBatchLinks(a.LegacyLinks, b.LegacyLinks)
}

func (s *Service) finishCopyBatchChild(ctx context.Context, c *copyBatchChild, code string, block bool) error {
	ctx, cancel := copyWorkerLocalCleanupContext(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if copyWorkerEpochFromContext(ctx) != nil {
		if _, err := lockCopyWorkerBatchStores(ctx, tx, c.Owner, c.Batch); err != nil {
			return err
		}
	}
	reason, index, total, err := c.lockPartition(ctx, tx)
	if err != nil {
		return err
	}
	if reason != "" {
		code, block = reason, true
	}
	if block {
		if reason == "" {
			reason = "identity_conflict"
		}
		if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=jsonb_set(
 sealed_merchant_partitions,ARRAY['partitions',$3::text],(sealed_merchant_partitions->'partitions'->($3::text)::int)
 || jsonb_build_object('authorization_state','blocked','blocked_reason',$4::text,'blocked_at',clock_timestamp()))
 WHERE owner_user_id=$1 AND id=$2`, c.Owner, c.Batch, fmt.Sprint(index), reason); err != nil {
			return err
		}
	}
	if code == "" {
		if err := checkCopyBatchContinuation(ctx, tx, c.Owner, c.Batch, c.Rep, c.Proof); err != nil {
			if !errors.Is(err, ErrCopyBatchContinuationBlocked) {
				return err
			}
			code = "identity_conflict"
		}
	}
	if code == "" {
		if c.Settlement != "" || c.Recovery != "pending" || c.FinalDigest == "" || c.CandidateDigest == "" {
			return errCopyLeaseLost
		}
		actual, err := copyBatchPersistedBytes(ctx, tx, c.Owner, c.Batch)
		if err != nil {
			return err
		}
		if actual != total {
			return errCopyBatchEvidenceCount
		}
		// Final metadata is two 64-byte hashes plus the 27-byte UTC timestamp.
		if total+155 > copyBatchMaxEvidenceBytes || c.EvidenceBytes+155 > copyBatchMaxEvidenceBytes {
			code = "batch_capacity_exceeded"
		}
	}
	if code == "" {
		if _, err = tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_group_evidence(owner_user_id,batch_id,group_id,evidence_version,
 identity_evidence,evidence_digest,final_revalidation_digest,candidate_digest,observed_at)
 SELECT owner_user_id,batch_id,id,planning_evidence_version,planning_identity_evidence,evidence_digest,$4,$5,clock_timestamp()
 FROM app.meli_copy_batch_groups WHERE owner_user_id=$1 AND batch_id=$2 AND id=$3 AND state='released'`,
			c.Owner, c.Batch, c.Group, c.FinalDigest, c.CandidateDigest); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batch_groups SET state='completed',planning_evidence_version=NULL,
 planning_identity_evidence=NULL,updated_at=clock_timestamp(),finished_at=clock_timestamp() WHERE owner_user_id=$1 AND batch_id=$2 AND id=$3`,
			c.Owner, c.Batch, c.Group); err != nil {
			return err
		}
		if _, err = insertCopyProduct(ctx, tx, c.copyTask, c.Candidate, c.Batch, c.Group); err != nil {
			return err
		}
		total += 155
	} else {
		if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections r SET state='needs_review',reason_code=$6,updated_at=clock_timestamp()
 FROM app.meli_copy_batch_groups g WHERE g.owner_user_id=$1 AND g.batch_id=$2 AND g.merchant_id=$3 AND g.state='released'
 AND ($4::boolean OR g.id=$5) AND r.owner_user_id=g.owner_user_id AND r.batch_id=g.batch_id AND r.group_id=g.id AND r.state='grouped'`,
			c.Owner, c.Batch, c.Merchant, block, c.Group, code); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batch_groups SET state='needs_review',reason_code=$6,
 finished_at=clock_timestamp(),updated_at=clock_timestamp() WHERE owner_user_id=$1 AND batch_id=$2 AND merchant_id=$3
 AND state='released' AND ($4::boolean OR id=$5)`, c.Owner, c.Batch, c.Merchant, block, c.Group, code); err != nil {
			return err
		}
		const stop = `UPDATE app.meli_copy_tasks SET state='needs_review',checkpoint=NULL,error_code=$4,
 lease_token=NULL,lease_until=NULL,settlement_reason=NULL,identity_recovery_state=NULL,finished_at=clock_timestamp(),
 updated_at=clock_timestamp(),failures=CASE WHEN id=$5 THEN $6 ELSE failures END
 WHERE owner_user_id=$1 AND batch_id=$2 AND merchant_id=$3 AND task_kind='batch_group_copy' AND state IN ('running','queued','retry_wait')`
		if block {
			if _, err = tx.Exec(ctx, stop+` AND id<>$5`, c.Owner, c.Batch, c.Merchant, code, c.ID, c.Failures); err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, stop+` AND id=$5 AND lease_token=$7 AND lease_until>clock_timestamp() AND batch_group_id=$8`,
			c.Owner, c.Batch, c.Merchant, code, c.ID, c.Failures, c.Lease, c.Group)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errCopyLeaseLost
		}
	}
	if _, err = tx.Exec(ctx, `WITH stats AS (
 SELECT CASE WHEN EXISTS (SELECT FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND batch_id=$2 AND state IN ('queued','running','retry_wait'))
 THEN 'copying' WHEN bool_and(g.state IS NOT DISTINCT FROM 'completed') THEN 'completed'
 WHEN bool_or(g.state='completed') THEN 'partial' ELSE 'needs_review' END AS result
 FROM app.meli_copy_batch_selections r LEFT JOIN app.meli_copy_batch_groups g
 ON g.owner_user_id=r.owner_user_id AND g.batch_id=r.batch_id AND g.id=r.group_id
 WHERE r.owner_user_id=$1 AND r.batch_id=$2)
 UPDATE app.meli_copy_batches SET state=result,finished_at=CASE WHEN result<>'copying' THEN clock_timestamp() END,
 paused_at=CASE WHEN result='copying' THEN paused_at ELSE NULL END,
 control_version=control_version+CASE WHEN result<>'copying' AND paused_at IS NOT NULL THEN 1 ELSE 0 END,
 identity_evidence_bytes=$3,updated_at=clock_timestamp() FROM stats WHERE owner_user_id=$1 AND id=$2`,
		c.Owner, c.Batch, total); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) releaseCopyBatchChild(ctx context.Context, c *copyBatchChild, code string, delay time.Duration, next []byte, block bool) error {
	ctx, cancel := copyWorkerLocalCleanupContext(ctx, 5*time.Second)
	defer cancel()
	// Ordinary segment yields use a fixed fairness floor. Time spent in the
	// previous segment is work already completed, not a reason to idle again.
	delay = max(delay, time.Second)
	tag, err := s.copyWorkerChildMutationExec(ctx, c, `WITH b AS MATERIALIZED (
 SELECT id,owner_user_id FROM app.meli_copy_batches WHERE owner_user_id=$1 AND id=$2 AND state IN ('resolving','copying')
 AND cancelled_at IS NULL FOR UPDATE), g AS MATERIALIZED (
 SELECT g.id FROM b JOIN app.meli_copy_batch_groups g ON g.owner_user_id=b.owner_user_id AND g.batch_id=b.id
 WHERE g.id=$3 AND g.state='released' AND g.evidence_digest=$11 FOR UPDATE OF g)
 UPDATE app.meli_copy_tasks t SET state='retry_wait',lease_token=NULL,lease_until=NULL,
 checkpoint=$6,failures=$7,error_code=$8,updated_at=clock_timestamp(),
 identity_recovery_state=CASE WHEN $10 AND identity_recovery_state IS NOT NULL THEN 'block_required' ELSE identity_recovery_state END,
 next_due_at=GREATEST(next_due_at,clock_timestamp()+$9*interval '1 second')
 FROM g WHERE t.owner_user_id=$1 AND t.batch_id=$2 AND t.batch_group_id=g.id AND t.id=$4
 AND t.task_kind='batch_group_copy' AND t.state='running' AND t.lease_token=$5 AND t.lease_until>clock_timestamp()`,
		c.Owner, c.Batch, c.Group, c.ID, c.Lease, next, c.Failures, code, delay.Seconds(), block, c.Digest)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyLeaseLost
	}
	return nil
}

func (s *Service) processCopyBatchChild(parent context.Context) (bool, error) {
	parent = withImportSourceLane(parent, importSourceLaneChild)
	ctx, stop := copyWorkerStepContext(parent)
	defer stop()
	c, err := s.claimCopyBatchChild(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	code, block := c.Settlement, c.Recovery == "block_required"
	var delay time.Duration
	var next []byte
	if !block && code == "" {
		step, cancel := copyWorkerReadContext(ctx, c.Started.Add(copyBatchCoordinatorStepTimeout), ErrCopyBatchCoordinatorStepYield)
		cause := s.readCopyBatchChild(step, &c)
		yielded := isCopyBatchCoordinatorStepYield(cause, step)
		cancel()
		var remote ListingPlatformError
		localReadFailed := errors.Is(cause, errCopyBatchChildLocalRead)
		wait, waiting := importMigrationWaitDelay(cause, time.Now())
		switch {
		case cause == nil:
		case errors.Is(cause, errCopyBatchGETReservationUnknown):
			// Only a new, fenced claim can recover an unconfirmed reservation.
			return true, cause
		case errors.Is(cause, ErrStoreOperationsPaused):
			// Preserve the last durable checkpoint and original migration/retry reason.
			return true, s.releaseCopyBatchChild(ctx, &c, c.ErrorCode, time.Second, c.Checkpoint, false)
		case errors.Is(cause, errCopyLeaseLost):
			return true, nil
		case waiting:
			code, delay = "uptin_migrating", max(wait, importMigrationPollBackoff(c.Attempts))
		case yielded || errors.Is(cause, ErrImportSourceBudgetExceeded):
			code, delay = "segment_pending", time.Second
		case errors.Is(cause, context.Canceled):
			code, delay = "interrupted", time.Second
		case errors.As(cause, &remote) && int(remote) == http.StatusTooManyRequests:
			code, delay = "rate_limited", max(importSourceDefaultCooldown, time.Until(c.Check.RetryUntil))
		case errors.Is(cause, ErrImportCheckpointExpired):
			code, delay = "restart_source", time.Second
			c.Failures++
		case localReadFailed || importSegmentRetryable(cause):
			code, delay = "transient", time.Minute
			c.Failures++
		case errors.Is(cause, ErrCopyBatchCapacityExceeded) || errors.Is(cause, ErrImportCheckpointLimit):
			code, block = "batch_capacity_exceeded", c.Recovery == "pending"
		case errors.Is(cause, ErrListingAuthorizationChanged) || errors.Is(cause, ErrListingTokenExpired) || copyBatchScopeAuthorizationError(cause):
			code = "authorization_changed"
		case errors.Is(cause, ErrImportConversionReview):
			code = "source_review"
		default:
			code, block = "identity_conflict", true
		}
		if delay > 0 {
			if c.Failures >= maxCopyFailures {
				code, delay, block = "retry_exhausted", 0, c.Recovery == "pending"
			} else if c.Reserved >= copyBatchCoordinatorMaxGET {
				code, delay, block = "batch_capacity_exceeded", 0, true
			} else if !waiting && code != "restart_source" {
				if localReadFailed || c.Check.Version == 0 {
					next = c.Checkpoint
				} else {
					next, err = c.Check.encode()
				}
				if err != nil || len(next)+c.EvidenceBytes > copyBatchMaxEvidenceBytes {
					code, delay, block = "batch_capacity_exceeded", 0, c.Recovery == "pending"
				}
			}
			if delay > 0 && (waiting || c.ErrorCode == "uptin_migrating") {
				code = "uptin_migrating"
				if delay >= time.Until(c.Created.Add(importMigrationLifetime)) {
					code, delay, block = "uptin_migration_deadline", 0, c.Recovery == "pending"
				}
			}
		}
	}
	if delay > 0 {
		err = s.releaseCopyBatchChild(ctx, &c, code, delay, next, false)
	} else {
		err = s.finishCopyBatchChild(ctx, &c, code, block)
	}
	if err == nil || errors.Is(err, errCopyLeaseLost) {
		return true, nil
	}
	// A lost commit response is not permission to retry a product insert.
	check, cancel := copyWorkerCleanupContext(ctx, 5*time.Second)
	defer cancel()
	var live bool
	if readErr := s.db.QueryRow(check, `SELECT state='running' AND lease_token=$4 AND lease_until>clock_timestamp()
 FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND batch_id=$2 AND id=$3 AND task_kind='batch_group_copy'`, c.Owner, c.Batch, c.ID, c.Lease).Scan(&live); readErr != nil {
		return true, errors.Join(err, readErr)
	}
	if !live {
		return true, nil
	}
	if delay > 0 {
		// Releasing the same live lease must preserve provider cooldown and checkpoint.
		return true, s.releaseCopyBatchChild(ctx, &c, code, delay, next, block)
	}
	if errors.Is(err, ErrImportCheckpointExpired) {
		return true, s.releaseCopyBatchChild(ctx, &c, "restart_source", time.Second, nil, false)
	}
	if !block && c.Settlement == "" && delay == 0 {
		c.Failures++
	}
	if c.Failures >= maxCopyFailures && c.Recovery == "" {
		return true, err
	}
	if releaseErr := s.releaseCopyBatchChild(ctx, &c, "persistence_retry", time.Minute, c.Checkpoint, block || c.Failures >= maxCopyFailures); releaseErr != nil {
		return true, errors.Join(err, releaseErr)
	}
	return true, err
}
