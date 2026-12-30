package procurement

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

const hxySignedFixtureBase = "https://jiahong.huoxiaoyi.com/api/open/developer_platform"

type hxyFixtureRoundTrip func(*http.Request) (*http.Response, error)

func (f hxyFixtureRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type hxyFixtureBody struct {
	io.Reader
	closed bool
}

func (b *hxyFixtureBody) Close() error { b.closed = true; return nil }

func hxySignedFixtureReader(t *testing.T) (*hxyOrderHTTPReader, []hxyOrderRequest) {
	t.Helper()
	s, _ := hxyExample(t)
	r, err := newHXYOrderHTTPReader(s, hxySignedFixtureBase, "synthetic-app", "dummy")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planHXYOrderReads(s)
	if err != nil {
		t.Fatal(err)
	}
	return r, plan
}

func assertHXYSignedRequest(t *testing.T, request *http.Request, expected hxyOrderRequest) {
	t.Helper()
	body, err := io.ReadAll(request.Body)
	if err != nil {
		t.Fatal(err)
	}
	_ = request.Body.Close()
	want := fmt.Sprintf(`{"tab":%q,"platform":"mercadolibre","isCb":"1","platformOrderSn":%q,"page":"1","pageSize":"10"}`, expected.tab, expected.scope.order)
	ts := request.Header.Get("RequestTimestamp")
	seconds, err := strconv.ParseInt(ts, 10, 64)
	now := time.Now().Unix()
	if err != nil || seconds < now-3 || seconds > now+1 || strconv.FormatInt(seconds, 10) != ts ||
		request.Method != "POST" || request.URL.String() != hxySignedFixtureBase+hxyOrderReadPath ||
		request.GetBody != nil || !request.Close || request.ContentLength != int64(len(body)) ||
		request.Header.Get("AppKey") != "synthetic-app" || request.Header.Get("Content-Type") != "application/json" ||
		request.Header.Get("Accept") != "application/json" || request.Header.Get("Signature") != hxyOrderSignature(body, ts, "dummy") ||
		request.Header.Get("Idempotency-Key") != "" || request.Header.Get("X-Idempotency-Key") != "" || len(body) == 0 || string(body) != want {
		t.Fatal("request bytes, signature or transport contract changed")
	}
}

func TestHXYOrderSignedTransport(t *testing.T) {
	// Independent golden from the previously executed A3 script's self-test.
	if got := hxyOrderSignature([]byte("{}"), "1700000000", "dummy"); got != "bfbd06fe8f4595fd72d32a6912a20c3f" {
		t.Fatal("signature golden mismatch")
	}
	r, plan := hxySignedFixtureReader(t)
	// A real transport would use only direct TLS/HTTP1 on a fresh connection.
	tr, ok := r.client.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil || !tr.DisableKeepAlives || !tr.DisableCompression ||
		tr.TLSClientConfig == nil || tr.TLSClientConfig.InsecureSkipVerify || tr.TLSClientConfig.MinVersion != tls.VersionTLS12 ||
		tr.Protocols == nil || !tr.Protocols.HTTP1() || tr.Protocols.HTTP2() ||
		r.client.Timeout != hxyPilotPageTimeout || tr.TLSHandshakeTimeout != hxyPilotPageTimeout ||
		tr.ResponseHeaderTimeout != hxyPilotPageTimeout || tr.MaxResponseHeaderBytes <= 0 {
		t.Fatal("transport policy missing")
	}
	for _, base := range []string{
		"http://jiahong.huoxiaoyi.com/api/open/developer_platform",
		"https://other.invalid/api/open/developer_platform",
		hxySignedFixtureBase + "/", hxySignedFixtureBase + "?redirect=other", hxySignedFixtureBase + "#frag",
		"https://jiahong.huoxiaoyi.com:443/api/open/developer_platform",
	} {
		if got, err := newHXYOrderHTTPReader(r.scope, base, "synthetic-app", "dummy"); err == nil || got != nil {
			t.Fatal("accepted alternate address")
		}
	}
	if got, err := newHXYOrderHTTPReader(r.scope, hxySignedFixtureBase, "key\r\nInjected:x", "dummy"); err == nil || got != nil {
		t.Fatal("accepted invalid AppKey header")
	}

	var calls int
	var bodies []*hxyFixtureBody
	r.client.Transport = hxyFixtureRoundTrip(func(request *http.Request) (*http.Response, error) {
		if calls >= len(plan) {
			t.Fatal("extra request")
		}
		assertHXYSignedRequest(t, request, plan[calls])
		calls++
		b := &hxyFixtureBody{Reader: strings.NewReader(hxyEmpty)}
		bodies = append(bodies, b)
		return &http.Response{StatusCode: 200, Body: b, ContentLength: int64(len(hxyEmpty))}, nil
	})
	parent, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, _, err := r.read(parent, plan[0]); !errors.Is(err, ErrConflict) || calls != 0 {
		t.Fatal("request without durable permit reached transport")
	}
	permit := &hxyStoredPagePermit{request: plan[0]}
	bound := context.WithValue(parent, hxyStoredPagePermitKey{}, permit)
	if _, _, err := r.read(bound, plan[1]); !errors.Is(err, ErrConflict) || calls != 0 {
		t.Fatal("permit used for wrong tab")
	}
	wrong := plan[0]
	wrong.scope.credentialRevision++
	if _, _, err := r.read(bound, wrong); !errors.Is(err, ErrConflict) || calls != 0 {
		t.Fatal("permit used for wrong account revision")
	}
	noDeadline := context.WithValue(context.Background(), hxyStoredPagePermitKey{}, permit)
	if _, _, err := r.read(noDeadline, plan[0]); !errors.Is(err, ErrConflict) || calls != 0 {
		t.Fatal("unbounded request")
	}
	dead, stop := context.WithCancel(bound)
	stop()
	if _, _, err := r.read(dead, plan[0]); !errors.Is(err, ErrConflict) || calls != 0 {
		t.Fatal("cancelled request")
	}
	for i, q := range plan {
		ctx := bound
		if i > 0 {
			ctx = context.WithValue(parent, hxyStoredPagePermitKey{}, &hxyStoredPagePermit{request: q})
		}
		if p, err := readHXYPilotPage(ctx, q, r.read); err != nil || string(p.body) != hxyEmpty || !bodies[i].closed {
			t.Fatal("expected one bounded response closed by the reader", err)
		}
		if _, _, err := r.read(ctx, q); !errors.Is(err, ErrConflict) || calls != i+1 {
			t.Fatal("permit replay")
		}
	}
	if calls != 6 {
		t.Fatal(calls)
	}
}

func TestHXYOrderSignedTransportFailure(t *testing.T) {
	for _, tc := range []struct {
		name           string
		status         int
		header         http.Header
		declared       int64
		size           int
		networkFailure bool
	}{
		{"redirect 302", 302, http.Header{"Location": {"https://other.invalid/collect"}}, 1, 1, false},
		{"redirect 307", 307, http.Header{"Location": {"https://other.invalid/collect"}}, 1, 1, false},
		{"rate limit", 429, nil, 1, 1, false},
		{"server unavailable", 503, nil, 1, 1, false},
		{"transport error", 0, nil, 0, 0, true},
		{"declared oversized", 200, nil, int64(hxyPageLimit + 1), 1, false},
		{"chunked oversized", 200, nil, -1, hxyPageLimit + 1, false},
		{"unverified compressed stream", 200, http.Header{"Content-Encoding": {"gzip"}}, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, plan := hxySignedFixtureReader(t)
			q := plan[0]
			calls := 0
			body := &hxyFixtureBody{Reader: strings.NewReader(strings.Repeat("x", tc.size))}
			r.client.Transport = hxyFixtureRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls != 1 {
					t.Fatal("request retried or redirected")
				}
				assertHXYSignedRequest(t, req, q)
				if tc.networkFailure {
					return nil, errors.New("untrusted transport diagnostic")
				}
				return &http.Response{StatusCode: tc.status, Header: tc.header, Body: body, ContentLength: tc.declared}, nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			ctx = context.WithValue(ctx, hxyStoredPagePermitKey{}, &hxyStoredPagePermit{request: q})
			p, err := readHXYPilotPage(ctx, q, r.read)
			if !errors.Is(err, errHXYOrderReadStopped) || len(p.body) != 0 || calls != 1 || (!tc.networkFailure && !body.closed) {
				t.Fatal("failed read not stopped")
			}
			if _, _, err := r.read(ctx, q); !errors.Is(err, ErrConflict) || calls != 1 {
				t.Fatal("replayed uncertain permit")
			}
		})
	}
}
