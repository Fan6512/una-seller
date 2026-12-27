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

type copyRouteStub struct {
	enabled bool
	owner   string
	in      meli.CopyTaskInput
	id      string
	err     error
}

func (s *copyRouteStub) CopyTasksEnabled() bool { return s.enabled }
func (s *copyRouteStub) CopyWorkerReadiness(_ context.Context, owner, store string) (string, error) {
	s.owner, s.id = owner, store
	return "unready", s.err
}
func (s *copyRouteStub) GetCopyTaskReceipt(_ context.Context, owner string, in meli.CopyTaskInput) (meli.CopyTaskStatus, error) {
	s.owner, s.in = owner, in
	return meli.CopyTaskStatus{ID: "observed", State: "queued"}, s.err
}
func (s *copyRouteStub) StartCopyTask(_ context.Context, owner string, in meli.CopyTaskInput) (meli.CopyTaskStatus, error) {
	s.owner, s.in = owner, in
	return meli.CopyTaskStatus{ID: "task", State: "queued"}, s.err
}
func (s *copyRouteStub) GetCopyTask(_ context.Context, owner, id string) (meli.CopyTaskStatus, error) {
	s.owner, s.id = owner, id
	return meli.CopyTaskStatus{ID: id, State: "completed", PublicationBlocked: true}, s.err
}
func (s *copyRouteStub) CancelCopyTask(_ context.Context, owner, id string) (meli.CopyTaskStatus, error) {
	s.owner, s.id = owner, id
	return meli.CopyTaskStatus{ID: id, State: "cancelled"}, s.err
}

func TestCopyTaskRouteGuards(t *testing.T) {
	const owner = "6cbe41df-69cb-4594-9bad-a5473aa1a5fb"
	const path = "/api/v1/stores/copy-tasks"
	const body = `{"request_id":"request","store_id":"store","site_id":"MLB","logistic_type":"remote","item_id":"MLB1"}`
	a := collectionAPI{store: &collections.Store{}, verifier: stubVerifier{id: owner}}
	s := &copyRouteStub{enabled: true}
	mux := http.NewServeMux()
	mux.HandleFunc(path, a.copyTaskRoute(s, "start"))
	mux.HandleFunc(path+"/{task}", a.copyTaskRoute(s, "status"))
	mux.HandleFunc(path+"/{task}/cancel", a.copyTaskRoute(s, "cancel"))
	for _, tc := range []struct {
		method, path, body string
		bearer, enabled    bool
		err                error
		want               int
	}{
		{"POST", path, body, false, true, nil, 401},
		{"GET", path, "", true, true, nil, 405},
		{"POST", path, body, true, false, nil, 503},
		{"POST", path, `{"owner":"other"}`, true, true, nil, 400},
		{"POST", path, body + "{}", true, true, nil, 400},
		{"POST", path, body, true, true, nil, 202},
		{"POST", path, body, true, true, meli.ErrCopyRequestConflict, 409},
		{"GET", path + "/task", "", true, true, meli.ErrCopyTaskNotFound, 404},
		{"GET", path + "/task", "", true, true, nil, 200},
		{"POST", path + "/task/cancel", "", true, true, meli.ErrCopyTaskTerminal, 409},
		{"POST", path + "/task/cancel", "", true, true, nil, 200},
		{"GET", path + "/task", "", true, true, errors.New("private internal detail"), 503},
	} {
		s.enabled, s.err, s.owner = tc.enabled, tc.err, ""
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != tc.want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: %d %s, want %d", tc.method, tc.path, w.Code, w.Body, tc.want)
		}
		if tc.want == 202 || tc.want == 200 {
			if s.owner != owner {
				t.Fatal("owner did not come from verified bearer")
			}
		}
		if errors.Is(tc.err, meli.ErrCopyTaskTerminal) && !strings.Contains(w.Body.String(), "copy task already terminal") {
			t.Fatal("terminal conflict is not distinguishable")
		}
		if strings.Contains(w.Body.String(), "private internal detail") {
			t.Fatal("internal error leaked")
		}
	}
	if s.in.ItemID != "MLB1" || s.id != "task" {
		t.Fatal("selection or route id not forwarded")
	}
	if authFastReadRoute(httptest.NewRequest("GET", path+"/task", nil)) {
		t.Fatal("copy status must use full remote verification")
	}
	// Verify actual registration and CORS, not merely the handler fixture.
	h := HandlerWithMediaAssets(&collections.Store{}, stubVerifier{id: owner}, nil, nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		method, origin string
		bearer         bool
		want           int
	}{
		{"POST", "", false, 401},
		{"POST", "", true, 503},
		{"OPTIONS", "https://tauri.localhost", false, 204},
		{"POST", "https://untrusted.invalid", true, 403},
	} {
		req := httptest.NewRequest(tc.method, path, strings.NewReader(body))
		req.Header.Set("Origin", tc.origin)
		if tc.bearer {
			req.Header.Set("Authorization", "Bearer test-only")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("registered route: %d want %d", w.Code, tc.want)
		}
	}
}
