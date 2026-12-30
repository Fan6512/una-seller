package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPublicationExactBatchReceiptHTTP(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("disposable PG17 required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cs, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.DB.Close()
	if err = migrations.Apply(ctx, cs.DB); err != nil {
		t.Fatal(err)
	}
	var owner, other, batch string
	if err = cs.DB.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&owner, &other, &batch); err != nil {
		t.Fatal(err)
	}
	if _, err = cs.DB.Exec(ctx, `INSERT INTO app.users(id) VALUES($1),($2)`, owner, other); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{
			`DELETE FROM app.cbt_publication_batch_seals WHERE owner_user_id IN ($1,$2)`,
			`DELETE FROM app.users WHERE id IN ($1,$2)`,
		} {
			if _, err := cs.DB.Exec(context.Background(), q, owner, other); err != nil {
				t.Error(err)
			}
		}
	}()
	svc, err := meli.NewService(cs.DB, meli.Config{ClientID: "fixture", ClientSecret: "fixture", RedirectURI: "https://example.invalid" + meli.CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	handler := HandlerWithCollections(cs, stubVerifier{id: owner}, svc)
	path := "/api/v1/products/publication-batches/receipt?batch_id=" + batch
	call := func(handler http.Handler, method, url, body, origin, auth, contentType string, want int, status string) {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d / %d %s", method, url, w.Code, want, w.Body.String())
		}
		if status != "" {
			var receipt meli.PublicationBatchReceipt
			if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || receipt.ID != batch || receipt.Status != status ||
				receipt.Admitted == nil || receipt.Jobs == nil || len(receipt.Jobs) != 0 || len(receipt.Admitted) != 0 || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("bad exact receipt: %+v %v", receipt, err)
			}
		}
	}
	const auth = "Bearer synthetic"
	const jsonType = "application/json"
	call(handler, "GET", path, "", "", "", "", 401, "")
	call(handler, "POST", path, "{}", "https://example.invalid", auth, jsonType, 403, "")
	call(handler, "POST", path, "{}", "", auth, "text/plain", 415, "")
	call(handler, "POST", path, `{"owner":"foreign"}`, "", auth, jsonType, 400, "")
	call(handler, "POST", path, "null", "", auth, jsonType, 400, "")
	call(handler, "DELETE", path, "", "", auth, "", 405, "")
	call(handler, "GET", "/api/v1/products/publication-batches/receipt?batch_id=not-a-uuid", "", "", auth, "", 400, "")
	call(handler, "GET", path, "", "", auth, "", 200, "not_registered")
	call(handler, "POST", path, "{}", "", auth, jsonType, 200, "sealed")
	call(handler, "GET", path, "", "", auth, "", 200, "sealed")
	call(handler, "POST", path, "{}", "", auth, jsonType, 200, "sealed")
	call(HandlerWithCollections(cs, stubVerifier{id: other}, svc), "GET", path, "", "", auth, "", 200, "not_registered")

	// Synthetic NOLOGIN roles only on the disposable test database. A role
	// granted table SELECT but filtered by RLS must not see a fake absence;
	// a second test phase represents a role with complete table visibility.
	role := "una_receipt_http_" + strings.ReplaceAll(batch, "-", "")
	if _, err = cs.DB.Exec(ctx, "CREATE ROLE "+role+" NOLOGIN"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{
			"REVOKE SELECT ON app.cbt_publication_batch_seals,app.cbt_publication_jobs FROM " + role,
			"REVOKE USAGE ON SCHEMA app FROM " + role,
			"DROP ROLE " + role,
		} {
			if _, err := cs.DB.Exec(context.Background(), q); err != nil {
				t.Error(err)
			}
		}
	}()
	if _, err = cs.DB.Exec(ctx, "GRANT USAGE ON SCHEMA app TO "+role); err != nil {
		t.Fatal(err)
	}
	if _, err = cs.DB.Exec(ctx, "GRANT SELECT ON app.cbt_publication_batch_seals,app.cbt_publication_jobs TO "+role); err != nil {
		t.Fatal(err)
	}
	limitedConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	limitedConfig.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, "SET ROLE "+role)
		return err
	}
	limitedPool, err := pgxpool.NewWithConfig(ctx, limitedConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer limitedPool.Close()
	limitedSvc, err := meli.NewService(limitedPool, meli.Config{ClientID: "fixture", ClientSecret: "fixture", RedirectURI: "https://example.invalid" + meli.CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	limitedHandler := HandlerWithCollections(cs, stubVerifier{id: owner}, limitedSvc)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", auth)
	w := httptest.NewRecorder()
	limitedHandler.ServeHTTP(w, req)
	var diag map[string]string
	if w.Code != 503 || json.Unmarshal(w.Body.Bytes(), &diag) != nil || diag["code"] != "PUBLICATION_RECEIPT_ACCESS_UNAVAILABLE" || strings.Contains(w.Body.String(), role) || diag["status"] != "" {
		t.Fatalf("RLS-filtered exact receipt not safely reported: %d %s", w.Code, w.Body.String())
	}
	// This grant cannot affect any real role or account: the generated
	// NOLOGIN fixture is destroyed on exit. It is not deployment guidance.
	if _, err = cs.DB.Exec(ctx, "ALTER ROLE "+role+" BYPASSRLS"); err != nil {
		t.Fatal(err)
	}
	limitedPool.Reset()
	call(limitedHandler, "GET", path, "", "", auth, "", 200, "sealed")
}

func TestPublicationBatchReceiptDiagnosticRedacted(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"access", fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "42501", Message: "private-role private-table"}), "PUBLICATION_RECEIPT_ACCESS_UNAVAILABLE"},
		{"missing_table", &pgconn.PgError{Code: "42P01", Message: "private-role private-table"}, "PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE"},
		{"missing_column", &pgconn.PgError{Code: "42703", Message: "private-role private-table"}, "PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE"},
		{"wrong_trigger", meli.ErrPublicationReceiptFence, "PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE"},
		{"transport", errors.New("private-role private-table"), "PUBLICATION_RECEIPT_UNAVAILABLE"},
		{"uncertain_commit", &pgconn.PgError{Code: "08006", Message: "private-role private-table"}, "PUBLICATION_RECEIPT_UNAVAILABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writePublicationBatchReceiptError(w, tc.err)
			var body map[string]string
			if w.Code != 503 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != tc.code ||
				body["status"] != "" || strings.Contains(w.Body.String(), "private-") {
				t.Fatalf("wrong diagnostic or leaked raw database details: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
