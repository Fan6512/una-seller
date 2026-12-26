package procurement

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrCommitUnknown = errors.New("procurement commit outcome unknown; read back before retrying")

// mappingEvidence is an internal, non-JSON input. The adapter must construct it
// from independently read platform variation and HXY goods/inventory responses.
// It is not a remote attestation or a public API payload.
type mappingEvidence struct {
	sale                              MappingInput
	storeGeneration, tenant, customer string
	authRevision                      int64
	goodsClass                        int
	parentCount                       int
	skuCount                          int
	unitRatio                         int
	stockGoodsID                      string
	stockSKUID                        string
}

func (e mappingEvidence) matches(in MappingInput) bool {
	s := e.sale
	return validID(e.storeGeneration) && validID(e.tenant) && validID(e.customer) && e.authRevision > 0 && e.goodsClass == 1 && e.parentCount == 1 && e.skuCount == 1 && e.unitRatio == 1 &&
		s.AccountID == in.AccountID && s.StoreID == in.StoreID && s.ParentSellerID == in.ParentSellerID &&
		s.SiteID == in.SiteID && s.LogisticType == in.LogisticType && s.ChildSellerID == in.ChildSellerID &&
		s.ItemID == in.ItemID && s.VariantKey == in.VariantKey && s.GoodsID == in.GoodsID &&
		s.GoodsSKUID == in.GoodsSKUID && s.SpecSummary == in.SpecSummary && strings.TrimSpace(in.SpecSummary) != "" && sameOptionalID(s.OuterID, in.OuterID) &&
		e.stockGoodsID == in.GoodsID && e.stockSKUID == in.GoodsSKUID
}

func sameOptionalID(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// ParseQuantity accepts a JSON integer token or null/missing, never a float,
// quoted number, sign, negative value, exponent or overflow.
func ParseQuantity(raw json.RawMessage) (*int64, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	for _, b := range raw {
		if b < '0' || b > '9' {
			return nil, ErrInvalid
		}
	}
	if len(raw) > 1 && raw[0] == '0' {
		return nil, ErrInvalid
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return nil, ErrInvalid
	}
	return &n, nil
}

// beginBounded bounds pool acquisition and transaction time separately.
// The returned cleanup runs even on cancellation, before releasing the pool slot.
func (r *Repository) beginBounded(parent context.Context) (pgx.Tx, context.Context, func(), error) {
	acquire, stop := context.WithTimeout(parent, 250*time.Millisecond)
	conn, err := r.db.Acquire(acquire)
	stop()
	if err != nil {
		return nil, nil, nil, err
	}
	ctx, cancel := context.WithTimeout(parent, time.Second)
	tx, err := conn.Begin(ctx)
	if err != nil {
		cancel()
		conn.Release()
		return nil, nil, nil, err
	}
	// Reserve database-side lock/statement time before the commit window.
	if _, err = tx.Exec(ctx, "SET LOCAL lock_timeout = '700ms'; SET LOCAL statement_timeout = '700ms'"); err != nil {
		rollback, stop := context.WithTimeout(context.Background(), 250*time.Millisecond)
		_ = tx.Rollback(rollback)
		stop()
		cancel()
		conn.Release()
		return nil, nil, nil, err
	}
	cleanup := func() {
		defer conn.Release()
		defer cancel()
		rollback, stop := context.WithTimeout(context.Background(), 250*time.Millisecond)
		defer stop()
		_ = tx.Rollback(rollback)
	}
	return tx, ctx, cleanup, nil
}

func commitBounded(ctx context.Context, tx pgx.Tx) error {
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) < 250*time.Millisecond {
		return context.DeadlineExceeded
	}
	if err := tx.Commit(ctx); err != nil {
		if errors.Is(err, pgx.ErrTxCommitRollback) {
			return err
		}
		return ErrCommitUnknown
	}
	return nil
}

// FindBoundAccount permits same-owner reconnection without exposing another
// owner's identity. A disconnected identity is never inserted a second time.
func (r *Repository) FindBoundAccount(ctx context.Context, owner, tenant, externalID string) (Account, error) {
	if !validID(tenant) || !validID(externalID) {
		return Account{}, ErrInvalid
	}
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return Account{}, err
	}
	defer release()
	return scanAccount(tx.QueryRow(ctx, `SELECT id::text,owner_user_id::text,account_name,base_url,canonical_tenant,external_account_id,status,credential_revision,auth_revision,sync_epoch FROM app.procurement_accounts WHERE owner_user_id=$1::uuid AND provider='hxy' AND canonical_tenant=$2 AND external_account_id=$3 AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$1::uuid)`, owner, tenant, externalID))
}

// ReadLease confirms a still-live exact token after an uncertain acquisition.
// A miss does not authorize repeating the operation with the old token.
func (r *Repository) ReadLease(ctx context.Context, owner, accountID string, lease Lease) error {
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return err
	}
	defer release()
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.procurement_accounts WHERE id=$1::uuid AND owner_user_id=$2::uuid AND status='active' AND lease_token=$3::uuid AND sync_epoch=$4 AND auth_revision=$5 AND credential_revision=$6 AND lease_until>clock_timestamp() AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$2::uuid))`, accountID, owner, lease.Token, lease.Epoch, lease.AuthRevision, lease.CredentialRevision).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return nil
}

// ReadMappingReceipt checks the exact generated ID, never a substitute mapping
// with the same sales key. A miss is not proof of a rolled-back commit.
func (r *Repository) ReadMappingReceipt(ctx context.Context, owner, accountID, id string) error {
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return err
	}
	defer release()
	var ok bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.warehouse_sku_mapping m JOIN app.procurement_accounts a ON a.id=m.account_id WHERE m.id=$1::uuid AND m.account_id=$2::uuid AND a.owner_user_id=$3::uuid AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$3::uuid))`, id, accountID, owner).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// ListMappedStock is a single local query. The exact mapping and current store
// relationship are revalidated; no HXY request, order write or fee write occurs.
func (r *Repository) ListMappedStock(ctx context.Context, owner, accountID, mappingID string) ([]StockRow, error) {
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	rows, err := tx.Query(ctx, `SELECT c.warehouse_id,c.goods_sku_id,c.goods_id,c.outer_id,c.goods_sku_warehouse_id,c.stock,c.available,c.locked,c.on_way,c.observed_at,c.sync_epoch,c.auth_revision,c.warehouse_revision,c.status,
(c.status='current' AND a.lease_token IS NULL AND w.status='active' AND c.auth_revision=a.auth_revision AND c.auth_revision=w.auth_revision AND c.warehouse_revision=w.revision AND c.observed_at>=clock_timestamp()-interval '5 minutes')
FROM app.warehouse_sku_mapping m
JOIN app.procurement_accounts a ON a.id=m.account_id AND a.status='active' AND a.auth_revision=m.auth_revision
JOIN app.meli_store_connections s ON s.id=m.store_id AND s.refresh_lock IS NULL AND s.operations_enabled AND s.procurement_generation=m.store_generation AND s.owner_user_id=a.owner_user_id AND s.seller_id=m.parent_seller_id AND s.status='connected' AND s.marketplaces_status='verified' AND s.access_token_expires_at>clock_timestamp()
JOIN app.warehouse_stock_cache c ON c.account_id=m.account_id AND c.goods_sku_id=m.goods_sku_id AND c.goods_id=m.goods_id
JOIN app.procurement_warehouses w ON w.account_id=c.account_id AND w.warehouse_id=c.warehouse_id
WHERE a.owner_user_id=$1::uuid AND a.id=$2::uuid AND m.id=$3::uuid AND m.status='confirmed'
AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=a.owner_user_id)
AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements(s.marketplaces) x WHERE x->>'user_id'=m.child_seller_id AND x->>'site_id' IS DISTINCT FROM m.site_id)
AND (SELECT count(*)=1 AND min(x->>'user_id')=m.child_seller_id FROM jsonb_array_elements(s.marketplaces) x WHERE x->>'site_id'=m.site_id AND x->>'logistic_type'=m.logistic_type)
ORDER BY c.warehouse_id`, owner, accountID, mappingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StockRow{}
	for rows.Next() {
		var x StockRow
		if err = rows.Scan(&x.WarehouseID, &x.GoodsSKUID, &x.GoodsID, &x.OuterID, &x.GoodsSKUWarehouseID, &x.Stock, &x.Available, &x.Locked, &x.OnWay, &x.ObservedAt, &x.SyncEpoch, &x.AuthRevision, &x.WarehouseRevision, &x.Status, &x.UsableNow); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ReadSyncReceipt returns only a matching durable last completion. A missing or
// superseded receipt is UNKNOWN, not permission to retry or infer rollback.
func (r *Repository) ReadSyncReceipt(ctx context.Context, owner, accountID string, lease Lease, warehouseID, sku string) (string, error) {
	tx, ctx, release, err := r.beginBounded(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	var outcome string
	err = tx.QueryRow(ctx, `SELECT last_sync_receipt->>'outcome' FROM app.procurement_accounts
WHERE id=$1::uuid AND owner_user_id=$2::uuid AND auth_revision=$4 AND last_sync_receipt->>'token'=$3::uuid::text
AND (last_sync_receipt->>'auth_revision')::bigint=$4 AND (last_sync_receipt->>'epoch')::bigint=$5
AND last_sync_receipt->>'warehouse'=$6 AND last_sync_receipt->>'sku'=$7 AND credential_revision=$8 AND (last_sync_receipt->>'credential_revision')::bigint=$8
AND EXISTS (SELECT 1 FROM app.users u WHERE u.id=$2::uuid)`, accountID, owner, lease.Token, lease.AuthRevision, lease.Epoch, warehouseID, sku, lease.CredentialRevision).Scan(&outcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCommitUnknown
	}
	if err != nil {
		return "", err
	}
	switch outcome {
	case "directory", "published", "stale", "identity_conflict":
		return outcome, nil
	default:
		return "", ErrCommitUnknown
	}
}

// Normalized observations from complete authorized reads, never client input.
// HXY's goods list identifies the parent. Only the warehouse row identifies
// the SKU. Do not rely on an embedded skuList or treat OuterID as unique.
type goodsParent struct {
	id    string
	class int
}

func bindMappingEvidence(sale MappingInput, generation, tenant, customer, warehouse string, auth int64, parents []goodsParent, stock []StockRow) (mappingEvidence, error) {
	if !validID(warehouse) || len(parents) > 300 || len(stock) > 300 {
		return mappingEvidence{}, ErrInvalid
	}
	e := mappingEvidence{sale: sale, storeGeneration: generation, tenant: tenant, customer: customer, authRevision: auth, unitRatio: 1}
	for _, p := range parents {
		if p.id == sale.GoodsID {
			e.parentCount++
			e.goodsClass = p.class
		}
	}
	for _, r := range stock {
		if r.GoodsSKUID != sale.GoodsSKUID {
			continue
		}
		if !r.UsableNow || r.Status != "current" || r.Available == nil || r.account != sale.AccountID || r.WarehouseID != warehouse || r.AuthRevision != auth || !sameOptionalID(sale.OuterID, r.OuterID) {
			return mappingEvidence{}, ErrConflict
		}
		e.skuCount++
		e.stockGoodsID, e.stockSKUID = r.GoodsID, r.GoodsSKUID
	}
	if !e.matches(sale) {
		return mappingEvidence{}, ErrInvalid
	}
	return e, nil
}
