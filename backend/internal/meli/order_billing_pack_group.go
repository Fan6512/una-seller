package meli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBillingPackGroupRateLimited = errors.New("pack group diagnostic incomplete: rate limited")
var ErrBillingPackGroupSnapshotUnavailable = errors.New("pack group authorization snapshot unavailable")
var ErrBillingPackGroupSharedCoordinationEnabled = errors.New("pack group diagnostic unavailable with shared order coordination enabled")

// These operator-only reports contain hashes, counts and money, never provider
// payloads or credentials. Nothing in this file is a net-income source.
type BillingPackGroupReport struct {
	Pack             string                 `json:"pack"`
	LocalOrders      int                    `json:"local_orders"`
	PackHTTP         int                    `json:"pack_http"`
	PackMatches      bool                   `json:"pack_matches"`
	PackStatus       string                 `json:"pack_status_class"`
	HasStatusDetail  bool                   `json:"has_status_detail"`
	HasFamilyPack    bool                   `json:"has_family_pack"`
	SplitPack        bool                   `json:"split_pack"`
	CachedBilling    int                    `json:"cached_billing"`
	FetchedBilling   int                    `json:"fetched_billing"`
	DuplicateDetails int                    `json:"duplicate_details"`
	Shipments        []BillingGroupShipment `json:"shipments"`
	Orders           []BillingGroupOrder    `json:"orders"`
	Charges          []BillingGroupCharge   `json:"charges"`
	ScopeCounts      map[string]int         `json:"scope_counts"`
	Blockers         []string               `json:"blockers"`
	NetComputable    bool                   `json:"net_computable"`
}

type BillingGroupOrder struct {
	Order            string `json:"order"`
	Shipment         string `json:"shipment"`
	Status           string `json:"status_class"`
	RelationHTTP     int    `json:"relation_http"`
	ForwardMatches   bool   `json:"forward_matches"`
	ReturnShipments  int    `json:"return_shipments"`
	UnknownShipments int    `json:"unknown_shipments"`
	HasTax           bool   `json:"has_tax"`
	HasRefund        bool   `json:"has_refund"`
	BillingAvailable bool   `json:"billing_available"`
	NetComputable    bool   `json:"net_computable"`
}

type BillingGroupShipment struct {
	Shipment         string             `json:"shipment"`
	HTTP             int                `json:"http_status"`
	Evidence         string             `json:"evidence"`
	Orders           int                `json:"observed_orders"`
	Packs            int                `json:"observed_packs"`
	Sellers          int                `json:"observed_sellers"`
	SameSellerOrders int                `json:"observed_same_seller_orders"`
	LocalOrders      int                `json:"local_orders"`
	Matches          bool               `json:"matches"`
	CostsHTTP        int                `json:"costs_http"`
	Currency         string             `json:"currency"`
	SellerCost       string             `json:"seller_cost,omitempty"`
	Costs            []BillingGroupCost `json:"cost_evidence"`
}

type BillingGroupCost struct {
	Kind   string `json:"kind"`
	Seller string `json:"seller,omitempty"`
	Amount string `json:"amount"`
}

type BillingGroupCharge struct {
	Detail               string   `json:"detail"`
	Scope                string   `json:"scope"`
	Order                string   `json:"order,omitempty"`
	Type                 string   `json:"type_class"`
	Subtype              string   `json:"subtype_class"`
	Currency             string   `json:"currency"`
	Amount               string   `json:"amount"`
	Debited              string   `json:"debited_class"`
	Reversal             bool     `json:"reversal"`
	Pack                 string   `json:"pack,omitempty"`
	Shipment             string   `json:"shipment,omitempty"`
	RefOrders            []string `json:"ref_orders"`
	Operations           []string `json:"operations"`
	UniqueOrderOperation bool     `json:"unique_order_operation"`
}

type packGroupLocal struct {
	id, pack, shipment, seller, status string
	billing                            BillingOrderPreview
	operationScopeIncomplete           bool
}
type packGroupMember struct {
	Order    json.Number `json:"order_id"`
	Pack     json.Number `json:"pack_id"`
	Seller   json.Number `json:"seller_id"`
	Quantity json.Number `json:"requested_quantity"`
}

func packGroupSnapshotError(err error) error {
	if errors.Is(err, ErrStoreNotFound) {
		return ErrOrderAuthorizationChanged
	}
	return fmt.Errorf("%w: %w", ErrBillingPackGroupSnapshotUnavailable, err)
}

func packGroupChargeEqual(a, b BillingCharge) bool {
	a.SalesRefs = append([]BillingSaleRef(nil), a.SalesRefs...)
	b.SalesRefs = append([]BillingSaleRef(nil), b.SalesRefs...)
	less := func(refs []BillingSaleRef, i, j int) bool {
		if refs[i].OrderID != refs[j].OrderID {
			return refs[i].OrderID < refs[j].OrderID
		}
		if refs[i].OperationID != refs[j].OperationID {
			return refs[i].OperationID < refs[j].OperationID
		}
		return refs[i].TransactionUSD < refs[j].TransactionUSD
	}
	sort.Slice(a.SalesRefs, func(i, j int) bool { return less(a.SalesRefs, i, j) })
	sort.Slice(b.SalesRefs, func(i, j int) bool { return less(b.SalesRefs, i, j) })
	return reflect.DeepEqual(a, b)
}

func packGroupHash(id string) string {
	if id == "" {
		return ""
	}
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])[:12]
}

func packGroupClass(value string, allowed ...string) string {
	for _, v := range allowed {
		if v == value {
			return v
		}
	}
	if value == "" {
		return "missing"
	}
	return "other"
}

func packGroupMembership(code int, members []packGroupMember, local []packGroupLocal, child string) (BillingGroupShipment, bool) {
	out := BillingGroupShipment{HTTP: code, Evidence: "unknown", LocalOrders: len(local)}
	switch code {
	case 204:
		out.Evidence = "no_member_evidence"
	case 401:
		out.Evidence = "blocked_authentication"
	case 403:
		out.Evidence = "blocked_permission"
	case 404:
		out.Evidence = "blocked_not_found"
	case 429:
		out.Evidence = "rate_limited"
	case 200:
		out.Evidence = "membership_mismatch"
	default:
		return out, false
	}
	if code != 200 || len(members) == 0 {
		return out, false
	}
	orders, packs, sellers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	want := map[string]packGroupLocal{}
	for _, o := range local {
		want[o.id] = o
	}
	valid := len(want) == len(local)
	for _, m := range members {
		id, p, s := m.Order.String(), m.Pack.String(), m.Seller.String()
		if !billingIDsValid([]string{id}) || !billingIDsValid([]string{p}) || !billingIDsValid([]string{s}) || orders[id] {
			valid = false
		}
		quantity := m.Quantity.String()
		if !orderNumber(quantity) || quantity[0] == '0' {
			valid = false
		}
		orders[id], packs[p], sellers[s] = true, true, true
		o, ok := want[id]
		if !ok || o.pack != p || o.seller != s {
			valid = false
		}
		if s == child {
			out.SameSellerOrders++
		}
	}
	out.Orders, out.Packs, out.Sellers = len(orders), len(packs), len(sellers)
	out.Matches = valid && len(orders) == len(want)
	if out.Matches {
		out.Evidence = "complete_members_match"
	}
	return out, out.Matches
}

// Classify the union of all cached/batched charges. A repeated detail is never
// summed. Even CCSI with one sales reference remains shipment scoped when shared.
func packGroupCharges(local []packGroupLocal, membership map[string]bool) ([]BillingGroupCharge, map[string]int, error) {
	byOrder := map[string]packGroupLocal{}
	shipmentCounts := map[string]int{}
	operationOwners := map[string]map[string]bool{}
	for _, o := range local {
		byOrder[o.id] = o
		if o.shipment != "" {
			shipmentCounts[o.shipment]++
		}
		for _, c := range o.billing.Charges {
			for _, r := range c.SalesRefs {
				if operationOwners[r.OperationID] == nil {
					operationOwners[r.OperationID] = map[string]bool{}
				}
				operationOwners[r.OperationID][r.OrderID] = true
			}
		}
	}
	seen := map[string]BillingCharge{}
	result := []BillingGroupCharge{}
	counts := map[string]int{"order_scoped": 0, "pack_scoped": 0, "shipment_scoped": 0, "shared_multi_order": 0, "unknown_scope": 0}
	for _, o := range local {
		for _, c := range o.billing.Charges {
			if c.DetailID != "" {
				if old, ok := seen[c.DetailID]; ok {
					if !packGroupChargeEqual(old, c) {
						return nil, nil, ErrOrderBillingInvalid
					}
					continue
				}
				seen[c.DetailID] = c
			}
			scope, order := "unknown_scope", ""
			refs := map[string]bool{}
			operations := map[string]bool{}
			baseValid := billingIDsValid([]string{c.DetailID}) && billingMoneyPattern.MatchString(c.Amount) && len(c.Currency) == 3
			valid := baseValid
			validRefs := true
			for _, r := range c.SalesRefs {
				refs[r.OrderID] = true
				operations[r.OperationID] = true
				validRefs = validRefs && billingIDsValid([]string{r.OrderID}) && billingIDsValid([]string{r.OperationID})
				member, ok := byOrder[r.OrderID]
				if !ok || !billingIDsValid([]string{r.OperationID}) || len(operationOwners[r.OperationID]) != 1 || (c.PackID != "" && c.PackID != member.pack) || (c.ShipmentID != "" && c.ShipmentID != member.shipment) {
					valid = false
				}
				order = r.OrderID
			}
			uniqueOrderOperation := valid && validRefs && len(refs) == 1 && len(operations) == 1 &&
				!byOrder[order].operationScopeIncomplete
			if valid && validRefs && len(refs) > 1 {
				scope = "shared_multi_order"
			} else if valid {
				switch {
				case c.Subtype == "CCSI":
					// A sales reference is not an allocation.
					if c.ShipmentID != "" && shipmentCounts[c.ShipmentID] > 0 {
						scope = "shipment_scoped"
					}
				case uniqueOrderOperation && membership[order] && c.DebitedFromOperation == "YES":
					scope = "order_scoped"
				case len(refs) == 0 && c.ShipmentID != "" && shipmentCounts[c.ShipmentID] > 0:
					scope = "shipment_scoped"
				case len(refs) == 0 && c.PackID == o.pack:
					scope = "pack_scoped"
				}
			}
			if scope != "order_scoped" {
				order = ""
			}
			counts[scope]++
			x := BillingGroupCharge{Detail: packGroupHash(c.DetailID), Scope: scope, Order: packGroupHash(order), Type: packGroupClass(c.Type, "CHARGE", "BONUS", "REFUND"), Subtype: packGroupClass(c.Subtype, "CCSI", "CVMPI", "CVMPCB", "CVMLCB", "CV"), Currency: packGroupClass(c.Currency, "USD", "BRL", "MXN", "ARS", "CLP", "COP", "PEN"), Amount: c.Amount, Debited: packGroupClass(c.DebitedFromOperation, "YES", "NO"), Reversal: c.ReversalOf != "", Pack: packGroupHash(c.PackID), Shipment: packGroupHash(c.ShipmentID), UniqueOrderOperation: uniqueOrderOperation}
			for id := range refs {
				x.RefOrders = append(x.RefOrders, packGroupHash(id))
			}
			sort.Strings(x.RefOrders)
			for id := range operations {
				x.Operations = append(x.Operations, packGroupHash(id))
				if len(operationOwners[id]) != 1 {
					x.UniqueOrderOperation = false
				}
			}
			sort.Strings(x.Operations)
			result = append(result, x)
		}
	}
	return result, counts, nil
}

// packGroupEstimatePreview reuses the original Billing inputs, not the estimated net.
func packGroupEstimatePreview(raw []byte, evidence string, scope OrderScope, o packGroupLocal) *BillingOrderPreview {
	var saved storedBillingEstimate
	if len(raw) == 0 || json.Unmarshal(raw, &saved) != nil ||
		saved.Source != ExpectedNetBillingEstimate || saved.Evidence != evidence ||
		saved.ObservedAt.IsZero() || !saved.calculationValid() {
		return nil
	}
	calc := saved.Calculation
	if calc.Scope.Site != scope.Site || calc.Scope.Logistic != scope.Logistic ||
		calc.OrderID != o.id || calc.PackID != o.pack || calc.ShipmentID != o.shipment ||
		!calc.Billing.Available || calc.Billing.OrderID != o.id ||
		calc.Billing.CheckedAt == nil || calc.Billing.CheckedAt.IsZero() {
		return nil
	}
	return &calc.Billing
}

// ProbeBillingPackGroup is strictly diagnostic. The read-only transaction also
// covers credential use: expired credentials are refused, never refreshed.
func (s *Service) ProbeBillingPackGroup(ctx context.Context, owner, store string, scope OrderScope, pack string) (BillingPackGroupReport, error) {
	out := BillingPackGroupReport{Pack: packGroupHash(pack), Orders: []BillingGroupOrder{}, Shipments: []BillingGroupShipment{}, Charges: []BillingGroupCharge{}, Blockers: []string{}}
	if !validUUID(owner) || !validUUID(store) || !orderScopeValid(scope) || !billingIDsValid([]string{pack}) {
		return out, ErrOrderBillingInvalid
	}
	// orderGET's shared coordinator writes a coordination row. Fail closed so
	// this explicitly read-only diagnostic can never enter that path.
	if s.sharedOrderCoordination {
		return out, ErrBillingPackGroupSharedCoordinationEnabled
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	// Share the collector's existing advisory lock without writing its attempts,
	// so separate diagnostic processes cannot duplicate a live Billing pass.
	var locked bool
	if err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, billingCollectorLock).Scan(&locked); err != nil {
		return out, err
	}
	if !locked {
		return out, ErrOrderBusy
	}
	var row tokenSnapshot
	err = tx.QueryRow(ctx, `SELECT seller_id,status,access_token_ciphertext,access_token_expires_at,refresh_lock::text,marketplaces,marketplaces_status,NOT operations_enabled FROM app.meli_store_connections WHERE id=$1::uuid AND owner_user_id=$2::uuid`, store, owner).Scan(&row.sellerID, &row.status, &row.accessCipher, &row.expires, &row.lock, &row.marketsJSON, &row.marketsStatus, &row.operationsPaused)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrOrderNotFound
	}
	if err != nil {
		return out, err
	}
	// Do not call RequireSiteConnection: that path can persist an OAuth refresh.
	if row.lock != nil || row.expires == nil || !row.expires.After(time.Now().Add(refreshAhead)) {
		return out, ErrReauthorizationRequired
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return out, err
	}
	child := ""
	mappings := 0
	for _, m := range auth.Markets {
		if m.SiteID == scope.Site && m.LogisticType == scope.Logistic {
			child = m.UserID.String()
			mappings++
		}
	}
	if !auth.Verified || mappings != 1 || !billingIDsValid([]string{child}) {
		return out, ErrSiteNotAuthorized
	}
	// A repeatable-read business snapshot is not a live authorization check.
	checkCurrent := func() error {
		current, err := s.snapshot(ctx, owner, store)
		if err != nil {
			return packGroupSnapshotError(err)
		}
		if current.operationsPaused {
			return ErrStoreOperationsPaused
		}
		if current.lock != nil || current.status != row.status ||
			current.sellerID != row.sellerID || current.marketsStatus != row.marketsStatus ||
			!reflect.DeepEqual(current.accessCipher, row.accessCipher) ||
			!reflect.DeepEqual(current.marketsJSON, row.marketsJSON) ||
			current.expires == nil || !current.expires.Equal(*row.expires) ||
			!current.expires.After(time.Now().Add(refreshAhead)) {
			return ErrOrderAuthorizationChanged
		}
		return nil
	}
	// Include local members in other Packs sharing the selected shipments.
	groupFingerprint := func(q interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}) (string, error) {
		var digest string
		err := q.QueryRow(ctx, `SELECT encode(sha256(convert_to(COALESCE(
		jsonb_agg(jsonb_build_array(`+expectedProfitEvidence+`,
		o.expected_profit_billing_attempt,o.expected_profit_billing_estimate)
		ORDER BY o.seller_id,o.order_id),'[]'::jsonb)::text,'UTF8')),'hex')
		FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
		WHERE o.store_id=$1::uuid AND o.site_id=$2 AND o.logistic_type=$3
		AND ((o.seller_id=$4 AND o.pack_id=$5) OR o.shipment_id IN (
		SELECT x.shipment_id FROM app.meli_orders x WHERE x.store_id=$1::uuid
		AND x.site_id=$2 AND x.logistic_type=$3 AND x.seller_id=$4 AND x.pack_id=$5
		AND COALESCE(x.shipment_id,'')<>''))`, store, scope.Site, scope.Logistic, child, pack).Scan(&digest)
		return digest, err
	}
	initialGroup, err := groupFingerprint(tx)
	if err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, `SELECT o.order_id,COALESCE(o.pack_id,''),COALESCE(o.shipment_id,''),o.seller_id,o.status,o.last_updated,o.billing_snapshot,
o.expected_profit_billing_attempt,o.expected_profit_billing_estimate,`+expectedProfitEvidence+`
FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
WHERE o.store_id=$1::uuid AND o.site_id=$2 AND o.logistic_type=$3 AND o.seller_id=$4 AND o.pack_id=$5 ORDER BY o.order_id LIMIT 61`, store, scope.Site, scope.Logistic, child, pack)
	if err != nil {
		return out, err
	}
	local := []packGroupLocal{}
	ids := []string{}
	shipments := map[string]bool{}
	missingShipment := false
	for rows.Next() {
		var o packGroupLocal
		var data, attempt, estimate []byte
		var evidence string
		var lastUpdated time.Time
		if err = rows.Scan(&o.id, &o.pack, &o.shipment, &o.seller, &o.status, &lastUpdated, &data, &attempt, &estimate, &evidence); err != nil {
			rows.Close()
			return out, err
		}
		if len(data) > 0 {
			var cached storedOrderBilling
			if json.Unmarshal(data, &cached) != nil {
				rows.Close()
				return out, ErrOrderBillingInvalid
			}
			if cached.ShipmentID == o.shipment && cached.Preview.OrderID == o.id && cached.Preview.Available && cached.Preview.CheckedAt != nil &&
				!cached.Preview.CheckedAt.IsZero() && !cached.Preview.CheckedAt.Before(lastUpdated) {
				o.billing = cached.Preview
				out.CachedBilling++
			}
		}
		if !o.billing.Available && len(attempt) > 0 {
			var cached billingCollectionAttempt
			if json.Unmarshal(attempt, &cached) != nil {
				rows.Close()
				return out, ErrOrderBillingInvalid
			}
			if cached.Evidence == evidence && cached.Preview != nil && cached.Preview.Available && cached.Preview.OrderID == o.id && cached.Preview.CheckedAt != nil {
				o.billing = *cached.Preview
				out.CachedBilling++
			}
		}
		if !o.billing.Available {
			if preview := packGroupEstimatePreview(estimate, evidence, scope, o); preview != nil {
				o.billing = *preview
				out.CachedBilling++
			}
		}
		local = append(local, o)
		ids = append(ids, o.id)
		if o.shipment == "" {
			missingShipment = true
		} else {
			shipments[o.shipment] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	if !billingIDsValid(ids) {
		return out, ErrOrderBillingInvalid
	}
	out.LocalOrders = len(local)
	out.SplitPack = len(shipments) > 1
	if out.SplitPack {
		out.Blockers = append(out.Blockers, "pack_split_across_shipments")
	}
	if missingShipment {
		out.Blockers = append(out.Blockers, "missing_shipment")
	}
	// The existing request gate serializes and paces every read and tracks 429.
	stopRead := func(readErr error) error {
		switch {
		case errors.Is(readErr, ErrOrderAuthorizationChanged):
			out.Blockers = append(out.Blockers, "authorization_changed_stop")
			return readErr
		case errors.Is(readErr, ErrBillingPackGroupSnapshotUnavailable):
			out.Blockers = append(out.Blockers, "authorization_snapshot_unavailable_stop")
			return readErr
		case errors.Is(readErr, ErrOrderBusy):
			out.Blockers = append(out.Blockers, "request_busy_stop")
			return ErrOrderBusy
		default:
			return nil
		}
	}
	read := func(path string, target any) (int, error) {
		if err := checkCurrent(); err != nil {
			return 0, err
		}
		code, err := s.orderGET(ctx, auth.AccessToken, path, target)
		if authErr := checkCurrent(); authErr != nil {
			return code, authErr
		}
		var limited *OrderRateLimitError
		if errors.As(err, &limited) {
			code = 429
		}
		return code, err
	}
	var official struct {
		ID     json.Number `json:"id"`
		Orders []struct {
			ID json.Number `json:"id"`
		} `json:"orders"`
		Shipment struct {
			ID json.Number `json:"id"`
		} `json:"shipment"`
		Family json.Number     `json:"family_pack_id"`
		Status string          `json:"status"`
		Detail json.RawMessage `json:"status_detail"`
	}
	code, readErr := read("/marketplace/orders/pack/"+pack, &official)
	out.PackHTTP = code
	if stopErr := stopRead(readErr); stopErr != nil {
		return out, stopErr
	}
	if code == 429 {
		out.Blockers = append(out.Blockers, "rate_limited_stop")
		return out, ErrBillingPackGroupRateLimited
	}
	got := map[string]bool{}
	matches := readErr == nil && code == 200 && official.ID.String() == pack && len(official.Orders) == len(local)
	for _, o := range official.Orders {
		id := o.ID.String()
		if got[id] {
			matches = false
		}
		got[id] = true
	}
	for _, o := range local {
		if !got[o.id] || official.Shipment.ID.String() != o.shipment {
			matches = false
		}
	}
	out.PackMatches = matches
	out.HasFamilyPack = official.Family != ""
	out.HasStatusDetail = len(official.Detail) > 0 && string(official.Detail) != "null"
	out.PackStatus = packGroupClass(official.Status, "paid", "cancelled", "released", "pending", "closed")
	if code == 200 && errors.Is(readErr, ErrListingResponse) {
		out.Blockers = append(out.Blockers, "pack_response_unparseable")
	} else if code != 200 || readErr != nil {
		out.Blockers = append(out.Blockers, "pack_response_unavailable")
	} else if !matches {
		out.Blockers = append(out.Blockers, "pack_membership_mismatch_or_unknown")
	}
	if code == 401 || code == 403 {
		out.Blockers = append(out.Blockers, "blocked_authorization")
	}
	verified := map[string]bool{}
	for _, o := range local {
		r := BillingGroupOrder{Order: packGroupHash(o.id), Shipment: packGroupHash(o.shipment), Status: packGroupClass(o.status, "paid", "cancelled", "refunded", "partially_refunded")}
		var links []struct {
			ID   json.Number `json:"id"`
			Type string      `json:"type"`
		}
		code, e := read("/orders/"+o.id+"/shipments", &links)
		r.RelationHTTP = code
		if stopErr := stopRead(e); stopErr != nil {
			return out, stopErr
		}
		if code == 429 {
			out.Blockers = append(out.Blockers, "rate_limited_stop")
			return out, ErrBillingPackGroupRateLimited
		}
		forward := 0
		correct := true
		seen := map[string]bool{}
		for _, l := range links {
			id := l.ID.String()
			if !billingIDsValid([]string{id}) || seen[id] {
				correct = false
			}
			seen[id] = true
			switch l.Type {
			case "forward":
				forward++
				correct = correct && id == o.shipment
			case "return", "return_to_buyer":
				r.ReturnShipments++
			default:
				r.UnknownShipments++
			}
		}
		r.ForwardMatches = e == nil && code == 200 && correct && forward == 1 && r.UnknownShipments == 0
		verified[o.id] = matches && r.ForwardMatches
		if !r.ForwardMatches {
			out.Blockers = append(out.Blockers, "order_shipment_membership_unknown")
		}
		out.Orders = append(out.Orders, r)
		if code == 401 || code == 403 {
			out.Blockers = append(out.Blockers, "blocked_authorization")
		}
	}
	shipmentIDs := []string{}
	for id := range shipments {
		shipmentIDs = append(shipmentIDs, id)
	}
	sort.Strings(shipmentIDs)
	for _, id := range shipmentIDs {
		if !billingIDsValid([]string{id}) {
			out.Blockers = append(out.Blockers, "missing_shipment")
			continue
		}
		// Compare the entire authorized local shipment, including other Packs.
		cache, err := tx.Query(ctx, `SELECT order_id,COALESCE(pack_id,''),seller_id FROM app.meli_orders WHERE store_id=$1::uuid AND site_id=$2 AND logistic_type=$3 AND shipment_id=$4`, store, scope.Site, scope.Logistic, id)
		if err != nil {
			return out, err
		}
		all := []packGroupLocal{}
		for cache.Next() {
			var o packGroupLocal
			if err = cache.Scan(&o.id, &o.pack, &o.seller); err != nil {
				cache.Close()
				return out, err
			}
			all = append(all, o)
		}
		err = cache.Err()
		cache.Close()
		if err != nil {
			return out, err
		}
		var members []packGroupMember
		code, e := read("/shipments/"+id+"/orders", &members)
		if stopErr := stopRead(e); stopErr != nil {
			return out, stopErr
		}
		r, ok := packGroupMembership(code, members, all, child)
		if e != nil && code == 200 {
			r.Matches = false
			r.Evidence = "invalid_response"
			ok = false
		}
		r.Shipment = packGroupHash(id)
		// This probe reads Billing only for the selected Pack. Even complete
		// Shipment membership cannot prove operation uniqueness across Packs.
		crossPack := r.Packs > 1
		for _, member := range all {
			if member.pack != pack {
				crossPack = true
			}
		}
		if crossPack {
			out.Blockers = append(out.Blockers, "cross_pack_operation_scope_incomplete")
		}
		for i := range local {
			o := &local[i]
			if o.shipment == id {
				o.operationScopeIncomplete = crossPack
				verified[o.id] = verified[o.id] && ok && !crossPack
			}
		}
		if !ok {
			out.Blockers = append(out.Blockers, "shipment_"+r.Evidence)
		}
		if code == 429 {
			out.Shipments = append(out.Shipments, r)
			out.Blockers = append(out.Blockers, "rate_limited_stop")
			return out, ErrBillingPackGroupRateLimited
		}
		var costs struct {
			Currency string `json:"currency_id"`
			Senders  []struct {
				User      json.Number `json:"user_id"`
				Cost      json.Number `json:"cost"`
				Discounts []struct {
					Rate     json.Number `json:"rate"`
					Promoted json.Number `json:"promoted_amount"`
				} `json:"discounts"`
				Compensations []struct {
					Amount json.Number `json:"amount"`
				} `json:"compensations"`
			} `json:"senders"`
			Receiver struct {
				Details []struct {
					Sender json.Number `json:"sender_id"`
					Amount json.Number `json:"amount"`
				} `json:"cost_details"`
			} `json:"receiver"`
		}
		code, e = read("/marketplace/shipments/"+id+"/costs", &costs)
		r.CostsHTTP = code
		if stopErr := stopRead(e); stopErr != nil {
			return out, stopErr
		}
		if code == 429 {
			out.Shipments = append(out.Shipments, r)
			out.Blockers = append(out.Blockers, "rate_limited_stop")
			return out, ErrBillingPackGroupRateLimited
		}
		if e == nil && code == 200 {
			r.Currency = packGroupClass(costs.Currency, "USD", "BRL", "MXN", "ARS", "CLP", "COP", "PEN")
			senderSeen := map[string]bool{}
			for _, sender := range costs.Senders {
				seller := sender.User.String()
				if !billingIDsValid([]string{seller}) || !billingMoneyPattern.MatchString(sender.Cost.String()) || senderSeen[seller] {
					return out, ErrOrderBillingInvalid
				}
				senderSeen[seller] = true
				r.Costs = append(r.Costs, BillingGroupCost{Kind: "shipment_seller_cost", Seller: packGroupHash(seller), Amount: sender.Cost.String()})
				if seller == child {
					r.SellerCost = sender.Cost.String()
				}
				for _, d := range sender.Discounts {
					for _, v := range []struct {
						kind  string
						value json.Number
					}{{"discount_rate", d.Rate}, {"discount_promoted_amount", d.Promoted}} {
						if v.value != "" {
							if !billingMoneyPattern.MatchString(v.value.String()) {
								return out, ErrOrderBillingInvalid
							}
							r.Costs = append(r.Costs, BillingGroupCost{Kind: v.kind, Seller: packGroupHash(seller), Amount: v.value.String()})
						}
					}
				}
				for _, c := range sender.Compensations {
					if !billingMoneyPattern.MatchString(c.Amount.String()) {
						return out, ErrOrderBillingInvalid
					}
					r.Costs = append(r.Costs, BillingGroupCost{Kind: "compensation", Seller: packGroupHash(seller), Amount: c.Amount.String()})
				}
			}
			for _, d := range costs.Receiver.Details {
				if !billingMoneyPattern.MatchString(d.Amount.String()) || !billingIDsValid([]string{d.Sender.String()}) {
					return out, ErrOrderBillingInvalid
				}
				r.Costs = append(r.Costs, BillingGroupCost{Kind: "receiver_cost_detail", Seller: packGroupHash(d.Sender.String()), Amount: d.Amount.String()})
			}
		}
		if e != nil || code != 200 || r.SellerCost == "" {
			out.Blockers = append(out.Blockers, "shipment_cost_evidence_incomplete")
		}
		out.Shipments = append(out.Shipments, r)
	}
	missing := []string{}
	for _, o := range local {
		if !o.billing.Available {
			missing = append(missing, o.id)
		}
	}
	if len(missing) > 0 {
		path, err := billingPath(missing, child)
		if err != nil {
			return out, err
		}
		var raw json.RawMessage
		code, e := read(path, &raw)
		if stopErr := stopRead(e); stopErr != nil {
			return out, stopErr
		}
		if code == 429 {
			out.Blockers = append(out.Blockers, "rate_limited_stop")
			return out, ErrBillingPackGroupRateLimited
		}
		if code == 200 && e == nil {
			page, err := parseBillingPreview(raw, missing)
			if err != nil {
				out.Blockers = append(out.Blockers, "billing_response_rejected_no_accounting")
				return out, err
			}
			for _, item := range page.Items {
				for i := range local {
					if local[i].id == item.OrderID {
						local[i].billing = item
						if item.Available {
							out.FetchedBilling++
						}
					}
				}
			}
		} else {
			out.Blockers = append(out.Blockers, "billing_unavailable")
		}
	}
	for i, o := range local {
		r := &out.Orders[i]
		r.BillingAvailable = o.billing.Available
		r.HasTax = len(o.billing.Taxes) > 0
		r.HasRefund = o.status == "refunded" || o.status == "partially_refunded"
		hasOtherAdjustment := false
		for _, c := range o.billing.Charges {
			if c.ReversalOf != "" || c.Type == "REFUND" {
				r.HasRefund = true
			} else if c.Type != "CHARGE" {
				hasOtherAdjustment = true
			}
		}
		if hasOtherAdjustment {
			out.Blockers = append(out.Blockers, "billing_adjustment_review")
		}
		if !o.billing.Available {
			out.Blockers = append(out.Blockers, "billing_incomplete")
		}
		if r.HasTax || r.HasRefund || r.ReturnShipments > 0 || o.status != "paid" {
			out.Blockers = append(out.Blockers, "refund_tax_or_nonpaid_review")
		}
	}
	currentGroup, err := groupFingerprint(s.db)
	if err != nil {
		return out, err
	}
	if currentGroup != initialGroup {
		out.Blockers = append(out.Blockers, "order_group_changed_stop")
		return out, ErrOrderAuthorizationChanged
	}
	if err := checkCurrent(); err != nil {
		return out, stopRead(err)
	}
	out.Charges, out.ScopeCounts, err = packGroupCharges(local, verified)
	if err != nil {
		out.Charges = nil
		out.Blockers = append(out.Blockers, "conflicting_billing_detail")
		return out, err
	}
	for _, o := range local {
		out.DuplicateDetails += len(o.billing.Charges)
	}
	out.DuplicateDetails -= len(out.Charges)
	// Attribution alone does not establish complete net proceeds or settlement.
	out.Blockers = append(out.Blockers, "net_contract_not_established_no_allocation")
	if err = tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// InventoryBillingGroups reads business data only, without OAuth or provider calls.
func InventoryBillingGroups(ctx context.Context, db *pgxpool.Pool) (json.RawMessage, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var result json.RawMessage
	err = tx.QueryRow(ctx, `WITH orders AS (
 SELECT o.*,c.owner_user_id FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
), groups AS (
 SELECT owner_user_id,store_id,site_id,logistic_type,seller_id,'pack' AS kind,pack_id AS group_id FROM orders WHERE COALESCE(pack_id,'')<>''
 UNION SELECT owner_user_id,store_id,site_id,logistic_type,seller_id,'shipment',shipment_id FROM orders WHERE COALESCE(shipment_id,'')<>''
), report AS (
 SELECT left(encode(sha256(convert_to(g.owner_user_id::text,'UTF8')),'hex'),12) AS owner,
 left(encode(sha256(convert_to(g.store_id::text,'UTF8')),'hex'),12) AS store,g.site_id,g.logistic_type,
 left(encode(sha256(convert_to(g.seller_id,'UTF8')),'hex'),12) AS seller,g.kind,
 left(encode(sha256(convert_to(g.group_id,'UTF8')),'hex'),12) AS group_id,
 count(*) AS orders,count(*) FILTER(WHERE o.status='paid') AS paid,
 count(*) FILTER(WHERE o.status='cancelled') AS cancelled,
 count(*) FILTER(WHERE o.status IN ('refunded','partially_refunded')) AS refunds,
 count(*) FILTER(WHERE o.billing_snapshot->'preview'->>'available'='true') AS billing_snapshots,
 count(*) FILTER(WHERE o.expected_profit_billing_estimate IS NOT NULL) AS estimates,
 count(DISTINCT o.pack_id) AS packs,count(DISTINCT o.shipment_id) AS shipments,
 (SELECT count(DISTINCT x.seller_id) FROM orders x WHERE x.owner_user_id=g.owner_user_id AND CASE WHEN g.kind='pack' THEN x.pack_id ELSE x.shipment_id END=g.group_id) AS sellers_across_owner,
 (SELECT count(DISTINCT x.pack_id) FROM orders x WHERE x.owner_user_id=g.owner_user_id AND CASE WHEN g.kind='pack' THEN x.pack_id ELSE x.shipment_id END=g.group_id) AS packs_across_owner
 FROM groups g JOIN orders o ON (o.store_id,o.site_id,o.logistic_type,o.seller_id)=(g.store_id,g.site_id,g.logistic_type,g.seller_id)
 AND CASE WHEN g.kind='pack' THEN o.pack_id ELSE o.shipment_id END=g.group_id
 GROUP BY g.owner_user_id,g.store_id,g.site_id,g.logistic_type,g.seller_id,g.kind,g.group_id
)
SELECT jsonb_build_object('observed_at',now(),'groups',COALESCE(jsonb_agg(to_jsonb(report) ORDER BY kind,store,site_id,group_id),'[]'::jsonb)) FROM report`).Scan(&result)
	if err != nil {
		return nil, fmt.Errorf("group inventory unavailable")
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
