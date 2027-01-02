package procurement

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"
)

// Isolated candidate. No production resolver, credential, route, or publisher
// is implemented. The separate signed transport requires a stored-page permit;
// only synthetic fixtures call these package-private protocols.
type hxyCoreStore struct {
	owner, store, parentSeller, childSeller, site, logistic string
}

// Read from the authorized Core order joined to the current, unique CBT store
// mapping. Neither the order number alone nor its vendor row grants authority.
type hxyCoreOrder struct {
	store                  hxyCoreStore
	order, storeGeneration string
	refs                   hxyOrderReferences
}

// Read from an independently authenticated merchant/shop binding. The provider
// shop and platform-shop identifiers need not be equal. Neither may come from
// the order response, a display name, or a client parameter.
type hxyMerchantShop struct {
	store                                                          hxyCoreStore
	account, tenant, customer, externalAccount, shop, platformShop string
	storeGeneration                                                string
	bindingRevision, authRevision, credentialRevision              int64
}

type hxyOrderEvidence struct {
	core     hxyCoreOrder
	account  Account
	merchant hxyMerchantShop
	// Explicit, current approval for THIS Core order and merchant. Resolver
	// withholds the entire result if policy denies, is stale or ambiguous.
	approval hxyOrderFence
}

type hxyOrderFence struct {
	scope                             hxyOrderScope
	parentSeller, shop                string
	bindingRevision, approvalRevision int64
	validThrough                      time.Time
}

func (e hxyOrderEvidence) fence(now time.Time) (hxyOrderFence, bool) {
	c, a, m := e.core, e.account, e.merchant
	s := c.store
	if s != m.store || !validID(s.parentSeller) || !hxyIdentifier.MatchString(m.shop) ||
		m.bindingRevision < 1 || e.approval.approvalRevision < 1 || !now.Before(e.approval.validThrough) ||
		m.storeGeneration != c.storeGeneration || m.authRevision != a.AuthRevision || m.credentialRevision != a.CredentialRevision ||
		a.Status != "active" || a.OwnerUserID != s.owner || a.ID != m.account ||
		a.CanonicalTenant == nil || *a.CanonicalTenant != m.tenant ||
		a.ExternalAccountID == nil || *a.ExternalAccountID != m.externalAccount {
		return hxyOrderFence{}, false
	}
	o := hxyOrderScope{owner: s.owner, store: s.store, site: s.site, logistic: s.logistic, seller: s.childSeller,
		order: c.order, storeGeneration: c.storeGeneration, account: a.ID, tenant: m.tenant, customer: m.customer,
		externalAccount: m.externalAccount, platformShop: m.platformShop, authRevision: a.AuthRevision, credentialRevision: a.CredentialRevision}
	if !o.valid() || !c.refs.valid() || o != e.approval.scope || e.approval.parentSeller != s.parentSeller || e.approval.shop != m.shop || e.approval.bindingRevision != m.bindingRevision {
		return hxyOrderFence{}, false
	}
	f := e.approval
	f.validThrough = f.validThrough.UTC()
	return f, true
}

// The budget is deliberately per approved order, never D1's inventory quota.
// In-memory one-shot only: no cross-process quota or persisted approval implied.
const hxyPilotRoundTimeout = 15 * time.Second
const hxyPilotPageTimeout = 3 * time.Second

type hxyOrderRound struct {
	approved hxyOrderFence
	refs     hxyOrderReferences
	used     atomic.Bool
}

func newHXYOrderRound(approved hxyOrderEvidence) (*hxyOrderRound, error) {
	f, ok := approved.fence(time.Now())
	if !ok {
		return nil, ErrConflict
	}
	return &hxyOrderRound{approved: f, refs: approved.core.refs}, nil
}

type hxyOrderResolve func(context.Context) (hxyOrderEvidence, error)

// One invocation = one response, no redirects or retries. Context covers header,
// stream read and closure. The signed reader additionally requires the one-shot
// stored-page permit; the in-memory round alone cannot dispatch it.
type hxyOrderReadOne func(context.Context, hxyOrderRequest) (int, io.ReadCloser, error)

var errHXYOrderReadStopped = errors.New("HXY order read stopped without a confirmed result")

func (r *hxyOrderRound) recheck(ctx context.Context, resolve hxyOrderResolve) bool {
	if ctx.Err() != nil {
		return false
	}
	e, err := resolve(ctx)
	f, ok := e.fence(time.Now())
	return err == nil && ok && ctx.Err() == nil && f == r.approved && e.core.refs == r.refs
}

func (r *hxyOrderRound) run(ctx context.Context, resolve hxyOrderResolve, read hxyOrderReadOne) (hxyOrderProjection, error) {
	var zero hxyOrderProjection
	if r == nil || ctx == nil || resolve == nil || read == nil {
		return zero, ErrInvalid
	}
	if !r.used.CompareAndSwap(false, true) {
		return zero, ErrConflict
	}
	plan, err := planHXYOrderReads(r.approved.scope)
	if err != nil {
		return zero, err
	}
	roundEnd := time.Now().Add(hxyPilotRoundTimeout)
	if r.approved.validThrough.Before(roundEnd) {
		roundEnd = r.approved.validThrough
	}
	ctx, cancel := context.WithDeadline(ctx, roundEnd)
	defer cancel()
	result := hxyOrderAccumulator{shop: r.approved.shop}
	for _, req := range plan {
		if !r.recheck(ctx, resolve) {
			return zero, ErrConflict
		}
		page, err := readHXYPilotPage(ctx, req, read)
		if err != nil {
			return zero, err
		}
		if err = result.add(req, r.refs, page); err != nil {
			return zero, err
		}
	}
	// Verify even a completely empty round before classifying it as unobserved.
	if !r.recheck(ctx, resolve) {
		return zero, ErrConflict
	}
	return result.projection()
}

func readHXYPilotPage(ctx context.Context, req hxyOrderRequest, read hxyOrderReadOne) (hxyOrderPage, error) {
	ctx, cancel := context.WithTimeout(ctx, hxyPilotPageTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return hxyOrderPage{}, errHXYOrderReadStopped
	}
	status, stream, err := read(ctx, req)
	if stream == nil {
		return hxyOrderPage{}, errHXYOrderReadStopped
	}
	if err != nil || status != 200 || ctx.Err() != nil {
		_ = stream.Close()
		return hxyOrderPage{}, errHXYOrderReadStopped
	}
	// Read at most limit+1 before parsing. Each tab is discarded before the
	// next read; do not accumulate raw bodies or echo provider/transport errors.
	data, readErr := io.ReadAll(io.LimitReader(&hxyOrderContextReader{ctx, stream}, hxyPageLimit+1))
	closeErr := stream.Close()
	if readErr != nil || closeErr != nil || len(data) > hxyPageLimit || ctx.Err() != nil {
		return hxyOrderPage{}, errHXYOrderReadStopped
	}
	return hxyOrderPage{req, status, data}, nil
}

type hxyOrderContextReader struct {
	ctx context.Context
	src io.Reader
}

func (r *hxyOrderContextReader) Read(b []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, errHXYOrderReadStopped
	}
	n, err := r.src.Read(b)
	if n < 0 || n > len(b) || (n == 0 && err == nil) {
		return 0, errHXYOrderReadStopped
	}
	return n, err
}
