package meli

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrImportIdentityConflict = errors.New("import identities resolve to conflicting products or variants")
	ErrImportHistoryRequired  = errors.New("complete current Legacy reconciliation required")
)

var (
	importIdentityNumber = regexp.MustCompile(`^[0-9]{1,30}$`)
	importSiteUPID       = regexp.MustCompile(`^[A-Z]{3}U[0-9]{1,30}$`)
)

type importIdentityClaim struct {
	kind, value, up string
}

// A check is internal evidence, not a user-supplied flag. Phase 2B must
// produce it from a fresh official read for each unresolved historical root.
// A nil migrated source is valid ONLY with explicit notStarted evidence.
// Phase 2A checks membership of the local unresolved-root set, not the
// observation time or authorization snapshot of the official evidence.
type importLegacyCheck struct {
	notStarted bool
	migrated   *ImportSource
}

type importIdentityResult struct {
	productID string
	created   bool
}

// The read phase snapshots the unresolved Legacy roots before doing official
// GETs, outside a transaction. The write phase must compare the exact set
// under the merchant lock. Resolved roots already have a verified Family key.
func unresolvedImportRoots(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, owner, merchant string) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT l.identity_value FROM app.meli_import_identities l
 WHERE l.owner_user_id=$1::uuid AND l.merchant_id=$2 AND l.identity_kind='legacy'
 AND NOT EXISTS (SELECT 1 FROM app.meli_import_identities f
 WHERE f.owner_user_id=l.owner_user_id AND f.merchant_id=l.merchant_id
 AND f.own_product_id=l.own_product_id AND f.identity_kind='family')
 ORDER BY l.identity_value`, owner, merchant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var roots []string
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			return nil, err
		}
		roots = append(roots, root)
	}
	return roots, rows.Err()
}

func importSourceClaims(source ImportSource) ([]importIdentityClaim, error) {
	var claims []importIdentityClaim
	seen := map[[2]string]string{}
	add := func(kind, value, up string) error {
		key := [2]string{kind, value}
		if previous, exists := seen[key]; exists {
			if previous != up {
				return ErrImportIdentityConflict
			}
			return nil
		}
		seen[key] = up
		claims = append(claims, importIdentityClaim{kind, value, up})
		return nil
	}
	addAlias := func(a ImportSourceAlias, up string) error {
		id := a.Item.ID
		if !listingID.MatchString(id) || len(a.Item.Site) != 3 ||
			a.Item.Site == "CBT" || !strings.HasPrefix(id, a.Item.Site) {
			return ErrImportSourceIncomplete
		}
		if err := add("site_item", id, up); err != nil {
			return err
		}
		if up != "" {
			if !importSiteUPID.MatchString(a.Item.UP) || !strings.HasPrefix(a.Item.UP, a.Item.Site+"U") {
				return ErrImportSourceIncomplete
			}
			return add("site_up", a.Item.UP, up)
		}
		return nil
	}
	if !validUUID(source.Key.Owner) || !importIdentityNumber.MatchString(source.Key.Merchant) {
		return nil, ErrImportSourceIncomplete
	}
	switch source.Key.Model {
	case "legacy":
		if source.Legacy == nil || source.Legacy.ID != source.Key.ID ||
			!strings.HasPrefix(source.Key.ID, "CBT") || !listingID.MatchString(source.Key.ID) ||
			source.Legacy.Seller.String() != source.Key.Merchant || len(source.Aliases) == 0 ||
			source.Migration != nil || len(source.Variants) != 0 {
			return nil, ErrImportSourceIncomplete
		}
		if err := add("legacy", source.Key.ID, ""); err != nil {
			return nil, err
		}
		for _, alias := range source.Aliases {
			if err := addAlias(alias, ""); err != nil {
				return nil, err
			}
		}
	case "up":
		if !source.RequiresLegacyReconciliation || !importIdentityNumber.MatchString(source.Key.ID) ||
			len(source.Variants) == 0 || len(source.Variants) > 100 || source.Legacy != nil || len(source.Aliases) != 0 {
			return nil, ErrImportSourceIncomplete
		}
		if err := add("family", source.Key.ID, ""); err != nil {
			return nil, err
		}
		for _, v := range source.Variants {
			if !importUPID.MatchString(v.UP.ID) || v.UP.Family.String() != source.Key.ID ||
				v.UP.Seller.String() != source.Key.Merchant || len(v.Parents) == 0 || len(v.Aliases) == 0 {
				return nil, ErrImportSourceIncomplete
			}
			// Unlike add(), which safely deduplicates repeated evidence for one
			// identity, two distinct variants must never share a Siteless UP ID.
			if _, exists := seen[[2]string{"siteless", v.UP.ID}]; exists {
				return nil, ErrImportIdentityConflict
			}
			if err := add("siteless", v.UP.ID, v.UP.ID); err != nil {
				return nil, err
			}
			for _, parent := range v.Parents {
				if !listingID.MatchString(parent.ID) || !strings.HasPrefix(parent.ID, "CBT") ||
					parent.Seller.String() != source.Key.Merchant {
					return nil, ErrImportSourceIncomplete
				}
				if err := add("cbt_parent", parent.ID, v.UP.ID); err != nil {
					return nil, err
				}
			}
			for _, alias := range v.Aliases {
				if err := addAlias(alias, v.UP.ID); err != nil {
					return nil, err
				}
			}
		}
	default:
		return nil, ErrImportSourceIncomplete
	}
	return claims, nil
}

// Only accept phase-1 completed-migration evidence, not a matching title or
// a caller-provided Family string. Every old mapping must still be represented
// in the candidate's current verified variants and parent identities.
func importMigrationMatches(source ImportSource, migration *ImportSourceMigration) bool {
	if migration == nil || source.Key.Model != "up" || migration.Site != "CBT" ||
		!listingID.MatchString(migration.LegacyParent) || !strings.HasPrefix(migration.LegacyParent, "CBT") ||
		len(migration.Variants) < 2 || len(migration.Variants) > 100 {
		return false
	}
	for _, raw := range []json.RawMessage{migration.Completed, migration.Activated} {
		var completed *time.Time
		if json.Unmarshal(raw, &completed) != nil || completed == nil || completed.IsZero() {
			return false
		}
	}
	seenOld, seenUP, seenParent := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, v := range migration.Variants {
		old := v.Variation.String()
		if !importIdentityNumber.MatchString(old) || seenOld[old] || seenUP[v.UP] || seenParent[v.Parent] ||
			v.Status != "completed" || v.Completed == nil || v.Completed.IsZero() || v.Parent == migration.LegacyParent {
			return false
		}
		found := false
		for _, current := range source.Variants {
			if current.UP.ID != v.UP {
				continue
			}
			for _, parent := range current.Parents {
				if parent.ID == v.Parent {
					found = true
				}
			}
		}
		if !found {
			return false
		}
		seenOld[old], seenUP[v.UP], seenParent[v.Parent] = true, true, true
	}
	return true
}

// mergeImportFamilyEvidence compares complete Siteless membership and shared
// alias ownership across reads of the same Family. Nonoverlapping aliases may
// represent different authorized sites. Remember them for subsequent comparisons
// so two historical reads cannot disagree on an alias absent from the main read.
func mergeImportFamilyEvidence(known map[[2]string]string, incoming []importIdentityClaim) bool {
	members := 0
	for key := range known {
		if key[0] == "siteless" {
			members++
		}
	}
	count := 0
	for _, claim := range incoming {
		key := [2]string{claim.kind, claim.value}
		previous, exists := known[key]
		if exists && previous != claim.up {
			return false
		}
		if claim.kind == "siteless" {
			if !exists {
				return false
			}
			count++
		}
	}
	if count != members {
		return false
	}
	for _, claim := range incoming {
		known[[2]string{claim.kind, claim.value}] = claim.up
	}
	return true
}

func importIdentityClaimsFromMap(identities map[[2]string]string) []importIdentityClaim {
	keys := make([][2]string, 0, len(identities))
	for key := range identities {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	claims := make([]importIdentityClaim, 0, len(keys))
	for _, key := range keys {
		claims = append(claims, importIdentityClaim{kind: key[0], value: key[1], up: identities[key]})
	}
	return claims
}

func importOtherFamilyEvidenceConflicts(current map[[2]string]string, historical map[string]map[[2]string]string) bool {
	owners := make(map[[2]string]string)
	for family, identities := range historical {
		for key := range identities {
			if _, overlaps := current[key]; overlaps {
				return true
			}
			if previous, exists := owners[key]; exists && previous != family {
				return true
			}
			owners[key] = family
		}
	}
	return false
}

// commitImportIdentityChecked is an internal transaction boundary, not an import
// endpoint. The caller in a later phase must perform authoritative readback,
// asset verification and conversion, and provide a transaction-local insert.
// The factory is never invoked for an already imported product. It must
// insert the reserved product ID, not select an existing product. It is
// trusted internal code: no remote calls, other product edits or transaction
// control. Any failure rolls back the insertion and all identity claims.
func (s *Service) commitImportIdentityChecked(ctx context.Context, owner, store string, source ImportSource, checks map[string]importLegacyCheck,
	create func(context.Context, pgx.Tx, string) error, verify func(tokenSnapshot) error,
) (importIdentityResult, error) {
	if verify == nil {
		return importIdentityResult{}, ErrImportHistoryRequired
	}
	if source.Key.Owner != owner || !validUUID(store) {
		return importIdentityResult{}, ErrStoreNotFound
	}
	claims, err := importSourceClaims(source)
	if err != nil {
		return importIdentityResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return importIdentityResult{}, err
	}
	defer tx.Rollback(ctx)
	// Global lock order for shared store/product operations is store -> product.
	// Keep the merchant row first before touching product or identity rows.
	// The seller is globally unique; no network calls under this row lock.
	var row tokenSnapshot
	err = tx.QueryRow(ctx, `SELECT seller_id,status,access_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status
 FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND status='connected'
 AND marketplaces_status='verified' AND access_token_expires_at > clock_timestamp()
 FOR UPDATE`, store, owner).Scan(&row.sellerID, &row.status, &row.accessCipher, &row.expires, &row.marketsJSON, &row.marketsStatus)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.sellerID != source.Key.Merchant) {
		return importIdentityResult{}, ErrStoreNotFound
	}
	if err != nil {
		return importIdentityResult{}, err
	}
	if err := verify(row); err != nil {
		return importIdentityResult{}, err
	}
	merchant := row.sellerID

	evidence := map[string]*ImportSourceMigration{}
	if source.Key.Model == "up" {
		known := make(map[[2]string]string, len(claims))
		for _, claim := range claims {
			known[[2]string{claim.kind, claim.value}] = claim.up
		}
		otherFamilyEvidence := make(map[string]map[[2]string]string)
		roots, err := unresolvedImportRoots(ctx, tx, owner, merchant)
		if err != nil {
			return importIdentityResult{}, err
		}
		if len(roots) != len(checks) {
			return importIdentityResult{}, ErrImportHistoryRequired
		}
		for _, root := range roots {
			check, ok := checks[root]
			if !ok || check.notStarted == (check.migrated != nil) {
				return importIdentityResult{}, ErrImportHistoryRequired
			}
			if check.notStarted {
				if source.Migration != nil && source.Migration.LegacyParent == root {
					return importIdentityResult{}, ErrImportHistoryRequired
				}
				continue
			}
			old := *check.migrated
			if old.Key.Owner != owner || old.Key.Merchant != merchant || old.Migration == nil ||
				old.Migration.LegacyParent != root || !importMigrationMatches(old, old.Migration) {
				return importIdentityResult{}, ErrImportHistoryRequired
			}
			oldClaims, err := importSourceClaims(old)
			if err != nil {
				return importIdentityResult{}, err
			}
			if old.Key == source.Key {
				if !importMigrationMatches(source, old.Migration) || !mergeImportFamilyEvidence(known, oldClaims) {
					return importIdentityResult{}, ErrImportHistoryRequired
				}
				evidence[root] = old.Migration
			} else {
				// Keep different-Family evidence separate until every root has
				// been read. Comparing during iteration is order-dependent: a
				// later same-Family read may contribute an alias claimed here.
				foreign, exists := otherFamilyEvidence[old.Key.ID]
				if !exists {
					foreign = make(map[[2]string]string, len(oldClaims))
					otherFamilyEvidence[old.Key.ID] = foreign
				} else if !mergeImportFamilyEvidence(foreign, oldClaims) {
					return importIdentityResult{}, ErrImportHistoryRequired
				}
				if !exists {
					for _, previous := range oldClaims {
						foreign[[2]string{previous.kind, previous.value}] = previous.up
					}
				}
			}
		}
		if importOtherFamilyEvidenceConflicts(known, otherFamilyEvidence) {
			return importIdentityResult{}, ErrImportHistoryRequired
		}
		if source.Migration != nil {
			if !importMigrationMatches(source, source.Migration) {
				return importIdentityResult{}, ErrImportHistoryRequired
			}
			if check, exists := checks[source.Migration.LegacyParent]; exists &&
				(check.notStarted || check.migrated == nil || check.migrated.Key != source.Key) {
				return importIdentityResult{}, ErrImportHistoryRequired
			}
			if previous := evidence[source.Migration.LegacyParent]; previous != nil {
				// Both reads must agree on the old-variation to new-UP mapping.
				for _, v := range source.Migration.Variants {
					found := false
					for _, p := range previous.Variants {
						if p.Variation == v.Variation && p.Parent == v.Parent && p.UP == v.UP {
							found = true
						}
					}
					if !found || len(previous.Variants) != len(source.Migration.Variants) {
						return importIdentityResult{}, ErrImportHistoryRequired
					}
				}
			}
			evidence[source.Migration.LegacyParent] = source.Migration
		}
		for root := range evidence {
			key := [2]string{"legacy", root}
			if previous, exists := known[key]; exists && previous != "" {
				return importIdentityResult{}, ErrImportIdentityConflict
			}
			known[key] = ""
		}
		// All subsequent DB conflict checks and UPSERTs must use the complete
		// identity set reconciled from the current and historical reads.
		claims = importIdentityClaimsFromMap(known)
	} else if len(checks) != 0 {
		return importIdentityResult{}, ErrImportHistoryRequired
	}

	productID := ""
	canonicalMatched := false
	migrationMatched := false
	for _, claim := range claims {
		// A CBT root cannot silently change from Legacy to UP (or vice versa)
		// without the official historical mapping. The two kinds share the
		// platform CBT item namespace, even though their roles are distinct.
		if claim.kind == "legacy" || claim.kind == "cbt_parent" {
			otherKind := "legacy"
			if claim.kind == "legacy" {
				otherKind = "cbt_parent"
			}
			var other bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_import_identities
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND identity_kind=$3 AND identity_value=$4)`,
				owner, merchant, otherKind, claim.value).Scan(&other); err != nil {
				return importIdentityResult{}, err
			}
			if other {
				return importIdentityResult{}, ErrImportIdentityConflict
			}
		}
		var existing, up string
		err := tx.QueryRow(ctx, `SELECT own_product_id::text,siteless_up_id
 FROM app.meli_import_identities
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND identity_kind=$3 AND identity_value=$4`,
			owner, merchant, claim.kind, claim.value).Scan(&existing, &up)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return importIdentityResult{}, err
		}
		if up != claim.up || (productID != "" && productID != existing) {
			return importIdentityResult{}, ErrImportIdentityConflict
		}
		productID = existing
		if claim.kind == "family" || (source.Key.Model == "legacy" && claim.kind == "legacy") {
			canonicalMatched = true
		}
		if source.Key.Model == "up" && claim.kind == "legacy" && evidence[claim.value] != nil {
			migrationMatched = true
		}
	}
	// An alias alone is not permission to promote an unrelated canonical
	// identity. Require a matching canonical key or verified migration.
	if productID != "" && !canonicalMatched && !migrationMatched {
		return importIdentityResult{}, ErrImportIdentityConflict
	}
	created := false
	if productID == "" {
		if create == nil {
			return importIdentityResult{}, ErrImportSourceIncomplete
		}
		// The transaction owns allocation of the ID. The factory cannot
		// substitute an existing product, even one owned by this user.
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&productID); err != nil {
			return importIdentityResult{}, err
		}
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.own_products WHERE id=$1::uuid)`, productID).Scan(&exists); err != nil {
			return importIdentityResult{}, err
		}
		if exists {
			return importIdentityResult{}, ErrImportIdentityConflict
		}
		if err := create(ctx, tx, productID); err != nil {
			return importIdentityResult{}, err
		}
		created = true
	}
	// Lock the owned product against deletion, and do not alter its fields,
	// timestamps, revision or source_product_id on a repeat import.
	var locked string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.own_products
 WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR KEY SHARE`, productID, owner).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return importIdentityResult{}, ErrImportIdentityConflict
	}
	if err != nil {
		return importIdentityResult{}, err
	}
	if source.Key.Model == "up" {
		var other bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_import_identities
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND own_product_id=$3::uuid
 AND identity_kind='family' AND identity_value<>$4)`, owner, merchant, productID, source.Key.ID).Scan(&other); err != nil {
			return importIdentityResult{}, err
		}
		if other {
			return importIdentityResult{}, ErrImportIdentityConflict
		}
	}
	for _, claim := range claims {
		var proof any
		if e := evidence[claim.value]; claim.kind == "legacy" && e != nil {
			raw, err := json.Marshal(e)
			if err != nil {
				return importIdentityResult{}, err
			}
			proof = string(raw)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO app.meli_import_identities AS i
 (owner_user_id,merchant_id,identity_kind,identity_value,own_product_id,siteless_up_id,migration_evidence)
 VALUES ($1::uuid,$2,$3,$4,$5::uuid,$6,$7::jsonb)
 ON CONFLICT (owner_user_id,merchant_id,identity_kind,identity_value) DO UPDATE
 SET migration_evidence=COALESCE(i.migration_evidence,EXCLUDED.migration_evidence)
 WHERE i.own_product_id=EXCLUDED.own_product_id AND i.siteless_up_id=EXCLUDED.siteless_up_id
 AND (i.migration_evidence IS NULL OR EXCLUDED.migration_evidence IS NULL
      OR i.migration_evidence=EXCLUDED.migration_evidence)`,
			owner, merchant, claim.kind, claim.value, productID, claim.up, proof)
		if err != nil {
			return importIdentityResult{}, normalizeImportClaimError(err)
		}
		if tag.RowsAffected() != 1 {
			return importIdentityResult{}, ErrImportIdentityConflict
		}
	}
	// Recheck observation age immediately before commit; the store row remains
	// locked, so the authorization snapshot cannot change during these writes.
	if err := verify(row); err != nil {
		return importIdentityResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return importIdentityResult{}, normalizeImportClaimError(err)
	}
	return importIdentityResult{productID, created}, nil
}

func normalizeImportClaimError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "meli_import_cbt_root_idx" &&
		pgErr.SchemaName == "app" && pgErr.TableName == "meli_import_identities" {
		return ErrImportIdentityConflict
	}
	return err
}
