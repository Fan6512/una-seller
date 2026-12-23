package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type copyBatchGroupEvidence struct {
	FamilyProof *copyBatchFamilyProofV1
	Ordinals    []int
	Digests     []string
}

type copyBatchAnchor struct {
	MarketsHash [32]byte
	Selection   copyBatchSelection
	Identity    importIdentityCandidate
	Child       string
	LegacyLinks []importLink
	Migration   *ImportSourceMigration
}

type copyBatchPartition struct {
	Merchant           string     `json:"merchant_id"`
	Ordinals           []int      `json:"ordinals"`
	Digest             string     `json:"partition_digest"`
	AuthorizationState string     `json:"authorization_state"`
	BlockedReason      *string    `json:"blocked_reason"`
	BlockedAt          *time.Time `json:"blocked_at"`
}

type copyBatchPartitions struct {
	Version    int                  `json:"version"`
	Partitions []copyBatchPartition `json:"partitions"`
}

func copyBatchPartitionDigest(ordinals []int, digests []string) string {
	raw, _ := json.Marshal(struct {
		Ordinals []int
		Digests  []string
	}{ordinals, digests})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func copyBatchEvidenceDigest(raw []byte) (string, int, error) {
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil || len(value) == 0 || !json.Valid(raw) {
		return "", 0, ErrImportSourceIncomplete
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", 0, err
	}
	return fmt.Sprintf("%x", sha256.Sum256(canonical)), len(canonical), nil
}

func copyBatchPersistedBytes(ctx context.Context, tx pgx.Tx, owner, batch string) (int, error) {
	total, err := copyBatchAnchorBytes(ctx, tx, owner, batch)
	if err != nil {
		return 0, err
	}
	var checkpoint int
	if err = tx.QueryRow(ctx, `SELECT COALESCE(octet_length(checkpoint),0) FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_resolve'`, owner, batch).Scan(&checkpoint); err != nil {
		return 0, err
	}
	total += checkpoint
	rows, err := tx.Query(ctx, `SELECT planning_identity_evidence,evidence_digest,planning_evidence_version,0
 FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND planning_identity_evidence IS NOT NULL
 UNION ALL SELECT identity_evidence,evidence_digest,evidence_version,155
 FROM app.meli_copy_batch_group_evidence WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, owner, batch)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		var digest string
		var version, metadata int
		if err = rows.Scan(&raw, &digest, &version, &metadata); err != nil {
			return 0, err
		}
		actual, size, err := copyBatchEvidenceDigest(raw)
		if err != nil || version != 1 || actual != digest {
			return 0, ErrListingIdentity
		}
		total += size + metadata
	}
	return total, rows.Err()
}

func lockCopyBatchPartitionStores(ctx context.Context, tx pgx.Tx, owner string, stores []string) (map[string]tokenSnapshot, error) {
	rows, err := tx.Query(ctx, `SELECT id::text,seller_id,status,access_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status
 FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=ANY($2::uuid[]) ORDER BY id FOR UPDATE`, owner, stores)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	locked := map[string]tokenSnapshot{}
	for rows.Next() {
		var id string
		var row tokenSnapshot
		if err = rows.Scan(&id, &row.sellerID, &row.status, &row.accessCipher, &row.expires, &row.marketsJSON, &row.marketsStatus); err != nil {
			return nil, err
		}
		locked[id] = row
	}
	return locked, rows.Err()
}

// A step keeps one copy of each Family proof until the merchant is sealed.
// No response bodies, token ciphertext, descriptions or image URLs enter this envelope.
type copyBatchWork struct {
	Version               int
	Owner, Batch, Payload string
	Revision              int
	Rows                  map[int]copyBatchObservation
	Proofs                map[string]*copyBatchFamilyProofV1
	Waits                 map[string]copyBatchWait
	Progress              copyBatchFamilyProgress
	Digest                string
}
type copyBatchWait struct {
	Merchant, Parent   string
	Ordinals           []int
	RetryDue, Deadline time.Time
}

// A migration wait belongs to every selection of this legacy parent.
func (w *copyBatchWork) removeWaitRow(key string, ordinal int, selection copyBatchSelection) {
	if w.Progress.Selection == selection {
		w.Progress = copyBatchFamilyProgress{}
	}
	wait := w.Waits[key]
	wait.Ordinals = slices.DeleteFunc(wait.Ordinals, func(n int) bool { return n == ordinal })
	if len(wait.Ordinals) == 0 {
		delete(w.Waits, key)
	} else {
		w.Waits[key] = wait
	}
}

type copyBatchObservation struct {
	Merchant   string
	Anchor     copyBatchAnchor
	AccessHash [32]byte
	ObservedAt time.Time
	Reason     string
}

func (w copyBatchWork) encode() ([]byte, error) {
	w.Digest = ""
	raw, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	w.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	return json.Marshal(w)
}

type copyBatchPending struct {
	selection copyBatchSelection
	ordinal   int
	merchant  string
}

type copyBatchProbe struct {
	work                    *copyBatchWork
	budget                  *copyBatchCoordinatorGETBudget
	reserved, remaining     int
	child, parent, merchant string
	retryUntil              time.Time
	migration               *ImportSourceMigration
	links                   []importLink
}

// Membership and member mappings are shared across rows. A matching
// selection alias can reuse the complete Family proof after a fresh local
// authorization recheck; the Child still performs the full provider read.
func (p *copyBatchProbe) getter(get importGetter) importGetter {
	return func(path string, dst any) error {
		switch target := dst.(type) {
		case *ImportSourceMigration:
			for _, r := range p.work.Rows {
				if m := r.Anchor.Migration; m != nil && r.Merchant == p.merchant && m.LegacyParent == p.parent {
					*target = *m
					return nil
				}
			}
			if wait, ok := p.work.Waits[p.merchant+"/legacy_parent/"+p.parent]; ok && time.Now().Before(wait.RetryDue) {
				return &importMigrationWaitError{until: wait.RetryDue}
			}
		case *importSegmentFamily:
			for _, proof := range p.work.Proofs {
				if proof.MerchantID == p.merchant && path == "/sites/CBT/user-products-families/"+proof.FamilyID {
					*target = importSegmentFamily{ID: json.Number(proof.FamilyID), Seller: json.Number(p.merchant), Members: slices.Clone(proof.MemberIDs)}
					return nil
				}
			}
			if err := get(path, dst); err != nil {
				return err
			}
			needed := len(target.Members)
			if prefix := p.work.Progress.Prefix; prefix != nil {
				needed -= len(prefix.Mappings)
			}
			if needed <= 100 && p.reserved+p.budget.attempts+needed+p.remaining > copyBatchCoordinatorMaxGET {
				return errCopyBatchGETCapacity
			}
			return nil
		}
		return get(path, dst)
	}
}

func (p *copyBatchProbe) migrated(owner string, a importSelectionAnchors, get importGetter) (importIdentityCandidate, error) {
	m := p.migration
	p.links = a.parent.Markets
	if m == nil || len(m.Variants) == 0 {
		return importIdentityCandidate{}, ErrImportSourceIncomplete
	}
	first := m.Variants[0]
	f, err := readImportFamilyAnchor(p.merchant, ImportSourceItem{}, ImportSourceItem{}, first.UP, get)
	if err != nil {
		return importIdentityCandidate{}, err
	}
	key := p.merchant + "/" + f.first.Family.String()
	proof := p.work.Proofs[key]
	if proof == nil {
		progress := &p.work.Progress
		progress.Parent = a.parentID
		full, err := progress.readCopyBatchFamilyMappingProof(owner, p.merchant, f.first.Family.String(), f.family.Members, get, nil, time.Now())
		if err != nil {
			return importIdentityCandidate{}, err
		}
		proof = &full
	}
	candidate := importIdentityCandidate{Key: ImportSourceKey{owner, p.merchant, "up", proof.FamilyID}, Parent: a.parentID,
		MigratedFrom: a.parentID, Members: proof.MemberIDs, Mappings: copyBatchFamilyProofIdentityMappings(*proof), FamilyProof: proof}
	for _, v := range m.Variants {
		candidate.Migration = append(candidate.Migration, importMigrationAnchor{Variation: v.Variation.String(), Parent: v.Parent, UP: v.UP})
	}
	if !validCopyBatchIdentity(owner, p.merchant, candidate) {
		return importIdentityCandidate{}, ErrListingIdentity
	}
	return candidate, nil
}

func (s *Service) runCopyBatchCoordinator(ctx context.Context, task copyBatchCoordinatorTask) error {
	ctx = withImportSourceLane(ctx, importSourceLaneCoordinator)
	budget := s.newCopyBatchCoordinatorGETBudget(task)
	step, cancel := copyWorkerReadContext(ctx, time.Now().Add(copyBatchCoordinatorStepTimeout), ErrCopyBatchCoordinatorStepYield)
	defer cancel()
	var created time.Time
	var reserved int
	err := s.db.QueryRow(step, `SELECT b.created_at,b.provider_get_attempts_reserved FROM app.meli_copy_batches b
 JOIN app.meli_copy_tasks t ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid AND b.plan_revision=$3 AND b.payload_digest=$4
 AND b.state IN ('resolving','copying') AND b.cancelled_at IS NULL AND t.id=$5::uuid AND t.task_kind='batch_resolve'
 AND t.state='running' AND t.lease_token=$6::uuid AND t.lease_until>clock_timestamp() AND t.settlement_reason IS NULL`,
		task.Owner, task.BatchID, task.PlanRevision, task.PayloadDigest, task.ID, task.Lease).Scan(&created, &reserved)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return err
	}
	rows, err := s.db.Query(step, `SELECT ordinal,store_id::text,site_id,logistic_type,item_id,COALESCE(merchant_id,''),state
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY ordinal`, task.Owner, task.BatchID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []copyBatchPending
	var all []copyBatchSelection
	for rows.Next() {
		var r copyBatchPending
		var state string
		sel := &r.selection
		if err = rows.Scan(&r.ordinal, &sel.StoreID, &sel.Site, &sel.Logistic, &sel.ItemID, &r.merchant, &state); err != nil {
			return err
		}
		if r.ordinal != len(all)+1 {
			return errCopyBatchCursor
		}
		all = append(all, *sel)
		if state == "pending_identity" {
			pending = append(pending, r)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	normalized, digest, err := normalizeCopyBatchSelections(all)
	if err != nil || !slices.Equal(normalized, all) || digest != task.PayloadDigest {
		return errCopyBatchCursor
	}
	w := copyBatchWork{Version: 2, Owner: task.Owner, Batch: task.BatchID, Payload: task.PayloadDigest, Revision: task.PlanRevision,
		Rows: map[int]copyBatchObservation{}, Proofs: map[string]*copyBatchFamilyProofV1{}, Waits: map[string]copyBatchWait{}}
	if len(task.Checkpoint) > 0 {
		// Children may have transferred planning proofs to final evidence
		// since the last checkpoint. Reconcile under the batch guard before I/O.
		tx, err := s.beginCopyWorkerTx(step)
		if err != nil {
			return err
		}
		defer tx.Rollback(step)
		var stored int
		if err = tx.QueryRow(step, `SELECT identity_evidence_bytes FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND id=$2::uuid FOR SHARE`, task.Owner, task.BatchID).Scan(&stored); err != nil {
			return err
		}
		size, err := copyBatchPersistedBytes(step, tx, task.Owner, task.BatchID)
		if err != nil {
			return err
		}
		if size != stored {
			return errCopyBatchEvidenceCount
		}
		if err = tx.Commit(step); err != nil {
			return err
		}
		w, err = task.restoreCopyBatchWork(pending)
		if err != nil {
			return err
		}
	}
	code := ""
	delay := time.Duration(0)
	deadline := created.Add(importMigrationLifetime)
	waits := map[int]string{}
	for key, wait := range w.Waits {
		if key != wait.Merchant+"/legacy_parent/"+wait.Parent || !deadline.Equal(wait.Deadline) || len(wait.Ordinals) == 0 {
			return errCopyBatchCursor
		}
		for _, n := range wait.Ordinals {
			waits[n] = key
		}
	}
	for i, r := range pending {
		n := r.ordinal
		if prior, done := w.Rows[n]; done {
			if prior.Merchant != r.merchant || prior.Anchor.Selection != r.selection {
				return errCopyBatchCursor
			}
			continue
		}
		key := waits[n]
		if key != "" {
			wait, active := w.Waits[key]
			if active && time.Now().Before(wait.RetryDue) && time.Now().Before(wait.Deadline) {
				continue
			}
			if !time.Now().Before(deadline) {
				w.Rows[n] = copyBatchObservation{Merchant: r.merchant, Anchor: copyBatchAnchor{Selection: r.selection}, Reason: "uptin_migration_deadline"}
				w.removeWaitRow(key, n, r.selection)
				continue
			}
		}
		if w.Progress.Prefix != nil && w.Progress.Selection != r.selection {
			// A previously deferred migration may have become due before the saved cursor.
			continue
		}
		p := copyBatchProbe{work: &w, budget: budget, reserved: reserved, remaining: len(pending) - i - 1, merchant: r.merchant}
		previous := w.Progress
		result, err := s.readCopyBatchIdentityMode(step, task.Owner, r.selection, &w.Progress, nil, &p)
		if errors.Is(err, ErrStoreOperationsPaused) {
			w.Progress = previous
			code = "store_paused"
			break
		}
		if err != nil {
			return err
		}
		cause := result.Cause
		var remote ListingPlatformError
		if errors.Is(cause, errCopyBatchCoordinatorLeaseLost) || errors.Is(cause, errCopyBatchGETReservationUnknown) {
			return cause
		}
		if errors.Is(cause, ErrStoreOperationsPaused) {
			w.Progress = previous
			code = "store_paused"
			break
		}
		if errors.Is(cause, ErrCopyBatchCapacityExceeded) {
			code = "batch_capacity_exceeded"
			break
		}
		if isCopyBatchCoordinatorStepYield(cause, step) || errors.Is(cause, context.Canceled) {
			if w.Progress.Prefix == nil {
				w.Progress = previous
			}
			code = "segment_pending"
			break
		}
		if errors.As(cause, &remote) && remote == 429 {
			code = "rate_limited"
			delay = max(importSourceDefaultCooldown, time.Until(p.retryUntil))
			w.Progress = previous
			break
		}
		if importSegmentRetryable(cause) {
			if task.Failures+1 >= maxCopyFailures {
				return s.retryCopyBatchCoordinatorFailure(ctx, task, cause, time.Since(budget.started))
			}
			code = "transient"
			delay = time.Minute
			w.Progress = previous
			break
		}
		w.Progress = copyBatchFamilyProgress{}
		if key != "" {
			w.removeWaitRow(key, n, r.selection)
		}
		anchor := copyBatchAnchor{Selection: r.selection, Child: p.child, MarketsHash: result.MarketsHash, LegacyLinks: p.links, Migration: p.migration}
		observation := copyBatchObservation{Merchant: r.merchant, AccessHash: result.AccessHash, ObservedAt: result.ObservedAt, Anchor: anchor}
		if d, waiting := importMigrationWaitDelay(cause, time.Now()); waiting && result.Merchant == r.merchant && p.parent != "" {
			due := time.Now().Add(max(d, importMigrationPollBackoff(task.Attempts)))
			if due.Before(deadline) {
				k := r.merchant + "/legacy_parent/" + p.parent
				wait := w.Waits[k]
				if len(wait.Ordinals) == 0 {
					wait = copyBatchWait{Merchant: r.merchant, Parent: p.parent, RetryDue: due, Deadline: deadline}
				}
				wait.RetryDue = due
				wait.Ordinals = append(wait.Ordinals, n)
				slices.Sort(wait.Ordinals)
				w.Waits[k] = wait
				waits[n] = k
				continue
			}
			observation.Reason = "uptin_migration_deadline"
		} else if result.State != copyBatchResolved {
			observation.Reason = "identity_unresolved"
			if result.Merchant == "" {
				observation.Reason = "authorization_changed"
			}
		} else {
			candidate := *result.Identity
			if proof := candidate.FamilyProof; proof != nil {
				w.Proofs[r.merchant+"/"+candidate.Key.ID] = proof
				candidate.FamilyProof = nil
				candidate.Mappings = nil
			}
			observation.Anchor.Identity = candidate
		}
		w.Rows[n] = observation
	}
	if delay > 0 && !time.Now().Add(delay).Before(deadline) {
		for _, r := range pending {
			if key := waits[r.ordinal]; key != "" {
				if _, done := w.Rows[r.ordinal]; !done {
					w.Rows[r.ordinal] = copyBatchObservation{Merchant: r.merchant, Anchor: copyBatchAnchor{Selection: r.selection}, Reason: "uptin_migration_deadline"}
					w.removeWaitRow(key, r.ordinal, r.selection)
				}
			}
		}
	}
	err = s.saveCopyBatchWork(ctx, task, pending, w, code, delay)
	if errors.Is(err, ErrCopyBatchCapacityExceeded) && code != "batch_capacity_exceeded" {
		return s.saveCopyBatchWork(ctx, task, pending, copyBatchWork{}, "batch_capacity_exceeded", 0)
	}
	return err
}

func (task copyBatchCoordinatorTask) restoreCopyBatchWork(pending []copyBatchPending) (copyBatchWork, error) {
	var saved copyBatchWork
	if len(task.Checkpoint) > task.EvidenceBytes || json.Unmarshal(task.Checkpoint, &saved) != nil ||
		saved.Version != 2 || saved.Owner != task.Owner || saved.Batch != task.BatchID || saved.Payload != task.PayloadDigest || saved.Revision != task.PlanRevision ||
		saved.Rows == nil || saved.Proofs == nil || saved.Waits == nil {
		return saved, errCopyBatchCheckpointVersion
	}
	raw, err := saved.encode()
	if err != nil || !bytes.Equal(raw, task.Checkpoint) {
		return saved, errCopyBatchCursor
	}
	for k, proof := range saved.Proofs {
		if proof == nil || proof.OwnerID != task.Owner || k != proof.MerchantID+"/"+proof.FamilyID || validateCopyBatchFamilyProof(*proof) != nil {
			return saved, ErrListingIdentity
		}
	}

	return saved, saved.validateCursor(task, pending, copyBatchWork{})
}

func (w copyBatchWork) validateCursor(task copyBatchCoordinatorTask, pending []copyBatchPending, previous copyBatchWork) error {
	p := w.Progress
	current := p.Prefix
	if current != nil {
		if current.OwnerID != task.Owner || (p.SelectedUP != "" && (!slices.Contains(current.MemberIDs, p.SelectedUP) || len(p.SelectedDigest) != 64)) ||
			!strings.HasPrefix(p.Parent, "CBT") || !listingID.MatchString(p.Parent) || p.AccessHash == [32]byte{} || p.MarketsHash == [32]byte{} {
			return ErrListingIdentity
		}
		prefix := *current
		if err := sealCopyBatchMappingCoverage(&prefix, false); err != nil {
			return err
		}
		if prefix.Digest != current.Digest {
			return ErrListingIdentity
		}
	}
	seen := 0
	found := current == nil
	for _, r := range pending {
		row, done := w.Rows[r.ordinal]
		if done {
			seen++
			if row.Merchant != r.merchant || row.Anchor.Selection != r.selection {
				return errCopyBatchCursor
			}
		}
		if prior, ok := previous.Rows[r.ordinal]; ok && (!done || !reflect.DeepEqual(prior, row)) {
			return errCopyBatchCursor
		}
		if previous.Progress.Prefix != nil && previous.Progress.Selection == r.selection && !done {
			old := previous.Progress.Prefix
			prior := previous.Progress
			prior.Prefix = current
			if current == nil || prior != p || old.MerchantID != current.MerchantID || old.FamilyID != current.FamilyID ||
				!old.ObservedAt.Equal(current.ObservedAt) || !slices.Equal(old.MemberIDs, current.MemberIDs) ||
				len(current.Mappings) < len(old.Mappings) || !reflect.DeepEqual(old.Mappings, current.Mappings[:len(old.Mappings)]) {
				return ErrListingIdentity
			}
		}
		if found {
			continue
		}
		if p.Selection == r.selection {
			if done || current.MerchantID != r.merchant {
				return errCopyBatchCursor
			}
			found = true
		} else if !done {
			waiting := false
			for _, wait := range w.Waits {
				if wait.Merchant == r.merchant && slices.Contains(wait.Ordinals, r.ordinal) {
					waiting = true
					break
				}
			}
			if !waiting {
				return errCopyBatchCursor
			}
		}
	}
	if !found || seen != len(w.Rows) {
		return errCopyBatchCursor
	}
	return nil
}

func (s *Service) saveCopyBatchWork(parent context.Context, task copyBatchCoordinatorTask, pending []copyBatchPending, w copyBatchWork, code string, delay time.Duration) error {
	return s.saveCopyBatchWorkWithCommit(parent, task, pending, w, code, delay, pgx.Tx.Commit)
}

func (s *Service) saveCopyBatchWorkWithCommit(parent context.Context, task copyBatchCoordinatorTask, pending []copyBatchPending, w copyBatchWork, code string, delay time.Duration, commit func(pgx.Tx, context.Context) error) error {
	ctx, cancel := copyWorkerLocalCleanupContext(parent, 5*time.Second)
	defer cancel()
	tx, err := s.beginCopyWorkerTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if copyWorkerEpochFromContext(ctx) != nil {
		if _, err := lockCopyWorkerBatchStores(ctx, tx, task.Owner, task.BatchID); err != nil {
			return err
		}
	}
	var ids []string
	partitions := map[string][]copyBatchPending{}
	incomplete := map[string]bool{}
	for _, r := range pending {
		ids = append(ids, r.selection.StoreID)
		partitions[r.merchant] = append(partitions[r.merchant], r)
		if _, done := w.Rows[r.ordinal]; !done {
			incomplete[r.merchant] = true
		}
	}
	stores, err := lockCopyBatchPartitionStores(ctx, tx, task.Owner, ids)
	if err != nil {
		return err
	}
	var sealed copyBatchPartitions
	var count int
	err = tx.QueryRow(ctx, `SELECT sealed_merchant_partitions,identity_evidence_bytes FROM app.meli_copy_batches
 WHERE owner_user_id=$1::uuid AND id=$2::uuid AND payload_digest=$3 AND plan_revision=$4
 AND state IN ('resolving','copying') AND cancelled_at IS NULL FOR UPDATE`, task.Owner, task.BatchID, task.PayloadDigest, task.PlanRevision).Scan(&sealed, &count)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCopyBatchCoordinatorLeaseLost
	}
	if err != nil {
		return err
	}
	for _, query := range []string{
		`SELECT id FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`,
		`SELECT id FROM app.meli_copy_tasks WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY id FOR UPDATE`,
	} {
		if _, err = tx.Exec(ctx, query, task.Owner, task.BatchID); err != nil {
			return err
		}
	}
	index := 0
	rejected := map[string][]int{}
	rows, err := tx.Query(ctx, `SELECT ordinal,COALESCE(merchant_id,''),state,store_id::text,site_id,logistic_type,item_id FROM app.meli_copy_batch_selections
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid ORDER BY ordinal FOR UPDATE`, task.Owner, task.BatchID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var sel copyBatchSelection
		var merchant, state string
		if err = rows.Scan(&n, &merchant, &state, &sel.StoreID, &sel.Site, &sel.Logistic, &sel.ItemID); err != nil {
			return err
		}
		if state == "pending_identity" {
			if index >= len(pending) || pending[index] != (copyBatchPending{sel, n, merchant}) {
				return errCopyBatchCursor
			}
			index++
		}
		if state == "rejected" {
			rejected[merchant] = append(rejected[merchant], n)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if index != len(pending) {
		return errCopyBatchCursor
	}
	before, err := copyBatchPersistedBytes(ctx, tx, task.Owner, task.BatchID)
	if err != nil {
		return err
	}
	if before != count {
		return errCopyBatchEvidenceCount
	}
	capacity := code == "batch_capacity_exceeded"
	if capacity {
		_, err = tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET state='needs_review',reason_code='batch_capacity_exceeded',updated_at=clock_timestamp()
  WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND state='pending_identity'`, task.Owner, task.BatchID)
		if err != nil {
			return err
		}
	} else {

		var previous copyBatchWork
		if len(task.Checkpoint) > 0 {
			previous, err = task.restoreCopyBatchWork(pending)
			if err != nil {
				return err
			}
		}
		if err = w.validateCursor(task, pending, previous); err != nil {
			return err
		}
		blocked := map[string]string{}
		for _, r := range pending {
			snapshot := stores[r.selection.StoreID]
			child, why := copyBatchSelectionChild(snapshot.marketsJSON, r.selection)
			observation, done := w.Rows[r.ordinal]
			if snapshot.sellerID != r.merchant || snapshot.status != "connected" || snapshot.marketsStatus != "verified" || why != "" ||
				snapshot.expires == nil || !snapshot.expires.After(time.Now()) || len(snapshot.accessCipher) == 0 ||
				(done && observation.Reason == "" && (observation.Anchor.MarketsHash != sha256.Sum256(snapshot.marketsJSON) || observation.Anchor.Child != child)) {
				blocked[r.merchant] = "authorization_changed"
				blocked[snapshot.sellerID] = "authorization_changed"
			} else if done && observation.Reason != "" {
				blocked[r.merchant] = observation.Reason
			}
		}
		for merchant, partition := range partitions {
			if incomplete[merchant] {
				continue
			}
			for _, existing := range sealed.Partitions {
				if existing.Merchant == merchant {
					return ErrListingIdentity
				}
			}
			if why := blocked[merchant]; why != "" {
				if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET state='needs_review',reason_code=$4,updated_at=clock_timestamp()
     WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND merchant_id=$3 AND state='pending_identity'`, task.Owner, task.BatchID, merchant, why); err != nil {
					return err
				}
			} else if err = releaseCopyBatchMerchant(ctx, tx, task, w, partition, rejected[merchant], &sealed); err != nil {
				return err
			}
			for _, r := range partition {
				delete(w.Rows, r.ordinal)
			}
			for k, p := range w.Proofs {
				if p.MerchantID == merchant {
					delete(w.Proofs, k)
				}
			}
		}
	}
	state := "resolved"
	var checkpoint []byte
	if capacity {
		state = "needs_review"
	} else if len(incomplete) > 0 {
		state = "retry_wait"
		if code == "" {
			var due time.Time
			for _, wait := range w.Waits {
				if due.IsZero() || wait.RetryDue.Before(due) {
					due = wait.RetryDue
				}
			}
			delay = time.Until(due)
			if due.IsZero() {
				code = "segment_pending"
			}
		}
		checkpoint, err = w.encode()
		if err != nil {
			return err
		}
		if len(checkpoint) > copyBatchMaxEvidenceBytes {
			return errCopyBatchCheckpointCapacity
		}
	} else {
		code = ""
	}
	// An ordinary segment yield uses only the fairness floor. Provider and
	// migration backoff are separate explicit delays; the elapsed time of the
	// finished step is not a reason to idle that same amount again.
	tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state=$5,checkpoint=$6,error_code=$7,
 failures=failures+CASE WHEN $7='transient' THEN 1 ELSE 0 END,
 lease_token=NULL,lease_until=NULL,updated_at=clock_timestamp(),
 next_due_at=GREATEST(next_due_at,clock_timestamp()+$8::float8*interval '1 second'),
 finished_at=CASE WHEN $5='retry_wait' THEN NULL ELSE clock_timestamp() END
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND id=$3::uuid AND task_kind='batch_resolve'
 AND lease_token=$4::uuid AND state='running' AND lease_until>clock_timestamp() AND settlement_reason IS NULL
 AND checkpoint IS NOT DISTINCT FROM $9::bytea AND attempts=$10`,
		task.Owner, task.BatchID, task.ID, task.Lease, state, checkpoint, code, max(delay, time.Second).Seconds(), task.Checkpoint, task.Attempts)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errCopyBatchCoordinatorLeaseLost
	}
	total, err := copyBatchPersistedBytes(ctx, tx, task.Owner, task.BatchID)
	if err != nil {
		return err
	}
	var active, completed int
	var covered bool
	if err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state='released'), count(*) FILTER (WHERE state='completed'),
 NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections s LEFT JOIN app.meli_copy_batch_groups g
 ON g.owner_user_id=s.owner_user_id AND g.batch_id=s.batch_id AND g.id=s.group_id
 WHERE s.owner_user_id=$1::uuid AND s.batch_id=$2::uuid AND g.state IS DISTINCT FROM 'completed')
 FROM app.meli_copy_batch_groups WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid`, task.Owner, task.BatchID).Scan(&active, &completed, &covered); err != nil {
		return err
	}
	if total+active*155 > copyBatchMaxEvidenceBytes {
		return errCopyBatchCheckpointCapacity
	}
	outcome := "needs_review"
	switch {
	case active > 0 || (state == "retry_wait" && len(sealed.Partitions) > 0):
		outcome = "copying"
	case state == "retry_wait":
		outcome = "resolving"
	case completed > 0 && covered:
		outcome = "completed"
	case completed > 0:
		outcome = "partial"
	}
	if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$3,state=$4,
 finished_at=CASE WHEN $4 IN ('resolving','copying') THEN NULL ELSE clock_timestamp() END,
 paused_at=CASE WHEN $4 IN ('resolving','copying') THEN paused_at ELSE NULL END,
 control_version=control_version+CASE WHEN $4 NOT IN ('resolving','copying') AND paused_at IS NOT NULL THEN 1 ELSE 0 END,
 updated_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, task.Owner, task.BatchID, total, outcome); err != nil {
		return err
	}
	if err = commit(tx, ctx); err != nil {
		readCtx, stop := copyWorkerCleanupContext(parent, 5*time.Second)
		defer stop()
		_ = tx.Rollback(readCtx)
		var saved bool
		readErr := s.db.QueryRow(readCtx, `SELECT EXISTS (SELECT 1 FROM app.meli_copy_tasks t
 JOIN app.meli_copy_batches b ON b.id=t.batch_id AND b.owner_user_id=t.owner_user_id
 WHERE t.id=$1::uuid AND t.owner_user_id=$2::uuid AND t.batch_id=$3::uuid AND t.task_kind='batch_resolve'
 AND t.state=$4 AND t.attempts=$5 AND t.checkpoint IS NOT DISTINCT FROM $6::bytea AND t.error_code=$7
 AND t.lease_token IS NULL AND t.lease_until IS NULL AND t.settlement_reason IS NULL
 AND b.identity_evidence_bytes=$8 AND b.state=$9 AND b.cancelled_at IS NULL
 AND b.payload_digest=$10 AND b.plan_revision=$11)`, task.ID, task.Owner, task.BatchID, state, task.Attempts, checkpoint, code, total, outcome, task.PayloadDigest, task.PlanRevision).Scan(&saved)
		if readErr != nil || !saved {
			return errors.Join(err, readErr)
		}
	}
	return nil
}

func releaseCopyBatchMerchant(ctx context.Context, tx pgx.Tx, task copyBatchCoordinatorTask, w copyBatchWork, partition []copyBatchPending, rejected []int, sealed *copyBatchPartitions) error {
	merchant := partition[0].merchant
	p := copyBatchPartition{Merchant: merchant, AuthorizationState: "active", Ordinals: slices.Clone(rejected)}
	var selections []copyBatchSelection
	var results []copyBatchResolution
	ordinals := map[copyBatchSelection]int{}
	anchors := map[int][]byte{}
	digests := map[int]string{}
	for _, r := range partition {
		observation := w.Rows[r.ordinal]
		candidate := observation.Anchor.Identity
		if candidate.Key.Model == "up" {
			proof := w.Proofs[merchant+"/"+candidate.Key.ID]
			if proof == nil {
				return ErrListingIdentity
			}
			candidate.FamilyProof = proof
			candidate.Mappings = copyBatchFamilyProofIdentityMappings(*proof)
		}
		raw, err := json.Marshal(observation.Anchor)
		if err != nil {
			return err
		}
		digest, _, err := copyBatchEvidenceDigest(raw)
		if err != nil {
			return err
		}
		anchors[r.ordinal], digests[r.ordinal] = raw, digest
		p.Ordinals = append(p.Ordinals, r.ordinal)
		selections = append(selections, r.selection)
		ordinals[r.selection] = r.ordinal
		results = append(results, copyBatchResolution{State: copyBatchResolved, Selection: r.selection, Merchant: merchant, Identity: &candidate,
			ObservedAt: observation.ObservedAt, AccessHash: observation.AccessHash, MarketsHash: observation.Anchor.MarketsHash})
	}
	plan, err := planCopyBatchWithFamilyProof(task.Owner, task.BatchID, selections, results)
	if err != nil {
		return err
	}
	slices.Sort(p.Ordinals)
	var evidence []string
	for _, n := range p.Ordinals {
		evidence = append(evidence, digests[n])
	}
	p.Digest = copyBatchPartitionDigest(p.Ordinals, evidence)
	sealed.Partitions = append(sealed.Partitions, p)
	if _, err = tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=jsonb_set(
 sealed_merchant_partitions,'{partitions}',(sealed_merchant_partitions->'partitions') || jsonb_build_array($3::jsonb))
 WHERE owner_user_id=$1::uuid AND id=$2::uuid`, task.Owner, task.BatchID, p); err != nil {
		return err
	}
	proofSet, proofErr := loadContinuationProofSet(ctx, tx, task.Owner, task.BatchID)
	if proofErr != nil && !errors.Is(proofErr, ErrCopyBatchContinuationBlocked) {
		return proofErr
	}
	for _, group := range plan.Groups {
		for _, sel := range group.Selections {
			a := w.Rows[ordinals[sel]].Anchor
			proof := w.Proofs[merchant+"/"+a.Identity.Key.ID]
			if err := errors.Join(proofErr, proofSet.check(a, proof)); err != nil {
				if !errors.Is(err, ErrCopyBatchContinuationBlocked) {
					return err
				}
				blockCopyBatchGroup(&group, "identity_conflict")
			}
		}
		key := group.Key.Source
		representative := ordinals[group.Representative]
		proof := w.Proofs[merchant+"/"+key.ID]
		var proofDigest string
		if proof != nil {
			proofDigest = proof.Digest
		}
		groupEvidence := copyBatchGroupEvidence{FamilyProof: proof}
		for _, selection := range group.Selections {
			ordinal := ordinals[selection]
			groupEvidence.Ordinals = append(groupEvidence.Ordinals, ordinal)
			groupEvidence.Digests = append(groupEvidence.Digests, digests[ordinal])
		}
		raw, err := json.Marshal(groupEvidence)
		if err != nil {
			return err
		}
		digest, _, err := copyBatchEvidenceDigest(raw)
		if err != nil {
			return err
		}
		groupState, selectionState, reason := "released", "grouped", ""
		if group.Blocked {
			groupState, selectionState, reason = "blocked", "needs_review", "identity_conflict"
		}
		var id string
		if err = tx.QueryRow(ctx, `INSERT INTO app.meli_copy_batch_groups(owner_user_id,batch_id,merchant_id,identity_model,identity_key,
   representative_ordinal,plan_revision,evidence_digest,planning_evidence_version,planning_identity_evidence,state,reason_code,finished_at)
   VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,1,$9::jsonb,$10,$11,CASE WHEN $10='blocked' THEN clock_timestamp() END) RETURNING id::text`,
			task.Owner, task.BatchID, merchant, key.Model, key.ID, representative, task.PlanRevision, digest, raw, groupState, reason).Scan(&id); err != nil {
			return err
		}
		if !group.Blocked {
			sel := group.Representative
			if _, err = tx.Exec(ctx, `INSERT INTO app.meli_copy_tasks(owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id,batch_group_id)
    VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5,$6,$7,$8,'batch_group_copy',$9::uuid,$2::uuid)`,
				task.Owner, id, sel.StoreID, merchant, w.Rows[representative].Anchor.Child, sel.Site, sel.Logistic, sel.ItemID, task.BatchID); err != nil {
				return err
			}
		}
		for _, n := range groupEvidence.Ordinals {
			r := w.Rows[n]
			tag, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET state=$4,reason_code=$5,group_id=$6::uuid,identity_model=$7,
    identity_key=$8,identity_evidence=$9::jsonb,evidence_version=1,evidence_digest=$10,family_proof_digest=NULLIF($11,''),
    access_hash=$12,markets_hash=$13,observed_at=$14,updated_at=clock_timestamp()
    WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=$3 AND state='pending_identity' AND merchant_id=$15`,
				task.Owner, task.BatchID, n, selectionState, reason, id, key.Model, key.ID, anchors[n], digests[n], proofDigest,
				hex.EncodeToString(r.AccessHash[:]), hex.EncodeToString(r.Anchor.MarketsHash[:]), r.ObservedAt, merchant)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return errCopyBatchCursor
			}
		}
	}
	return nil
}
