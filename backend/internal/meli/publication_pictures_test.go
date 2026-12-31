package meli

import (
	"bytes"
	"context"
	"errors"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/jackc/pgx/v5/pgxpool"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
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
		count.Add(1)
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
		io.WriteString(w, `{"id":"photo-red"}`)
	}))
	defer server.Close()
	oldURL, oldClient := s.apiURL, s.client
	defer func() { s.apiURL, s.client = oldURL, oldClient; s.cfg.PictureUploadsEnabled = false }()
	s.apiURL, s.client = server.URL, server.Client()
	var source string
	for k := range r.bySource {
		source = k
	}
	asset := source
	if !collections.ValidUserID(source) {
		asset = "33333333-3333-4333-8333-333333333333"
	}
	var grant string
	g := pictureGrant{assets: map[string]string{source: asset}}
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
		if id != asset || owner != r.owner {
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
	err = send()
	if (unknown && !errors.Is(err, ErrPublicationReadback)) || (!unknown && err != nil) {
		t.Fatal("dispatch", err)
	}
	if send() == nil || count.Load() != 1 {
		t.Fatal("duplicate upload", count.Load())
	}
	list, e := s.PictureTargets(ctx, r.owner, p)
	if e != nil || (unknown && (len(list) != 1 || !list[0].Pending)) || (!unknown && len(list) > 0) {
		t.Fatal("incorrect receipt", list, e)
	}
}
