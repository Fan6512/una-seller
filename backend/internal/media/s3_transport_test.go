package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

type s3TestRoundTripFunc func(*http.Request) (*http.Response, error)

func (f s3TestRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestS3TransportErrorClassification(t *testing.T) {
	for _, tc := range []struct {
		err   error
		class string
		retry bool
	}{
		{io.EOF, "eof", true},
		{io.ErrUnexpectedEOF, "unexpected_eof", true},
		{fmt.Errorf("wrapped: %w", syscall.ECONNRESET), "connection_reset", true},
		{syscall.EPIPE, "broken_pipe", true},
		{errors.New("http: server closed idle connection"), "idle_connection_closed", true},
		{errors.New("http2: client connection lost"), "http2_connection_lost", true},
		{errors.New("http2: Transport: cannot retry err [http2: Transport received Server's graceful shutdown GOAWAY] after Request.Body was written; define Request.GetBody to avoid this error"), "http2_replay_required", true},
		{errors.New("http2: Transport: cannot retry err [stream error: stream ID 3; REFUSED_STREAM; received from peer] after Request.Body was written; define Request.GetBody to avoid this error"), "http2_refused_stream", true},
		{errors.New("http2: request body larger than specified content length"), "http2_request_body_length", false},
		{errors.New("net/http: HTTP/1.x transport connection broken: http: ContentLength=100 with Body length 10"), "http1_request_body_length", false},
		{context.Canceled, "cancelled", false},
		{context.DeadlineExceeded, "deadline", false},
		{errors.New("x509: certificate signed by unknown authority"), "unclassified", false},
		{errors.New("synthetic lost successful response"), "unclassified", false},
		{errors.New("connection timeout private detail"), "unclassified", false},
	} {
		class, retry := s3TransportErrorClass(tc.err)
		if class != tc.class || retry != tc.retry {
			t.Fatalf("class=%s retry=%t, want %s %t", class, retry, tc.class, tc.retry)
		}
	}
}

func TestS3ConditionalTransportRetryBudget(t *testing.T) {
	data := testStorePNG(t)
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"eof", io.EOF, 3},
		{"reset", syscall.ECONNRESET, 3},
		{"unknown", errors.New("unclassified secret detail"), 1},
		{"deadline", context.DeadlineExceeded, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			transport := s3TestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				defer req.Body.Close()
				body, err := io.ReadAll(req.Body)
				if err != nil || req.Method != http.MethodPut || req.Header.Get("If-None-Match") != "*" || !bytes.Equal(body, data) {
					t.Error("retry did not preserve immutable conditional PUT")
				}
				return nil, tc.err
			})
			adapter, err := newS3OriginalObjects(S3OriginalConfig{Endpoint: "https://127.0.0.1", Region: "auto", Bucket: "private-test", ForcePathStyle: true}, aws.CredentialsProviderFunc(s3TestCredentials), transport)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := StoreVerifiedOriginal(context.Background(), adapter, s3TestOwner, bytes.NewReader(data)); !errors.Is(err, ErrOriginalStorage) || calls != tc.want {
				t.Fatalf("unexpected retry result: %v calls=%d want=%d", err, calls, tc.want)
			}
		})
	}
}

func TestS3ConditionalTransportCancellation(t *testing.T) {
	data := testStorePNG(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	adapter, err := newS3OriginalObjects(S3OriginalConfig{Endpoint: "https://127.0.0.1", Region: "auto", Bucket: "private-test", ForcePathStyle: true}, aws.CredentialsProviderFunc(s3TestCredentials), s3TestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		req.Body.Close()
		cancel()
		return nil, io.EOF
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := StoreVerifiedOriginal(ctx, adapter, s3TestOwner, bytes.NewReader(data)); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation not honored: %v calls=%d", err, calls)
	}
}

// A real TLS HTTP/1.1 and HTTP/2 server commits the first write; the client
// transport then loses its successful response. Retry must use the same key
// and condition, observe 412, and read exact bytes before success.
func TestS3ConditionalLostResponseProtocols(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		for _, corrupt := range []bool{false, true} {
			t.Run(fmt.Sprintf("http2=%t/corrupt=%t", h2, corrupt), func(t *testing.T) {
				data := testStorePNG(t)
				key := s3TestKey(t, data)
				var mu sync.Mutex
				var stored []byte
				var puts, gets int
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					defer mu.Unlock()
					if (r.ProtoMajor == 2) != h2 || r.URL.Path != "/private-test/"+key {
						t.Error("incorrect protocol or immutable key")
					}
					switch r.Method {
					case http.MethodPut:
						puts++
						body, err := io.ReadAll(r.Body)
						if err != nil || !bytes.Equal(body, data) || r.Header.Get("If-None-Match") != "*" {
							t.Error("invalid retry body or condition")
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						if stored != nil {
							w.Header().Set("Content-Type", "application/xml")
							w.WriteHeader(http.StatusPreconditionFailed)
							_, _ = io.WriteString(w, "<Error><Code>PreconditionFailed</Code></Error>")
							return
						}
						stored = bytes.Clone(body)
					case http.MethodGet:
						gets++
						w.Header().Set("Content-Type", "image/png")
						if corrupt {
							_, _ = w.Write([]byte("different bytes"))
						} else {
							_, _ = w.Write(stored)
						}
					default:
						t.Error("unexpected HTTP method")
						w.WriteHeader(http.StatusMethodNotAllowed)
					}
				}))
				server.EnableHTTP2 = h2
				server.StartTLS()
				defer server.Close()
				base := server.Client().Transport
				lost := false
				transport := s3TestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					resp, err := base.RoundTrip(req)
					if err == nil && req.Method == http.MethodPut && resp.StatusCode == http.StatusOK && !lost {
						lost = true
						resp.Body.Close()
						return nil, io.ErrUnexpectedEOF
					}
					return resp, err
				})
				adapter, err := newS3OriginalObjects(S3OriginalConfig{Endpoint: server.URL, Region: "auto", Bucket: "private-test", ForcePathStyle: true}, aws.CredentialsProviderFunc(s3TestCredentials), transport)
				if err != nil {
					t.Fatal(err)
				}
				verified, err := StoreVerifiedOriginal(context.Background(), adapter, s3TestOwner, bytes.NewReader(data))
				if corrupt {
					if !errors.Is(err, ErrOriginalMismatch) || verified.ObjectKey != "" {
						t.Fatalf("corrupt readback accepted: %v", err)
					}
				} else if err != nil || verified.ObjectKey != key || !strings.HasSuffix(key, verified.SHA256) {
					t.Fatalf("lost response recovery failed: %v", err)
				}
				mu.Lock()
				defer mu.Unlock()
				if !lost || puts != 2 || gets != 1 || !bytes.Equal(stored, data) {
					t.Fatalf("expected two conditional PUTs and one independent GET; puts=%d gets=%d lost=%t", puts, gets, lost)
				}
			})
		}
	}
}
