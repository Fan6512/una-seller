package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrCopyBatchContinuationBlocked = errors.New("copy batch continuation requires verified uncommitted selections")
	ErrCopyBatchSuccessorExists     = errors.New("copy batch already has a successor")
)

type CopyBatchContinueInput struct {
	RequestID string `json:"request_id"`
}

type copyBatchAncestor struct{ id, state string }

func copyBatchAncestors(ctx context.Context, tx pgx.Tx, owner, batch string) ([]copyBatchAncestor, error) {
	rows, err := tx.Query(ctx, `WITH RECURSIVE chain AS (
 SELECT id,parent_batch_id,state,0 depth FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid
 UNION ALL SELECT b.id,b.parent_batch_id,b.state,c.depth+1 FROM chain c
 JOIN app.meli_copy_batches b ON b.id=c.parent_batch_id AND b.owner_user_id=$1::uuid WHERE c.depth<4
 ) SELECT id::text,state,parent_batch_id::text FROM chain ORDER BY depth DESC`, owner, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []copyBatchAncestor
	seen := map[string]bool{}
	for rows.Next() {
		var a copyBatchAncestor
		var p *string
		if err := rows.Scan(&a.id, &a.state, &p); err != nil {
			return nil, err
		}
		if seen[a.id] || len(result) == 0 && p != nil {
			return nil, ErrCopyBatchContinuationBlocked
		}
		seen[a.id] = true
		result = append(result, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(result) == 0 {
		return nil, ErrCopyBatchNotFound
	}
	if len(result) > 4 {
		return nil, ErrCopyBatchContinuationBlocked
	}
	return result, nil
}
func copyBatchChainStoreIDs(ctx context.Context, tx pgx.Tx, owner, batch string) ([]string, error) {
	var stores []string
	err := tx.QueryRow(ctx, `WITH RECURSIVE chain AS (
 SELECT id,parent_batch_id,0 depth FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid
 UNION ALL SELECT b.id,b.parent_batch_id,c.depth+1 FROM chain c JOIN app.meli_copy_batches b
 ON b.id=c.parent_batch_id AND b.owner_user_id=$1::uuid WHERE c.depth<4
 ) SELECT array_agg(DISTINCT s.store_id::text ORDER BY s.store_id::text) FROM chain c
 JOIN app.meli_copy_batch_selections s ON s.owner_user_id=$1::uuid AND s.batch_id=c.id`, owner, batch).Scan(&stores)
	return stores, err
}

type continuationAnchor struct {
	anchor    copyBatchAnchor
	proof     *copyBatchFamilyProofV1
	completed bool
}

func decodeContinuationEvidence(raw []byte, digest string, target any) bool {
	h, _, err := copyBatchEvidenceDigest(raw)
	if err != nil || h != digest {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil {
		return false
	}
	var trailing any
	return errors.Is(d.Decode(&trailing), io.EOF)
}

func readContinuationAnchors(ctx context.Context, tx pgx.Tx, owner, batch string) ([]continuationAnchor, error) {
	rows, err := tx.Query(ctx, `SELECT r.ordinal,r.store_id::text,r.site_id,r.logistic_type,r.item_id,r.identity_evidence,
 COALESCE(r.evidence_digest,''),COALESCE(r.evidence_version,0),g.id::text,g.merchant_id,g.identity_model,g.identity_key,
 g.state,COALESCE(g.planning_identity_evidence,e.identity_evidence),COALESCE(g.evidence_digest,''),
 COALESCE(g.planning_evidence_version,e.evidence_version,0),t.state,t.product_id::text
 FROM app.meli_copy_batch_groups g JOIN app.meli_copy_batch_selections r
 ON r.owner_user_id=g.owner_user_id AND r.batch_id=g.batch_id AND r.group_id=g.id
 LEFT JOIN app.meli_copy_batch_group_evidence e ON e.owner_user_id=g.owner_user_id AND e.batch_id=g.batch_id AND e.group_id=g.id
 LEFT JOIN app.meli_copy_tasks t ON t.owner_user_id=g.owner_user_id AND t.batch_id=g.batch_id AND t.batch_group_id=g.id AND t.task_kind='batch_group_copy'
 WHERE g.owner_user_id=$1::uuid AND g.batch_id=$2::uuid AND (g.state='completed' OR (g.state='cancelled' AND r.state='cancelled'))
 ORDER BY g.id,r.ordinal`, owner, batch)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []continuationAnchor
	var previous string
	var plan copyBatchGroupEvidence
	var seen int
	for rows.Next() {
		var ordinal, version, groupVersion int
		var sel copyBatchSelection
		var raw, groupRaw []byte
		var digest, groupID, merchant, model, key, state, groupDigest string
		var taskState, product *string
		if err := rows.Scan(&ordinal, &sel.StoreID, &sel.Site, &sel.Logistic, &sel.ItemID, &raw, &digest, &version, &groupID, &merchant, &model, &key, &state, &groupRaw, &groupDigest, &groupVersion, &taskState, &product); err != nil {
			return nil, err
		}
		if groupID != previous {
			if previous != "" && seen != len(plan.Ordinals) {
				return nil, ErrCopyBatchContinuationBlocked
			}
			plan = copyBatchGroupEvidence{}
			if groupVersion != 1 || !decodeContinuationEvidence(groupRaw, groupDigest, &plan) || len(plan.Ordinals) == 0 || len(plan.Ordinals) != len(plan.Digests) || (plan.FamilyProof != nil) != (model == "up") {
				return nil, ErrCopyBatchContinuationBlocked
			}
			previous = groupID
			seen = 0
		}
		completed := state == "completed"
		if taskState == nil || (completed && *taskState != "completed") || (!completed && (*taskState != "cancelled" || product != nil)) {
			return nil, ErrCopyBatchContinuationBlocked
		}
		var anchor copyBatchAnchor
		if version != 1 || !decodeContinuationEvidence(raw, digest, &anchor) || seen >= len(plan.Ordinals) || plan.Ordinals[seen] != ordinal || plan.Digests[seen] != digest || anchor.Selection != sel || anchor.Identity.Key != (ImportSourceKey{Owner: owner, Merchant: merchant, Model: model, ID: key}) || !validChildAnchor(anchor, plan.FamilyProof) {
			return nil, ErrCopyBatchContinuationBlocked
		}
		seen++
		if plan.FamilyProof != nil {
			anchor.Identity.FamilyProof = plan.FamilyProof
			anchor.Identity.Mappings = copyBatchFamilyProofIdentityMappings(*plan.FamilyProof)
		}
		out = append(out, continuationAnchor{anchor: anchor, proof: plan.FamilyProof, completed: completed})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if previous != "" && seen != len(plan.Ordinals) {
		return nil, ErrCopyBatchContinuationBlocked
	}
	return out, nil
}

func continuationIdentityAllowed(current copyBatchAnchor, proof *copyBatchFamilyProofV1, previous continuationAnchor) bool {
	if previous.completed {
		if current.Identity.Key.Merchant != previous.anchor.Identity.Key.Merchant {
			return true
		}
		return current.Identity.Key != previous.anchor.Identity.Key && !copyBatchIdentityConflict(current.Identity, previous.anchor.Identity)
	}
	if current.Selection != previous.anchor.Selection {
		return true
	}
	if current.Child != previous.anchor.Child || current.MarketsHash != previous.anchor.MarketsHash || current.Identity.Key != previous.anchor.Identity.Key || copyBatchIdentityConflict(current.Identity, previous.anchor.Identity) {
		return false
	}
	if proof != nil {
		return previous.proof != nil && copyBatchFamilyProofSemanticEqual(*proof, *previous.proof) && reflect.DeepEqual(current.Migration, previous.anchor.Migration)
	}
	return previous.proof == nil && sameCopyBatchLinks(current.LegacyLinks, previous.anchor.LegacyLinks)
}

// Compare against immutable terminal evidence on release and again prior to
// product commit. The existing complete reader verifies the released proof.
type continuationProofSet struct {
	linked bool
	prior  []continuationAnchor
}

func loadContinuationProofSet(ctx context.Context, tx pgx.Tx, owner, batch string) (continuationProofSet, error) {
	chain, err := copyBatchAncestors(ctx, tx, owner, batch)
	if err != nil {
		return continuationProofSet{}, err
	}
	// Terminal ancestors are immutable; only the direct parent's cancelled
	// anchors and all ancestors' completed anchors matter to this continuation.
	set := continuationProofSet{linked: len(chain) > 1}
	for i, a := range chain[:len(chain)-1] {
		anchors, err := readContinuationAnchors(ctx, tx, owner, a.id)
		if err != nil {
			return set, err
		}
		for _, old := range anchors {
			if old.completed || i == len(chain)-2 {
				set.prior = append(set.prior, old)
			}
		}
	}
	return set, nil
}
func (set continuationProofSet) check(current copyBatchAnchor, proof *copyBatchFamilyProofV1) error {
	if !set.linked {
		return nil
	}
	if proof != nil {
		current.Identity.FamilyProof = proof
		current.Identity.Mappings = copyBatchFamilyProofIdentityMappings(*proof)
	}
	matched := false
	for _, old := range set.prior {
		if !old.completed && old.anchor.Selection == current.Selection {
			matched = true
		}
		if !continuationIdentityAllowed(current, proof, old) {
			return ErrCopyBatchContinuationBlocked
		}
	}
	if !matched {
		return ErrCopyBatchContinuationBlocked
	}
	return nil
}
func checkCopyBatchContinuation(ctx context.Context, tx pgx.Tx, owner, batch string, current copyBatchAnchor, proof *copyBatchFamilyProofV1) error {
	set, err := loadContinuationProofSet(ctx, tx, owner, batch)
	if err != nil {
		return err
	}
	return set.check(current, proof)
}

// The server derives the candidate set from terminal, proven cancelled work.
// Do not reinterpret needs_review, unknown or unproved rows as safe retries.
func (s *Service) ContinueCopyBatch(ctx context.Context, owner, parent, requestID string) (CopyBatchStatus, error) {
	var empty CopyBatchStatus
	if s == nil || s.db == nil || s.copyWorkerAccess == nil {
		return empty, ErrCopyBatchesDisabled
	}
	if !validUUID(owner) || !validUUID(parent) || !validUUID(requestID) {
		return empty, ErrCopyBatchInvalid
	}
	parent, owner, requestID = strings.ToLower(parent), strings.ToLower(owner), strings.ToLower(requestID)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	p := s.copyWorkerAccess
	if err := p.lock(ctx, tx, false, ErrCopyBatchesDisabled); err != nil {
		return empty, err
	}
	stores, err := copyBatchChainStoreIDs(ctx, tx, owner, parent)
	if err != nil {
		return empty, err
	}
	if err := p.lockStores(ctx, tx, owner, stores, ErrCopyBatchNotFound); err != nil {
		return empty, err
	}
	chain, err := copyBatchAncestors(ctx, tx, owner, parent)
	if err != nil {
		return empty, err
	}
	for i, a := range chain {
		if err := tx.QueryRow(ctx, `SELECT state FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR UPDATE`, owner, a.id).Scan(&chain[i].state); err != nil {
			return empty, err
		}
	}
	var existing string
	var existingParent *string
	err = tx.QueryRow(ctx, `SELECT id::text,parent_batch_id::text FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND request_id=$2::uuid`, owner, requestID).Scan(&existing, &existingParent)
	if err == nil {
		if existingParent == nil || *existingParent != parent {
			return empty, ErrCopyBatchRequestConflict
		}
		_ = tx.Rollback(ctx)
		return s.getCopyBatch(ctx, owner, existing)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return empty, err
	}
	if s.copyBatchUnavailable.Load() {
		return empty, ErrCopyBatchesDisabled
	}
	if err := p.lock(ctx, tx, true, ErrCopyBatchesDisabled); err != nil {
		return empty, err
	}
	if len(chain) >= 4 {
		return empty, ErrCopyBatchContinuationBlocked
	}
	for _, a := range chain {
		if a.state == "resolving" || a.state == "copying" {
			return empty, ErrCopyBatchContinuationBlocked
		}
	}
	if err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND parent_batch_id=$2::uuid`, owner, parent).Scan(&existing); err == nil {
		return empty, ErrCopyBatchSuccessorExists
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return empty, err
	}
	anchors, err := readContinuationAnchors(ctx, tx, owner, parent)
	if err != nil {
		return empty, err
	}
	var total int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, parent).Scan(&total); err != nil {
		return empty, err
	}
	if total != len(anchors) {
		return empty, ErrCopyBatchContinuationBlocked
	}
	var candidates []copyBatchSelection
	known := map[copyBatchSelection]copyBatchAnchor{}
	for _, a := range anchors {
		if !a.completed {
			candidates = append(candidates, a.anchor.Selection)
			known[a.anchor.Selection] = a.anchor
		}
	}
	if len(candidates) == 0 {
		return empty, ErrCopyBatchContinuationBlocked
	}
	candidates, digest, err := normalizeCopyBatchSelections(candidates)
	if err != nil {
		return empty, err
	}
	var covered []continuationAnchor
	for _, a := range chain {
		prior, err := readContinuationAnchors(ctx, tx, owner, a.id)
		if err != nil {
			return empty, err
		}
		for _, x := range prior {
			if x.completed {
				covered = append(covered, x)
			}
		}
	}
	admissions := make([]copyBatchSelectionAdmission, len(candidates))
	for i, sel := range candidates {
		if err := checkLockedStoreOperations(ctx, tx, owner, sel.StoreID); err != nil {
			return empty, err
		}
		old := known[sel]
		var st copyBatchLocalStore
		if err := tx.QueryRow(ctx, `SELECT seller_id,status,marketplaces,marketplaces_status FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid`, owner, sel.StoreID).Scan(&st.sellerID, &st.status, &st.marketsJSON, &st.marketsStatus); err != nil {
			return empty, err
		}
		child, reason := copyBatchSelectionChild(st.marketsJSON, sel)
		if reason != "" || st.status != "connected" || st.marketsStatus != "verified" || st.sellerID != old.Identity.Key.Merchant || child != old.Child || sha256.Sum256(st.marketsJSON) != old.MarketsHash {
			return empty, ErrCopyBatchContinuationBlocked
		}
		admissions[i] = copyBatchSelectionAdmission{merchant: st.sellerID, child: child, valid: true}
		if slices.ContainsFunc(covered, func(x continuationAnchor) bool { return !continuationIdentityAllowed(old, old.Identity.FamilyProof, x) }) {
			return empty, ErrCopyBatchContinuationBlocked
		}

	}
	batchID, err := randomCopyBatchID(ctx, tx)
	if err != nil {
		return empty, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batches(id,owner_user_id,request_id,payload_digest,parent_batch_id) VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5::uuid)`, batchID, owner, requestID, digest, parent); err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.Code == "23505" {
			_ = tx.Rollback(ctx)
			return s.readContinuationByRequest(ctx, owner, parent, requestID, err)
		}
		return empty, err
	}
	if err := insertCopyBatchSelectionsAndCoordinator(ctx, tx, owner, batchID, candidates, admissions, 0); err != nil {
		return empty, err
	}
	if err := tx.Commit(ctx); err != nil {
		return s.readContinuationByRequest(ctx, owner, parent, requestID, err)
	}
	return s.getCopyBatch(ctx, owner, batchID)
}

// A lost acknowledgement never generates another request ID or candidate set.
func (s *Service) readContinuationByRequest(parentCtx context.Context, owner, parent, requestID string, cause error) (CopyBatchStatus, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 5*time.Second)
	defer cancel()
	page, err := s.ListCopyBatches(ctx, owner, 1, "", requestID)
	if err != nil {
		return CopyBatchStatus{}, errors.Join(cause, err)
	}
	if len(page.Items) != 1 {
		return CopyBatchStatus{}, cause
	}
	item := page.Items[0]
	if item.ParentBatchID == nil || *item.ParentBatchID != parent {
		return CopyBatchStatus{}, ErrCopyBatchRequestConflict
	}
	return s.getCopyBatch(ctx, owner, item.ID)
}
