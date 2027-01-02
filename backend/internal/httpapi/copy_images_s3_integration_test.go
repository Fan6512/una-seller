package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Reuse the same disposable TLS MinIO bucket created by the media acceptance
// test. No real provider or production database is permitted.
func TestDisposableCopyImageHTTPUpload(t *testing.T) {
	if os.Getenv("TEST_MEDIA_S3_DISPOSABLE") != "1" {
		t.Skip("requires disposable loopback S3 acceptance service")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	endpoint, bucket := os.Getenv("TEST_MEDIA_S3_ENDPOINT"), os.Getenv("TEST_MEDIA_S3_BUCKET")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || net.ParseIP(u.Hostname()) == nil ||
		!net.ParseIP(u.Hostname()).IsLoopback() || !strings.HasPrefix(bucket, "una-seller-test-") {
		t.Fatal("requires disposable loopback HTTPS bucket")
	}
	id, secret := os.Getenv("TEST_MEDIA_S3_ACCESS_KEY"), os.Getenv("TEST_MEDIA_S3_SECRET_KEY")
	if id == "" || secret == "" {
		t.Fatal("missing disposable storage credentials")
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil || cfg.ConnConfig.Host != "127.0.0.1" || cfg.ConnConfig.Port != 5432 ||
		cfg.ConnConfig.Database != "una_seller_test" || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("requires disposable PG17 database")
	}
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	var version int
	if err := admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil || version/10000 != 17 {
		t.Fatal("requires PG17")
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = "una_seller_test_media_http_" + hex.EncodeToString(nonce[:])
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{cfg.ConnConfig.Database}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		db.Close()
		dropCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := admin.Exec(dropCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{cfg.ConnConfig.Database}.Sanitize()); err != nil {
			t.Errorf("drop disposable HTTP media database: %v", err)
		}
	}()
	if err := migrations.Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	var owner, product string
	if err := db.QueryRow(ctx, "INSERT INTO app.users(id) VALUES(gen_random_uuid()) RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO app.own_products(owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES($1::uuid,'mercadolibre','MLB','https://example.invalid/product','source','HTTP image fixture') RETURNING id::text`, owner).Scan(&product); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,state,product_id,finished_at)
 VALUES($1::uuid,gen_random_uuid(),gen_random_uuid(),'123','456','MLB','remote','MLB123','completed',$2::uuid,clock_timestamp())`, owner, product); err != nil {
		t.Fatal(err)
	}
	objects, err := media.NewS3OriginalObjects(media.S3OriginalConfig{
		Endpoint: endpoint, Bucket: bucket, Region: os.Getenv("TEST_MEDIA_S3_REGION"), ForcePathStyle: true,
	}, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	assets, err := media.NewAssetService(db, objects)
	if err != nil {
		t.Fatal(err)
	}
	api := collectionAPI{store: &collections.Store{DB: db}, verifier: stubVerifier{id: owner}}
	gate := &copyRouteStub{enabled: true}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/products/{id}/copy-images", api.copyImageRoute(gate, assets, false))
	mux.HandleFunc("/api/v1/products/{id}/copy-images/upload", api.copyImageRoute(gate, assets, true))
	mux.HandleFunc("/api/v1/products/media-assets/{asset}/signed-read", api.mediaSignedRead(assets))
	request := func(method, path, kind string, body []byte, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body)).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer test-only")
		req.Header.Set("Content-Type", kind)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s returned %d, want %d", method, w.Code, want)
		}
		return w.Body.Bytes()
	}
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/products/" + product + "/copy-images"
	request(http.MethodPost, path+"/upload", "image/png", []byte("not an image"), http.StatusBadRequest)
	digest := sha256.Sum256(original.Bytes())
	hash := hex.EncodeToString(digest[:])
	lookup := []byte(`{"sha256":"` + hash + `"}`)
	request(http.MethodPost, path+"/upload", "application/json", lookup, http.StatusNotFound)
	request(http.MethodPost, path+"/upload?sha256="+strings.Repeat("f", 64), "image/png", original.Bytes(), http.StatusBadRequest)

	var uploaded struct {
		AssetID string `json:"asset_id"`
	}
	if err := json.Unmarshal(request(http.MethodPost, path+"/upload?sha256="+hash, "image/png", original.Bytes(), http.StatusCreated), &uploaded); err != nil || !collections.ValidUserID(uploaded.AssetID) {
		t.Fatal("missing verified asset id")
	}
	var found struct {
		AssetID string `json:"asset_id"`
	}
	if err := json.Unmarshal(request(http.MethodPost, path+"/upload", "application/json", lookup, http.StatusOK), &found); err != nil || found.AssetID != uploaded.AssetID {
		t.Fatal("digest lookup did not return confirmed same-owner asset")
	}
	var count, refs int
	if err := db.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM app.media_assets WHERE owner_user_id=$1::uuid AND id=$2::uuid),
 (SELECT count(*) FROM app.media_refs WHERE own_product_id=$3::uuid)`, owner, uploaded.AssetID, product).Scan(&count, &refs); err != nil || count != 1 || refs != 0 {
		t.Fatalf("upload attached or failed to persist: %d %d %v", count, refs, err)
	}
	var state collections.CopyImageState
	if err := json.Unmarshal(request(http.MethodGet, path, "", nil, http.StatusOK), &state); err != nil {
		t.Fatal(err)
	}
	slots := []collections.CopyImageSelection{{AssetID: uploaded.AssetID}}
	body, err := json.Marshal(collections.CopyImageEdit{ExpectedRevision: state.Revision, Action: "set_group", Slots: &slots})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request(http.MethodPut, path, "application/json", body, http.StatusOK), &state); err != nil ||
		len(state.Slots) != 1 || state.Slots[0].State != "ready" || state.Slots[0].AssetID == nil ||
		*state.Slots[0].AssetID != uploaded.AssetID || state.PublicationBlocked == nil || !*state.PublicationBlocked {
		t.Fatal("verified asset not attached by explicit CAS")
	}
	var signed media.SignedAssetRead
	if err := json.Unmarshal(request(http.MethodPost, "/api/v1/products/media-assets/"+uploaded.AssetID+"/signed-read", "", nil, http.StatusOK), &signed); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed.URL, nil)
	if err != nil {
		t.Fatal("invalid signed read")
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal("signed read transport failed")
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(io.LimitReader(resp.Body, int64(original.Len())+1))
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(got, original.Bytes()) {
		t.Fatal("signed read differs from uploaded original")
	}
	t.Log("PASS: authenticated HTTP original upload, real S3 verification and PG17 asset, explicit CAS attachment, signed original read")
}
