package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestOwnProductAddedDateFiltersUseBeijingBoundariesAndStableSort(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing")
		}
		t.Skip("requires disposable PostgreSQL 17")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.DB.Close)
	if err = migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}

	// Create fresh owners; never adopt an existing row on a UUID collision.
	// Register each cleanup immediately, including when later setup fails.
	createOwner := func() string {
		t.Helper()
		var id string
		if err := store.DB.QueryRow(ctx, `INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := store.DB.Exec(cleanup, `DELETE FROM app.users WHERE id=$1::uuid`, id); err != nil {
				t.Errorf("cleanup test owner %s: %v", id, err)
			}
		})
		return id
	}
	owner, other := createOwner(), createOwner()

	insert := func(user, title string, created time.Time) string {
		t.Helper()
		var id string
		err := store.DB.QueryRow(ctx, `INSERT INTO app.own_products
			(owner_user_id,source_platform,source_site,source_url,source_title,title,created_at,updated_at)
			VALUES($1::uuid,'amazon','US',$2,$3,$3,$4,$4) RETURNING id::text`,
			user, "https://example.invalid/"+title, title, created).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := store.DB.Exec(cleanup, `DELETE FROM app.own_products WHERE id=$1::uuid AND owner_user_id=$2::uuid`, id, user); err != nil {
				t.Errorf("cleanup test product %s: %v", id, err)
			}
		})
		return id
	}
	before := insert(owner, "before-beijing-day", time.Date(2026, 12, 3, 15, 59, 59, 0, time.UTC))
	start := insert(owner, "at-beijing-day-start", time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC))
	end := insert(owner, "at-beijing-day-end", time.Date(2026, 12, 4, 15, 59, 59, 0, time.UTC))
	after := insert(owner, "after-beijing-day", time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC))
	_ = insert(other, "foreign-owner-product", time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))

	handler := HandlerWithCollections(store, stubVerifier{id: owner})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer synthetic-session")
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	readIDs := func(path string) ([]string, []collections.OwnProductSummary) {
		t.Helper()
		response := call(http.MethodGet, path, "")
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, response.Code, response.Body.String())
		}
		var body struct {
			Items []collections.OwnProductSummary `json:"items"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(body.Items))
		for _, item := range body.Items {
			ids = append(ids, item.ID)
			if item.CreatedAt.IsZero() {
				t.Fatalf("list item %s omitted created_at", item.ID)
			}
		}
		return ids, body.Items
	}
	assertIDs := func(path string, want ...string) {
		t.Helper()
		got, _ := readIDs(path)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("GET %s IDs = %v, want %v", path, got, want)
		}
	}

	assertIDs("/api/v1/products?created_from=2026-12-04&created_to=2026-12-04&sort=created_at_asc", start, end)
	assertIDs("/api/v1/products?created_from=2026-12-04", after, end, start)
	assertIDs("/api/v1/products?created_to=2026-12-04&sort=created_at_asc", before, start, end)
	assertIDs("/api/v1/products?sort=created_at_asc", before, start, end, after)
	assertIDs("/api/v1/products", after, end, start, before)
	assertIDs("/api/v1/products?q=day-start&created_from=2026-12-04&created_to=2026-12-04", start)
	assertIDs("/api/v1/products?q=day-start&created_from=2026-12-05&created_to=2026-12-05", []string{}...)

	for _, path := range []string{
		"/api/v1/products?created_from=2026-02-30",
		"/api/v1/products?created_from=2026-12-05&created_to=2026-12-04",
		"/api/v1/products?sort=updated_at_desc",
	} {
		response := call(http.MethodGet, path, "")
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid filter %s returned %d: %s", path, response.Code, response.Body.String())
		}
	}

	// Compare real list responses before and after the edit in both directions.
	descBefore, _ := readIDs("/api/v1/products")
	ascBefore, _ := readIDs("/api/v1/products?sort=created_at_asc")
	var createdBefore time.Time
	if err = store.DB.QueryRow(ctx, `SELECT created_at FROM app.own_products WHERE id=$1::uuid AND owner_user_id=$2::uuid`, start, owner).Scan(&createdBefore); err != nil {
		t.Fatal(err)
	}
	edited := call(http.MethodPut, "/api/v1/products/"+start,
		`{"title":"edited after import","description":"","notes":"","expected_revision":1}`)
	if edited.Code != http.StatusOK {
		t.Fatalf("edit product: %d %s", edited.Code, edited.Body.String())
	}
	var createdAfter time.Time
	if err = store.DB.QueryRow(ctx, `SELECT created_at FROM app.own_products WHERE id=$1::uuid AND owner_user_id=$2::uuid`, start, owner).Scan(&createdAfter); err != nil {
		t.Fatal(err)
	}
	if !createdBefore.Equal(createdAfter) {
		t.Fatalf("editing changed created_at: before=%s after=%s", createdBefore, createdAfter)
	}

	assertIDs("/api/v1/products", descBefore...)
	assertIDs("/api/v1/products?sort=created_at_asc", ascBefore...)

	var indexExists bool
	if err = store.DB.QueryRow(ctx, `SELECT to_regclass('app.own_products_owner_created_idx') IS NOT NULL`).Scan(&indexExists); err != nil {
		t.Fatal(err)
	}
	if !indexExists {
		t.Fatal("owner/created_at index was not installed")
	}
}
