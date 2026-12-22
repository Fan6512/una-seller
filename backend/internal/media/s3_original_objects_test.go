package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

const s3TestOwner = "11111111-1111-1111-1111-111111111111"

func s3TestCredentials(context.Context) (aws.Credentials, error) {
	return aws.Credentials{AccessKeyID: "test-access", SecretAccessKey: "test-secret"}, nil
}

func s3TestAdapter(t *testing.T, server *httptest.Server) *S3OriginalObjects {
	t.Helper()
	adapter, err := newS3OriginalObjects(S3OriginalConfig{
		Endpoint: server.URL, Region: "auto", Bucket: "private-test", ForcePathStyle: true,
	}, aws.CredentialsProviderFunc(s3TestCredentials), server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func s3TestKey(t *testing.T, data []byte) string {
	t.Helper()
	hash := sha256.Sum256(data)
	key, err := OriginalObjectKey(s3TestOwner, hex.EncodeToString(hash[:]))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestS3OriginalObjectsSignedConditionalRoundTrip(t *testing.T) {
	data := testStorePNG(t)
	key := s3TestKey(t, data)
	var mu sync.Mutex
	var stored []byte
	var puts, gets int
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/private-test/"+key || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") ||
			!strings.Contains(r.Header.Get("Authorization"), "Credential=test-access/") ||
			!strings.Contains(r.Header.Get("Authorization"), "/auto/s3/aws4_request") {
			t.Error("unexpected object path or missing signed request")
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodPut:
			puts++
			if r.Header.Get("If-None-Match") != "*" || r.Header.Get("x-amz-acl") != "" ||
				r.Header.Get("Content-Type") != "image/png" || r.ContentLength != int64(len(data)) {
				t.Error("missing conditional/private PUT contract")
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			in, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(in, data) {
				t.Error("incorrect original payload")
				http.Error(w, "invalid body", http.StatusBadRequest)
				return
			}
			if stored != nil {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
				return
			}
			stored = bytes.Clone(in)
			w.Header().Set("ETag", `"test"`)
		case http.MethodGet:
			gets++
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(stored)
		default:
			t.Error("unexpected method")
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	adapter := s3TestAdapter(t, server)
	first, err := StoreVerifiedOriginal(context.Background(), adapter, s3TestOwner, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	second, err := StoreVerifiedOriginal(context.Background(), adapter, s3TestOwner, bytes.NewReader(data))
	if err != nil || first != second || first.ObjectKey != key {
		t.Fatalf("dedup failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 2 || gets != 2 {
		t.Fatalf("expected independent readback after both writes; put=%d get=%d", puts, gets)
	}
}

func TestS3OriginalObjectsErrorMapping(t *testing.T) {
	data := testStorePNG(t)
	key := s3TestKey(t, data)
	for _, tc := range []struct {
		status int
		code   string
		want   error
	}{
		{http.StatusPreconditionFailed, "PreconditionFailed", ErrOriginalAlreadyExists},
		{http.StatusConflict, "ConditionalRequestConflict", ErrOriginalConflict},
		{http.StatusConflict, "OtherConflict", ErrOriginalStorage},
		{http.StatusForbidden, "AccessDenied", ErrOriginalStorage},
		{http.StatusNotImplemented, "NotImplemented", ErrOriginalStorage},
	} {
		t.Run(tc.code, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.Header.Get("If-None-Match") != "*" {
					t.Error("unexpected fallback operation")
				}
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>private provider detail</Message></Error>", tc.code)
			}))
			defer server.Close()
			adapter := s3TestAdapter(t, server)
			if err := adapter.Create(context.Background(), key, "image/png", data); !errors.Is(err, tc.want) {
				t.Fatalf("unexpected classified error: %v", err)
			}
		})
	}
}

func TestS3OriginalObjectsRejectRedirectAndInvalidInput(t *testing.T) {
	data := testStorePNG(t)
	key := s3TestKey(t, data)
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("must not follow storage redirects")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer target.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/private-test/"+key {
			t.Error("invalid input unexpectedly reached storage")
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	adapter := s3TestAdapter(t, server)
	if err := adapter.Create(context.Background(), key, "image/png", []byte("wrong digest")); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatal(err)
	}
	if _, err := adapter.Get(context.Background(), "../wrong"); !errors.Is(err, ErrInvalidOriginal) {
		t.Fatal(err)
	}
	if _, err := adapter.Get(context.Background(), key); !errors.Is(err, ErrOriginalStorage) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := adapter.Get(ctx, key); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestS3OriginalObjectsConfigRejectsUnsafeEndpoints(t *testing.T) {
	for _, endpoint := range []string{"", "http://example.invalid", "https://user:secret@example.invalid", "https://example.invalid/path", "https://example.invalid/?q=1", "https://example.invalid/#secret"} {
		cfg := S3OriginalConfig{Endpoint: endpoint, Region: "auto", Bucket: "private-test"}
		if _, err := NewS3OriginalObjects(cfg, aws.CredentialsProviderFunc(s3TestCredentials)); !errors.Is(err, ErrInvalidStorageConfig) {
			t.Error("unsafe endpoint accepted")
		}
	}
	cfg := S3OriginalConfig{Endpoint: "https://example.invalid", Region: "auto", Bucket: "private-test"}
	if _, err := NewS3OriginalObjects(cfg, nil); !errors.Is(err, ErrInvalidStorageConfig) {
		t.Fatal("missing explicit credentials accepted")
	}
}
