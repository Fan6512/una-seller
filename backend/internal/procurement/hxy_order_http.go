package procurement

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Package-private, one-shot capability minted only after reserveHXYPage's
// confirmed database commit, never by the in-memory round or the HTTP reader.
// It is not a substitute for the round's rechecks and final receipt transaction.
type hxyStoredPagePermitKey struct{}

type hxyStoredPagePermit struct {
	request hxyOrderRequest
	used    atomic.Bool
}

// hxyOrderHTTPReader is an isolated transport, with no credential resolver or
// production caller. The future approved caller must provide a decrypted
// snapshot belonging to exactly this account and its credential/auth revisions.
// A scope here is an equality fence, not proof of real merchant authorization.
type hxyOrderHTTPReader struct {
	scope                   hxyOrderScope
	baseURL, appKey, secret string
	client                  *http.Client
}

func newHXYOrderHTTPReader(scope hxyOrderScope, baseURL, appKey, secret string) (*hxyOrderHTTPReader, error) {
	if !scope.valid() || !validBaseURL(baseURL) || !validID(appKey) ||
		secret == "" || len(secret) > 4096 || !utf8.ValidString(secret) {
		return nil, ErrInvalid
	}
	// One fresh connection per request. No environment proxy, redirect,
	// HTTP/2 stream retry, cookie jar, or generic caller-controlled path.
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	transport := &http.Transport{
		DialContext:       (&net.Dialer{Timeout: hxyPilotPageTimeout}).DialContext,
		DisableKeepAlives: true, DisableCompression: true,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: hxyPilotPageTimeout, ResponseHeaderTimeout: hxyPilotPageTimeout,
		MaxResponseHeaderBytes: 16 << 10, MaxConnsPerHost: 1, Protocols: protocols,
	}
	return &hxyOrderHTTPReader{
		scope: scope, baseURL: baseURL, appKey: appKey, secret: secret,
		client: &http.Client{
			Transport: transport, Timeout: hxyPilotPageTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// Compatibility with the previously evidenced HXY wire protocol only. The
// exact UTF-8 body is used both here and for the single POST; lowercase MD5
// hex per the A3 signed-read fixture, not a general-purpose security primitive.
func hxyOrderSignature(body []byte, timestamp, secret string) string {
	digest := md5.Sum(body)
	sig := md5.Sum([]byte(hex.EncodeToString(digest[:]) + timestamp + secret))
	return hex.EncodeToString(sig[:])
}

func (r *hxyOrderHTTPReader) read(ctx context.Context, req hxyOrderRequest) (int, io.ReadCloser, error) {
	if r == nil || r.client == nil || ctx == nil || req.scope != r.scope || !validBaseURL(r.baseURL) {
		return 0, nil, ErrConflict
	}
	plan, err := planHXYOrderReads(r.scope)
	if err != nil {
		return 0, nil, ErrConflict
	}
	found := false
	for _, page := range plan {
		if page == req {
			found = true
			break
		}
	}
	deadline, bounded := ctx.Deadline()
	if !found || !bounded || time.Until(deadline) > hxyPilotPageTimeout || ctx.Err() != nil {
		return 0, nil, ErrConflict
	}
	permit, _ := ctx.Value(hxyStoredPagePermitKey{}).(*hxyStoredPagePermit)
	if permit == nil || permit.request != req || !permit.used.CompareAndSwap(false, true) {
		return 0, nil, ErrConflict
	}
	// Failure after the durable permit is consumed is never authorization to
	// resend it (including a failure before a byte was put on the wire).
	// Preserve the evidenced A3 request's original compact field order,
	// signing and sending the very same bytes (no map sorting/canonicalization).
	body, err := json.Marshal(struct {
		Tab      string `json:"tab"`
		Platform string `json:"platform"`
		IsCB     string `json:"isCb"`
		Order    string `json:"platformOrderSn"`
		Page     string `json:"page"`
		PageSize string `json:"pageSize"`
	}{req.tab, "mercadolibre", "1", req.scope.order, "1", "10"})
	if err != nil {
		return 0, nil, errHXYOrderReadStopped
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	httpReq, err := http.NewRequestWithContext(ctx, hxyOrderReadMethod, r.baseURL+hxyOrderReadPath, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errHXYOrderReadStopped
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("AppKey", r.appKey)
	httpReq.Header.Set("RequestTimestamp", stamp)
	httpReq.Header.Set("Signature", hxyOrderSignature(body, stamp, r.secret))
	// No replayable body or idempotency header. Even the client's transport
	// cannot retry this POST on a stale connection.
	httpReq.GetBody = nil
	httpReq.Close = true
	if ctx.Err() != nil {
		return 0, nil, errHXYOrderReadStopped
	}
	resp, err := r.client.Do(httpReq)
	if err != nil || resp == nil {
		// Never return provider/transport diagnostics.
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return 0, nil, errHXYOrderReadStopped
	}
	encoding := resp.Header.Get("Content-Encoding")
	if resp.StatusCode != 200 || resp.Body == nil || resp.ContentLength > hxyPageLimit ||
		(encoding != "" && encoding != "identity") || ctx.Err() != nil {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
		return 0, nil, errHXYOrderReadStopped
	}
	// readHXYPilotPage is the only consumer: applies limit+1 to the actual
	// stream, verifies context, closes it and discards bytes before the next page.
	return resp.StatusCode, resp.Body, nil
}
