package meli

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// Observations are not permissions. A failed or absent observation is unknown,
// never evidence that a store is suspended or no notice exists.
type StoreInformation struct {
	StoreID             string                    `json:"store_id"`
	StoreName           string                    `json:"store_name"`
	Authorization       string                    `json:"authorization"`
	OperationsEnabled   bool                      `json:"operations_enabled"`
	OperationModeStatus string                    `json:"operation_mode_status"`
	MarketsStatus       string                    `json:"marketplaces_status"`
	SyncIssues          []StoreInformationIssue   `json:"sync_issues"`
	SyncIssuesTruncated bool                      `json:"sync_issues_truncated"`
	Snapshot            *StoreInformationSnapshot `json:"snapshot,omitempty"`
}

type StoreInformationIssue struct {
	Site      string    `json:"site_id"`
	Logistic  string    `json:"logistic_type"`
	State     string    `json:"state"`
	UpdatedAt time.Time `json:"updated_at"`
}

type StoreInformationSnapshot struct {
	CheckedAt   time.Time                    `json:"checked_at"`
	Restriction *StoreInformationRestriction `json:"restriction,omitempty"`
	Mapping     *StoreInformationMapping     `json:"mapping,omitempty"`
	Notices     *StoreInformationNotices     `json:"notices,omitempty"`
	Performance *StorePerformance            `json:"performance,omitempty"`
	Changes     []StoreInformationChange     `json:"changes"`
	Errors      []string                     `json:"errors"`
}

type StoreInformationRestriction struct {
	ListAllow         *bool      `json:"list_allow"`
	SellAllow         *bool      `json:"sell_allow"`
	SiteStatus        string     `json:"site_status"`
	ListCheckedAt     *time.Time `json:"list_checked_at"`
	SellCheckedAt     *time.Time `json:"sell_checked_at"`
	SiteStatusChecked *time.Time `json:"site_status_checked_at"`
	CheckedAt         time.Time  `json:"checked_at"`
}

type StoreInformationMapping struct {
	State     string                 `json:"state"`
	Added     []StoreInformationSite `json:"added"`
	CheckedAt time.Time              `json:"checked_at"`
}

type StoreInformationSite struct {
	Site     string `json:"site_id"`
	Logistic string `json:"logistic_type"`
}

type StoreInformationNotices struct {
	Items     []StoreInformationNotice `json:"items"`
	Total     int                      `json:"total"`
	Truncated bool                     `json:"truncated"`
	CheckedAt time.Time                `json:"checked_at"`
}

type StoreInformationNotice struct {
	ID          string    `json:"id"`
	Label       string    `json:"label"`
	Description string    `json:"description"`
	Highlighted bool      `json:"highlighted"`
	FromDate    time.Time `json:"from_date"`
	Category    string    `json:"category"`
	SubCategory string    `json:"sub_category"`
}

type StoreInformationChange struct {
	Kind      string    `json:"kind"`
	Site      string    `json:"site_id"`
	Logistic  string    `json:"logistic_type"`
	Before    string    `json:"before"`
	After     string    `json:"after"`
	CheckedAt time.Time `json:"checked_at"`
}

type informationNoticeResponse struct {
	Paging *struct {
		Total  *int `json:"total"`
		Offset *int `json:"offset"`
		Limit  *int `json:"limit"`
	} `json:"paging"`
	Results []struct {
		ID          string `json:"id"`
		Label       string `json:"label"`
		Description string `json:"description"`
		Highlighted *bool  `json:"highlighted"`
		FromDate    string `json:"from_date"`
		Category    string `json:"category"`
		SubCategory string `json:"sub_category"`
	} `json:"results"`
}

var informationTagPattern = regexp.MustCompile(`(?is)<[^>]*>`)
var informationIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var informationEnumPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
var informationLogisticPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// No provider actions or URL fields survive the projection. Strip markup
// for readability, decode entities, and return bounded plain text only.
// Consumers must render this as a text node, never injected HTML.
func informationPlainText(raw string, limit int) string {
	raw = html.UnescapeString(informationTagPattern.ReplaceAllString(raw, " "))
	var b strings.Builder
	count := 0
	for _, r := range raw {
		if count == limit {
			break
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.IsSpace(r) {
			r = ' '
		}
		if r == ' ' && (b.Len() == 0 || strings.HasSuffix(b.String(), " ")) {
			continue
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

func informationNotices(raw informationNoticeResponse, now time.Time) (*StoreInformationNotices, bool) {
	p := raw.Paging
	if p == nil || p.Total == nil || p.Offset == nil || p.Limit == nil || *p.Total < 0 ||
		*p.Offset != 0 || *p.Limit < 1 || *p.Limit > 20 || raw.Results == nil ||
		len(raw.Results) > *p.Limit || len(raw.Results) > *p.Total {
		return nil, false
	}
	items := make([]StoreInformationNotice, 0, len(raw.Results))
	seen := make(map[string]StoreInformationNotice)
	for _, item := range raw.Results {
		day, err := time.Parse(time.RFC3339, item.FromDate)
		label := informationPlainText(item.Label, 256)
		if err != nil || day.IsZero() || !informationIDPattern.MatchString(item.ID) || label == "" || item.Highlighted == nil {
			return nil, false
		}
		notice := StoreInformationNotice{
			ID: item.ID, Label: label, Description: informationPlainText(item.Description, 2048),
			Highlighted: *item.Highlighted, FromDate: day,
			Category: informationPlainText(item.Category, 64), SubCategory: informationPlainText(item.SubCategory, 64),
		}
		if previous, ok := seen[notice.ID]; ok {
			if previous != notice {
				return nil, false
			}
			continue
		}
		seen[notice.ID] = notice
		items = append(items, notice)
	}
	return &StoreInformationNotices{Items: items, Total: *p.Total, Truncated: *p.Total > len(items), CheckedAt: now}, true
}

type informationAccountResponse struct {
	ID     json.Number `json:"id"`
	SiteID string      `json:"site_id"`
	Status struct {
		List struct {
			Allow *bool `json:"allow"`
		} `json:"list"`
		Sell struct {
			Allow *bool `json:"allow"`
		} `json:"sell"`
		SiteStatus string `json:"site_status"`
	} `json:"status"`
}

type informationMappingResponse struct {
	UserID       json.Number   `json:"user_id"`
	SiteID       string        `json:"site_id"`
	Marketplaces []Marketplace `json:"marketplaces"`
}

// Display-only projection of exact or purely additive mappings; no write or
// expanded local authorization. Different old child identity is a mismatch.
func informationMapping(auth AuthorizedStore, raw informationMappingResponse, now time.Time) (*StoreInformationMapping, bool) {
	if raw.UserID.String() != auth.SellerID || raw.SiteID != "CBT" || raw.Marketplaces == nil || len(raw.Marketplaces) > 32 {
		return nil, false
	}
	known := make(map[[2]string]string, len(auth.Markets))
	for _, m := range auth.Markets {
		known[[2]string{m.SiteID, m.LogisticType}] = m.UserID.String()
	}
	seen := make(map[[2]string]bool, len(raw.Marketplaces))
	added := []StoreInformationSite{}
	mismatch := &StoreInformationMapping{State: "mismatch", Added: []StoreInformationSite{}, CheckedAt: now}
	for _, m := range raw.Marketplaces {
		key := [2]string{m.SiteID, m.LogisticType}
		id := m.UserID.String()
		if seen[key] || !orderSitePattern.MatchString(m.SiteID) || m.SiteID == "CBT" || !informationLogisticPattern.MatchString(m.LogisticType) ||
			!sellerID.MatchString(id) || id == "0" || id == auth.SellerID {
			return mismatch, true
		}
		seen[key] = true
		old, ok := known[key]
		if !ok {
			// New combinations with unfamiliar logistics remain unverified.
			// This read model never infers a new operational capability.
			switch m.LogisticType {
			case "remote", "fulfillment", "fulfilment":
			default:
				return mismatch, true
			}
			added = append(added, StoreInformationSite{m.SiteID, m.LogisticType})
		} else if old != id {
			return mismatch, true
		} else {
			delete(known, key)
		}
	}
	if len(known) != 0 {
		return mismatch, true
	}
	state := "exact"
	if len(added) != 0 {
		state = "additions_pending"
	}
	return &StoreInformationMapping{State: state, Added: added, CheckedAt: now}, true
}

// Return the newest confirmed change once per exact site and metric. First
// observations, absent values, failed reads and repeated equal values never
// manufacture new events. The saved scope binds all child identities.
func informationPerformanceChanges(previous []StoreInformationChange, old, fresh *StorePerformance, now time.Time) []StoreInformationChange {
	changes := append([]StoreInformationChange{}, previous...)
	if old == nil || fresh == nil {
		return changes
	}
	oldBySite := make(map[[2]string]StorePerformanceSite, len(old.Items))
	for _, item := range old.Items {
		oldBySite[[2]string{item.Site, item.Logistic}] = item
	}
	update := func(kind string, item StorePerformanceSite, before, after string) {
		if before == "" || after == "" || before == after {
			return
		}
		for i := range changes {
			if changes[i].Kind == kind && changes[i].Site == item.Site && changes[i].Logistic == item.Logistic {
				changes[i] = StoreInformationChange{kind, item.Site, item.Logistic, before, after, now}
				return
			}
		}
		changes = append(changes, StoreInformationChange{kind, item.Site, item.Logistic, before, after, now})
	}
	for _, item := range fresh.Items {
		prior, ok := oldBySite[[2]string{item.Site, item.Logistic}]
		if !ok {
			continue
		}
		if fresh.ReputationCheckedAt != nil && prior.Reputation != nil && item.Reputation != nil {
			update("reputation_level", item, prior.Reputation.Level, item.Reputation.Level)
		}
		if fresh.CapacityCheckedAt != nil && prior.Capacity != nil && item.Capacity != nil {
			update("listing_quota", item, strconv.FormatInt(prior.Capacity.Quota, 10), strconv.FormatInt(item.Capacity.Quota, 10))
		}
	}
	return changes
}

func mergeInformationPerformance(old, fresh *StorePerformance) *StorePerformance {
	if old == nil || fresh == nil {
		if fresh == nil {
			return old
		}
		return fresh
	}
	// Preserve missing per-site observations without pretending the newer
	// upstream timestamp verified every returned site.
	if fresh.ReputationCheckedAt == nil {
		fresh.ReputationCheckedAt = old.ReputationCheckedAt
	}
	if fresh.CapacityCheckedAt == nil {
		fresh.CapacityCheckedAt = old.CapacityCheckedAt
	}
	previous := make(map[[2]string]StorePerformanceSite, len(old.Items))
	for _, item := range old.Items {
		previous[[2]string{item.Site, item.Logistic}] = item
	}
	for i := range fresh.Items {
		item := &fresh.Items[i]
		prior := previous[[2]string{item.Site, item.Logistic}]
		if item.Reputation == nil {
			item.Reputation = prior.Reputation
		}
		if item.Capacity == nil {
			item.Capacity = prior.Capacity
		}
	}
	return fresh
}

// Information center's local read model never requests the platform.
func (s *Service) ListStoreInformation(ctx context.Context, owner string) ([]StoreInformation, error) {
	if !validUUID(owner) {
		return nil, ErrStoreNotFound
	}
	stores, err := s.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	items := make([]StoreInformation, 0, len(stores))
	index := make(map[string]int, len(stores))
	scopes := make(map[string]string, len(stores))
	for _, store := range stores {
		name := store.DisplayName
		if name == "" {
			name = store.Nickname
		}
		if name == "" {
			name = store.SellerID
		}
		index[store.ID] = len(items)
		if store.MarketsStatus == "verified" {
			scopes[store.ID] = storeModeScope(owner, store.ID, store.SellerID, store.Marketplaces)
		}
		items = append(items, StoreInformation{
			StoreID: store.ID, StoreName: name, Authorization: store.Status,
			OperationsEnabled: store.OperationsEnabled, OperationModeStatus: store.OperationModeStatus,
			MarketsStatus: store.MarketsStatus, SyncIssues: []StoreInformationIssue{},
		})
	}
	rows, err := s.db.Query(ctx, `SELECT store_id::text,scope_key,snapshot FROM app.meli_store_information WHERE owner_user_id=$1::uuid`, owner)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, key string
		var raw []byte
		if err := rows.Scan(&id, &key, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		i, ok := index[id]
		if !ok || scopes[id] == "" || scopes[id] != key {
			continue
		}
		var snapshot StoreInformationSnapshot
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			rows.Close()
			return nil, errors.New("invalid store information snapshot")
		}
		items[i].Snapshot = &snapshot
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A bounded current-scope task observation, not a new task or history
	// reconstruction. Do not surface unrelated, superseded seller scopes.
	tasks, err := s.db.Query(ctx, `SELECT t.store_id::text,t.site_id,t.logistic_type,t.state,t.updated_at
 FROM app.meli_listing_tasks t JOIN app.meli_store_connections c
 ON c.id=t.store_id AND c.owner_user_id=t.owner_user_id AND c.seller_id=t.parent_seller_id
 WHERE t.owner_user_id=$1::uuid AND t.state IN ('failed','needs_review') AND c.marketplaces_status='verified'
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m
 WHERE m->>'site_id'=t.site_id AND m->>'logistic_type'=t.logistic_type AND m->>'user_id'=t.seller_id)
 ORDER BY t.updated_at DESC,t.id LIMIT 501`, owner)
	if err != nil {
		return nil, err
	}
	defer tasks.Close()
	count := 0
	for tasks.Next() {
		var id string
		var issue StoreInformationIssue
		if err := tasks.Scan(&id, &issue.Site, &issue.Logistic, &issue.State, &issue.UpdatedAt); err != nil {
			return nil, err
		}
		if count < 500 {
			if i, ok := index[id]; ok {
				items[i].SyncIssues = append(items[i].SyncIssues, issue)
			}
		}
		count++
	}
	if err := tasks.Err(); err != nil {
		return nil, err
	}
	if count > 500 {
		// Never report an apparently complete empty list for omitted stores.
		for i := range items {
			items[i].SyncIssuesTruncated = true
		}
	}
	return items, nil
}

// One per-store shared lease and the original credential snapshot are
// verified together at each actual GET dispatch (after shared read pacing).
func (s *Service) informationReadPermit(ctx context.Context, owner, store string, auth AuthorizedStore, expires *time.Time, lease string) error {
	var enabled, current bool
	err := s.db.QueryRow(ctx, `SELECT operations_enabled,COALESCE(
 seller_id=$3 AND status='connected' AND access_token_ciphertext=$4
 AND marketplaces_status='verified' AND marketplaces=$5::jsonb AND refresh_lock IS NULL
 AND access_token_expires_at=$6::timestamptz AND access_token_expires_at>clock_timestamp()
 AND EXISTS (SELECT 1 FROM app.meli_cbt_read_leases l WHERE l.store_id=c.id AND l.owner_user_id=c.owner_user_id
 AND l.lease_id=$7::uuid AND l.lease_until>clock_timestamp()),false)
 FROM app.meli_store_connections c WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid`,
		store, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON), expires, lease).Scan(&enabled, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrCBTProbeStale
	}
	if err != nil {
		return err
	}
	if !enabled {
		return ErrStoreOperationsPaused
	}
	if !current {
		return ErrCBTProbeStale
	}
	return nil
}

func readInformationPrevious(ctx context.Context, db storeModeQueryRower, owner, store, scope string) (StoreInformationSnapshot, error) {
	var raw []byte
	err := db.QueryRow(ctx, `SELECT snapshot FROM app.meli_store_information
 WHERE store_id=$1::uuid AND owner_user_id=$2::uuid AND scope_key=$3`, store, owner, scope).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return StoreInformationSnapshot{Changes: []StoreInformationChange{}, Errors: []string{}}, nil
	}
	if err != nil {
		return StoreInformationSnapshot{}, err
	}
	var result StoreInformationSnapshot
	err = json.Unmarshal(raw, &result)
	return result, err
}

// A returned missing channel is stale. Per-site partial data invalidates the
// whole channel for the current refresh rather than assigning new timestamps
// to old evidence.
func completeInformationPerformance(p *StorePerformance) (reputationOK, capacityOK bool) {
	reputationOK, capacityOK = p.ReputationCheckedAt != nil, p.CapacityCheckedAt != nil
	for _, item := range p.Items {
		// reputationFor deliberately retains other metrics even when the
		// upstream level is absent or unknown. That is useful for #317,
		// but not sufficient to replace a confirmed change baseline.
		levelKnown := false
		if item.Reputation != nil {
			switch item.Reputation.Level {
			case "1_red", "2_orange", "3_yellow", "4_light_green", "5_green":
				levelKnown = true
			}
		}
		reputationOK = reputationOK && levelKnown
		capacityOK = capacityOK && item.Capacity != nil
	}
	if !reputationOK {
		p.ReputationCheckedAt = nil
	}
	if !capacityOK {
		p.CapacityCheckedAt = nil
	}
	for i := range p.Items {
		if !reputationOK {
			p.Items[i].Reputation = nil
		}
		if !capacityOK {
			p.Items[i].Capacity = nil
		}
	}
	return reputationOK, capacityOK
}

func informationRestriction(previous *StoreInformationRestriction, raw informationAccountResponse, now time.Time) (*StoreInformationRestriction, bool) {
	result := StoreInformationRestriction{CheckedAt: now}
	if previous != nil {
		result = *previous
		result.CheckedAt = now
	}
	if raw.Status.List.Allow != nil {
		result.ListAllow, result.ListCheckedAt = raw.Status.List.Allow, &now
	}
	if raw.Status.Sell.Allow != nil {
		result.SellAllow, result.SellCheckedAt = raw.Status.Sell.Allow, &now
	}
	if informationEnumPattern.MatchString(raw.Status.SiteStatus) {
		result.SiteStatus, result.SiteStatusChecked = raw.Status.SiteStatus, &now
	}
	return &result, raw.Status.List.Allow != nil && raw.Status.Sell.Allow != nil && informationEnumPattern.MatchString(raw.Status.SiteStatus)
}

// Explicit owner/store refresh, at most five documented GETs. It never
// refreshes a token, submits an action, or starts a scheduled platform read.
func (s *Service) RefreshStoreInformation(ctx context.Context, owner, store string) (StoreInformationSnapshot, error) {
	ctx, cancel := context.WithTimeout(withStoreOperationScope(ctx, owner, store, false), 25*time.Second)
	defer cancel()
	if !validUUID(owner) || !validUUID(store) {
		return StoreInformationSnapshot{}, ErrStoreNotFound
	}
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		return StoreInformationSnapshot{}, err
	}
	auth, err := s.accessFromSnapshot(owner, row)
	if err != nil {
		return StoreInformationSnapshot{}, err
	}
	scope := storeModeScope(owner, store, auth.SellerID, auth.Markets)
	if !auth.Verified || scope == "" || !sellerID.MatchString(auth.SellerID) {
		return StoreInformationSnapshot{}, ErrSiteNotAuthorized
	}
	for _, m := range auth.Markets {
		id := m.UserID.String()
		if !orderSitePattern.MatchString(m.SiteID) || m.SiteID == "CBT" || !informationLogisticPattern.MatchString(m.LogisticType) ||
			!sellerID.MatchString(id) || id == "0" || id == auth.SellerID {
			return StoreInformationSnapshot{}, ErrSiteNotAuthorized
		}
	}
	if row.lock != nil || row.expires == nil || !row.expires.After(time.Now().Add(25*time.Second)) {
		return StoreInformationSnapshot{}, ErrCBTProbeStale
	}
	if err := s.claimC0Probe(auth.SellerID); err != nil {
		return StoreInformationSnapshot{}, err
	}
	lease, err := s.claimCBTReadLease(ctx, owner, store, auth, 40)
	if err != nil {
		return StoreInformationSnapshot{}, err
	}
	defer s.releaseCBTReadLease(ctx, owner, store, lease)
	permit := func(ctx context.Context) error {
		return s.informationReadPermit(ctx, owner, store, auth, row.expires, lease)
	}
	ctx = context.WithValue(ctx, listingReadPermitKey{}, listingReadPermit(permit))
	out, err := readInformationPrevious(ctx, s.db, owner, store, scope)
	if err != nil {
		return StoreInformationSnapshot{}, err
	}
	out.Errors = []string{}
	out.CheckedAt = time.Now().UTC()
	// Require explicit parent identity before further requests. A 401/403
	// or absence of fields says nothing about platform account suspension.
	var self informationAccountResponse
	status, readErr := s.orderGET(ctx, auth.AccessToken, "/users/me", &self)
	if err := permit(ctx); err != nil {
		return StoreInformationSnapshot{}, err
	}
	if readErr != nil || status != http.StatusOK || self.ID.String() != auth.SellerID || self.SiteID != "CBT" {
		out.Errors = append(out.Errors, "restriction", "mapping", "notices", "reputation", "capacity")
	} else {
		var complete bool
		out.Restriction, complete = informationRestriction(out.Restriction, self, time.Now().UTC())
		if !complete {
			out.Errors = append(out.Errors, "restriction")
		}
		var mapping informationMappingResponse
		status, readErr = s.orderGET(ctx, auth.AccessToken, "/marketplace/users/"+url.PathEscape(auth.SellerID), &mapping)
		if err := permit(ctx); err != nil {
			return StoreInformationSnapshot{}, err
		}
		if observed, valid := informationMapping(auth, mapping, time.Now().UTC()); readErr == nil && status == http.StatusOK && valid {
			out.Mapping = observed
		} else {
			out.Errors = append(out.Errors, "mapping")
		}
		var notices informationNoticeResponse
		status, readErr = s.orderGET(ctx, auth.AccessToken, "/communications/notices?limit=20&offset=0", &notices)
		if err := permit(ctx); err != nil {
			return StoreInformationSnapshot{}, err
		}
		if observed, valid := informationNotices(notices, time.Now().UTC()); readErr == nil && status == http.StatusOK && valid {
			out.Notices = observed
		} else {
			out.Errors = append(out.Errors, "notices")
		}
		performance, err := s.readStorePerformanceForAuthorization(ctx, auth, func() error { return permit(ctx) })
		if err != nil {
			return StoreInformationSnapshot{}, err
		}
		reputationOK, capacityOK := completeInformationPerformance(&performance)
		if !reputationOK {
			out.Errors = append(out.Errors, "reputation")
		}
		if !capacityOK {
			out.Errors = append(out.Errors, "capacity")
		}
		out.Changes = informationPerformanceChanges(out.Changes, out.Performance, &performance, time.Now().UTC())
		out.Performance = mergeInformationPerformance(out.Performance, &performance)
	}
	out.CheckedAt = time.Now().UTC()
	if err := permit(ctx); err != nil {
		return StoreInformationSnapshot{}, err
	}
	payload, err := json.Marshal(out)
	if err != nil || len(payload) > 250000 {
		return StoreInformationSnapshot{}, errors.New("store information snapshot exceeds limit")
	}
	// A single short CAS write; no DB transaction spans HTTP. Do not commit an
	// old scope, expired lease, or changed authorization after its last GET.
	tag, err := s.db.Exec(ctx, `WITH current_store AS (
 SELECT c.id,c.owner_user_id FROM app.meli_store_connections c
 WHERE c.id=$1::uuid AND c.owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND operations_enabled AND access_token_ciphertext=$4 AND marketplaces_status='verified'
 AND marketplaces=$5::jsonb AND refresh_lock IS NULL
 AND access_token_expires_at=$6::timestamptz AND access_token_expires_at>clock_timestamp()
 AND EXISTS (SELECT 1 FROM app.meli_cbt_read_leases l WHERE l.store_id=c.id AND l.owner_user_id=c.owner_user_id
 AND l.lease_id=$7::uuid AND l.lease_until>clock_timestamp()) FOR UPDATE
 ) INSERT INTO app.meli_store_information AS i(store_id,owner_user_id,scope_key,snapshot,checked_at)
 SELECT id,owner_user_id,$8,$9::jsonb,$10 FROM current_store
 ON CONFLICT(store_id) DO UPDATE SET scope_key=EXCLUDED.scope_key,snapshot=EXCLUDED.snapshot,checked_at=EXCLUDED.checked_at
 WHERE i.owner_user_id=EXCLUDED.owner_user_id AND i.checked_at<=EXCLUDED.checked_at`,
		store, owner, auth.SellerID, auth.accessCipher, string(auth.marketsJSON), row.expires, lease, scope, string(payload), out.CheckedAt)
	if err != nil {
		return StoreInformationSnapshot{}, errors.New("store information write result unconfirmed")
	}
	if tag.RowsAffected() != 1 {
		return StoreInformationSnapshot{}, ErrCBTProbeStale
	}
	return out, nil
}
