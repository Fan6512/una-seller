package procurement

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
)

// This is an unnumbered, offline candidate. A future, separately authorized
// resolver must admit merchant bindings and one-order approvals. No method here
// accepts an order response as identity evidence, decrypts a credential, opens
// a network connection, creates an approval or writes Core procurement data.
// The stable procurement generation is the binding identity. An ordinary
// refresh preserves it, but the executing round must not cross a token change.
// This stamp lives exclusively in the claim's memory, never in its receipt,
// request, merchant binding, or persisted approval.
type hxyCoreTokenStamp struct {
	access, refresh [sha256.Size]byte
	expires         time.Time
}

// Token validity can end sooner than the separately approved read window.
// Do not extend either deadline, even though the stable grant may survive.
func (s hxyCoreTokenStamp) deadline(approvalExpiry time.Time) time.Time {
	if s.expires.Before(approvalExpiry) {
		return s.expires
	}
	return approvalExpiry
}

type hxyStoredRead struct {
	evidence   hxyOrderEvidence
	coreToken  hxyCoreTokenStamp
	state      string
	pages      int
	projection []byte
}
type hxyReadKeys struct {
	binding, store, account, site, logistic, seller, order string
}

func hxyNoRow(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}

// All short transactions lock Core store -> Core order -> account -> merchant
// binding -> approval. Core's manual purchase writer locks that same order
// before changing its purchase note. No SQL connection is held across a page.
func lockHXYRead(ctx context.Context, tx pgx.Tx, owner, approval string) (hxyStoredRead, error) {
	var out hxyStoredRead
	var k hxyReadKeys
	err := tx.QueryRow(ctx, `SELECT b.id::text,b.store_id::text,b.account_id::text,b.site_id,b.logistic_type,b.child_seller_id,q.order_id
  FROM app.procurement_hxy_order_read_approvals q JOIN app.procurement_hxy_shop_bindings b ON (b.id,b.owner_user_id)=(q.binding_id,q.owner_user_id)
  WHERE q.id=$1::uuid AND q.owner_user_id=$2::uuid`, approval, owner).Scan(&k.binding, &k.store, &k.account, &k.site, &k.logistic, &k.seller, &k.order)
	if err != nil {
		return out, hxyNoRow(err)
	}
	var found int
	for _, lock := range []struct {
		q    string
		args []any
	}{
		{`SELECT 1 FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR SHARE`, []any{k.store, owner}},
		{`SELECT 1 FROM app.meli_orders WHERE (store_id,site_id,logistic_type,seller_id,order_id)=($1::uuid,$2,$3,$4,$5) FOR SHARE`, []any{k.store, k.site, k.logistic, k.seller, k.order}},
		{`SELECT 1 FROM app.procurement_accounts WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR SHARE`, []any{k.account, owner}},
		{`SELECT 1 FROM app.procurement_hxy_shop_bindings WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR SHARE`, []any{k.binding, owner}},
		{`SELECT 1 FROM app.procurement_hxy_order_read_approvals WHERE id=$1::uuid AND owner_user_id=$2::uuid FOR UPDATE`, []any{approval, owner}},
	} {
		if err := tx.QueryRow(ctx, lock.q, lock.args...).Scan(&found); err != nil {
			return out, hxyNoRow(err)
		}
	}
	e := &out.evidence
	m := &e.merchant
	a := &e.account
	var approvedRevision int64
	var expires, tokenExpiry time.Time
	var accessCipher, refreshCipher []byte
	err = tx.QueryRow(ctx, `SELECT c.seller_id,c.procurement_generation::text,a.id::text,a.canonical_tenant,a.external_account_id,
  a.auth_revision,a.credential_revision,a.status,b.customer_id,b.shop_id,b.platform_shop_id,b.binding_revision,
  q.binding_revision,q.valid_through,COALESCE(p.purchase_tracking_number,''),COALESCE(p.purchase_order_id,''),q.state,q.pages_reserved,q.projection,
  c.access_token_ciphertext,c.refresh_token_ciphertext,c.access_token_expires_at
 FROM app.procurement_hxy_order_read_approvals q
 JOIN app.procurement_hxy_shop_bindings b ON (b.id,b.owner_user_id)=(q.binding_id,q.owner_user_id)
 JOIN app.meli_store_connections c ON (c.id,c.owner_user_id)=(b.store_id,b.owner_user_id)
 JOIN app.meli_orders o ON (o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)=(b.store_id,b.site_id,b.logistic_type,b.child_seller_id,q.order_id)
 JOIN app.procurement_accounts a ON (a.id,a.owner_user_id)=(b.account_id,b.owner_user_id)
 LEFT JOIN app.meli_order_purchases p ON (p.store_id,p.site_id,p.logistic_type,p.seller_id,p.order_id)=(o.store_id,o.site_id,o.logistic_type,o.seller_id,o.order_id)
 WHERE q.id=$1::uuid AND q.owner_user_id=$2::uuid AND b.id=$3::uuid
 AND (b.store_id,b.account_id,b.site_id,b.logistic_type,b.child_seller_id,q.order_id)=($4::uuid,$5::uuid,$6,$7,$8,$9)
 AND EXISTS (SELECT FROM app.users WHERE id=q.owner_user_id)
 AND b.active AND b.binding_revision=q.binding_revision AND q.approved_at<=clock_timestamp() AND q.valid_through>clock_timestamp()
 AND c.unbound_at IS NULL AND c.archived_seller_id IS NULL AND c.status='connected' AND c.operations_enabled AND c.marketplaces_status='verified'
 AND c.seller_id=b.parent_seller_id AND c.procurement_generation=b.store_generation
 AND c.access_token_expires_at>clock_timestamp() AND c.refresh_lock IS NULL AND c.refresh_lease_until IS NULL
 AND octet_length(c.access_token_ciphertext)>0 AND octet_length(c.refresh_token_ciphertext)>0
 AND app.procurement_marketplaces_valid(c.marketplaces,c.seller_id)
 AND (SELECT count(*)=1 AND min(m->>'user_id')=b.child_seller_id FROM jsonb_array_elements(c.marketplaces) m
       WHERE m->>'site_id'=b.site_id AND m->>'logistic_type'=b.logistic_type)
 AND NOT EXISTS (SELECT FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'user_id'=b.child_seller_id AND m->>'site_id' IS DISTINCT FROM b.site_id)
 AND a.provider='hxy' AND a.status='active' AND a.auth_revision=b.auth_revision AND a.credential_revision=b.credential_revision
 AND a.canonical_tenant=b.tenant AND a.external_account_id=b.external_account_id
 AND o.updated_at=q.order_updated_at AND p.updated_at IS NOT DISTINCT FROM q.purchase_updated_at`,
		approval, owner, k.binding, k.store, k.account, k.site, k.logistic, k.seller, k.order).Scan(&e.core.store.parentSeller, &e.core.storeGeneration, &a.ID, &a.CanonicalTenant, &a.ExternalAccountID, &a.AuthRevision, &a.CredentialRevision, &a.Status, &m.customer, &m.shop, &m.platformShop, &m.bindingRevision, &approvedRevision, &expires, &e.core.refs.domestic, &e.core.refs.purchase1688, &out.state, &out.pages, &out.projection, &accessCipher, &refreshCipher, &tokenExpiry)
	if err != nil {
		return out, hxyNoRow(err)
	}
	out.coreToken = hxyCoreTokenStamp{sha256.Sum256(accessCipher), sha256.Sum256(refreshCipher), tokenExpiry.UTC()}
	a.OwnerUserID = owner
	e.core.store.owner = owner
	e.core.store.store = k.store
	e.core.store.childSeller = k.seller
	e.core.store.site = k.site
	e.core.store.logistic = k.logistic
	e.core.order = k.order
	m.store = e.core.store
	m.storeGeneration = e.core.storeGeneration
	m.account = a.ID
	if a.CanonicalTenant == nil || a.ExternalAccountID == nil {
		return out, ErrConflict
	}
	m.tenant = *a.CanonicalTenant
	m.externalAccount = *a.ExternalAccountID
	m.authRevision = a.AuthRevision
	m.credentialRevision = a.CredentialRevision
	e.approval = hxyOrderFence{scope: hxyOrderScope{owner: owner, store: k.store, site: k.site, logistic: k.logistic, seller: k.seller, order: k.order, storeGeneration: e.core.storeGeneration, account: a.ID, tenant: m.tenant, customer: m.customer, externalAccount: m.externalAccount, platformShop: m.platformShop, authRevision: a.AuthRevision, credentialRevision: a.CredentialRevision},
		parentSeller: e.core.store.parentSeller, shop: m.shop, bindingRevision: m.bindingRevision, approvalRevision: approvedRevision, validThrough: expires.UTC()}
	if _, ok := e.fence(time.Now()); !ok {
		return out, ErrConflict
	}
	return out, nil
}

func (r *Repository) withHXYRead(ctx context.Context, owner, id string, write func(context.Context, pgx.Tx, hxyStoredRead) error) (hxyStoredRead, error) {
	var zero hxyStoredRead
	tx, txCtx, release, err := r.beginBounded(ctx)
	if err != nil {
		return zero, err
	}
	defer release()
	current, err := lockHXYRead(txCtx, tx, owner, id)
	if err != nil {
		return zero, err
	}
	if write != nil {
		if err = write(txCtx, tx, current); err != nil {
			return zero, err
		}
		if err = commitBounded(txCtx, tx); err != nil {
			return zero, err
		}
	}
	return current, nil
}

func sameHXYRead(v hxyStoredRead, round *hxyOrderRound, token hxyCoreTokenStamp, state string, pages int) bool {
	f, ok := v.evidence.fence(time.Now())
	return ok && f == round.approved && v.evidence.core.refs == round.refs && v.coreToken == token && v.state == state && v.pages == pages
}

func (r *Repository) reserveHXYPage(ctx context.Context, owner, id string, round *hxyOrderRound, token hxyCoreTokenStamp, n int, req hxyOrderRequest) error {
	plan, err := planHXYOrderReads(round.approved.scope)
	if err != nil || n < 0 || n >= len(plan) || plan[n] != req {
		return ErrConflict
	}
	_, err = r.withHXYRead(ctx, owner, id, func(ctx context.Context, tx pgx.Tx, v hxyStoredRead) error {
		if !sameHXYRead(v, round, token, "running", n) {
			return ErrConflict
		}
		tag, err := tx.Exec(ctx, `UPDATE app.procurement_hxy_order_read_approvals SET pages_reserved=pages_reserved+1
   WHERE id=$1::uuid AND owner_user_id=$2::uuid AND state='running' AND pages_reserved=$3 AND valid_through>clock_timestamp()`, id, owner, n)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrConflict
		}
		return err
	})
	return err
}

// Closing the already-consumed receipt is local audit maintenance only; it
// does not require a still-live merchant authorization or create any new read.
func (r *Repository) stopHXYRead(ctx context.Context, owner, id string, expiredOnly bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	tx, txCtx, release, err := r.beginBounded(ctx)
	if err != nil {
		return err
	}
	defer release()
	tag, err := tx.Exec(txCtx, `UPDATE app.procurement_hxy_order_read_approvals SET state='stopped'
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND
 ((state='running' AND (NOT $3::boolean OR valid_through<=clock_timestamp()))
 OR (state='approved' AND $3::boolean AND valid_through<=clock_timestamp()))`, id, owner, expiredOnly)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return commitBounded(txCtx, tx)
}

// No generic HTTP client or request retry. This consumes a pre-existing
// synthetic approval, reserves each of the six known pages before calling the
// supplied reader (with isolated transport still restricted to synthetic tests), and returns only after final transactional fencing.
func (r *Repository) runStoredHXYOrder(ctx context.Context, owner, id string, read hxyOrderReadOne) (hxyOrderProjection, error) {
	var zero hxyOrderProjection
	if read == nil || ctx == nil {
		return zero, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, hxyPilotRoundTimeout)
	defer cancel()
	var round *hxyOrderRound
	var token hxyCoreTokenStamp
	_, err := r.withHXYRead(ctx, owner, id, func(ctx context.Context, tx pgx.Tx, v hxyStoredRead) error {
		if v.state != "approved" || v.pages != 0 {
			return ErrConflict
		}
		var err error
		round, err = newHXYOrderRound(v.evidence)
		if err != nil {
			return err
		}
		token = v.coreToken
		tag, err := tx.Exec(ctx, `UPDATE app.procurement_hxy_order_read_approvals SET state='running'
   WHERE id=$1::uuid AND owner_user_id=$2::uuid AND state='approved' AND valid_through>clock_timestamp()`, id, owner)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrConflict
		}
		return err
	})
	if err != nil {
		return zero, err
	} // unknown commit never dispatches
	ctx, expire := context.WithDeadline(ctx, token.deadline(round.approved.validThrough))
	defer expire()
	pages := 0
	p, err := round.run(ctx, func(ctx context.Context) (hxyOrderEvidence, error) {
		v, e := r.withHXYRead(ctx, owner, id, nil)
		if e == nil && !sameHXYRead(v, round, token, "running", pages) {
			e = ErrConflict
		}
		return v.evidence, e
	}, func(ctx context.Context, req hxyOrderRequest) (int, io.ReadCloser, error) {
		if e := r.reserveHXYPage(ctx, owner, id, round, token, pages, req); e != nil {
			return 0, nil, e
		}
		pages++
		if ctx.Err() != nil {
			return 0, nil, errHXYOrderReadStopped
		}
		// The signed reader must consume this exact one-shot permit. It is
		// created only after the durable reservation has definitely committed.
		return read(context.WithValue(ctx, hxyStoredPagePermitKey{}, &hxyStoredPagePermit{request: req}), req)
	})
	state := "observed"
	if err != nil {
		if !errors.Is(err, errHXYOrderNotObserved) {
			// Best effort, never reissue a reserved page. On a crash an
			// expired approval can be explicitly closed with expiredOnly.
			_ = r.stopHXYRead(ctx, owner, id, false)
			return zero, err
		}
		state = "not_observed"
	}
	// Existing round's final read check is necessary but not enough: commit the
	// authoritative receipt under the same fence. No raw body, fee, reference or
	// credential is stored; only already-allowlisted projection labels.
	var payload []byte
	if state == "observed" {
		payload, err = encodeStoredHXYProjection(p)
		if err != nil {
			return zero, err
		}
	}
	_, err = r.withHXYRead(ctx, owner, id, func(ctx context.Context, tx pgx.Tx, v hxyStoredRead) error {
		if !sameHXYRead(v, round, token, "running", 6) {
			return ErrConflict
		}
		tag, err := tx.Exec(ctx, `UPDATE app.procurement_hxy_order_read_approvals SET state=$3,projection=$4::jsonb
   WHERE id=$1::uuid AND owner_user_id=$2::uuid AND state='running' AND pages_reserved=6 AND valid_through>clock_timestamp()`, id, owner, state, payload)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrConflict
		}
		return err
	})
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if !time.Now().Before(token.deadline(round.approved.validThrough)) {
		return zero, ErrConflict
	}
	if state == "not_observed" {
		return zero, errHXYOrderNotObserved
	}
	return p, nil
}

// Only the immutable, fenced receipt can be read after a response is lost.
// No re-dispatch, and expired/revoked/changed approvals yield no result.
func (r *Repository) readStoredHXYOrderReceipt(ctx context.Context, owner, id string) (hxyOrderProjection, error) {
	var zero hxyOrderProjection
	if ctx == nil {
		return zero, ErrInvalid
	}
	v, err := r.withHXYRead(ctx, owner, id, nil)
	if err != nil {
		return zero, err
	}
	var p hxyOrderProjection
	if v.state == "observed" {
		p, err = decodeStoredHXYProjection(v.projection)
	}
	// The current token bounds recovered receipts, but its stamp need not
	// equal the earlier completed round's. Recheck as close to return as
	// possible, including time spent decoding a bounded stored projection.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return zero, ctxErr
	}
	if !time.Now().Before(v.coreToken.deadline(v.evidence.approval.validThrough)) {
		return zero, ErrConflict
	}
	switch v.state {
	case "not_observed":
		return zero, errHXYOrderNotObserved
	case "observed":
		return p, err
	default:
		return zero, ErrCommitUnknown
	}
}

type hxyReceiptLabels struct {
	Stage     string `json:"stage"`
	Process   string `json:"process"`
	Warehouse string `json:"warehouse"`
	Alibb     string `json:"alibb"`
	Domestic  string `json:"domestic"`
	Purchase  string `json:"purchase"`
	Shipment  string `json:"shipment"`
}

func encodeStoredHXYProjection(p hxyOrderProjection) ([]byte, error) {
	data, err := json.Marshal(hxyReceiptLabels{p.stage, p.process, p.warehouseMeaning, p.alibbService, p.domesticTracking, p.purchase1688Reference, p.officialShipment})
	if err != nil {
		return nil, err
	}
	if _, err = decodeStoredHXYProjection(data); err != nil {
		return nil, err
	}
	return data, nil
}
func decodeStoredHXYProjection(data []byte) (hxyOrderProjection, error) {
	var v hxyReceiptLabels
	var zero hxyOrderProjection
	obj, err := decodeHXYObject(data)
	if len(data) > 1024 || err != nil || len(obj) != 7 || json.Unmarshal(data, &v) != nil {
		return zero, ErrInvalid
	}
	one := func(s string, values ...string) bool {
		for _, v := range values {
			if s == v {
				return true
			}
		}
		return false
	}
	ref := func(s string) bool { return one(s, "not_reported", "reported", "match", "different", "multiple") }
	if !one(v.Stage, "wait_process", "unknown") || !one(v.Process, "wait_process", "unknown") ||
		!one(v.Warehouse, "pending_processing", "unknown") || (v.Warehouse == "pending_processing" && (v.Stage != "wait_process" || v.Process != "wait_process")) ||
		!one(v.Alibb, "unknown", "no", "yes") || !ref(v.Domestic) || !ref(v.Purchase) || v.Shipment != "not_provided" {
		return zero, ErrInvalid
	}
	return hxyOrderProjection{stage: v.Stage, process: v.Process, warehouseMeaning: v.Warehouse, alibbService: v.Alibb, domesticTracking: v.Domestic, purchase1688Reference: v.Purchase, officialShipment: v.Shipment}, nil
}
