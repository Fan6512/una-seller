package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Opt-in only, local TLS server and disposable bucket. Never point at a
// production provider. The test does not delete objects or create buckets.
func TestDisposableS3PrivateRoundTrip(t *testing.T) {
	if os.Getenv("TEST_MEDIA_S3_DISPOSABLE") != "1" {
		t.Skip("requires explicitly enabled disposable loopback S3 server")
	}
	endpoint := os.Getenv("TEST_MEDIA_S3_ENDPOINT")
	bucket := os.Getenv("TEST_MEDIA_S3_BUCKET")
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || !strings.HasPrefix(bucket, "una-seller-test-") {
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
	adapter, err := NewS3OriginalObjects(cfg, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: id, SecretAccessKey: secret}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf("%x-%x-%x-%x-%x", nonce[:4], nonce[4:6], nonce[6:8], nonce[8:10], nonce[10:])
	data := testStorePNG(t)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for attempt := 0; attempt < 3; attempt++ {
				_, err := StoreVerifiedOriginal(ctx, adapter, owner, bytes.NewReader(data))
				if err != ErrOriginalConflict {
					errs <- err
					return
				}
			}
			errs <- ErrOriginalConflict
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal("concurrent conditional write failed")
		}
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
	if err == nil {
		t.Fatal("provider accepted overwrite")
	}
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
}
