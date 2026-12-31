package procurement

import (
	"context"
	"fmt"
	"time"
)

// SalesLink is a server-side snapshot. Neither desktop nor supplier supplies scope.
type SalesLink struct {
	Owner, Store, Parent, Child, Site, Logistic, Order, Generation string
	UpdatedAt                                                      time.Time
	ManualRevision, Purchase, Cost, Tracking                       string
	Shared                                                         bool
}

type BuyerGrant struct {
	Link                                           SalesLink
	Binding, Buyer                                 string
	AuthRevision, CredentialRevision               int64
	Expires                                        time.Time
	HistoricalOrders, Logistics, WholeCostVerified bool
}

// BuyerReader requires an independent, server-side buyer binding. Resolve must
// check revocation, scopes and allocation. Read uses only that credential.
// Provider-specific OAuth and wire formats remain disabled pending approval.
type BuyerReader interface {
	Resolve(context.Context, SalesLink) (BuyerGrant, error)
	Read(context.Context, BuyerGrant) ([]BuyerRecord, error)
}

type BuyerParcel struct{ ID, Tracking string }
type BuyerRecord struct {
	Buyer, Purchase                            string
	Currency, Unit                             string
	Paid, Refunded                             *int64
	Settled, ParcelsComplete, Split, Exception bool
	Parcels                                    []BuyerParcel
}

type BuyerReport struct {
	Reference string   `json:"reference"`
	Cost      string   `json:"cost"`
	Domestic  string   `json:"domestic"`
	Net       string   `json:"net_cny,omitempty"`
	Refund    string   `json:"refund_cny,omitempty"`
	Tracking  []string `json:"tracking,omitempty"`
	Review    bool     `json:"review"`
	Revision  string   `json:"revision"`
}

func ReadBuyer(ctx context.Context, reader BuyerReader, snapshot func(context.Context) (SalesLink, error)) (BuyerReport, error) {
	var zero BuyerReport
	link, err := snapshot(ctx)
	if err != nil {
		return zero, err
	}
	if !buyerPurchaseNumber.MatchString(link.Purchase) || link.ManualRevision == "" {
		return zero, ErrInvalid
	}
	grant, err := reader.Resolve(ctx, link)
	if err != nil || grant.Link != link || !grant.HistoricalOrders || !grant.Expires.After(time.Now()) {
		return zero, ErrConflict
	}
	scope := buyerOrderReadScope{
		owner: link.Owner, store: link.Store, parentSeller: link.Parent, childSeller: link.Child, site: link.Site, logistic: link.Logistic, order: link.Order, storeGeneration: link.Generation,
		buyerBinding: grant.Binding, buyerID: grant.Buyer, requestedPurchaseID: link.Purchase, authRevision: grant.AuthRevision, credentialRevision: grant.CredentialRevision, orderUpdatedAt: link.UpdatedAt,
		manual:                    buyerManualReference{link.ManualRevision, link.Purchase, link.Cost, link.Tracking},
		wholePurchaseCostVerified: grant.WholeCostVerified && !link.Shared,
	}
	if !scope.valid() {
		return zero, ErrInvalid
	}
	rows, err := reader.Read(ctx, grant)
	if err != nil {
		return zero, ErrInvalid
	}
	latest, err := reader.Resolve(ctx, link)
	if err != nil || latest != grant {
		return zero, ErrConflict
	}
	current, err := snapshot(ctx)
	if err != nil || current != link || !grant.Expires.After(time.Now()) || ctx.Err() != nil {
		return zero, ErrConflict
	}
	out := BuyerReport{Reference: "unknown", Cost: "unknown", Domestic: "unknown", Review: true, Revision: link.ManualRevision}
	if len(rows) != 1 {
		if len(rows) == 0 {
			out.Reference = "not_observed"
		} else {
			out.Reference = "multiple"
		}
		return out, nil
	}
	row := rows[0]
	evidence := buyerOrderEvidence{buyerID: row.Buyer, purchaseID: row.Purchase,
		settlement:       buyerSettlementEvidence{row.Currency, row.Unit, row.Paid, row.Refunded, row.Settled && !row.Exception && !row.Split},
		packagesComplete: grant.Logistics && row.ParcelsComplete && len(row.Parcels) <= 100}
	if evidence.packagesComplete {
		for _, p := range row.Parcels {
			if !buyerTrackingNumber.MatchString(p.Tracking) {
				evidence.packagesComplete = false
				break
			}
			evidence.packages = append(evidence.packages, buyerPackageEvidence{p.ID, p.Tracking})
		}
	}
	projection, err := projectBuyerOrder(scope, scope, []buyerOrderEvidence{evidence})
	if err != nil {
		return zero, err
	}
	out.Reference, out.Cost, out.Domestic = projection.purchaseReference, projection.manualCost, projection.domesticTracking
	if out.Cost != "unknown" {
		amount := func(fen int64) string { return fmt.Sprintf("%d.%02d", fen/100, fen%100) }
		out.Net = amount(*row.Paid - *row.Refunded)
		out.Refund = amount(*row.Refunded)
	}
	if out.Domestic != "unknown" {
		for _, p := range evidence.packages {
			out.Tracking = append(out.Tracking, p.domesticTracking)
		}
	}
	out.Review = out.Cost != "match" || out.Domestic != "match" || out.Refund != "0.00"
	return out, nil
}
