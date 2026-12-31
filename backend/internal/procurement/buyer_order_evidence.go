package procurement

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var errBuyerOrderNotObserved = errors.New("1688 buyer order not observed in this read")

// These are the existing Core manual link formats, not 1688 wire contracts.
var buyerPurchaseNumber = regexp.MustCompile("^[0-9]{8,40}$")
var buyerTrackingNumber = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_/-]{2,79}$")
var buyerManualCost = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,2})?$`)

const buyerMaxCostFen int64 = 99999999999999

type buyerManualReference struct {
	// The current Core row's canonical revision, empty only when absent.
	revision, purchaseID, costCNY, tracking string
}

// Internal, normalized snapshots from a future verified caller. Never
// authorize a buyer/account or construct this scope from a provider response.
type buyerOrderReadScope struct {
	owner, store, parentSeller, childSeller, site, logistic, order, storeGeneration string
	buyerBinding, buyerID, requestedPurchaseID                                      string
	authRevision, credentialRevision                                                int64
	// Actual Core meli_orders.updated_at read in canonical UTC, not a client timestamp.
	orderUpdatedAt time.Time
	// Independently established that the entire supplier order cost belongs only to
	// this sales order. Existing purchase_order_id is not unique; neither an exact
	// ID nor one observed local link establishes exclusivity or allocation.
	wholePurchaseCostVerified bool
	manual                    buyerManualReference
}

func (s buyerOrderReadScope) valid() bool {
	for _, id := range []string{s.owner, s.store, s.parentSeller, s.childSeller, s.site, s.logistic, s.order, s.storeGeneration, s.buyerBinding, s.buyerID} {
		if !validID(id) {
			return false
		}
	}
	m := s.manual
	if !buyerPurchaseNumber.MatchString(s.requestedPurchaseID) || s.authRevision < 1 || s.credentialRevision < 1 ||
		s.orderUpdatedAt.IsZero() || s.orderUpdatedAt.Location() != time.UTC {
		return false
	}
	if m.revision == "" {
		return m == (buyerManualReference{})
	}
	return validID(m.revision) &&
		(m.purchaseID != "" && buyerPurchaseNumber.MatchString(m.purchaseID) || m.purchaseID == "" && m.costCNY != "" && m.tracking != "") &&
		(m.costCNY == "" || buyerManualCost.MatchString(m.costCNY)) &&
		(m.tracking == "" || buyerTrackingNumber.MatchString(m.tracking))
}

// Not JSON DTOs and not a provider parser. An adapter may populate settlement
// only after proving whole-order paid (not quoted price/subtotal), currency,
// minor units and completed refund totals, including absence of unresolved
// payment/refund transactions. Do not infer these facts from field names or
// from HXY references. nil amounts are unknown, never implicit zero.
type buyerSettlementEvidence struct {
	currency, unit       string
	paidFen, refundedFen *int64
	settlementVerified   bool
}

type buyerPackageEvidence struct {
	packageID, domesticTracking string
}

type buyerOrderEvidence struct {
	buyerID, purchaseID string
	settlement          buyerSettlementEvidence
	// Complete is set only for a verified full parcel list, never a partial
	// page or first result. No status observation here proves warehouse intake.
	packagesComplete bool
	packages         []buyerPackageEvidence
}

// Only comparisons leave this isolated candidate. No IDs, money, tracking,
// carrier narrative, addresses, or inferred logistics state are returned.
type buyerOrderProjection struct {
	purchaseReference, manualCost, domesticTracking string
	warehouseReceipt, officialShipment              string
}

// The caller must obtain both snapshots under independently verified Core and
// buyer authorization and recheck before exposing the projection. A failed
// lookup or changed manual link is not permission to overwrite old notes.
// This has no HTTP, DB, credential or production caller.
func projectBuyerOrder(start, current buyerOrderReadScope, rows []buyerOrderEvidence) (buyerOrderProjection, error) {
	if !start.valid() {
		return buyerOrderProjection{}, ErrInvalid
	}
	if start != current {
		return buyerOrderProjection{}, ErrConflict
	}
	if len(rows) == 0 {
		return buyerOrderProjection{}, errBuyerOrderNotObserved
	}
	if len(rows) != 1 || rows[0].buyerID != start.buyerID || rows[0].purchaseID != start.requestedPurchaseID {
		return buyerOrderProjection{}, ErrConflict
	}
	r, m := rows[0], start.manual
	out := buyerOrderProjection{
		purchaseReference: "reported", manualCost: "unknown", domesticTracking: "unknown",
		warehouseReceipt: "not_provided", officialShipment: "not_provided",
	}
	if m.purchaseID != "" {
		if m.purchaseID != r.purchaseID {
			// Never compare another linked purchase's cost or tracking as if
			// this result came from the existing association.
			out.purchaseReference = "different"
			return out, nil
		}
		out.purchaseReference = "match"
	}
	if start.wholePurchaseCostVerified {
		out.manualCost = compareBuyerCost(m.costCNY, r.settlement)
	}
	out.domesticTracking = compareBuyerPackages(m.tracking, r.packagesComplete, r.packages)
	return out, nil
}

func compareBuyerCost(manual string, evidence buyerSettlementEvidence) string {
	if !evidence.settlementVerified || evidence.currency != "CNY" || evidence.unit != "fen" ||
		evidence.paidFen == nil || evidence.refundedFen == nil {
		return "unknown"
	}
	paid, refunded := *evidence.paidFen, *evidence.refundedFen
	if paid < 0 || paid > buyerMaxCostFen || refunded < 0 || refunded > paid {
		return "unknown"
	}
	if manual == "" {
		return "reported"
	}
	if !buyerManualCost.MatchString(manual) {
		return "unknown"
	}
	whole, frac, _ := strings.Cut(manual, ".")
	amount, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return "unknown"
	}
	cents, err := strconv.ParseInt((frac + "00")[:2], 10, 64)
	if err != nil {
		return "unknown"
	}
	if amount*100+cents == paid-refunded {
		return "match"
	}
	return "different"
}

func compareBuyerPackages(manual string, complete bool, packages []buyerPackageEvidence) string {
	if !complete || len(packages) > 100 {
		return "unknown"
	}
	if len(packages) == 0 {
		// Empty observation proves neither not shipped nor no parcel exists.
		return "not_observed"
	}
	seen := make(map[string]bool, len(packages))
	for _, p := range packages {
		if !validID(p.packageID) || seen[p.packageID] {
			return "unknown"
		}
		seen[p.packageID] = true
	}
	if len(packages) > 1 {
		// Even if waybills repeat or one matches, each parcel is independent.
		return "multiple"
	}
	tracking := packages[0].domesticTracking
	if !buyerTrackingNumber.MatchString(tracking) {
		return "unknown"
	}
	if manual == "" {
		return "reported"
	}
	if manual == tracking {
		return "match"
	}
	return "different"
}

// Compare only already collected, independently authorized snapshots. No lookup,
// inferred warehouse receipt, fee allocation or mutation of the manual link.
func compareBuyerAndHXY(start, current buyerOrderReadScope, orders []buyerOrderEvidence, approved, latest hxyOrderEvidence, pages []hxyOrderPage) (hxyOrderProjection, error) {
	var zero hxyOrderProjection
	buyer, err := projectBuyerOrder(start, current, orders)
	if err != nil {
		return zero, err
	}
	if buyer.purchaseReference != "match" || buyer.domesticTracking != "match" {
		return zero, ErrConflict
	}
	now := time.Now()
	f, ok := approved.fence(now)
	g, stillValid := latest.fence(now)
	expected := hxyCoreOrder{
		store: hxyCoreStore{owner: start.owner, store: start.store, parentSeller: start.parentSeller, childSeller: start.childSeller, site: start.site, logistic: start.logistic},
		order: start.order, storeGeneration: start.storeGeneration,
		refs: hxyOrderReferences{domestic: start.manual.tracking, purchase1688: start.manual.purchaseID},
	}
	if !ok || !stillValid || f != g || approved.core != expected || latest.core != expected {
		return zero, ErrConflict
	}
	plan, err := planHXYOrderReads(f.scope)
	if err != nil || len(pages) != len(plan) {
		return zero, ErrInvalid
	}
	result := hxyOrderAccumulator{shop: f.shop}
	for i, page := range pages {
		if err := result.add(plan[i], expected.refs, page); err != nil {
			return zero, err
		}
	}
	p, err := result.projection()
	if err != nil {
		return zero, err
	}
	// A missing 1688 ID permits tracking comparison only. Never promote it to a verified purchase.
	if p.domesticTracking != "match" || (p.purchase1688Reference != "match" && p.purchase1688Reference != "not_reported") || !time.Now().Before(f.validThrough) {
		return zero, ErrConflict
	}
	return p, nil
}
