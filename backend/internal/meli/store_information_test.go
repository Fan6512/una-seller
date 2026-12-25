package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInformationNoticeAndMappingProjection(t *testing.T) {
	now := time.Now().UTC()
	const body = `{"paging":{"total":3,"offset":0,"limit":20},"results":[{"id":"42","label":"<strong>Alert</strong>","description":"<p>Hello &amp; welcome<img src=x onerror=evil()></p>","highlighted":true,"from_date":"2026-12-01T12:00:00Z","category":"ALERT","actions":[{"link":"javascript:evil()"}]},{"id":"42","label":"<strong>Alert</strong>","description":"<p>Hello &amp; welcome<img src=x onerror=evil()></p>","highlighted":true,"from_date":"2026-12-01T12:00:00Z","category":"ALERT"}]}`
	var raw informationNoticeResponse
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	notices, ok := informationNotices(raw, now)
	if !ok || len(notices.Items) != 1 || !notices.Truncated || notices.Items[0].Label != "Alert" || notices.Items[0].Description != "Hello & welcome" {
		t.Fatal("notice projection lost plaintext or duplicated ID")
	}
	encoded, _ := json.Marshal(notices)
	for _, bad := range []string{"onerror", "javascript:", "actions", "<img"} {
		if strings.Contains(string(encoded), bad) {
			t.Fatal("unsafe provider content escaped projection")
		}
	}
	raw.Results[1].Label = "different"
	if _, ok := informationNotices(raw, now); ok {
		t.Fatal("conflicting notice ID accepted")
	}

	auth := AuthorizedStore{SellerID: "7000", Verified: true, Markets: []Marketplace{{UserID: "8000", SiteID: "MLB", LogisticType: "remote"}}}
	response := informationMappingResponse{UserID: "7000", SiteID: "CBT", Marketplaces: []Marketplace{
		{UserID: "8000", SiteID: "MLB", LogisticType: "remote"}, {UserID: "9000", SiteID: "MPE", LogisticType: "remote"},
	}}
	mapping, ok := informationMapping(auth, response, now)
	if !ok || mapping.State != "additions_pending" || len(mapping.Added) != 1 || mapping.Added[0].Site != "MPE" || len(auth.Markets) != 1 {
		t.Fatal("additive observation changed authorization or failed")
	}
	for _, logistic := range []string{"future_mode", "REMOTE", "remote|unknown"} {
		response.Marketplaces[1].LogisticType = logistic
		if mapping, ok = informationMapping(auth, response, now); !ok || mapping.State != "mismatch" || len(mapping.Added) != 0 {
			t.Fatalf("unknown or malformed added logistics admitted: %s", logistic)
		}
	}
	response.Marketplaces[1].LogisticType = "remote"
	response.Marketplaces[0].UserID = "9001"
	if mapping, ok = informationMapping(auth, response, now); !ok || mapping.State != "mismatch" || len(mapping.Added) != 0 {
		t.Fatal("child replacement not fenced")
	}
	response.UserID = "7001"
	if _, ok := informationMapping(auth, response, now); ok {
		t.Fatal("wrong account accepted")
	}
}

func TestInformationChangesUseOnlyConfirmedBaseline(t *testing.T) {
	now := time.Now().UTC()
	makePerformance := func(level string, quota int64) *StorePerformance {
		return &StorePerformance{
			Items:               []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Reputation: &StoreReputation{Level: level}, Capacity: &StoreListingCapacity{Quota: quota}}},
			ReputationCheckedAt: &now, CapacityCheckedAt: &now,
		}
	}
	old := makePerformance("4_light_green", 50)
	fresh := makePerformance("5_green", 100)
	if changes := informationPerformanceChanges(nil, nil, fresh, now); len(changes) != 0 {
		t.Fatal("first observation manufactured a change")
	}
	changes := informationPerformanceChanges(nil, old, fresh, now)
	if len(changes) != 2 {
		t.Fatalf("expected two confirmed changes: %+v", changes)
	}
	repeated := informationPerformanceChanges(changes, fresh, fresh, now.Add(time.Second))
	if len(repeated) != 2 || !repeated[0].CheckedAt.Equal(now) {
		t.Fatal("repeated observations duplicated changes")
	}
	lost := makePerformance("5_green", 100)
	lost.Items[0].Capacity = nil
	_, capacityOK := completeInformationPerformance(lost)
	if capacityOK || lost.CapacityCheckedAt != nil {
		t.Fatal("partial capacity marked fresh")
	}
	merged := mergeInformationPerformance(fresh, lost)
	if merged.Items[0].Capacity == nil || merged.Items[0].Capacity.Quota != 100 {
		t.Fatal("missing evidence erased confirmed capacity baseline")
	}
	var account informationAccountResponse
	denied := false
	account.Status.List.Allow = &denied
	restriction, complete := informationRestriction(nil, account, now)
	if complete || restriction.ListAllow == nil || *restriction.ListAllow || restriction.SellAllow != nil {
		t.Fatal("partial explicit restriction was misclassified")
	}
	later, _ := informationRestriction(restriction, informationAccountResponse{}, now.Add(time.Minute))
	if later.ListCheckedAt == nil || !later.ListCheckedAt.Equal(now) || later.SellAllow != nil {
		t.Fatal("absent restriction changed prior evidence or timestamp")
	}
}

// Exercise the exact shared reputation decoder and the information center's
// stricter change-baseline admission, including zero as a real quota value.
func TestInformationReputationMissingThenChangedKeepsBaseline(t *testing.T) {
	initial := time.Now().UTC()
	missingAt := initial.Add(time.Minute)
	finalAt := initial.Add(2 * time.Minute)
	market := Marketplace{UserID: "8000", SiteID: "MLB", LogisticType: "remote"}
	previous := &StorePerformance{
		Items:               []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Reputation: &StoreReputation{Level: "4_light_green"}, Capacity: &StoreListingCapacity{Quota: 0}}},
		ReputationCheckedAt: &initial, CapacityCheckedAt: &initial,
	}
	for _, repJSON := range []string{`{}`, `{"level_id":null}`, `{"level_id":"future_grade"}`} {
		var raw reputationResponse
		body := fmt.Sprintf(`{"user_id":7000,"site_id":"CBT","seller_reputation":[{"user_id":8000,"site_id":"MLB","logistic_type":"remote","seller_reputation":%s}]}`, repJSON)
		if err := json.Unmarshal([]byte(body), &raw); err != nil {
			t.Fatal(err)
		}
		reputation := reputationFor(raw, market)
		if reputation == nil || reputation.Level != "" {
			t.Fatal("fixture did not reach incomplete #317 level shape")
		}
		observed := &StorePerformance{
			Items:               []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Reputation: reputation, Capacity: &StoreListingCapacity{Quota: 0}}},
			ReputationCheckedAt: &missingAt, CapacityCheckedAt: &missingAt,
		}
		reputationOK, capacityOK := completeInformationPerformance(observed)
		if reputationOK || !capacityOK || observed.ReputationCheckedAt != nil {
			t.Fatal("missing/unknown reputation treated as a confirmed level")
		}
		if len(informationPerformanceChanges(nil, previous, observed, missingAt)) != 0 {
			t.Fatal("incomplete observation manufactured a change")
		}
		previous = mergeInformationPerformance(previous, observed)
		if previous.Items[0].Reputation == nil || previous.Items[0].Reputation.Level != "4_light_green" ||
			previous.ReputationCheckedAt == nil || !previous.ReputationCheckedAt.Equal(initial) ||
			previous.Items[0].Capacity == nil || previous.Items[0].Capacity.Quota != 0 || !previous.CapacityCheckedAt.Equal(missingAt) {
			t.Fatal("confirmed level or zero quota baseline erased")
		}
	}
	final := &StorePerformance{
		Items:               []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Reputation: &StoreReputation{Level: "5_green"}, Capacity: &StoreListingCapacity{Quota: 100}}},
		ReputationCheckedAt: &finalAt, CapacityCheckedAt: &finalAt,
	}
	reputationOK, capacityOK := completeInformationPerformance(final)
	changes := informationPerformanceChanges(nil, previous, final, finalAt)
	if !reputationOK || !capacityOK || len(changes) != 2 {
		t.Fatal("confirmed changes after missing observation not recorded")
	}
	if changes[0].Kind != "reputation_level" || changes[0].Before != "4_light_green" || changes[0].After != "5_green" ||
		changes[1].Kind != "listing_quota" || changes[1].Before != "0" || changes[1].After != "100" {
		t.Fatalf("incorrect retained baseline changes: %+v", changes)
	}
}

func TestInformationQuotaMissingThenUnlimitedKeepsEvidence(t *testing.T) {
	initial := time.Now().UTC()
	missingAt := initial.Add(time.Minute)
	unlimitedAt := initial.Add(2 * time.Minute)
	repeatAt := initial.Add(3 * time.Minute)
	finalAt := initial.Add(4 * time.Minute)
	prior := &StorePerformance{Items: []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Capacity: &StoreListingCapacity{Quota: 50}}},
		CapacityCheckedAt: &initial}
	missing := &StorePerformance{Items: []StorePerformanceSite{{Site: "MLB", Logistic: "remote"}}, CapacityCheckedAt: &missingAt}
	if _, valid := completeInformationPerformance(missing); valid {
		t.Fatal("missing quota treated as confirmed")
	}
	changes := informationPerformanceChanges(nil, prior, missing, missingAt)
	prior = mergeInformationPerformance(prior, missing)
	if len(changes) != 0 || prior.Items[0].Capacity == nil || prior.Items[0].Capacity.Quota != 50 ||
		prior.CapacityCheckedAt == nil || !prior.CapacityCheckedAt.Equal(initial) {
		t.Fatal("missing quota erased confirmed evidence")
	}
	unlimited := &StorePerformance{Items: []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Capacity: &StoreListingCapacity{Quota: 0}}},
		CapacityCheckedAt: &unlimitedAt}
	if _, valid := completeInformationPerformance(unlimited); !valid {
		t.Fatal("documented unlimited quota zero was treated as missing")
	}
	changes = informationPerformanceChanges(changes, prior, unlimited, unlimitedAt)
	if len(changes) != 1 || changes[0].Before != "50" || changes[0].After != "0" || !changes[0].CheckedAt.Equal(unlimitedAt) {
		t.Fatalf("wrong unlimited quota change: %+v", changes)
	}
	repeated := &StorePerformance{Items: []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Capacity: &StoreListingCapacity{Quota: 0}}},
		CapacityCheckedAt: &repeatAt}
	changes = informationPerformanceChanges(changes, unlimited, repeated, repeatAt)
	if len(changes) != 1 || !changes[0].CheckedAt.Equal(unlimitedAt) {
		t.Fatal("repeated unlimited quota duplicated or changed event timestamp")
	}
	final := &StorePerformance{Items: []StorePerformanceSite{{Site: "MLB", Logistic: "remote", Capacity: &StoreListingCapacity{Quota: 100}}},
		CapacityCheckedAt: &finalAt}
	changes = informationPerformanceChanges(changes, repeated, final, finalAt)
	if len(changes) != 1 || changes[0].Before != "0" || changes[0].After != "100" || !changes[0].CheckedAt.Equal(finalAt) {
		t.Fatalf("wrong final quota change: %+v", changes)
	}
}

func TestStoreInformationRefreshScopeAndSnapshotPG(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var private bool
	if err := db.QueryRow(ctx, `SELECT relrowsecurity
 AND NOT EXISTS (SELECT 1 FROM pg_policy WHERE polrelid='app.meli_store_information'::regclass)
 AND NOT EXISTS (SELECT 1 FROM pg_roles r WHERE r.rolname IN ('anon','authenticated','service_role')
 AND has_table_privilege(r.oid,'app.meli_store_information','SELECT,INSERT,UPDATE,DELETE'))
 FROM pg_class WHERE oid='app.meli_store_information'::regclass`).Scan(&private); err != nil || !private {
		t.Fatal("information snapshot is not a private RLS table")
	}
	var seller string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '2 hours',read_only_protection=true WHERE id=$1 RETURNING seller_id`, store).Scan(&seller); err != nil {
		t.Fatal(err)
	}
	var calls, sequence atomic.Int32
	var denied, drift atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("unexpected provider request")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/users/me":
			if denied.Load() {
				w.WriteHeader(403)
				return
			}
			if drift.Load() {
				if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET operations_enabled=false WHERE id=$1`, store); err != nil {
					t.Error("fixture pause failed")
				}
			}
			fmt.Fprintf(w, `{"id":%s,"site_id":"CBT","status":{"list":{"allow":true},"sell":{"allow":true},"site_status":"active"}}`, seller)
		case "/marketplace/users/" + seller:
			fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","marketplaces":[{"site_id":"MLB","logistic_type":"remote","user_id":987654},{"site_id":"MPE","logistic_type":"remote","user_id":654321}]}`, seller)
		case "/communications/notices":
			if r.URL.RawQuery != "limit=20&offset=0" {
				t.Error("notice pagination exceeded bound")
			}
			fmt.Fprint(w, `{"paging":{"total":1,"offset":0,"limit":20},"results":[{"id":"42","label":"Alert","description":"<b>Plain</b>","highlighted":true,"from_date":"2026-12-01T12:00:00Z"}]}`)
		case "/global/users/seller_reputation":
			level := "4_light_green"
			if sequence.Load() > 0 {
				level = "5_green"
			}
			fmt.Fprintf(w, `{"user_id":%s,"site_id":"CBT","seller_reputation":[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","seller_reputation":{"level_id":%q}}]}`, seller, level)
		case listingCapacityPath:
			quota := 50
			if sequence.Load() > 0 {
				quota = 100
			}
			fmt.Fprintf(w, `[{"user_id":987654,"site_id":"MLB","logistic_type":"remote","quota":%d,"total_items":10}]`, quota)
		default:
			t.Error("unexpected provider path")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	s.client, s.apiURL = server.Client(), server.URL
	reset := func() {
		s.probeMu.Lock()
		delete(s.probeNext, seller)
		s.probeMu.Unlock()
	}
	if _, err := s.RefreshStoreInformation(ctx, "99999999-9999-4999-8999-999999999999", store); !errors.Is(err, ErrStoreNotFound) || calls.Load() != 0 {
		t.Fatal("cross-owner refresh made a request")
	}
	first, err := s.RefreshStoreInformation(ctx, owner, store)
	if err != nil || calls.Load() != 5 || len(first.Errors) != 0 || len(first.Changes) != 0 || first.Notices == nil || first.Mapping == nil || first.Mapping.State != "additions_pending" {
		t.Fatalf("initial information observation failed: %v %+v", err, first)
	}
	reset()
	sequence.Store(1)
	second, err := s.RefreshStoreInformation(ctx, owner, store)
	if err != nil || calls.Load() != 10 || len(second.Changes) != 2 {
		t.Fatalf("confirmed changes missing: %v %+v", err, second)
	}
	reset()
	denied.Store(true)
	third, err := s.RefreshStoreInformation(ctx, owner, store)
	if err != nil || calls.Load() != 11 || len(third.Errors) != 5 || third.Restriction.ListAllow == nil || !*third.Restriction.ListAllow || len(third.Changes) != 2 {
		t.Fatal("403 fabricated restrictions or erased baseline")
	}
	list, err := s.ListStoreInformation(ctx, owner)
	if err != nil || len(list) != 1 || list[0].Snapshot == nil || len(list[0].Snapshot.Changes) != 2 || calls.Load() != 11 {
		t.Fatal("local read model lost evidence or called provider")
	}
	other, err := s.ListStoreInformation(ctx, "99999999-9999-4999-8999-999999999999")
	if err != nil || len(other) != 0 {
		t.Fatal("cross-owner snapshot visible")
	}
	reset()
	denied.Store(false)
	drift.Store(true)
	if _, err := s.RefreshStoreInformation(ctx, owner, store); !errors.Is(err, ErrStoreOperationsPaused) || calls.Load() != 12 {
		t.Fatalf("pause during provider response did not fence next GET: %v", err)
	}
	if _, err := s.RefreshStoreInformation(ctx, owner, store); !errors.Is(err, ErrStoreOperationsPaused) || calls.Load() != 12 {
		t.Fatal("paused store dispatched a GET")
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":333,"site_id":"MLB","logistic_type":"remote"}]'::jsonb WHERE id=$1`, store); err != nil {
		t.Fatal(err)
	}
	list, err = s.ListStoreInformation(ctx, owner)
	if err != nil || len(list) != 1 || list[0].Snapshot != nil || calls.Load() != 12 {
		t.Fatal("changed mapping retained obsolete snapshot")
	}
}
