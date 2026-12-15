package httpapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/migrations"
)

func TestClaimActionRoutesArePOSTOnlyAndReachAfterSalesHandler(t *testing.T) {
	for _, path := range []string{
		"/api/v1/stores/after-sales/claim-actions/options",
		"/api/v1/stores/after-sales/claim-actions",
		"/api/v1/stores/after-sales/claim-actions/recheck",
		"/api/v1/stores/after-sales/claim-actions/recover",
	} {
		t.Run(path, func(t *testing.T) {
			api := storeAPI{}
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, path, nil)
			api.storeAction(rec, req)
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
				t.Fatalf("claim action route did not enforce POST: status=%d allow=%q body=%s",
					rec.Code, rec.Header().Get("Allow"), rec.Body.String())
			}
		})
	}
}

func TestClaimActionErrorsRemainExplicitAndFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code int
		body string
	}{
		{"unknown", meli.ErrClaimActionUnknown, http.StatusConflict, "after_sales_claim_action_unknown"},
		{"rejected", meli.ErrClaimActionRejected, http.StatusConflict, "after_sales_claim_action_rejected"},
		{"unavailable", meli.ErrClaimActionUnavailable, http.StatusConflict, "after_sales_claim_action_unavailable"},
		{"conflict", meli.ErrClaimActionConflict, http.StatusConflict, "after_sales_claim_action_conflict"},
		{"restricted", meli.ErrClaimActionRestricted, http.StatusForbidden, "after_sales_claim_action_restricted"},
		{"not_found", meli.ErrClaimActionNotFound, http.StatusNotFound, "after_sales_claim_action_not_found"},
		{"disabled", meli.ErrClaimActionsDisabled, http.StatusServiceUnavailable, "after_sales_disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeAfterSalesResult(rec, nil, tc.err)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.body) {
				t.Fatalf("wrong claim action error mapping: status=%d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestClaimActionRoutesRequireSessionAndDefaultOff(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const target = `{"store_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb","site_id":"MLB","seller_id":"987654","resource_id":"123"`
	h := HandlerWithCollections(&collections.Store{}, stubVerifier{id: owner}, &meli.Service{})
	for _, route := range []struct {
		path string
		body string
	}{
		{"/api/v1/stores/after-sales/claim-actions/options", target + "}"},
		{"/api/v1/stores/after-sales/claim-actions", target + `,"action":"refund","confirmed":true,"request_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb"}`},
		{"/api/v1/stores/after-sales/claim-actions/recheck", target + "}"},
		{"/api/v1/stores/after-sales/claim-actions/recover", target + `,"request_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb"}`},
	} {
		for _, tc := range []struct {
			body string
			auth bool
			want int
		}{
			{route.body, false, http.StatusUnauthorized},
			{route.body + "{}", true, http.StatusBadRequest},
			{`{"owner_user_id":"spoofed"}`, true, http.StatusBadRequest},
			{route.body, true, http.StatusServiceUnavailable},
		} {
			req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(tc.body))
			if tc.auth {
				req.Header.Set("Authorization", "Bearer fixture")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("%s status=%d want=%d body=%s", route.path, rec.Code, tc.want, rec.Body.String())
			}
		}
	}
}

type claimActionDenyTransport struct {
	t *testing.T
}

func (transport claimActionDenyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	transport.t.Error("cross-owner/default-off API accessed upstream")
	return nil, context.Canceled
}

func TestClaimActionHTTPOwnerIsolationPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("TEST_DATABASE_URL missing in CI")
		}
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal(err)
	}
	var owner, other, storeID string
	if err := store.DB.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := store.DB.Exec(cleanup, "DELETE FROM app.meli_store_connections WHERE owner_user_id=$1", owner); err != nil {
			t.Error(err)
		}
		if _, err := store.DB.Exec(cleanup, "DELETE FROM app.users WHERE id=$1", owner); err != nil {
			t.Error(err)
		}
	}()
	if err := store.DB.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&other); err != nil {
		t.Fatal(err)
	}
	seller := strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := store.DB.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,status)
 VALUES($1,$2,'disconnected') RETURNING id::text`, owner, seller).Scan(&storeID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(ctx, `INSERT INTO app.meli_claim_actions
 (store_id,owner_user_id,site_id,seller_id,claim_id,request_id,action_type,state,dispatched,dispatched_at)
 VALUES($1,$2,'MLB',$3,'123','10000000-0000-4000-8000-000000000100','refund','unknown',true,clock_timestamp())`, storeID, owner, seller); err != nil {
		t.Fatal(err)
	}
	service, err := meli.NewService(store.DB, meli.Config{
		ClientID: "synthetic_app", ClientSecret: "synthetic_secret",
		RedirectURI: "https://example.invalid" + meli.CallbackPath, TokenEncryptionKey: base64.StdEncoding.EncodeToString(make([]byte, 32)),
		AfterSalesClaimActionsEnabled: true, HTTPClient: &http.Client{Transport: claimActionDenyTransport{t}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"store_id":"` + storeID + `","site_id":"MLB","seller_id":"` + seller + `","resource_id":"123"`
	for _, route := range []struct {
		path string
		body string
		want int
	}{
		{"/options", body + "}", http.StatusNotFound},
		{"", body + `,"action":"refund","confirmed":true,"request_id":"10000000-0000-4000-8000-000000000100"}`, http.StatusNotFound},
		{"/recheck", body + "}", http.StatusNotFound},
		{"/recover", body + `,"request_id":"10000000-0000-4000-8000-000000000100"}`, http.StatusNotFound},
	} {
		h := HandlerWithCollections(store, stubVerifier{id: other}, service)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/stores/after-sales/claim-actions"+route.path, strings.NewReader(route.body))
		req.Header.Set("Authorization", "Bearer fixture")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != route.want || strings.Contains(rec.Body.String(), "10000000-0000-4000-8000-000000000100") {
			t.Fatalf("cross-owner route %s status=%d body=%s", route.path, rec.Code, rec.Body.String())
		}
	}
	h := HandlerWithCollections(store, stubVerifier{id: owner}, service)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stores/after-sales/claim-actions/options", strings.NewReader(body+"}"))
	req.Header.Set("Authorization", "Bearer fixture")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "10000000-0000-4000-8000-000000000100") {
		t.Fatalf("owner cannot recover own durable receipt: %d %s", rec.Code, rec.Body.String())
	}
}
