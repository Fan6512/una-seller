package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

type listingNoticeField struct {
	At    time.Time       `json:"at"`
	Value json.RawMessage `json:"value"`
}
type listingNoticePatch struct {
	Logistics string                        `json:"logistic_type"`
	Mapping   string                        `json:"mapping"`
	Fields    map[string]listingNoticeField `json:"fields"`
}

func listingNoticeMapping(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// The notice ID and seller must be the exact site item and child. This first
// slice deliberately excludes same-child multiple-logistics mappings, even if
// a response supplies a logistics hint, because the old projection key lacks it.
func listingNoticeScope(auth AuthorizedStore, n marketplaceStatusNotice) string {
	if n.sourceSeller != n.seller || n.sourceSeller == auth.SellerID {
		return ""
	}
	scope := ""
	count := 0
	for _, m := range auth.Markets {
		if m.SiteID == n.site && m.UserID.String() == n.seller {
			count++
			scope = m.LogisticType
		}
	}
	if count != 1 || scope == "" || (n.logistic != "" && n.logistic != scope) {
		return ""
	}
	return scope
}

func writeListingNoticePatch(ctx context.Context, tx notifications.LocalWriter, job notifications.Job, n marketplaceStatusNotice, auth AuthorizedStore, refresh bool) error {
	scope := listingNoticeScope(auth, n)
	var currentMarkets, currentToken []byte
	var enabled bool
	var expires *time.Time
	err := tx.QueryRow(ctx, `SELECT marketplaces,access_token_ciphertext,operations_enabled,access_token_expires_at FROM app.meli_store_connections WHERE id=$1 AND owner_user_id=$2 AND seller_id=$3 AND status='connected' AND marketplaces_status='verified' FOR SHARE`, job.StoreID, job.OwnerID, job.ParentSellerID).Scan(&currentMarkets, &currentToken, &enabled, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return notifications.ErrScope
	}
	if err != nil {
		return err
	}
	if !enabled {
		return notificationAuthError(ErrStoreOperationsPaused)
	}
	if expires == nil || !expires.After(time.Now()) || !bytes.Equal(currentToken, auth.accessCipher) || !bytes.Equal(currentMarkets, auth.marketsJSON) {
		return notifications.ErrScope
	}
	if scope == "" {
		// An accepted newer event with insufficient scope evidence cannot keep
		// an older patch alive if that mapping later returns. A stale event
		// cannot clear the patch because it did not win the projection upsert.
		_, err := tx.Exec(ctx, `UPDATE app.meli_item_notifications SET listing_patch=NULL WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND seller_id=$4 AND site_id=$5 AND item_id=$6 AND last_updated=$7 AND checked_at=$8`, job.StoreID, job.OwnerID, job.ParentSellerID, n.seller, n.site, n.id, n.updated, n.checked)
		return err
	}
	var previous []byte
	// Existing status upsert serializes the row. Only its accepted exact event
	// may write the optional patch. Older events cannot advance any field.
	err = tx.QueryRow(ctx, `SELECT listing_patch FROM app.meli_item_notifications WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND seller_id=$4 AND site_id=$5 AND item_id=$6 AND last_updated=$7 AND checked_at=$8 FOR UPDATE`, job.StoreID, job.OwnerID, job.ParentSellerID, n.seller, n.site, n.id, n.updated, n.checked).Scan(&previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if refresh {
		// A newer event fences any in-flight fetch. Duplicate events cannot
		// reset the retry budget or reopen a completed refresh.
		_, err = tx.Exec(ctx, `INSERT INTO app.meli_order_listing_backfills AS b
        (store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id,refresh_after)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8)
        ON CONFLICT(store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id)
        DO UPDATE SET refresh_after=EXCLUDED.refresh_after,state='queued',failures=0,error_code='',
        next_due_at=CASE WHEN b.state='retry_wait' THEN b.next_due_at ELSE clock_timestamp() END,
        lease_token=NULL,lease_until=NULL,finished_at=NULL,updated_at=clock_timestamp()
        WHERE b.refresh_after IS NULL OR b.refresh_after<EXCLUDED.refresh_after`,
			job.StoreID, job.OwnerID, job.ParentSellerID, n.site, scope, n.seller, n.id, n.updated)
		if err != nil {
			return err
		}
	}
	mapping := listingNoticeMapping(currentMarkets)
	patch := listingNoticePatch{Logistics: scope, Mapping: mapping, Fields: map[string]listingNoticeField{}}
	var old listingNoticePatch
	if json.Unmarshal(previous, &old) == nil && old.Logistics == scope && old.Mapping == mapping && old.Fields != nil {
		patch.Fields = old.Fields
	}
	put := func(key string, value any) {
		if existing, ok := patch.Fields[key]; ok && !n.updated.After(existing.At) {
			return
		}
		raw, _ := json.Marshal(value)
		patch.Fields[key] = listingNoticeField{At: n.updated, Value: raw}
	}
	put("status", n.status)
	if n.quantity != nil {
		put("available_quantity", *n.quantity)
	}
	if n.subStatus != nil {
		put("sub_status", n.subStatuses)
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE app.meli_item_notifications SET listing_patch=$7 WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND seller_id=$4 AND site_id=$5 AND item_id=$6`, job.StoreID, job.OwnerID, job.ParentSellerID, n.seller, n.site, n.id, raw)
	return err
}

// Keep the full-scan cache untouched; use only individually newer verified
// fields at read time. This prevents late full scans and missing event fields
// from reverting newer evidence. Unparseable source times are not compared.
func overlayListingNotice(detail, raw json.RawMessage, row tokenSnapshot, scope ListingScope, seller string) json.RawMessage {
	if scope.Site == "CBT" || row.operationsPaused || row.expires == nil || !row.expires.After(time.Now()) || len(row.accessCipher) == 0 {
		return detail
	}
	var markets []Marketplace
	if json.Unmarshal(row.marketsJSON, &markets) != nil {
		return detail
	}
	if listingNoticeScope(AuthorizedStore{SellerID: row.sellerID, Markets: markets}, marketplaceStatusNotice{site: scope.Site, sourceSeller: seller, seller: seller, logistic: scope.Logistic}) != scope.Logistic {
		return detail
	}
	var patch listingNoticePatch
	if json.Unmarshal(raw, &patch) != nil || patch.Logistics != scope.Logistic || patch.Mapping != listingNoticeMapping(row.marketsJSON) {
		return detail
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(detail, &fields) != nil || fields == nil {
		return detail
	}
	var timestamp time.Time
	if json.Unmarshal(fields["last_updated"], &timestamp) != nil || timestamp.IsZero() {
		return detail
	}
	changed := false
	for _, key := range []string{"status", "sub_status", "available_quantity"} {
		f, ok := patch.Fields[key]
		if !ok || !f.At.After(timestamp) || !json.Valid(f.Value) {
			continue
		}
		fields[key] = f.Value
		changed = true
	}
	if !changed {
		return detail
	}
	result, err := json.Marshal(fields)
	if err != nil {
		return detail
	}
	return result
}
