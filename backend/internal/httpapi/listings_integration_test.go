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
	if err := db.QueryRow(ctx, `INSERT INTO app.meli_store_connections
		(owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at)
		VALUES ($1::uuid,$2,$3,$3,now()+interval '30 minutes') RETURNING id::text`,
		owner, seller, encrypted).Scan(&store); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_published_listings
		(store_id,site_id,logistic_type,listing_id,details) VALUES
		($1::uuid,'CBT','','CBT1',jsonb_build_object('id','CBT1','seller_id',$2::text)),
		($1::uuid,'CBT','','CBT2',jsonb_build_object('id','CBT2','seller_id',$2::text))`, store, seller); err != nil {
		t.Fatal(err)
	}

	service, err := meli.NewService(db, meli.Config{
		ClientID: "synthetic", ClientSecret: "synthetic",
		RedirectURI:        "https://example.invalid" + meli.CallbackPath,
		TokenEncryptionKey: key, ListingTasksEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := HandlerWithCollections(collectionStore, stubVerifier{id: owner}, service)
	base := "/api/v1/stores/" + store
	listingPath := base + "/published-listings"
	taskPath := listingPath + "/sync?site=CBT"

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
	status, _, _ := call(http.MethodGet, taskPath)
	if status != http.StatusNotFound {
		t.Fatalf("GET task status without a task: HTTP %d", status)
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
	status, _, _ = call(http.MethodGet, taskPath)
	if status != http.StatusNotFound {
		t.Fatalf("legacy POST created a background task: GET status HTTP %d", status)
	}

	// The ordinary listing GET still reads the cached product list and uses its
	// own page offset, independent of the background worker's scan cursor.
	status, headers, firstPage := call(http.MethodGet, listingPath+"?site=CBT")
	if status != http.StatusOK || headers.Get("Cache-Control") != "no-store" ||
		len(firstPage["items"].([]any)) != 2 || firstPage["has_more"] != false ||
		!strings.HasPrefix(headers.Get("Server-Timing"), "auth;dur=") {
		t.Fatalf("ordinary listing GET failed: HTTP %d body=%v", status, firstPage)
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

	// Only the explicit POST to the new task endpoint creates work.
	status, headers, started := call(http.MethodPost, taskPath)
	taskID, ok := started["task_id"].(string)
	if status != http.StatusAccepted || !ok || taskID == "" || started["state"] != "queued" ||
		headers.Get("Cache-Control") != "no-store" {
		t.Fatalf("explicit task start failed: HTTP %d body=%v", status, started)
	}
	status, _, taskStatus := call(http.MethodGet, taskPath)
	if status != http.StatusOK || taskStatus["id"] != taskID || taskStatus["state"] != "queued" {
		t.Fatalf("task status did not restore: HTTP %d body=%v", status, taskStatus)
	}
	status, _, duplicate := call(http.MethodPost, taskPath)
	if status != http.StatusAccepted || duplicate["task_id"] != taskID {
		t.Fatalf("repeated click created a duplicate task: HTTP %d body=%v", status, duplicate)
	}
	status, _, monitor = call(http.MethodGet, "/api/v1/stores/listing-sync-tasks")
	items, ok := monitor["items"].([]any)
	if status != http.StatusOK || !ok || len(items) != 1 || items[0].(map[string]any)["id"] != taskID {
		t.Fatalf("Ding monitor did not return the one durable task: HTTP %d body=%v", status, monitor)
	}
	var taskCount int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM app.meli_listing_tasks WHERE owner_user_id=$1::uuid", owner).Scan(&taskCount); err != nil || taskCount != 1 {
		t.Fatalf("expected one task after one explicit start and a duplicate click: count=%d err=%v", taskCount, err)
	}
}
