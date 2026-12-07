package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

const (
	maxImportCheckpointReads = 4096
	maxImportCheckpointBytes = 16 << 20
	importCheckpointLifetime = 24 * time.Hour
)

var (
	errImportCheckpointChanged = errors.New("import read checkpoint no longer matches source")
	errImportCheckpointLimit   = errors.New("import read checkpoint storage budget exceeded")
)

type importCheckpointRead struct {
	Path string
	Body json.RawMessage
}

// Never expose this transcript through an API. It contains provider GET
// responses, but not credentials. It is bound to one queue lease's identity,
// selected scope and current authorization, and retains its original age.
type importRootCheckpoint struct {
	Started    time.Time
	AccessHash [32]byte
	MarketHash [32]byte
	Expires    time.Time
	Scope      ListingScope
	Reads      []importCheckpointRead
	cursor     int
	bytes      int
	replayed   bool
}

func newImportRootCheckpoint(row tokenSnapshot, scope ListingScope, started time.Time) *importRootCheckpoint {
	return &importRootCheckpoint{Started: started, AccessHash: sha256.Sum256(row.accessCipher),
		MarketHash: sha256.Sum256(row.marketsJSON), Expires: *row.expires, Scope: scope}
}

func (p *importRootCheckpoint) matches(row tokenSnapshot, scope ListingScope, now time.Time) bool {
	return !p.Started.IsZero() && !now.Before(p.Started) && now.Sub(p.Started) < importCheckpointLifetime &&
		row.expires != nil && row.expires.Equal(p.Expires) && p.Expires.After(now) &&
		p.AccessHash == sha256.Sum256(row.accessCipher) && p.MarketHash == sha256.Sum256(row.marketsJSON) && p.Scope == scope
}

func (p *importRootCheckpoint) getter(fresh importGetter) importGetter {
	return func(path string, target any) error {
		if p.cursor < len(p.Reads) {
			entry := p.Reads[p.cursor]
			if entry.Path != path {
				return errImportCheckpointChanged
			}
			p.cursor++
			p.replayed = true
			return json.Unmarshal(entry.Body, target)
		}
		if len(p.Reads) >= maxImportCheckpointReads {
			return errImportCheckpointLimit
		}
		var raw json.RawMessage
		if err := fresh(path, &raw); err != nil {
			return err
		}
		if p.bytes+len(raw)+len(path) > maxImportCheckpointBytes {
			return errImportCheckpointLimit
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return err
		}
		p.Reads = append(p.Reads, importCheckpointRead{Path: path, Body: raw})
		p.bytes += len(raw) + len(path)
		p.cursor++
		return nil
	}
}

func (p *importRootCheckpoint) verifyCompletion(source ImportSource, parent ImportSourceItem, fresh importGetter) error {
	if p.cursor != len(p.Reads) || source.Migration == nil {
		return errImportCheckpointChanged
	}
	var family struct {
		ID      json.Number `json:"family_id"`
		Seller  json.Number `json:"user_id"`
		Members []string    `json:"user_products_ids"`
	}
	if err := fresh("/sites/CBT/user-products-families/"+source.Key.ID, &family); err != nil {
		return err
	}
	members := make([]string, 0, len(source.Variants))
	for _, variant := range source.Variants {
		members = append(members, variant.UP.ID)
	}
	slices.Sort(members)
	slices.Sort(family.Members)
	if family.ID.String() != source.Key.ID || family.Seller.String() != source.Key.Merchant ||
		!slices.Equal(members, family.Members) {
		return errImportCheckpointChanged
	}
	var currentParent ImportSourceItem
	if err := fresh("/marketplace/items/"+parent.ID+"?include_attributes=all", &currentParent); err != nil {
		return err
	}
	if currentParent.ID != parent.ID || currentParent.Site != "CBT" || currentParent.Seller != parent.Seller {
		return errImportCheckpointChanged
	}
	migration, err := readImportMigration(currentParent, fresh)
	if err != nil {
		return err
	}
	old, err := json.Marshal(source.Migration)
	if err != nil {
		return err
	}
	current, err := json.Marshal(migration)
	if err != nil {
		return err
	}
	if !bytes.Equal(old, current) {
		return errImportCheckpointChanged
	}
	return nil
}

func isImportRootRateLimited(err error) bool {
	var rate importRootRateLimit
	return errors.As(err, &rate)
}

func (s *Service) loadImportRootCheckpoint(ctx context.Context, lease importRootLease, row tokenSnapshot, scope ListingScope) (*importRootCheckpoint, error) {
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT read_checkpoint FROM app.meli_import_root_checks
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id=$3 AND lease_generation=$4
 AND state='checking' AND lease_until>clock_timestamp() AND queue_id=$5::uuid`,
		lease.owner, lease.merchant, lease.root, lease.generation, lease.queueID).Scan(&raw)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var p importRootCheckpoint
	if len(raw) > 2*maxImportCheckpointBytes || json.Unmarshal(raw, &p) != nil || !p.matches(row, scope, time.Now()) ||
		len(p.Reads) > maxImportCheckpointReads {
		return nil, s.clearImportRootCheckpoint(ctx, lease)
	}
	for _, r := range p.Reads {
		p.bytes += len(r.Path) + len(r.Body)
	}
	if p.bytes > maxImportCheckpointBytes {
		return nil, s.clearImportRootCheckpoint(ctx, lease)
	}
	return &p, nil
}

func (s *Service) saveImportRootCheckpoint(ctx context.Context, lease importRootLease, p *importRootCheckpoint) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(raw) > 2*maxImportCheckpointBytes {
		return errImportCheckpointLimit
	}
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_import_root_checks SET read_checkpoint=$6::jsonb,checkpoint_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id=$3 AND lease_generation=$4
 AND state='checking' AND lease_until>clock_timestamp() AND queue_id=$5::uuid`,
		lease.owner, lease.merchant, lease.root, lease.generation, lease.queueID, string(raw))
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errImportRootLeaseLost
	}
	return nil
}

func (s *Service) clearImportRootCheckpoint(ctx context.Context, lease importRootLease) error {
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_import_root_checks SET read_checkpoint=NULL,checkpoint_at=NULL
 WHERE owner_user_id=$1::uuid AND merchant_id=$2 AND root_item_id=$3 AND lease_generation=$4
 AND state='checking' AND lease_until>clock_timestamp() AND queue_id=$5::uuid`,
		lease.owner, lease.merchant, lease.root, lease.generation, lease.queueID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errImportRootLeaseLost
	}
	return nil
}
