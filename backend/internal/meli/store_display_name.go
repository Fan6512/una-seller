package meli

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

var ErrInvalidStoreDisplayName = errors.New("invalid store display name")

const MaxStoreDisplayNameLength = 32

// UpdateDisplayName stores an owner-scoped local alias. It never changes the
// Mercado Libre nickname, seller identity, authorization, or platform data.
// An empty value clears the alias and restores the official nickname in UI.
func (s *Service) UpdateDisplayName(ctx context.Context, owner, id, displayName string) (string, error) {
	if !validUUID(id) {
		return "", ErrStoreNotFound
	}
	name := strings.TrimSpace(displayName)
	if !utf8.ValidString(name) || strings.ContainsRune(name, 0) || utf8.RuneCountInString(name) > MaxStoreDisplayNameLength {
		return "", ErrInvalidStoreDisplayName
	}
	tag, err := s.db.Exec(ctx, `UPDATE app.meli_store_connections
 SET display_name=NULLIF($3,'')
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND unbound_at IS NULL`, id, owner, name)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", ErrStoreNotFound
	}
	return name, nil
}
