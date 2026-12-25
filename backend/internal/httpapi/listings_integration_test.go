package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/migrations"
)

type listingTestTransport func(*http.Request) (*http.Response, error)

func (f listingTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPublishedListingRoutesUseOnlyDurableTasks(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	collectionStore, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := collectionStore.DB
	defer db.Close()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}

	var owner, store string
	if err := db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		for _, query := range []string{
			"DELETE FROM app.meli_listing_tasks WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.meli_store_connections WHERE owner_user_id=$1::uuid",
			"DELETE FROM app.users WHERE id=$1::uuid",
		} {
			if _, err := db.Exec(cleanup, query, owner); err != nil {
				t.Errorf("listing fixture cleanup: %v", err)
			}
		}
	}()

	const seller = "678901"
	const access = "synthetic_listing_access"
	key := base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))
	cipher, err := meli.NewTokenCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := cipher.Seal(access, []byte("meli|"+owner+"|"+seller+"|access"))
	if err != nil {
		t.Fatal(err)
	}
	marketplaces := `[
		{"user_id":678902,"site_id":"MLM","logistic_type":"remote"},
		{"user_id":678903,"site_id":"MLB","logistic_type":"remote"}
	]`
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_store_connections
		(owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
		VALUES ($1::uuid,$2,$3,$3,now()+interval '30 minutes',$4::jsonb,'verified') RETURNING id::text`,
		owner, seller, encrypted, marketplaces).Scan(&store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
		(store_id,site_id,logistic_type,listing_id,details) VALUES
		($1::uuid,'CBT','','CBT1',jsonb_build_object('id','CBT1','seller_id',$2::text)),
		($1::uuid,'CBT','','CBT2',jsonb_build_object('id','CBT2','seller_id',$2::text)),
		($1::uuid,'MLB','remote','MLB1',jsonb_build_object('id','MLB1','seller_id','678903','cbt_item_id','CBT1')),
		($1::uuid,'MLB','remote','MLB2',jsonb_build_object('id','MLB2','seller_id','678903','cbt_item_id','CBT1')),
		($1::uuid,'MLB','remote','MLB3',jsonb_build_object('id','MLB3','seller_id','678903','cbt_item_id','CBT1'))`, store, seller); err != nil {
		t.Fatal(err)
	}

	var automationRequests atomic.Int32
	service, err := meli.NewService(db, meli.Config{
		ClientID: "synthetic", ClientSecret: "synthetic",
		RedirectURI:        "https://example.invalid" + meli.CallbackPath,
		TokenEncryptionKey: key, ListingTasksEnabled: true,
		HTTPClient: &http.Client{Transport: listingTestTransport(func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, "/prices/automate") {
				automationRequests.Add(1)
			}
			status, body := http.StatusOK, `{"item_id":"MLB1","status":"ACTIVE","item_rule":{"rule_id":"INT_EXT","description":"discard"},"status_detail":{"private":"discard"},"min_price":10,"max_price":20}`
			switch req.URL.Path {
			case "/marketplace/items/MLB1/prices/automate":
			case "/marketplace/items/MLB2/prices/automate":
				status, body = http.StatusNotFound, `{"error":"automation_not_found"}`
			case "/marketplace/items/MLB3/prices/automate":
				status, body = http.StatusNotFound, `{"error":"item_not_found"}`
			default:
				status, body = http.StatusNotFound, `{"error":"item_not_found"}`
			}
			if req.Method != http.MethodGet || req.Header.Get("Authorization") != "Bearer "+access {
				return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(`{"error":"unauthorized"}`)), Request: req}, nil
			}
			return &http.Response{StatusCode: status, Header: make(http.Header),
				Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := HandlerWithCollections(collectionStore, stubVerifier{id: owner}, service)
	base := "/api/v1/stores/" + store
	listingPath := base + "/published-listings"
	initPath := listingPath + "/sync"
	firstChildPath := initPath + "?site=MLM&logistic_type=remote"
	secondChildPath := initPath + "?site=MLB&logistic_type=remote"

	call := func(method, path string, body ...string) (int, http.Header, map[string]any) {
		t.Helper()
		var requestBody io.Reader
		if len(body) > 0 {
			requestBody = strings.NewReader(body[0])
		}
		req := httptest.NewRequest(method, path, requestBody)
		req.Header.Set("Authorization", "Bearer synthetic-session")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		var result map[string]any
		if w.Body.Len() > 0 {
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatalf("%s %s returned invalid JSON: %s", method, path, w.Body.String())
			}
		}
		return w.Code, w.Header(), result
	}

	// Reading the task endpoint and the global Ding monitor must not create work.
	status, _, _ := call(http.MethodGet, initPath)
	if status != http.StatusNotFound {
		t.Fatalf("GET all-site initialization without a run: HTTP %d", status)
	}
	status, _, missingChild := call(http.MethodGet, firstChildPath)
	if status != http.StatusNotFound || missingChild["code"] != "listing_task_not_found" {
		t.Fatalf("GET child task status without a task must return structured 404: HTTP %d body=%v", status, missingChild)
	}
	status, _, missingSkip := call(http.MethodPost, firstChildPath+"&skip_invalid=1", `{"listing_id":"MLM123456"}`)
	if status != http.StatusNotFound || missingSkip["code"] != "listing_task_not_found" {
		t.Fatalf("skip_invalid for a missing child task must return structured 404: HTTP %d body=%v", status, missingSkip)
	}
	status, headers, monitor := call(http.MethodGet, "/api/v1/stores/listing-sync-tasks")
	if status != http.StatusOK || headers.Get("Cache-Control") != "no-store" ||
		len(monitor["items"].([]any)) != 0 {
		t.Fatalf("empty task monitor unexpectedly contains work: HTTP %d body=%v", status, monitor)
	}

	// The retired endpoint is read-only now; legacy POST can never start a task.
	status, _, legacy := call(http.MethodPost, listingPath)
	if status != http.StatusGone || legacy["code"] != "listing_sync_legacy_retired" {
		t.Fatalf("legacy POST was not retired: HTTP %d body=%v", status, legacy)
	}
	status, _, _ = call(http.MethodGet, initPath)
	if status != http.StatusNotFound {
		t.Fatalf("legacy POST created an initialization run: GET status HTTP %d", status)
	}

	// The ordinary listing GET still reads the cached product list and uses its
	// own page offset, independent of the background worker's scan cursor.
	status, headers, firstPage := call(http.MethodGet, listingPath+"?site=CBT")
	if status != http.StatusOK || headers.Get("Cache-Control") != "no-store" ||
		len(firstPage["items"].([]any)) != 2 || firstPage["has_more"] != false ||
		!strings.HasPrefix(headers.Get("Server-Timing"), "auth;dur=") {
		t.Fatalf("ordinary listing GET failed: HTTP %d body=%v", status, firstPage)
	}
	if _, ok := firstPage["total"]; ok {
		t.Fatal("ordinary polling must not compute total")
	}
	status, _, countedPage := call(http.MethodGet, listingPath+"?site=CBT&offset=99&include_total=1")
	if status != http.StatusOK || countedPage["total"] != float64(2) || len(countedPage["items"].([]any)) != 0 {
		t.Fatalf("counted out-of-range cache page: HTTP %d body=%v", status, countedPage)
	}
	status, _, searchPage := call(http.MethodGet, listingPath+"?site=CBT&q=cbt2&include_total=1")
	if status != http.StatusOK || searchPage["search_query"] != "cbt2" || searchPage["total"] != float64(1) || len(searchPage["items"].([]any)) != 1 || searchPage["items"].([]any)[0].(map[string]any)["id"] != "CBT2" {
		t.Fatalf("search route did not return matching cached ID: HTTP %d body=%v", status, searchPage)
	}
	status, _, invalidSearch := call(http.MethodGet, listingPath+"?site=CBT&q="+strings.Repeat("x", 121))
	if status != http.StatusBadRequest || invalidSearch["code"] != "listing_search_invalid" {
		t.Fatalf("invalid search accepted: HTTP %d body=%v", status, invalidSearch)
	}
	for _, suffix := range []string{"?site=CBT&q=CBT1&q=CBT2", "?site=CBT&q=%ZZ"} {
		status, _, invalid := call(http.MethodGet, listingPath+suffix)
		if status != http.StatusBadRequest || invalid["code"] != "listing_search_invalid" {
			t.Fatalf("ambiguous/malformed search: %d %v", status, invalid)
		}
	}
	status, _, secondPage := call(http.MethodGet, listingPath+"?site=CBT&offset=1")
	if status != http.StatusOK || len(secondPage["items"].([]any)) != 1 {
		t.Fatalf("listing page offset was not preserved: HTTP %d body=%v", status, secondPage)
	}
	status, _, invalidPage := call(http.MethodGet, listingPath+"?site=CBT&offset=100001")
	if status != http.StatusBadRequest || invalidPage["code"] != "listing_offset" {
		t.Fatalf("invalid list page offset was accepted: HTTP %d body=%v", status, invalidPage)
	}
	if _, ok := firstPage["next_offset"]; ok {
		t.Fatal("ordinary list response exposed the retired sync checkpoint")
	}
	if _, ok := firstPage["scan_required"]; ok {
		t.Fatal("ordinary list response exposed the retired scan flag")
	}

	// The selected listing's automation status is read-only and owner/seller scoped.
	status, headers, methodError := call(http.MethodPost, listingPath+"/MLB1/price-automation?site=MLB&logistic_type=remote")
	if status != http.StatusMethodNotAllowed || headers.Get("Allow") != http.MethodGet || methodError["code"] != "listing_price_automation_method" || automationRequests.Load() != 0 {
		t.Fatalf("automation POST was not rejected: HTTP %d body=%v", status, methodError)
	}
	status, headers, automation := call(http.MethodGet,
		listingPath+"/MLB1/price-automation?site=MLB&logistic_type=remote")
	if status != http.StatusOK || headers.Get("Cache-Control") != "no-store" ||
		automation["item_id"] != "MLB1" || automation["state"] != "protected" {
		t.Fatalf("active price automation was not exposed as protected: HTTP %d body=%v", status, automation)
	}
	if details, ok := automation["automation"].(map[string]any); !ok || details["status"] != "ACTIVE" || details["status_detail"] != nil || details["item_rule"].(map[string]any)["description"] != nil {
		t.Fatalf("automation details missing: %v", automation)
	}
	status, _, automation = call(http.MethodGet,
		listingPath+"/MLB2/price-automation?site=MLB&logistic_type=remote")
	if status != http.StatusOK || automation["state"] != "inactive" {
		t.Fatalf("explicit automation_not_found was not classified inactive: HTTP %d body=%v", status, automation)
	}
	status, _, automation = call(http.MethodGet,
		listingPath+"/MLB3/price-automation?site=MLB&logistic_type=remote")
	if status != http.StatusOK || automation["state"] != "not_applicable" {
		t.Fatalf("documented item_not_found was not classified not_applicable: HTTP %d body=%v", status, automation)
	}
	status, _, automation = call(http.MethodGet,
		listingPath+"/MLB999/price-automation?site=MLB&logistic_type=remote")
	if status != http.StatusNotFound || automation["code"] != "listing_price_automation_listing_missing" {
		t.Fatalf("uncached listing automation query was not rejected: HTTP %d body=%v", status, automation)
	}

	// One explicit click creates a parent initialization and one child task
	// for every verified site/logistic mapping.
	status, headers, started := call(http.MethodPost, initPath)
	runID, ok := started["run_id"].(string)
	if status != http.StatusAccepted || !ok || runID == "" || started["state"] != "queued" ||
		headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("explicit all-site initialization failed: HTTP %d body=%v", status, started)
	}
	status, _, runStatus := call(http.MethodGet, initPath)
	runItems, ok := runStatus["items"].([]any)
	if status != http.StatusOK || runStatus["id"] != runID || runStatus["state"] != "queued" ||
		runStatus["total_scopes"] != float64(2) || !ok || len(runItems) != 2 {
		t.Fatalf("parent status did not restore both site children: HTTP %d body=%v", status, runStatus)
	}
	status, _, duplicate := call(http.MethodPost, initPath)
	if status != http.StatusAccepted || duplicate["run_id"] != runID {
		t.Fatalf("repeated click created a duplicate parent run: HTTP %d body=%v", status, duplicate)
	}
	for _, childPath := range []string{firstChildPath, secondChildPath} {
		status, _, child := call(http.MethodGet, childPath)
		if status != http.StatusOK || child["state"] != "queued" {
			t.Fatalf("child task status missing for %s: HTTP %d body=%v", childPath, status, child)
		}
	}
	status, _, scopedStart := call(http.MethodPost, firstChildPath)
	if status != http.StatusBadRequest {
		t.Fatalf("site-scoped POST must not start an independent full scan: HTTP %d body=%v", status, scopedStart)
	}
	status, _, monitor = call(http.MethodGet, "/api/v1/stores/listing-sync-tasks")
	items, ok := monitor["items"].([]any)
	if status != http.StatusOK || !ok || len(items) != 2 {
		t.Fatalf("Ding monitor did not return both durable site tasks: HTTP %d body=%v", status, monitor)
	}

	// Listing requests carry structured error codes so the desktop can show
	// actionable messages instead of a generic HTTP status.
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces_status='unverified' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	status, _, unverified := call(http.MethodGet, initPath)
	if status != http.StatusForbidden || unverified["code"] != "listing_site_unverified" {
		t.Fatalf("unverified marketplace GET must return a structured 403: HTTP %d body=%v", status, unverified)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
		SET marketplaces_status='verified' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		storeStatus string
		code        string
	}{
		{storeStatus: "reauth_required", code: "listing_reauthorization"},
		{storeStatus: "refresh_unknown", code: "listing_refresh_unknown"},
	} {
		if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status=$2 WHERE id=$1::uuid`, store, test.storeStatus); err != nil {
			t.Fatal(err)
		}
		status, _, response := call(http.MethodGet, initPath)
		if status != http.StatusConflict || response["code"] != test.code {
			t.Fatalf("%s parent GET must return %s with a structured 409: HTTP %d body=%v",
				test.storeStatus, test.code, status, response)
		}
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET status='connected' WHERE id=$1::uuid`, store); err != nil {
		t.Fatal(err)
	}

	var taskCount, childCount int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app.meli_listing_tasks WHERE owner_user_id=$1::uuid", owner).Scan(&taskCount); err != nil || taskCount != 2 {
		t.Fatalf("expected two site child tasks after one explicit click: count=%d err=%v", taskCount, err)
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app.meli_listing_sync_run_tasks WHERE run_id=$1::uuid", runID).Scan(&childCount); err != nil || childCount != 2 {
		t.Fatalf("expected parent run to own both child tasks: count=%d err=%v", childCount, err)
	}
}
