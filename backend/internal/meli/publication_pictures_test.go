package meli

import (
	"bytes"
	"context"
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5/pgxpool"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func testPictureGrant(t *testing.T, s *Service, db *pgxpool.Pool, r reviewedUploads, unknown bool) {
	t.Helper()
	ctx := context.Background()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 5, 5))); err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ordinal := count.Add(1)
		if req.URL.Path != "/pictures/items/upload" || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("wrong dispatch")
			w.WriteHeader(400)
			return
		}
		f, _, err := req.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil || !bytes.Equal(b, buf.Bytes()) {
			t.Error("changed original")
		}
		if unknown {
			w.WriteHeader(502)
			return
		}
		id := "photo-red"
		if ordinal > 1 {
			id = "photo-blue"
		}
		io.WriteString(w, `{"id":"`+id+`"}`)
	}))
	defer server.Close()
	oldURL, oldClient := s.apiURL, s.client
	defer func() { s.apiURL, s.client = oldURL, oldClient; s.cfg.PictureUploadsEnabled = false }()
	s.apiURL, s.client = server.URL, server.Client()
	assets := map[string]string{}
	for source, id := range r.bySource {
		asset := source
		if !collections.ValidUserID(source) {
			if id == "photo-red" {
				asset = "33333333-3333-4333-8333-333333333333"
			} else {
				asset = "44444444-4444-4444-8444-444444444444"
			}
		}
		assets[source] = asset
	}
	remaining := remainingPictureAssets(assets, nil)
	var grant string
	g := pictureGrant{assets: assets}
	if err := s.reviewPictureSet(ctx, r, &g); err != nil {
		t.Fatal("approval", err)
	}
	if err := s.reviewPictureSet(ctx, r, &g); !errors.Is(err, ErrPublicationConflict) {
		t.Fatal("duplicate approval", err)
	}
	err := db.QueryRow(ctx, "SELECT id::text FROM app.cbt_picture_grants WHERE own_product_id=$1", r.product).Scan(&grant)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(ctx, "DELETE FROM app.cbt_picture_grants WHERE id=$1", grant); err != nil {
			t.Error(err)
		}
	}()
	read := func(_ context.Context, owner, id string) ([]byte, error) {
		if !slices.Contains(remaining, id) || owner != r.owner {
			t.Fatal("asset scope")
		}
		return buf.Bytes(), nil
	}
	send := func() error { return s.UploadApprovedPictures(ctx, r.owner, r.product, grant, r.revision, read) }
	if !errors.Is(send(), ErrPublicationNotReady) {
		t.Fatal("feature disabled")
	}
	s.cfg.PictureUploadsEnabled = true
	if s.UploadApprovedPictures(ctx, r.store, r.product, grant, r.revision, read) == nil || s.UploadApprovedPictures(ctx, r.owner, r.product, grant, r.revision+1, read) == nil {
		t.Fatal("scope bypass")
	}
	p := collections.OwnProduct{ID: r.product, Revision: r.revision}
	if list, e := s.PictureTargets(ctx, r.owner, p); e != nil || len(list) != 1 || list[0].Pending {
		t.Fatal(list, e)
	}
	err = s.UploadApprovedPictures(ctx, r.owner, r.product, grant, r.revision, func(context.Context, string, string) ([]byte, error) {
		return make([]byte, publication.MaxPictureBytes+1), nil
	})
	if !errors.Is(err, publication.ErrPictureTooLarge) || count.Load() != 0 {
		t.Fatal("oversized bytes crossed dispatch boundary", err)
	}
	// Simulate a retained reservation on another revision alongside this already
	// issued grant. Both registration and POST must respect the same identity.
	if unknown {
		var hold string
		_, err = db.Exec(ctx, "UPDATE app.cbt_picture_grants SET product_revision=product_revision+100, pending_asset=$2 WHERE id=$1", grant, remaining[0])
		if err != nil {
			t.Fatal(err)
		}
		if e := s.reviewPictureSet(ctx, r, &g); !errors.Is(e, ErrPublicationConflict) {
			t.Fatal("new revision bypassed outstanding same-asset hold", e)
		}
		if visible, e := s.PictureTargets(ctx, r.owner, p); e != nil || len(visible) != 1 || !visible[0].Pending || visible[0].Revision != r.revision+100 || visible[0].ID != grant {
			t.Fatal("cross-revision hold cannot be located", visible, e)
		}
		if _, err = db.Exec(ctx, "UPDATE app.cbt_picture_grants SET pending_asset=NULL WHERE id=$1", grant); err != nil {
			t.Fatal(err)
		}
		if e := s.reviewPictureSet(ctx, r, &g); e != nil {
			t.Fatal(e)
		}
		if err = db.QueryRow(ctx, "SELECT id::text FROM app.cbt_picture_grants WHERE owner_user_id=$1 AND own_product_id=$2 AND product_revision=$3", r.owner, r.product, r.revision).Scan(&hold); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, "UPDATE app.cbt_picture_grants SET pending_asset=$2 WHERE id=$1", grant, remaining[0]); err != nil {
			t.Fatal(err)
		}
		e := s.UploadApprovedPictures(ctx, r.owner, r.product, hold, r.revision, read)
		if !errors.Is(e, ErrPublicationConflict) || count.Load() != 0 {
			t.Fatal("existing other revision dispatched", e, count.Load())
		}
		// An unrelated asset on the other revision must not block the current one.
		old := grant
		grant = hold
		if _, err = db.Exec(ctx, "UPDATE app.cbt_picture_grants SET pending_asset='55555555-5555-4555-8555-555555555555' WHERE id=$1", old); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, e := db.Exec(ctx, "DELETE FROM app.cbt_picture_grants WHERE id=$1", old); e != nil {
				t.Error(e)
			}
		}()
		err = send()
		// Remove the synthetic second revision before asserting the public target count.
		if _, e := db.Exec(ctx, "DELETE FROM app.cbt_picture_grants WHERE id=$1", old); e != nil {
			t.Fatal(e)
		}
	} else {
		err = send()
	}
	if !unknown && len(remaining) > 1 {
		if !errors.Is(err, ErrMoreApprovedPictures) || count.Load() != 1 {
			t.Fatal("first step", err, count.Load())
		}
		var receipts int
		var idle bool
		if e := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM jsonb_object_keys(receipts)), pending_asset IS NULL FROM app.cbt_picture_grants WHERE id=$1", grant).Scan(&receipts, &idle); e != nil || receipts != 1 || !idle {
			t.Fatal("partial receipt", e, receipts, idle)
		}
		err = send()
	}
	if (unknown && !errors.Is(err, ErrPublicationReadback)) || (!unknown && err != nil) {
		t.Fatal("dispatch", err)
	}
	expected := int32(len(remaining))
	if unknown {
		expected = 1
	}
	if send() == nil || count.Load() != expected {
		t.Fatal("duplicate upload", count.Load())
	}
	list, e := s.PictureTargets(ctx, r.owner, p)
	if e != nil || (unknown && (len(list) != 1 || !list[0].Pending)) || (!unknown && len(list) > 0) {
		t.Fatal("incorrect receipt", list, e)
	}
	// Offline renewal must fence old confirmations and retain both unknown
	// reservations and known receipts across the original deadline.
	if _, e = db.Exec(ctx, "UPDATE app.cbt_picture_grants SET approved_until=now()-interval '1 minute' WHERE id=$1", grant); e != nil {
		t.Fatal(e)
	}
	if unknown {
		if pending, err := s.PictureTargets(ctx, r.owner, p); err != nil || len(pending) != 1 || !pending[0].Pending || pending[0].ID != grant {
			t.Fatal("expired unresolved upload must remain visible", pending, err)
		}
		if e = s.reviewPictureSet(ctx, r, &g); !errors.Is(e, ErrPublicationConflict) {
			t.Fatal("renewed unresolved upload", e)
		}
		return
	}
	if _, e = db.Exec(ctx, "UPDATE app.cbt_publication_inputs SET approved_until=now()-interval '1 minute' WHERE own_product_id=$1", r.product); e != nil {
		t.Fatal(e)
	}
	r.until = r.until.Add(time.Hour)
	changed := r
	changed.listingType = "gold_special"
	if e = s.reviewPictureSet(ctx, changed, &g); !errors.Is(e, ErrPublicationConflict) {
		t.Fatal("changed scope", e)
	}
	if e = s.reviewPictureSet(ctx, r, &g); e != nil {
		t.Fatal("renewal", e)
	}
	if !errors.Is(send(), ErrPublicationConflict) {
		t.Fatal("old confirmation accepted")
	}
	list, e = s.PictureTargets(ctx, r.owner, p)
	if e != nil || len(list) != 1 {
		t.Fatal("missing renewed approval", e)
	}
	grant = list[0].ID
	if e = send(); e != nil || count.Load() != expected {
		t.Fatal("renewal repeated upload", count.Load(), e)
	}
}

func TestDuplicateOriginalInPictureGroup(t *testing.T) {
	id := "33333333-3333-4333-8333-333333333333"
	g := pictureGrant{preflight: true, assets: map[string]string{"a": id, "b": id}}
	if e := g.lock(context.Background(), nil, reviewedUploads{}, map[string][]string{"": {"a", "b"}}, false); !errors.Is(e, ErrPublicationNotReady) {
		t.Fatal("duplicate asset accepted", e)
	}
	if e := g.lock(context.Background(), nil, reviewedUploads{}, map[string][]string{"": {"a"}, "sku": {"b"}}, false); e != nil {
		t.Fatal("cross-group reuse", e)
	}
}

func TestRemainingPictureAssetsAreUniqueAndOrdered(t *testing.T) {
	got := remainingPictureAssets(map[string]string{"a": "2", "b": "2", "c": "3", "d": "1", "e": "4"}, map[string]string{"3": "photo-c"})
	if !slices.Equal(got, []string{"1", "2", "4"}) {
		t.Fatal(got)
	}
}
