package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	importSegmentVersion  = 1
	importSegmentReads    = 4096
	importSegmentBytes    = 16 << 20
	importSegmentLifetime = 24 * time.Hour
	// Reserve GETs for rechecking the selected item, parent, UP, Family
	// and selected Legacy migration, before and after replay.
	importSegmentReserve          = 12
	importSegmentMinTokenLifetime = 90 * time.Second
)

var (
	ErrImportSelectionChanged  = errors.New("selected product or Family changed; restart source read")
	ErrImportCheckpointLimit   = errors.New("selected source checkpoint exceeds storage limit")
	ErrImportCheckpointExpired = errors.New("selected source checkpoint expired or incompatible")
)

type importSegmentRead struct {
	Path string
	Body json.RawMessage
}

// Private task-owned checkpoint. Never accept it from an HTTP client or
// persist it in OwnProduct. A future task writer must fence its updates.
// No access token, official permanent identity claims, or product ID.
type importSelectedCheckpoint struct {
	Version                             int
	Owner, Store, Merchant, Child, Item string
	Scope                               ListingScope
	Started, Expires, RetryUntil        time.Time
	AccessHash, MarketsHash             [32]byte
	Reads                               []importSegmentRead
}

func (p *importSelectedCheckpoint) matches(owner, store, item, child string, scope ListingScope, row tokenSnapshot, now time.Time) bool {
	return p.Version == importSegmentVersion && p.Owner == owner && p.Store == store &&
		p.Item == item && p.Child == child && p.Scope == scope && p.Merchant == row.sellerID &&
		!p.Started.IsZero() && !now.Before(p.Started) && now.Sub(p.Started) < importSegmentLifetime &&
		row.expires != nil && p.Expires.Equal(*row.expires) &&
		p.AccessHash == sha256.Sum256(row.accessCipher) && p.MarketsHash == sha256.Sum256(row.marketsJSON)
}

func (p *importSelectedCheckpoint) encode() ([]byte, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(raw) > importSegmentBytes {
		return nil, ErrImportCheckpointLimit
	}
	return raw, nil
}

func (p *importSelectedCheckpoint) body(path string) json.RawMessage {
	for _, read := range p.Reads {
		if read.Path == path {
			return read.Body
		}
	}
	return nil
}

func (p *importSelectedCheckpoint) getter(fresh importGetter, cursor *int) importGetter {
	return p.getterWithLimit(fresh, cursor, maxImportSourceCalls-importSegmentReserve)
}

func (p *importSelectedCheckpoint) getterWithLimit(fresh importGetter, cursor *int, limit int) importGetter {
	calls, size := 0, 0
	for _, read := range p.Reads {
		size += len(read.Path) + len(read.Body)
	}
	return func(path string, target any) error {
		if *cursor < len(p.Reads) {
			read := p.Reads[*cursor]
			if read.Path != path {
				return ErrImportSelectionChanged
			}
			*cursor++
			return json.Unmarshal(read.Body, target)
		}
		if len(p.Reads) >= importSegmentReads || size >= importSegmentBytes {
			return ErrImportCheckpointLimit
		}
		if calls >= limit {
			return ErrImportSourceBudgetExceeded
		}
		calls++
		var raw json.RawMessage
		if err := fresh(path, &raw); err != nil {
			return err
		}
		if size+len(path)+len(raw) > importSegmentBytes {
			return ErrImportCheckpointLimit
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return err
		}
		p.Reads = append(p.Reads, importSegmentRead{Path: path, Body: raw})
		size += len(path) + len(raw)
		*cursor++
		return nil
	}
}

type importSegmentFamily struct {
	ID      json.Number `json:"family_id"`
	Seller  json.Number `json:"user_id"`
	Members []string    `json:"user_products_ids"`
}

func sameImportSegmentItem(a, b ImportSourceItem) bool {
	return a.ID == b.ID && a.Site == b.Site && a.Seller == b.Seller && a.Logistic == b.Logistic &&
		a.Global == b.Global && a.Parent == b.Parent && a.UP == b.UP && a.Siteless == b.Siteless &&
		a.Family == b.Family && a.SiteFamily == b.SiteFamily && a.Status == b.Status &&
		importUPHint(a) == importUPHint(b)
}

// Freshly compare the selected entry and its authoritative membership anchor.
// This is a bounded observational snapshot, NOT remote atomic consistency.
// Other member details may change after collection; no global identity proof
// or unrelated merchant roots are involved.
func (p *importSelectedCheckpoint) verifyAnchors(fresh importGetter) error {
	selectedPath := "/marketplace/items/" + p.Item + "?include_attributes=all"
	raw := p.body(selectedPath)
	if len(raw) == 0 {
		return nil
	}
	var old, current ImportSourceItem
	if json.Unmarshal(raw, &old) != nil {
		return ErrImportCheckpointExpired
	}
	if err := fresh(selectedPath, &current); err != nil {
		return err
	}
	if !sameImportSegmentItem(old, current) || current.ID != p.Item ||
		current.Site != p.Scope.Site || current.Logistic != p.Scope.Logistic || current.Seller.String() != p.Child {
		return ErrImportSelectionChanged
	}
	parentID, err := importParent(current)
	if err != nil {
		return ErrImportSelectionChanged
	}
	parentPath := "/marketplace/items/" + parentID + "?include_attributes=all"
	var parent ImportSourceItem
	if raw := p.body(parentPath); len(raw) != 0 {
		var previous ImportSourceItem
		if json.Unmarshal(raw, &previous) != nil {
			return ErrImportCheckpointExpired
		}
		if err := fresh(parentPath, &parent); err != nil {
			return err
		}
		if !sameImportSegmentItem(previous, parent) || parent.ID != parentID ||
			parent.Site != "CBT" || parent.Seller.String() != p.Merchant {
			return ErrImportSelectionChanged
		}
		// Legacy variation membership is also a selected-product anchor.
		// Compare IDs (not mutable price or stock); distinguish absent/null
		// from an explicit empty list.
		if !importUPHint(previous) && !sameImportSegmentVariations(previous.Variations, parent.Variations) {
			return ErrImportSelectionChanged
		}
		// Parent links are identity evidence, not a title/price comparison.
		a, b := slices.Clone(previous.Markets), slices.Clone(parent.Markets)
		sortLinks := func(v []importLink) {
			slices.SortFunc(v, func(a, b importLink) int { return strings.Compare(a.Item, b.Item) })
		}
		sortLinks(a)
		sortLinks(b)
		if (a == nil) != (b == nil) || !slices.Equal(a, b) {
			return ErrImportSelectionChanged
		}
	}
	migrationPath := "/marketplace/items/" + parentID + "/migration_live_listing"
	if raw := p.body(migrationPath); len(raw) != 0 {
		var previous, current ImportSourceMigration
		if json.Unmarshal(raw, &previous) != nil {
			return ErrImportCheckpointExpired
		}
		if err := fresh(migrationPath, &current); err != nil {
			return err
		}
		sortMigration := func(v *ImportSourceMigration) {
			slices.SortFunc(v.Variants, func(a, b ImportMigratedVariant) int {
				return strings.Compare(a.Variation.String(), b.Variation.String())
			})
		}
		sortMigration(&previous)
		sortMigration(&current)
		a, _ := json.Marshal(previous)
		b, _ := json.Marshal(current)
		if !bytes.Equal(a, b) {
			return ErrImportSelectionChanged
		}
	}
	// Recheck the selected siteless UP even if the site item omits the
	// Family hint. A member moving to a different Family invalidates replay.
	siteless := current.Siteless
	if siteless == "" {
		siteless = parent.Siteless
	}
	if siteless == "" {
		for _, link := range parent.Markets {
			if link.Item == p.Item {
				siteless = link.Siteless
				break
			}
		}
	}
	if siteless != "" {
		path := "/user-products/" + siteless
		if raw := p.body(path); len(raw) != 0 {
			var previous, freshUP ImportSourceUP
			if json.Unmarshal(raw, &previous) != nil {
				return ErrImportCheckpointExpired
			}
			if err := fresh(path, &freshUP); err != nil {
				return err
			}
			if previous.ID != freshUP.ID || previous.Seller != freshUP.Seller ||
				previous.Family != freshUP.Family || freshUP.ID != siteless || freshUP.Seller.String() != p.Merchant {
				return ErrImportSelectionChanged
			}
		}
	}
	// The existing reader can reach one current Family via the direct UP
	// entry or the selected Legacy root's migration. Never scan other roots.
	familyCount := 0
	for _, read := range p.Reads {
		if !strings.HasPrefix(read.Path, "/sites/CBT/user-products-families/") {
			continue
		}
		familyCount++
		if familyCount > 1 {
			return ErrImportSelectionChanged
		}
		var previous, current importSegmentFamily
		if json.Unmarshal(read.Body, &previous) != nil {
			return ErrImportCheckpointExpired
		}
		if err := fresh(read.Path, &current); err != nil {
			return err
		}
		slices.Sort(previous.Members)
		slices.Sort(current.Members)
		if previous.ID != current.ID || current.Seller.String() != p.Merchant ||
			previous.Seller != current.Seller || !slices.Equal(previous.Members, current.Members) {
			return ErrImportSelectionChanged
		}
	}
	return nil
}

func sameImportSegmentVariations(a, b json.RawMessage) bool {
	type variation struct {
		ID json.Number `json:"id"`
	}
	var old, current []variation
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	if json.Unmarshal(a, &old) != nil || json.Unmarshal(b, &current) != nil {
		return false
	}
	if (old == nil) != (current == nil) {
		return false
	}
	sortIDs := func(rows []variation) {
		slices.SortFunc(rows, func(a, b variation) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	}
	sortIDs(old)
	sortIDs(current)
	return slices.Equal(old, current)
}

func importSegmentRetryable(err error) bool {
	var remote ListingPlatformError
	return errors.Is(err, ErrImportSourceBudgetExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrListingTransport) ||
		(errors.As(err, &remote) && (int(remote) == http.StatusTooManyRequests || int(remote) >= 500))
}

// Read one bounded pass. A checkpoint is returned only for resumable errors;
// the source remains zero until all members and final anchors are verified.
func (s *Service) readSelectedImportSegment(ctx context.Context, owner, store string, scope ListingScope, item string, checkpoint []byte) (ImportSource, []byte, error) {
	ctx = withStoreOperationScope(ctx, owner, store, false)
	ctx, cancel := copyWorkerReadContext(ctx, time.Now().Add(copyWorkerReadLimit), context.DeadlineExceeded)
	defer cancel()
	row, child, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return ImportSource{}, nil, err
	}
	if scope.Site == "CBT" || scope.Logistic == "" || row.marketsStatus != "verified" {
		return ImportSource{}, nil, ErrSiteNotAuthorized
	}
	now := time.Now()
	if row.expires == nil || !row.expires.After(now.Add(importSegmentMinTokenLifetime)) {
		return ImportSource{}, nil, ErrListingTokenExpired
	}
	p := importSelectedCheckpoint{Version: importSegmentVersion, Owner: owner, Store: store, Merchant: row.sellerID,
		Child: child, Item: item, Scope: scope, Started: now, Expires: *row.expires,
		AccessHash: sha256.Sum256(row.accessCipher), MarketsHash: sha256.Sum256(row.marketsJSON)}
	resuming := len(checkpoint) != 0
	if resuming {
		var restored importSelectedCheckpoint
		if len(checkpoint) > importSegmentBytes || json.Unmarshal(checkpoint, &restored) != nil ||
			len(restored.Reads) > importSegmentReads || !restored.matches(owner, store, item, child, scope, row, now) {
			return ImportSource{}, nil, ErrImportCheckpointExpired
		}
		p = restored
		if p.RetryUntil.After(now) {
			return ImportSource{}, checkpoint, ListingPlatformError(http.StatusTooManyRequests)
		}
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return ImportSource{}, nil, err
	}
	ctx, err = s.bindCopyWorkerSingle(ctx, owner, store, scope, item, child, row)
	if err != nil {
		return ImportSource{}, nil, err
	}
	fresh := retryIncompleteImportItem(s.importSourceGetterWithRetry(ctx, auth.AccessToken, &p.RetryUntil))
	retry := func(err error) (ImportSource, []byte, error) {
		if !importSegmentRetryable(err) {
			return ImportSource{}, nil, err
		}
		next, encodeErr := p.encode()
		if encodeErr != nil {
			return ImportSource{}, nil, encodeErr
		}
		return ImportSource{}, next, err
	}
	if resuming {
		if err := p.verifyAnchors(fresh); err != nil {
			return retry(err)
		}
	}
	cursor := 0
	source, err := readImportSource(owner, row.sellerID, auth.Markets, scope, child, item, p.getter(fresh, &cursor))
	if err != nil {
		return retry(err)
	}
	if cursor != len(p.Reads) {
		return ImportSource{}, nil, ErrImportSelectionChanged
	}
	if err := p.verifyAnchors(fresh); err != nil {
		return retry(err)
	}
	current, seller, err := s.listingScope(ctx, owner, store, scope)
	if err != nil {
		return retry(err)
	}
	if !p.matches(owner, store, item, seller, scope, current, time.Now()) {
		return ImportSource{}, nil, ErrListingAuthorizationChanged
	}
	return source, nil, nil
}
