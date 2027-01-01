package meli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/jackc/pgx/v5/pgxpool"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type cosPictureFixture struct {
	service         *media.AssetService
	raw, stored     []byte
	key, digest     string
	reads, puts     int
	corrupt, public bool
	probes          int
}

const cosMockHost = "fixture-123456.cos.ap-guangzhou.myqcloud.com"

func (f *cosPictureFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != cosMockHost {
		return nil, errors.New("blocked unexpected endpoint")
	}
	status := 200
	var body []byte
	if r.Header.Get("Authorization") == "" {
		if r.Method != "GET" || r.URL.RequestURI() != "/"+f.key {
			return nil, errors.New("unexpected anonymous request")
		}
		f.probes++
		if f.public {
			body = f.stored
		} else {
			status = 403
			body = []byte("<Error><Code>AccessDenied</Code></Error>")
		}
	} else {
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /?versioning":
			body = []byte("<VersioningConfiguration/>")
		case "GET /?acl":
			body = []byte("<AccessControlPolicy><Owner><ID>A</ID></Owner><AccessControlList><Grant><Grantee><ID>A</ID></Grantee><Permission>FULL_CONTROL</Permission></Grant></AccessControlList></AccessControlPolicy>")
		case "PUT /" + f.key:
			data, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil || !bytes.Equal(data, f.raw) || r.Header.Get("x-cos-forbid-overwrite") != "true" || r.Header.Get("Content-Type") != "image/png" {
				return nil, errors.New("unsafe put")
			}
			if f.stored != nil {
				status = 409
				body = []byte("<Error><Code>FileAlreadyExists</Code></Error>")
			} else {
				f.stored = data
				f.puts++
			}
		case "GET /" + f.key:
			if f.stored == nil {
				status = 404
			} else {
				f.reads++
				body = f.stored
				if f.corrupt {
					body = []byte("bad")
				}
			}
		default:
			return nil, errors.New("unexpected COS request")
		}
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Request: r}, nil
}
func setupCOSPicture(t *testing.T, db *pgxpool.Pool, owner string) *cosPictureFixture {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 5, 5))); err != nil {
		t.Fatal(err)
	}
	f := &cosPictureFixture{raw: buf.Bytes(), digest: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}
	var err error
	f.key, err = media.OriginalObjectKey(owner, f.digest)
	if err != nil {
		t.Fatal(err)
	}
	old := http.DefaultTransport
	http.DefaultTransport = f
	defer func() { http.DefaultTransport = old }()
	f.service, err = media.NewCOSAssetService(db, media.COSConfig{PreviewOrigin: "https://img.example.test", Endpoint: "https://" + cosMockHost, AcceptedBucket: "https://" + cosMockHost, Region: "ap-guangzhou", Bucket: "fixture-123456", SecretID: "synthetic", SecretKey: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}
func testPictureGrant(t *testing.T, s *Service, db *pgxpool.Pool, r reviewedUploads, f *cosPictureFixture, unknown bool) {
	t.Helper()
	ctx := context.Background()
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		count.Add(1)
		if req.URL.Path != "/pictures/items/upload" || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Error("wrong dispatch")
			w.WriteHeader(400)
			return
		}
		file, _, err := req.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		defer file.Close()
		b, err := io.ReadAll(file)
		if err != nil || !bytes.Equal(b, f.raw) {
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
	s.cfg.PictureUploadsEnabled = true
	approve := func(r reviewedUploads, key string) error {
		a := PictureApproval{Owner: r.owner, Product: r.product, Store: r.store, Site: r.site, Parent: r.parent, Child: r.child, ListingType: r.listingType, Until: r.until, Revision: r.revision, Originals: map[string]struct {
			SHA256 string
			Data   []byte
		}{key: {}}}
		if !collections.ValidUserID(key) {
			a.Originals[key] = struct {
				SHA256 string
				Data   []byte
			}{f.digest, f.raw}
		}
		return s.RegisterPictureApproval(ctx, a, f.service)
	}
	if e := approve(r, "wrong"); e == nil {
		t.Fatal("accepted unrelated source")
	}
	if e := approve(r, source); e != nil {
		t.Fatal("approval", e)
	}
	if e := approve(r, source); !errors.Is(e, ErrPublicationConflict) {
		t.Fatal("duplicate", e)
	}
	var grant string
	err := db.QueryRow(ctx, "SELECT id::text FROM app.cbt_picture_grants WHERE own_product_id=$1", r.product).Scan(&grant)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(ctx, "DELETE FROM app.cbt_picture_grants WHERE id=$1", grant); err != nil {
			t.Error(err)
		}
	}()
	read := f.service.PublicationOriginal
	s.cfg.PictureUploadsEnabled = false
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
	f.public = true
	if e := send(); !errors.Is(e, ErrPublicationNotReady) || count.Load() != 0 {
		t.Fatal("sent public original", e)
	}
	f.public = false
	f.corrupt = true
	if e := send(); !errors.Is(e, ErrPublicationNotReady) || count.Load() != 0 {
		t.Fatal("sent damaged original", e)
	}
	f.corrupt = false
	probes := f.probes
	reads := f.reads
	err = send()
	if f.probes != probes+1 || f.puts != 1 || f.reads != reads+1 {
		t.Fatal("unexpected COS activity", f.puts, f.reads-reads)
	}
	t.Logf("COS verified unknown=%v stored=%d anonymous_denied=%d upload_reads=%d platform_calls=%d", unknown, f.puts, f.probes-probes, f.reads-reads, count.Load())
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
	// Offline renewal must fence old confirmations and retain both unknown
	// reservations and known receipts across the original deadline.
	if _, e = db.Exec(ctx, "UPDATE app.cbt_picture_grants SET approved_until=now()-interval '1 minute' WHERE id=$1", grant); e != nil {
		t.Fatal(e)
	}
	if unknown {
		if pending, err := s.PictureTargets(ctx, r.owner, p); err != nil || len(pending) != 1 || !pending[0].Pending || pending[0].ID != grant {
			t.Fatal("expired unresolved upload must remain visible", pending, err)
		}
		if e = approve(r, source); !errors.Is(e, ErrPublicationConflict) {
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
	if e = approve(changed, source); !errors.Is(e, ErrPublicationConflict) {
		t.Fatal("changed scope", e)
	}
	if e = approve(r, source); e != nil {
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
	if e = send(); e != nil || count.Load() != 1 {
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
