package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// Opt-in only, local TLS server and disposable bucket. Never point at a
// production provider. The test creates a fresh private bucket; the runner
// destroys the entire disposable storage instance after the test.
func TestDisposableS3PrivateRoundTrip(t *testing.T) {
	if os.Getenv("TEST_MEDIA_S3_DISPOSABLE") != "1" {
		t.Skip("requires explicitly enabled disposable loopback S3 server")
	}
	endpoint := os.Getenv("TEST_MEDIA_S3_ENDPOINT")
	bucket := os.Getenv("TEST_MEDIA_S3_BUCKET")
	u, err := url.Parse(endpoint)
	if err != nil || u == nil || u.Scheme != "https" || !strings.HasPrefix(bucket, "una-seller-test-") {
		t.Fatal("requires disposable HTTPS loopback bucket")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		t.Fatal("test storage must use a literal loopback IP")
	}
	id, secret := os.Getenv("TEST_MEDIA_S3_ACCESS_KEY"), os.Getenv("TEST_MEDIA_S3_SECRET_KEY")
	if id == "" || secret == "" {
		t.Fatal("missing disposable credentials")
	}
	cfg := S3OriginalConfig{Endpoint: endpoint, Bucket: bucket, Region: os.Getenv("TEST_MEDIA_S3_REGION"), ForcePathStyle: true}
	adapter, err := newS3OriginalObjects(cfg, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret}, nil
	}), &disposableS3Trace{base: http.DefaultTransport, t: t, mode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := adapter.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatal("disposable bucket creation failed")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf("%x-%x-%x-%x-%x", nonce[:4], nonce[4:6], nonce[6:8], nonce[8:10], nonce[10:])
	data := testStorePNG(t)
	t.Run("default", func(t *testing.T) {
		runDisposableS3Race(t, ctx, adapter, data, owner, "default")
	})
	// HTTP/1.1 reuse and fresh connections; HTTP/2 preferred with an
	// explicit negotiated-protocol check (MinIO may not offer h2).
	for _, mode := range []string{"http1_reuse", "http1_fresh", "http2_preferred"} {
		t.Run(mode, func(t *testing.T) {
			transport := http.DefaultTransport.(*http.Transport).Clone()
			transport.Proxy = nil
			protocols := new(http.Protocols)
			protocols.SetHTTP1(true)
			protocols.SetHTTP2(mode == "http2_preferred")
			transport.Protocols = protocols
			transport.DisableKeepAlives = mode == "http1_fresh"
			defer transport.CloseIdleConnections()
			trace := &disposableS3Trace{base: transport, t: t, mode: mode}
			var fresh [16]byte
			if _, err := rand.Read(fresh[:]); err != nil {
				t.Fatal(err)
			}
			first := fmt.Sprintf("%x-%x-%x-%x-%x", fresh[:4], fresh[4:6], fresh[6:8], fresh[8:10], fresh[10:])
			candidate, err := newS3OriginalObjects(cfg, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
				return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret}, nil
			}), trace)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				t.Logf("S3_MATRIX mode=%s http1=%d http2=%d reused=%d", mode, trace.h1.Load(), trace.h2.Load(), trace.reused.Load())
			})
			runDisposableS3Race(t, ctx, candidate, data, first, mode)
			h1, h2, reused := trace.h1.Load(), trace.h2.Load(), trace.reused.Load()
			if mode != "http2_preferred" && (h1 == 0 || h2 != 0) {
				t.Fatal("HTTP/1.1 protocol not verified")
			}
			if mode == "http1_fresh" && reused != 0 {
				t.Fatal("fresh connection mode reused a connection")
			}
			if mode == "http1_reuse" && reused == 0 {
				t.Fatal("connection reuse not observed")
			}
			if mode == "http2_preferred" && h2 == 0 {
				t.Log("S3_MATRIX HTTP2_NOT_NEGOTIATED: provider offered HTTP/1.1; not HTTP/2 evidence")
			}
		})
	}
	if t.Failed() {
		t.Fatal("S3 transport matrix failed")
	}
	verified, err := StoreVerifiedOriginal(ctx, adapter, owner, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Bypass adapter digest guard only in this disposable test to prove the
	// actual server, not a local mock, rejects a conflicting conditional PUT.
	_, err = adapter.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(verified.ObjectKey),
		Body: bytes.NewReader([]byte("different")), IfNoneMatch: aws.String("*"),
	})
	var apiErr smithy.APIError
	var status interface{ HTTPStatusCode() int }
	if !errors.As(err, &apiErr) || !errors.As(err, &status) ||
		apiErr.ErrorCode() != "PreconditionFailed" || status.HTTPStatusCode() != http.StatusPreconditionFailed {
		t.Fatal("provider did not explicitly reject conflicting bytes with 412 PreconditionFailed")
	}
	t.Log("PASS: concurrent conditional creation and conflicting bytes rejected")
	signed, err := adapter.SignRead(ctx, verified.ObjectKey, AssetReadTTL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, signed, nil)
	if err != nil {
		t.Fatal("invalid signed URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal("signed read transport failed")
	}
	got, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(len(data))+1))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || readErr != nil || !bytes.Equal(got, data) {
		t.Fatal("signed read did not return immutable bytes")
	}
	unsigned, err := url.Parse(signed)
	if err != nil {
		t.Fatal("invalid signed URL")
	}
	unsigned.RawQuery = ""
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, unsigned.String(), nil)
	if err != nil {
		t.Fatal("invalid unsigned URL")
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal("unsigned read transport failed")
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned read not explicitly denied: %d", resp.StatusCode)
	}
	t.Log("PASS: signed GET returned verified bytes; anonymous GET denied")

	expiring, err := adapter.SignRead(ctx, verified.ObjectKey, time.Second)
	if err != nil {
		t.Fatal("short expiration signing failed")
	}
	time.Sleep(3 * time.Second)
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, expiring, nil)
	if err != nil {
		t.Fatal("invalid expiring URL")
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal("expired read transport failed")
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expired signature not denied: %d", resp.StatusCode)
	}
	t.Log("PASS: expired signed GET denied")

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("disposable S3 acceptance requires isolated PG17")
	}
	store, err := collections.Open(ctx, dsn)
	if err != nil {
		t.Fatal("open disposable database failed")
	}
	defer store.DB.Close()
	if err := migrations.Apply(ctx, store.DB); err != nil {
		t.Fatal("apply disposable migrations failed")
	}
	tx, err := store.DB.Begin(ctx)
	if err != nil {
		t.Fatal("begin disposable transaction failed")
	}
	defer tx.Rollback(context.Background())
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	other := fmt.Sprintf("%x-%x-%x-%x-%x", nonce[:4], nonce[4:6], nonce[6:8], nonce[8:10], nonce[10:])
	if _, err := tx.Exec(ctx, `INSERT INTO app.users(id) VALUES ($1::uuid),($2::uuid)`, owner, other); err != nil {
		t.Fatal("create disposable owners failed")
	}
	service, err := NewAssetService(tx, adapter)
	if err != nil {
		t.Fatal(err)
	}
	asset, err := service.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil || asset == "" {
		t.Fatalf("real S3 to PG17 save failed: %v", err)
	}
	again, err := service.SaveOriginal(ctx, owner, bytes.NewReader(data))
	if err != nil || again != asset {
		t.Fatal("real S3 to PG17 dedup failed")
	}
	if _, err := service.SignedRead(ctx, other, asset); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal("cross-owner asset access was not denied")
	}
	read, err := service.SignedRead(ctx, owner, asset)
	if err != nil || read.ExpiresInSeconds != 60 {
		t.Fatal("owner asset signature failed")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, read.URL, nil)
	if err != nil {
		t.Fatal("invalid asset URL")
	}
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal("asset signed read transport failed")
	}
	got, readErr = io.ReadAll(io.LimitReader(resp.Body, int64(len(data))+1))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || readErr != nil || !bytes.Equal(got, data) {
		t.Fatal("owner asset signature did not return original bytes")
	}
	t.Log("PASS: actual S3 and PG17 save/dedup/owner-only signing")

	// Simulate a lost successful PUT response from the real server. The
	// service must not register metadata before independently verified bytes.
	lost := &loseSuccessfulPutTransport{base: http.DefaultTransport}
	faultAdapter, err := newS3OriginalObjects(cfg, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret}, nil
	}), lost)
	if err != nil {
		t.Fatal(err)
	}
	faultService, err := NewAssetService(tx, faultAdapter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := faultService.SaveOriginal(ctx, other, bytes.NewReader(data)); !errors.Is(err, ErrOriginalStorage) || !lost.lost {
		t.Fatal("lost response was not observed as an ambiguous storage error")
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.media_assets WHERE owner_user_id=$1::uuid`, other).Scan(&count); err != nil || count != 0 {
		t.Fatal("ambiguous write produced metadata")
	}
	recovered, err := service.SaveOriginal(ctx, other, bytes.NewReader(data))
	if err != nil || recovered == "" || recovered == asset {
		t.Fatal("retry did not recover independent owner asset")
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.media_assets WHERE owner_user_id=$1::uuid`, other).Scan(&count); err != nil || count != 1 {
		t.Fatal("retry did not create exactly one asset")
	}
	t.Log("PASS: actual successful PUT with lost response, no premature metadata, safe retry")

	// Repeat the actual successful PUT with a *classified* transport loss.
	// No metadata exists for the new owner until the retried conditional
	// creation receives 412 and independent GET verifies exact bytes.
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	retryOwner := fmt.Sprintf("%x-%x-%x-%x-%x", nonce[:4], nonce[4:6], nonce[6:8], nonce[8:10], nonce[10:])
	if _, err := tx.Exec(ctx, "INSERT INTO app.users(id) VALUES ($1::uuid)", retryOwner); err != nil {
		t.Fatal(err)
	}
	retryLoss := &loseSuccessfulPutTransport{base: http.DefaultTransport, failure: io.ErrUnexpectedEOF}
	retryAdapter, err := newS3OriginalObjects(cfg, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret}, nil
	}), retryLoss)
	if err != nil {
		t.Fatal(err)
	}
	retryService, err := NewAssetService(tx, retryAdapter)
	if err != nil {
		t.Fatal(err)
	}
	retryAsset, err := retryService.SaveOriginal(ctx, retryOwner, bytes.NewReader(data))
	if err != nil || !retryLoss.lost || retryAsset == "" || retryLoss.puts != 2 || retryLoss.gets != 1 {
		t.Fatalf("classified real PUT loss recovery failed: %v", err)
	}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM app.media_assets WHERE owner_user_id=$1::uuid", retryOwner).Scan(&count); err != nil || count != 1 {
		t.Fatal("classified retry did not create exactly one verified asset")
	}
	t.Log("PASS: classified actual successful PUT response loss retried conditionally and verified before metadata")

	// Reuse the same real private S3 adapter with the actual copy worker.
	// Source bytes are a local fixture, not a live CDN request.
	product := seedCopyImageProduct(t, ctx, tx, owner)
	seedCopyImageRef(t, ctx, tx, owner, product, 0)
	w := &CopyImageWorker{db: tx, assets: service, download: func(context.Context, string) ([]byte, error) { return data, nil }}
	if worked, err := w.step(ctx); !worked || err != nil {
		t.Fatalf("copy image worker real S3 step: %t %v", worked, err)
	}
	var attached string
	if err := tx.QueryRow(ctx, `SELECT asset_id::text FROM app.media_refs
 WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND position=0 AND state='ready'`, owner, product).Scan(&attached); err != nil || attached != asset {
		t.Fatalf("copy worker did not attach verified owner asset: %v", err)
	}
	t.Log("PASS: copy worker attached verified real S3 original in PG17")
}

func runDisposableS3Race(t *testing.T, ctx context.Context, adapter *S3OriginalObjects, data []byte, firstOwner, mode string) {
	t.Helper()
	// Reproduce the original four-writer race repeatedly on fresh keys.
	// Keep the exact retry contract; any unexpected result fails the gate.
	const rounds = 16
	for round := 1; round <= rounds; round++ {
		raceOwner := firstOwner
		if round > 1 {
			var fresh [16]byte
			if _, err := rand.Read(fresh[:]); err != nil {
				t.Fatal(err)
			}
			raceOwner = fmt.Sprintf("%x-%x-%x-%x-%x", fresh[:4], fresh[4:6], fresh[6:8], fresh[8:10], fresh[10:])
		}
		t.Logf("S3_RACE mode=%s round=%d writers=4", mode, round)
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		start := make(chan struct{})
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for attempt := 0; attempt < 3; attempt++ {
					_, err := StoreVerifiedOriginal(ctx, adapter, raceOwner, bytes.NewReader(data))
					if !errors.Is(err, ErrOriginalConflict) {
						errs <- err
						return
					}
				}
				errs <- ErrOriginalConflict
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		failures := 0
		for err := range errs {
			if err != nil {
				failures++
				t.Errorf("concurrent conditional write failed: round=%d error=%v", round, err)
			}
		}
		if failures != 0 {
			t.Errorf("S3_RACE failed: mode=%s round=%d failures=%d", mode, round, failures)
		}
	}
	if !t.Failed() {
		t.Logf("PASS: S3_RACE mode=%s %d fresh keys, four writers each", mode, rounds)
	}
}

type loseSuccessfulPutTransport struct {
	base    http.RoundTripper
	lost    bool
	failure error
	puts    int
	gets    int
}

func (t *loseSuccessfulPutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.Method {
	case http.MethodPut:
		t.puts++
	case http.MethodGet:
		t.gets++
	}
	resp, err := t.base.RoundTrip(req)
	if err == nil && req.Method == http.MethodPut && resp.StatusCode == http.StatusOK && !t.lost {
		t.lost = true
		_ = resp.Body.Close()
		if t.failure != nil {
			return nil, t.failure
		}
		return nil, errors.New("synthetic lost successful response")
	}
	return resp, err
}

// Test-only transport tracing: record operation, HTTP status and bounded
// S3 XML error code, never URLs, headers, credentials or raw bodies.
// Replaying the prefix preserves the response for the existing SDK parser.
// Do not log raw errors or alter the response's conditional-write semantics.
type disposableS3Trace struct {
	base   http.RoundTripper
	t      *testing.T
	mode   string
	h1     atomic.Int64
	h2     atomic.Int64
	reused atomic.Int64
}

type tracedS3ResponseBody struct {
	io.Reader
	io.Closer
}

var disposableS3CodePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

func (d *disposableS3Trace) RoundTrip(req *http.Request) (*http.Response, error) {
	var reused atomic.Bool
	var protocol atomic.Int32
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		reused.Store(info.Reused)
		if info.Reused {
			d.reused.Add(1)
		}
		if conn, ok := info.Conn.(*tls.Conn); ok && conn.ConnectionState().NegotiatedProtocol == "h2" {
			protocol.Store(2)
		} else {
			protocol.Store(1)
		}
	}}
	resp, err := d.base.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err != nil {
		class, retry := s3TransportErrorClass(err)
		d.t.Logf("S3_TRACE mode=%s method=%s protocol=%d reused=%t transport_class=%s retryable=%t type=%T", d.mode, req.Method, protocol.Load(), reused.Load(), class, retry, err)
		return resp, err
	}
	if resp.ProtoMajor == 2 {
		d.h2.Add(1)
	} else if resp.ProtoMajor == 1 {
		d.h1.Add(1)
	}
	code := "-"
	if resp.StatusCode >= 400 && resp.Body != nil {
		const limit = 64 << 10
		prefix, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		original := resp.Body
		if readErr != nil {
			// Preserve the partial bytes and the original read error.
			resp.Body = &tracedS3ResponseBody{Reader: io.MultiReader(bytes.NewReader(prefix), s3TraceReadError{err: readErr}), Closer: original}
			code = "body_read_error"
		} else {
			resp.Body = &tracedS3ResponseBody{Reader: io.MultiReader(bytes.NewReader(prefix), original), Closer: original}
			var payload struct {
				Code string `xml:"Code"`
			}
			if len(prefix) <= limit && xml.Unmarshal(prefix, &payload) == nil && disposableS3CodePattern.MatchString(payload.Code) {
				code = payload.Code
			} else {
				code = "unparsed"
			}
		}
	}
	d.t.Logf("S3_TRACE mode=%s method=%s protocol=%d reused=%t status=%d code=%s", d.mode, req.Method, resp.ProtoMajor, reused.Load(), resp.StatusCode, code)
	return resp, nil
}

type s3TraceReadError struct {
	err error
}

func (r s3TraceReadError) Read([]byte) (int, error) { return 0, r.err }
