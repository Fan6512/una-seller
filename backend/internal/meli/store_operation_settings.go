package meli

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// StoreOperationSettings is the local account-and-store preference, not
// OAuth connection state, platform capability, or WB-06 deployment policy.
type StoreOperationSettings struct {
	OperationsEnabled bool `json:"operations_enabled"`
	MessagesEnabled   bool `json:"messages_enabled"`
}

// readStoreOperationSettings reads the durable preferences even when the
// store is disconnected, so that settings and historical views remain usable.
func (s *Service) readStoreOperationSettings(ctx context.Context, owner, store string) (StoreOperationSettings, error) {
	var out StoreOperationSettings
	if !validUUID(owner) || !validUUID(store) {
		return out, ErrStoreNotFound
	}
	err := s.db.QueryRow(ctx, `SELECT operations_enabled,messages_enabled
FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid`,
		owner, store).Scan(&out.OperationsEnabled, &out.MessagesEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrStoreNotFound
	}
	return out, err
}

// updateStoreOperationPreference is a persistence primitive only. Do not
// expose it as a public pause/resume endpoint before the execution fences,
// in-flight settlement and queue recovery contract are implemented.
func (s *Service) updateStoreOperationPreference(ctx context.Context, owner, store string, messagesOnly, enabled bool) (StoreOperationSettings, error) {
	var out StoreOperationSettings
	if !validUUID(owner) || !validUUID(store) {
		return out, ErrStoreNotFound
	}
	err := s.db.QueryRow(ctx, `UPDATE app.meli_store_connections
SET operations_enabled=CASE WHEN $3::boolean THEN operations_enabled ELSE $4::boolean END,
    messages_enabled=CASE WHEN $3::boolean THEN $4::boolean ELSE messages_enabled END
WHERE owner_user_id=$1::uuid AND id=$2::uuid
RETURNING operations_enabled,messages_enabled`, owner, store, messagesOnly, enabled).Scan(&out.OperationsEnabled, &out.MessagesEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrStoreNotFound
	}
	return out, err
}
