package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTitlePreferenceHTTPPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("PostgreSQL integration requires TEST_DATABASE_URL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var a, b string
	if err = db.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&a, &b); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), `DELETE FROM app.users WHERE id IN ($1::uuid,$2::uuid)`, a, b)
	call := func(owner, method, body string, auth bool, want int) titlePreference {
		t.Helper()
		h := HandlerWithCollections(&collections.Store{DB: db}, stubVerifier{id: owner})
		r := httptest.NewRequest(method, "/api/v1/account/title-preferences", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if auth {
			r.Header.Set("Authorization", "Bearer fixture")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("status %d want %d body=%s", w.Code, want, w.Body)
		}
		var got titlePreference
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal("invalid response")
		}
		return got
	}
	call(a, "GET", "", false, 401)
	call(a, "PUT", `{"mode":"platform_auto","revision":0}`, false, 401)
	if got := call(a, "GET", "", true, 200); got != (titlePreference{Mode: "localized"}) {
		t.Fatal(got)
	}
	call(a, "PUT", `{"mode":"bad","revision":0}`, true, 400)
	call(a, "PUT", `{"mode":"localized","revision":0,"owner_user_id":"forged"}`, true, 400)
	call(a, "PUT", `{"mode":"localized","revision":0}{}`, true, 400)
	if got := call(a, "PUT", `{"mode":"platform_auto","revision":0}`, true, 200); got != (titlePreference{Mode: "platform_auto", Revision: 1}) {
		t.Fatal(got)
	}
	// A new handler/request has no local state; it reads the same cloud preference.
	if got := call(a, "GET", "", true, 200); got != (titlePreference{Mode: "platform_auto", Revision: 1}) {
		t.Fatal(got)
	}
	if got := call(b, "GET", "", true, 200); got != (titlePreference{Mode: "localized"}) {
		t.Fatal(got)
	}
	call(a, "PUT", `{"mode":"localized","revision":0}`, true, 409)
	if got := call(a, "PUT", `{"mode":"localized","revision":1}`, true, 200); got != (titlePreference{Mode: "localized", Revision: 2}) {
		t.Fatal(got)
	}
	if got := call(b, "PUT", `{"mode":"platform_auto","revision":0}`, true, 200); got != (titlePreference{Mode: "platform_auto", Revision: 1}) {
		t.Fatal(got)
	}
	if err = migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	if got := call(a, "GET", "", true, 200); got != (titlePreference{Mode: "localized", Revision: 2}) {
		t.Fatal(got)
	}
	var rls bool
	var publicACL int
	if err = db.QueryRow(ctx, `SELECT relrowsecurity,(SELECT count(*) FROM aclexplode(coalesce(relacl,acldefault('r',relowner))) WHERE grantee=0)
      FROM pg_class WHERE oid='app.user_title_preferences'::regclass`).Scan(&rls, &publicACL); err != nil || !rls || publicACL != 0 {
		t.Fatalf("private schema: rls=%v public=%d err=%v", rls, publicACL, err)
	}
}
