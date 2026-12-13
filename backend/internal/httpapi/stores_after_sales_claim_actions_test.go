package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
