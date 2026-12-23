package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

const pictureFixture = `{"id":"MLB123","site_id":"MLB","seller_id":987654,"user_logistic_type":"remote","partial":false,"category_id":"MLB1234","pictures":[{"id":"12345-MLB12345678","secure_url":"https://private.invalid/photo.jpg"},{"id":"9999-MLB1234"}]}`

func TestMainPictureDiagnosticContract(t *testing.T) {
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	snap := publishedDraftSnapshot{raw: json.RawMessage(pictureFixture)}
	if err := json.Unmarshal(snap.raw, &snap.detail); err != nil {
		t.Fatal(err)
	}
	req, err := mainPictureDiagnosticRequest(snap, scope)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(req)
	if string(got) != `{"picture_id":"12345-MLB12345678","context":{"category_id":"MLB1234","picture_type":"thumbnail"}}` {
		t.Fatal("wrong exact official request", string(got))
	}
	for name, change := range map[string]func(*publishedDraftSnapshot){
		"partial":                   func(s *publishedDraftSnapshot) { s.source.Partial = true },
		"missing_explicit_complete": func(s *publishedDraftSnapshot) { s.raw = json.RawMessage(`{}`) },
		"wrong_logistic":            func(s *publishedDraftSnapshot) { s.detail.Logistic = "fulfillment" },
		"missing_category":          func(s *publishedDraftSnapshot) { s.detail.Category = nil },
		"uri_instead_of_id": func(s *publishedDraftSnapshot) {
			s.detail.Pictures = json.RawMessage(`[{"id":"https://private.invalid/a.jpg"}]`)
		},
		"missing_main": func(s *publishedDraftSnapshot) {
			s.detail.Pictures = json.RawMessage(`[{"secure_url":"https://private.invalid/a.jpg"},{"id":"valid"}]`)
		},
		"ambiguous_main": func(s *publishedDraftSnapshot) { s.detail.Pictures = json.RawMessage(`[{"id":"same"},{"id":"same"}]`) },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := snap
			change(&candidate)
			if _, err := mainPictureDiagnosticRequest(candidate, scope); err == nil {
				t.Fatal("unverified source accepted")
			}
		})
	}
}

func TestMainPictureDiagnosticResponse(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"pass", 200, `{"picture_hash":"abc","diagnostics":[{"picture_type":"thumbnail","action":"","detections":[]}]}`, "official_pass"},
		{"issue", 200, `{"picture_hash":"abc","diagnostics":[{"picture_type":"thumbnail","action":"diagnostic","detections":[{"name":"minimum_size"},{"name":"text_logo"},{"name":"watermark"}]}]}`, "official_issue"},
		{"wrong_role", 200, `{"picture_hash":"abc","diagnostics":[{"picture_type":"other","action":"","detections":[]}]}`, "unverified"},
		{"unknown_rule", 200, `{"picture_hash":"abc","diagnostics":[{"picture_type":"thumbnail","action":"diagnostic","detections":[{"name":"white_background"}]}]}`, "unverified"},
		{"missing_data", 200, `{"picture_hash":"abc","diagnostics":[{"picture_type":"thumbnail","action":""}]}`, "unverified"},
		{"inconsistent", 200, `{"picture_hash":"abc","diagnostics":[{"picture_type":"thumbnail","action":"","detections":[{"name":"watermark"}]}]}`, "unverified"},
		{"not_authorized", 403, `{}`, "unverified"},
		{"rate_limit", 429, `{}`, "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := parseMainPictureDiagnostic(tc.status, []byte(tc.body))
			if r.State != tc.want {
				t.Fatalf("state=%q want=%q", r.State, tc.want)
			}
			if r.State != "official_issue" && len(r.Codes) != 0 {
				t.Fatal("unverified codes leaked")
			}
		})
	}
}

func TestMainPictureDiagnosticMockPostgres(t *testing.T) {
	c := newNotificationCase(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("actual HTTP request not permitted")
		w.WriteHeader(500)
	})
	ctx := t.Context()
	if _, err := c.db.Exec(ctx, `INSERT INTO app.meli_published_listings(store_id,site_id,logistic_type,listing_id,details) VALUES($1,'MLB','remote','MLB123',$2::jsonb)`, c.store, pictureFixture); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "read_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "publication", false); err != nil {
		t.Fatal(err)
	}
	scope := ListingScope{Site: "MLB", Logistic: "remote"}
	calls := 0
	sender := func(_ context.Context, token, path string, req pictureDiagnosticRequest) (int, []byte, error) {
		calls++
		if token == "" || path != pictureDiagnosticPath || req.PictureID != "12345-MLB12345678" || req.Context.PictureType != "thumbnail" {
			t.Fatal("incorrect dispatch")
		}
		return 200, []byte(`{"picture_hash":"abc","diagnostics":[{"picture_type":"thumbnail","action":"diagnostic","detections":[{"name":"watermark"}]}]}`), nil
	}
	result, err := c.service.diagnosePublishedMainPicture(ctx, c.owner, c.store, scope, "MLB123", nil)
	if err != nil || result.State != "not_run" || calls != 0 {
		t.Fatal("disconnected transport not closed")
	}
	result, err = c.service.diagnosePublishedMainPicture(ctx, c.owner, c.store, scope, "MLB123", sender)
	if err != nil || result.State != "official_issue" || calls != 1 {
		t.Fatal("mock dispatch", result, err, calls)
	}
	if _, err := c.service.diagnosePublishedMainPicture(ctx, "9f25a96b-321b-411b-bc4a-99fa9c65bf42", c.store, scope, "MLB123", sender); !errors.Is(err, ErrStoreNotFound) || calls != 1 {
		t.Fatal("cross owner dispatched", err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "operations", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.service.diagnosePublishedMainPicture(ctx, c.owner, c.store, scope, "MLB123", sender); !errors.Is(err, ErrStoreOperationsPaused) || calls != 1 {
		t.Fatal("paused dispatched", err)
	}
	if _, err := c.service.SetStoreOperationPreference(ctx, c.owner, c.store, "operations", true); err != nil {
		t.Fatal(err)
	}
	drift := func(ctx context.Context, token, path string, req pictureDiagnosticRequest) (int, []byte, error) {
		status, data, err := sender(ctx, token, path, req)
		if _, e := c.db.Exec(ctx, `UPDATE app.meli_published_listings SET details=jsonb_set(details,'{pictures,0,id}','"NEW-PIC"') WHERE store_id=$1 AND listing_id='MLB123'`, c.store); e != nil {
			t.Fatal(e)
		}
		return status, data, err
	}
	result, err = c.service.diagnosePublishedMainPicture(ctx, c.owner, c.store, scope, "MLB123", drift)
	if !errors.Is(err, ErrListingAuthorizationChanged) || result.State != "unverified" || calls != 2 {
		t.Fatal("stale result exposed", result, err, calls)
	}
	if len(c.calls()) != 0 {
		t.Fatal("transport not isolated")
	}
}
