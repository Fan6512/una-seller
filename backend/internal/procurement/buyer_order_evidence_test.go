package procurement

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func buyerTestFen(v int64) *int64 { return &v }

func buyerTestOrder() (buyerOrderReadScope, buyerOrderEvidence) {
	scope := buyerOrderReadScope{
		owner: "owner", store: "store", parentSeller: "parent", childSeller: "child", site: "MLB", logistic: "remote",
		order: "20000000000001", storeGeneration: "generation-1", buyerBinding: "binding", buyerID: "buyer",
		requestedPurchaseID: "01234567890123456789", authRevision: 3, credentialRevision: 5,
		orderUpdatedAt: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC), wholePurchaseCostVerified: true,
		manual: buyerManualReference{revision: "rev1", purchaseID: "01234567890123456789", costCNY: "39.00", tracking: "SF/123"},
	}
	row := buyerOrderEvidence{
		buyerID: scope.buyerID, purchaseID: scope.requestedPurchaseID,
		settlement:       buyerSettlementEvidence{currency: "CNY", unit: "fen", paidFen: buyerTestFen(4500), refundedFen: buyerTestFen(600), settlementVerified: true},
		packagesComplete: true, packages: []buyerPackageEvidence{{"parcel1", "SF/123"}},
	}
	return scope, row
}

func TestBuyerOrderEvidenceProjection(t *testing.T) {
	s, row := buyerTestOrder()
	p, err := projectBuyerOrder(s, s, []buyerOrderEvidence{row})
	if err != nil || p != (buyerOrderProjection{"match", "match", "match", "not_provided", "not_provided"}) {
		t.Fatal(p, err)
	}
	// No local note: comparison is merely a reported observation, never a link.
	noManual := s
	noManual.manual = buyerManualReference{}
	p, err = projectBuyerOrder(noManual, noManual, []buyerOrderEvidence{row})
	if err != nil || p != (buyerOrderProjection{"reported", "reported", "reported", "not_provided", "not_provided"}) {
		t.Fatal(p, err)
	}
	// A tracking-only note must retain its provenance; matching cost/waybill is a clue.
	trackingOnly := s
	trackingOnly.manual.purchaseID = ""
	p, err = projectBuyerOrder(trackingOnly, trackingOnly, []buyerOrderEvidence{row})
	if err != nil || p.purchaseReference != "reported" || p.manualCost != "match" || p.domesticTracking != "match" {
		t.Fatal(p, err)
	}
	otherPurchase := s
	otherPurchase.manual.purchaseID = "99999999"
	p, err = projectBuyerOrder(otherPurchase, otherPurchase, []buyerOrderEvidence{row})
	if err != nil || p != (buyerOrderProjection{"different", "unknown", "unknown", "not_provided", "not_provided"}) {
		t.Fatal(p, err)
	}
	for _, tc := range []struct {
		name string
		rows []buyerOrderEvidence
		want error
	}{
		{"absent", nil, errBuyerOrderNotObserved},
		{"multiple", []buyerOrderEvidence{row, row}, ErrConflict},
		{"wrong buyer", []buyerOrderEvidence{{buyerID: "buyer2", purchaseID: s.requestedPurchaseID}}, ErrConflict},
		{"wrong exact order number", []buyerOrderEvidence{{buyerID: s.buyerID, purchaseID: s.requestedPurchaseID[1:]}}, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := projectBuyerOrder(s, s, tc.rows)
			if !errors.Is(err, tc.want) || got != (buyerOrderProjection{}) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestBuyerOrderEvidenceScopeFence(t *testing.T) {
	s, row := buyerTestOrder()
	for _, tc := range []struct {
		name   string
		mutate func(*buyerOrderReadScope)
	}{
		{"owner", func(s *buyerOrderReadScope) { s.owner += "2" }},
		{"store", func(s *buyerOrderReadScope) { s.store += "2" }},
		{"parent seller", func(s *buyerOrderReadScope) { s.parentSeller += "2" }},
		{"child seller", func(s *buyerOrderReadScope) { s.childSeller += "2" }},
		{"site", func(s *buyerOrderReadScope) { s.site = "MLM" }},
		{"logistic", func(s *buyerOrderReadScope) { s.logistic = "fulfillment" }},
		{"sale", func(s *buyerOrderReadScope) { s.order += "2" }},
		{"sale revision changed", func(s *buyerOrderReadScope) { s.orderUpdatedAt = s.orderUpdatedAt.Add(time.Microsecond) }},
		{"whole order allocation proof revoked", func(s *buyerOrderReadScope) { s.wholePurchaseCostVerified = false }},
		{"store generation", func(s *buyerOrderReadScope) { s.storeGeneration += "2" }},
		{"buyer binding", func(s *buyerOrderReadScope) { s.buyerBinding += "2" }},
		{"buyer id", func(s *buyerOrderReadScope) { s.buyerID += "2" }},
		{"requested order", func(s *buyerOrderReadScope) { s.requestedPurchaseID += "2" }},
		{"revoke or change authorization", func(s *buyerOrderReadScope) { s.authRevision++ }},
		{"credential rotation", func(s *buyerOrderReadScope) { s.credentialRevision++ }},
		{"manual revision", func(s *buyerOrderReadScope) { s.manual.revision += "2" }},
		{"manual cost", func(s *buyerOrderReadScope) { s.manual.costCNY = "40" }},
		{"manual link", func(s *buyerOrderReadScope) { s.manual.purchaseID = "39999999" }},
		{"manual tracking", func(s *buyerOrderReadScope) { s.manual.tracking = "ABC123" }},
		{"manual remove", func(s *buyerOrderReadScope) { s.manual = buyerManualReference{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := s
			tc.mutate(&current)
			got, err := projectBuyerOrder(s, current, []buyerOrderEvidence{row})
			if !errors.Is(err, ErrConflict) || got != (buyerOrderProjection{}) {
				t.Fatal(got, err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*buyerOrderReadScope)
	}{
		{"no buyer", func(s *buyerOrderReadScope) { s.buyerID = "" }},
		{"missing Core sale revision", func(s *buyerOrderReadScope) { s.orderUpdatedAt = time.Time{} }},
		{"noncanonical Core sale revision", func(s *buyerOrderReadScope) { s.orderUpdatedAt = s.orderUpdatedAt.In(time.FixedZone("offset", 3600)) }},
		{"no auth revision", func(s *buyerOrderReadScope) { s.authRevision = 0 }},
		{"no credential revision", func(s *buyerOrderReadScope) { s.credentialRevision = 0 }},
		{"blank requested order", func(s *buyerOrderReadScope) { s.requestedPurchaseID = "" }},
		{"trimmed identity not allowed", func(s *buyerOrderReadScope) { s.childSeller += " " }},
		{"manual without revision", func(s *buyerOrderReadScope) { s.manual.revision = "" }},
		{"manual fractional fen", func(s *buyerOrderReadScope) { s.manual.costCNY = "1.001" }},
		{"tracking-only missing cost", func(s *buyerOrderReadScope) { s.manual.purchaseID = ""; s.manual.costCNY = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := s
			tc.mutate(&invalid)
			got, err := projectBuyerOrder(invalid, invalid, []buyerOrderEvidence{row})
			if !errors.Is(err, ErrInvalid) || got != (buyerOrderProjection{}) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestBuyerOrderWholeCostAllocation(t *testing.T) {
	s, row := buyerTestOrder()
	// A purchase number may be referenced by multiple Core sales orders. Even a
	// complete CNY settlement and exact purchase/waybill match prove no allocation.
	s.wholePurchaseCostVerified = false
	for _, manual := range []buyerManualReference{s.manual, {}, {revision: "tracking-only", costCNY: "39", tracking: "SF/123"}} {
		s.manual = manual
		got, err := projectBuyerOrder(s, s, []buyerOrderEvidence{row})
		if err != nil || got.manualCost != "unknown" || got.domesticTracking == "unknown" {
			t.Fatal(got, err)
		}
	}
}

func TestBuyerOrderCostEvidence(t *testing.T) {
	_, row := buyerTestOrder()
	for _, tc := range []struct {
		name, manual, want string
		mutate             func(*buyerSettlementEvidence)
	}{
		{"exact decimal", "39", "match", nil},
		{"exact fractional decimal", "39.0", "match", nil},
		{"different cost", "38.99", "different", nil},
		{"cost not recorded", "", "reported", nil},
		{"unverified payment or refund", "39", "unknown", func(e *buyerSettlementEvidence) { e.settlementVerified = false }},
		{"unknown currency", "39", "unknown", func(e *buyerSettlementEvidence) { e.currency = "" }},
		{"other currency", "39", "unknown", func(e *buyerSettlementEvidence) { e.currency = "USD" }},
		{"unit not proved", "39", "unknown", func(e *buyerSettlementEvidence) { e.unit = "" }},
		{"whole unit is not fen", "39", "unknown", func(e *buyerSettlementEvidence) { e.unit = "yuan" }},
		{"missing paid", "0", "unknown", func(e *buyerSettlementEvidence) { e.paidFen = nil }},
		{"missing refund not zero", "45", "unknown", func(e *buyerSettlementEvidence) { e.refundedFen = nil }},
		{"explicit zero refund", "45", "match", func(e *buyerSettlementEvidence) { e.refundedFen = buyerTestFen(0) }},
		{"explicit fully refunded zero", "0", "match", func(e *buyerSettlementEvidence) { e.refundedFen = buyerTestFen(4500) }},
		{"negative", "0", "unknown", func(e *buyerSettlementEvidence) { e.paidFen = buyerTestFen(-1) }},
		{"negative refund", "0", "unknown", func(e *buyerSettlementEvidence) { e.refundedFen = buyerTestFen(-1) }},
		{"refund more than paid", "0", "unknown", func(e *buyerSettlementEvidence) { e.refundedFen = buyerTestFen(4501) }},
		{"maximum exact", "999999999999.99", "match", func(e *buyerSettlementEvidence) {
			e.paidFen = buyerTestFen(buyerMaxCostFen)
			e.refundedFen = buyerTestFen(0)
		}},
		{"over maximum", "0", "unknown", func(e *buyerSettlementEvidence) { e.paidFen = buyerTestFen(buyerMaxCostFen + 1) }},
		{"not a valid manual decimal", "39.001", "unknown", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := row.settlement
			if tc.mutate != nil {
				tc.mutate(&e)
			}
			if got := compareBuyerCost(tc.manual, e); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestBuyerOrderPackageEvidence(t *testing.T) {
	known := buyerPackageEvidence{"p1", "SF/123"}
	for _, tc := range []struct {
		name, manual, want string
		complete           bool
		packages           []buyerPackageEvidence
	}{
		{"known match", "SF/123", "match", true, []buyerPackageEvidence{known}},
		{"different", "SF/124", "different", true, []buyerPackageEvidence{known}},
		{"reported", "", "reported", true, []buyerPackageEvidence{known}},
		{"partial even if current matches", "SF/123", "unknown", false, []buyerPackageEvidence{known}},
		{"unobserved", "SF/123", "not_observed", true, nil},
		{"missing parcel id", "SF/123", "unknown", true, []buyerPackageEvidence{{"", "SF/123"}}},
		{"missing waybill", "SF/123", "unknown", true, []buyerPackageEvidence{{"p1", ""}}},
		{"invalid waybill", "SF/123", "unknown", true, []buyerPackageEvidence{{"p1", "SF\nPRIVATE"}}},
		{"multiple parcels same waybill", "SF/123", "multiple", true, []buyerPackageEvidence{known, {"p2", "SF/123"}}},
		{"multiple parcels one missing waybill", "SF/123", "multiple", true, []buyerPackageEvidence{known, {"p2", ""}}},
		{"duplicate parcel identity", "SF/123", "unknown", true, []buyerPackageEvidence{known, {"p1", "SF/124"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := compareBuyerPackages(tc.manual, tc.complete, tc.packages); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
	tooMany := make([]buyerPackageEvidence, 101)
	for i := range tooMany {
		tooMany[i] = buyerPackageEvidence{fmt.Sprint(i), "SF/123"}
	}
	if got := compareBuyerPackages("SF/123", true, tooMany); got != "unknown" {
		t.Fatal(got)
	}
}
