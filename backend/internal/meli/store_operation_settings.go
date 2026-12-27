package meli

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// StoreOperationSettings is the local account-and-store preference, not
// OAuth connection state, platform capability, or WB-06 deployment policy.
var (
	ErrStoreOperationsPaused        = errors.New("store operations paused")
	ErrStoreMessagesPaused          = errors.New("store message intake paused")
	ErrStoreReadOnly                = errors.New("store read-only protection enabled")
	ErrStorePublicationDisabled     = errors.New("store publication disabled")
	ErrInvalidStoreOperationSetting = errors.New("invalid store operation setting")
)

type StoreOperationSettings struct {
	OperationsEnabled  bool `json:"operations_enabled"`
	MessagesEnabled    bool `json:"messages_enabled"`
	ReadOnlyProtection bool `json:"read_only_protection"`
	PublicationEnabled bool `json:"publication_enabled"`
}

// readStoreOperationSettings reads the durable preferences even when the
// store is disconnected, so that settings and historical views remain usable.
func (s *Service) readStoreOperationSettings(ctx context.Context, owner, store string) (StoreOperationSettings, error) {
	var out StoreOperationSettings
	if !validUUID(owner) || !validUUID(store) {
		return out, ErrStoreNotFound
	}
	err := s.db.QueryRow(ctx, `SELECT operations_enabled,messages_enabled,read_only_protection,publication_enabled
FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid AND unbound_at IS NULL`,
		owner, store).Scan(&out.OperationsEnabled, &out.MessagesEnabled, &out.ReadOnlyProtection, &out.PublicationEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrStoreNotFound
	}
	return out, err
}

// SetStoreOperationPreference changes exactly one cloud setting for the
// authenticated owner. It performs no platform IO and does not revoke OAuth.
// The operation is an explicit desired state, never a read-modify-toggle.
func (s *Service) SetStoreOperationPreference(ctx context.Context, owner, store, setting string, enabled bool) (StoreOperationSettings, error) {
	switch setting {
	case "operations", "messages", "read_only", "publication":
	default:
		return StoreOperationSettings{}, ErrInvalidStoreOperationSetting
	}
	var out StoreOperationSettings
	if !validUUID(owner) || !validUUID(store) {
		return out, ErrStoreNotFound
	}
	err := s.db.QueryRow(ctx, `UPDATE app.meli_store_connections
SET operations_enabled=CASE WHEN $3='operations' THEN $4::boolean ELSE operations_enabled END,
    messages_enabled=CASE WHEN $3='messages' THEN $4::boolean ELSE messages_enabled END,
    read_only_protection=CASE WHEN $3='read_only' THEN $4::boolean ELSE read_only_protection END,
    publication_enabled=CASE WHEN $3='publication' THEN $4::boolean ELSE publication_enabled END
WHERE owner_user_id=$1::uuid AND id=$2::uuid AND unbound_at IS NULL
RETURNING operations_enabled,messages_enabled,read_only_protection,publication_enabled`, owner, store, setting, enabled).Scan(&out.OperationsEnabled, &out.MessagesEnabled, &out.ReadOnlyProtection, &out.PublicationEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrStoreNotFound
	}
	return out, err
}

// Keep existing internal callers of the two original independent preferences.
func (s *Service) updateStoreOperationPreference(ctx context.Context, owner, store string, messagesOnly, enabled bool) (StoreOperationSettings, error) {
	setting := "operations"
	if messagesOnly {
		setting = "messages"
	}
	return s.SetStoreOperationPreference(ctx, owner, store, setting, enabled)
}

// Store policy is a capability ceiling. The authenticated owner remains the
// subject today; future member authorization must further restrict this action
// against the store/site/resource, not replace this store-wide policy.
type storeBusinessAction uint8

const (
	storeSafeRead storeBusinessAction = iota
	storePlatformSideEffect
	storeManualBusinessChange
	storePublish
)

func (p StoreOperationSettings) permit(action storeBusinessAction, messages bool) error {
	if !p.OperationsEnabled {
		return ErrStoreOperationsPaused
	}
	if action != storeSafeRead && p.ReadOnlyProtection {
		return ErrStoreReadOnly
	}
	if action == storePublish && !p.PublicationEnabled {
		return ErrStorePublicationDisabled
	}
	if messages && !p.MessagesEnabled {
		return ErrStoreMessagesPaused
	}
	return nil
}

// Reuse the caller's owner/store scope; at write reservations use a row lock
// before the existing resource/idempotency lock. Never hold over network I/O.
func checkLockedStoreAction(ctx context.Context, q copyTaskReader, owner, store string, action storeBusinessAction, messages bool) error {
	var p StoreOperationSettings
	err := q.QueryRow(ctx, `SELECT operations_enabled,messages_enabled,read_only_protection,publication_enabled
FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid AND unbound_at IS NULL FOR SHARE`, owner, store).Scan(&p.OperationsEnabled, &p.MessagesEnabled, &p.ReadOnlyProtection, &p.PublicationEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStoreNotFound
	}
	if err != nil {
		return err
	}
	return p.permit(action, messages)
}
func (s *Service) requireStoreAction(ctx context.Context, owner, store string, action storeBusinessAction, messages bool) error {
	p, err := s.readStoreOperationSettings(ctx, owner, store)
	if err != nil {
		return err
	}
	return p.permit(action, messages)
}

// A mixed batch waits as a unit while one of its current source stores is
// paused. Historical ancestor selections do not introduce new platform work.
// All callers use the owning batch alias b.
const copyBatchStoresEnabledSQL = `NOT EXISTS (
 SELECT 1 FROM app.meli_copy_batch_selections bs
 JOIN app.meli_store_connections sc ON sc.owner_user_id=bs.owner_user_id AND sc.id=bs.store_id
 WHERE bs.owner_user_id=b.owner_user_id AND bs.batch_id=b.id AND NOT sc.operations_enabled)`

// Legacy reservations previously validated the exact batch/lease themselves.
// Acquire existing source rows for the pause fence without silently changing
// their missing-batch or authorization error contract. Controlled reservations
// retain the stronger existing epoch and allowlist lock.
func (s *Service) lockCopyBatchOperationStores(ctx context.Context, tx pgx.Tx, owner, batch string) error {
	if copyWorkerEpochFromContext(ctx) != nil {
		_, err := lockCopyWorkerBatchStores(ctx, tx, owner, batch)
		return err
	}
	ids, err := copyBatchChainStoreIDs(ctx, tx, owner, batch)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	_, err = lockCopyBatchPartitionStores(ctx, tx, owner, ids)
	return err
}

// The caller has already locked the batch chain's store rows in UUID order.
// A rejected reservation has sent nothing; an earlier committed permit remains
// in-flight and must finish with its original response/unknown receipt.
func requireLockedCopyBatchOperations(ctx context.Context, tx pgx.Tx, owner, batch string) error {
	var enabled bool
	err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM app.meli_copy_batches b
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid AND NOT (`+copyBatchStoresEnabledSQL+`))`, owner, batch).Scan(&enabled)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrStoreOperationsPaused
	}
	return nil
}

// checkLockedStoreOperations reads the preference under the same transaction
// that already holds the store row for the existing admission/send contract.
// Do not use a transaction lock across external HTTP.
func checkLockedStoreOperations(ctx context.Context, q copyTaskReader, owner, store string) error {
	var enabled bool
	err := q.QueryRow(ctx, `SELECT operations_enabled FROM app.meli_store_connections WHERE owner_user_id=$1::uuid AND id=$2::uuid AND unbound_at IS NULL`, owner, store).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStoreNotFound
	}
	if err != nil {
		return err
	}
	if !enabled {
		return ErrStoreOperationsPaused
	}
	return nil
}

// Store-scoped read permits are sampled from committed cloud settings at the
// actual dispatch boundary, after pacing gates. A permit admits only this
// request: a subsequent pause blocks the next page, not the response already
// admitted. No SQL transaction is held over a provider request.
type storeOperationScopeKey struct{}
type storeOperationScope struct {
	owner, store string
	messages     bool
	action       storeBusinessAction
}

func withStoreOperationScope(ctx context.Context, owner, store string, messages bool) context.Context {
	return withStoreActionScope(ctx, owner, store, storeSafeRead, messages)
}
func withStoreActionScope(ctx context.Context, owner, store string, action storeBusinessAction, messages bool) context.Context {
	return context.WithValue(ctx, storeOperationScopeKey{}, storeOperationScope{owner: owner, store: store, messages: messages, action: action})
}
func (s *Service) checkStoreReadPermit(ctx context.Context) error {
	scope, ok := ctx.Value(storeOperationScopeKey{}).(storeOperationScope)
	if !ok {
		return nil
	} // Unscoped low-level helpers and OAuth onboarding only.
	settings, err := s.readStoreOperationSettings(ctx, scope.owner, scope.store)
	if err != nil {
		return err
	}
	return settings.permit(scope.action, scope.messages)
}

// requireStoreMessages blocks fetching new platform message content or hints.
// Local history and setting management intentionally do not use this gate.
func (s *Service) requireStoreMessages(ctx context.Context, owner, store string) error {
	settings, err := s.readStoreOperationSettings(ctx, owner, store)
	if err != nil {
		return err
	}
	if !settings.OperationsEnabled {
		return ErrStoreOperationsPaused
	}
	if !settings.MessagesEnabled {
		return ErrStoreMessagesPaused
	}
	return nil
}
