package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestClaimActionRoutesArePOSTOnlyAndReachAfterSalesHandler(t *testing.T) {
	for _, path := range []string{
		"/api/v1/stores/after-sales/claim-actions/options",
		"/api/v1/stores/after-sales/claim-actions",
		"/api/v1/stores/after-sales/claim-actions/recheck",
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
