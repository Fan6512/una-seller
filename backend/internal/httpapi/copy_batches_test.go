package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/meli"
)

type copyBatchRouteStub struct {
	enabled        bool
	owner          string
	input          meli.CopyBatchInput
	id             string
	err            error
	calls          int
	controlVersion *int64
}

func (s *copyBatchRouteStub) CopyBatchAPIsEnabled() bool { return s.enabled }
func (s *copyBatchRouteStub) StartCopyBatch(_ context.Context, owner string, in meli.CopyBatchInput) (meli.CopyBatchStatus, error) {
	s.calls++
	s.owner, s.input = owner, in
	return meli.CopyBatchStatus{ID: "batch", State: "resolving"}, s.err
}
func (s *copyBatchRouteStub) GetCopyBatch(_ context.Context, owner, id string) (meli.CopyBatchStatus, error) {
	s.calls++
	s.owner, s.id = owner, id
	return meli.CopyBatchStatus{ID: id, State: "resolving"}, s.err
}
func (s *copyBatchRouteStub) CancelCopyBatchVersioned(_ context.Context, owner, id string, expected *int64) (meli.CopyBatchStatus, error) {
	s.calls++
	s.owner, s.id = owner, id
	s.controlVersion = expected
	return meli.CopyBatchStatus{ID: id, State: "cancelled"}, s.err
}
func (s *copyBatchRouteStub) PauseCopyBatch(_ context.Context, owner, id string, expected int64) (meli.CopyBatchStatus, error) {
	s.calls++
	s.owner, s.id = owner, id
	s.controlVersion = &expected
	return meli.CopyBatchStatus{ID: id, State: "resolving", ControlVersion: expected + 1}, s.err
}
func (s *copyBatchRouteStub) ResumeCopyBatch(_ context.Context, owner, id string, expected int64) (meli.CopyBatchStatus, error) {
	s.calls++
	s.owner, s.id = owner, id
	s.controlVersion = &expected
	return meli.CopyBatchStatus{ID: id, State: "resolving", ControlVersion: expected + 1}, s.err
}

func TestCopyBatchRoutesRemainClosedAndEnforceOwnerContract(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const path = "/api/v1/stores/copy-batches"
	const body = `{"request_id":"550e8400-e29b-41d4-a716-446655440000","selections":[{"store_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb","site_id":"MLB","logistic_type":"remote","item_id":"MLB1"},{"store_id":"6cbe41df-69cb-4594-9bad-a5473aa1a5fb","site_id":"MLB","logistic_type":"remote","item_id":"MLB2"}]}`
	a := collectionAPI{store: &collections.Store{}, verifier: stubVerifier{id: owner}}
	s := &copyBatchRouteStub{}
	mux := http.NewServeMux()
	mux.HandleFunc(path, a.copyBatchRoute(s, "create"))
	mux.HandleFunc(path+"/{batch}", a.copyBatchRoute(s, "status"))
	mux.HandleFunc(path+"/{batch}/cancel", a.copyBatchRoute(s, "cancel"))
	mux.HandleFunc(path+"/{batch}/pause", a.copyBatchRoute(s, "pause"))
	mux.HandleFunc(path+"/{batch}/resume", a.copyBatchRoute(s, "resume"))

	for _, tc := range []struct {
		method, route, body string
		bearer, enabled     bool
		err                 error
		want                int
	}{
		{"POST", path, body, false, true, nil, 401},
		{"GET", path, "", true, true, nil, 405},
		{"POST", path, body, true, false, nil, 503},
		{"POST", path, `{"request_id":"x","unknown":true}`, true, true, nil, 400},
		{"POST", path, strings.Repeat(" ", (64<<10)+1), true, true, nil, 413},
		{"POST", path, body, true, true, nil, 202},
		{"POST", path, body, true, true, meli.ErrCopyBatchRequestConflict, 409},
		{"POST", path, body, true, true, meli.ErrCopyBatchAnchorUnavailable, 422},
		{"POST", path, body, true, true, &meli.CopyBatchSelectionTooSmallError{Selection: meli.CopyBatchSelectionInput{ItemID: "MLB1"}}, 400},
		{"GET", path + "/batch", "", true, true, nil, 200},
		{"GET", path + "/missing", "", true, true, meli.ErrCopyBatchNotFound, 404},
		{"POST", path + "/batch/cancel", "", true, true, nil, 200},
		{"POST", path + "/batch/cancel", `{"control_version":2}`, true, true, nil, 200},
		{"POST", path + "/batch/cancel", `{"control_version":2}`, true, true, meli.ErrCopyBatchVersionConflict, 409},
		{"POST", path + "/batch/cancel", `{"unknown":1}`, true, true, nil, 400},
		{"POST", path + "/batch/cancel", "", true, true, meli.ErrCopyBatchTerminal, 409},
		{"POST", path + "/batch/cancel", "", true, true, meli.ErrCopyBatchCompletionPending, 409},
		{"POST", path + "/batch/pause", `{"control_version":0}`, true, true, nil, 200},
		{"POST", path + "/batch/pause", `{"control_version":0}`, true, true, meli.ErrCopyBatchVersionConflict, 409},
		{"POST", path + "/batch/pause", `{}`, true, true, nil, 400},
		{"POST", path + "/batch/resume", `{"control_version":1}`, true, true, nil, 200},
		{"POST", path + "/batch/resume", `{"control_version":1}`, true, true, meli.ErrCopyBatchPausePending, 409},
		{"POST", path + "/batch/resume", `{"control_version":1}`, true, true, meli.ErrCopyBatchesDisabled, 503},
		{"GET", path + "/batch", "", true, true, errors.New("private batch detail"), 503},
	} {
		s.enabled, s.err, s.owner, s.calls, s.controlVersion = tc.enabled, tc.err, "", 0, nil
		req := httptest.NewRequest(tc.method, tc.route, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: status=%d body=%s want=%d", tc.method, tc.route, w.Code, w.Body, tc.want)
		}
		if tc.want == http.StatusServiceUnavailable && w.Header().Get("Retry-After") != "5" {
			t.Fatalf("%s %s: Retry-After=%q want=5", tc.method, tc.route, w.Header().Get("Retry-After"))
		}
		if tc.want == 503 && tc.enabled == false && s.calls != 0 {
			t.Fatal("closed batch API called the service")
		}
		if tc.want == 413 && s.calls != 0 {
			t.Fatal("oversized batch body reached the service")
		}
		if (tc.want == 202 || tc.want == 200) && s.owner != owner {
			t.Fatal("owner did not come from verified bearer")
		}
		if tc.want == 400 && errors.Is(tc.err, meli.ErrCopyBatchSelectionTooSmall) &&
			!strings.Contains(w.Body.String(), `"normalized_selection"`) {
			t.Fatal("single normalized coordinate was not returned")
		}
		if strings.Contains(w.Body.String(), "private batch detail") {
			t.Fatal("internal error leaked")
		}
	}
	if s.input.RequestID == "" || len(s.input.Selections) != 2 || s.id != "batch" {
		t.Fatal("batch payload or route id was not forwarded")
	}
	if authFastReadRoute(httptest.NewRequest("GET", path+"/batch", nil)) {
		t.Fatal("batch status must use full remote verification")
	}

	// The actual registered service is hard-disabled in D3.5B, including
	// query/cancel routes. OPTIONS remains available for the desktop shell.
	h := HandlerWithMediaAssets(&collections.Store{}, stubVerifier{id: owner}, nil, nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		method, route, origin string
		bearer                bool
		want                  int
	}{
		{"POST", path, "", false, 401},
		{"POST", path, "", true, 503},
		{"GET", path + "/batch", "", true, 503},
		{"POST", path + "/batch/cancel", "", true, 503},
		{"POST", path + "/batch/pause", "", true, 503},
		{"POST", path + "/batch/resume", "", true, 503},
		{"OPTIONS", path, "https://tauri.localhost", false, 204},
	} {
		req := httptest.NewRequest(tc.method, tc.route, strings.NewReader(body))
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Content-Type", "application/json")
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("registered %s %s: status=%d want=%d body=%s", tc.method, tc.route, w.Code, tc.want, w.Body)
		}
	}
}
