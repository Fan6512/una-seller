package media

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
)

// Classify only actual RoundTrip errors. No provider response, request URL,
// headers, raw error text or credentials are exposed. Unknown errors,
// certificate failures and caller cancellation are not retried.
func s3TransportErrorClass(err error) (string, bool) {
	switch {
	case err == nil:
		return "none", false
	case errors.Is(err, context.Canceled):
		return "cancelled", false
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline", false
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected_eof", true
	case errors.Is(err, io.EOF):
		return "eof", true
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset", true
	case errors.Is(err, syscall.EPIPE):
		return "broken_pipe", true
	case errors.Is(err, syscall.ECONNABORTED):
		return "connection_aborted", true
	case errors.Is(err, net.ErrClosed):
		return "connection_closed", true
	}
	// net/http has private sentinels and an HTTP/2 replay error with no
	// Unwrap. Match only documented/known connection-loss forms, never
	// arbitrary text containing "timeout", "connection" or "retry".
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		msg := cause.Error()
		switch msg {
		case "http2: request body larger than specified content length":
			return "http2_request_body_length", false
		case "http2: response body closed":
			return "http2_response_body_closed", false
		case "http: server closed idle connection":
			return "idle_connection_closed", true
		case "http2: client connection lost", "http2: client conn is closed", "http2: client conn not usable", "http2: client conn could not be established", "http2: Transport received Server's graceful shutdown GOAWAY":
			return "http2_connection_lost", true
		}
		if strings.HasPrefix(msg, "http2: server sent GOAWAY and closed the connection; LastStreamID=") {
			return "http2_goaway", true
		}
		const prefix = "http2: Transport: cannot retry err ["
		const suffix = "] after Request.Body was written; define Request.GetBody to avoid this error"
		if strings.HasPrefix(msg, prefix) && strings.HasSuffix(msg, suffix) {
			inner := strings.TrimSuffix(strings.TrimPrefix(msg, prefix), suffix)
			switch inner {
			case "http2: client conn not usable", "http2: client conn is closed", "http2: client connection lost", "http2: Transport received Server's graceful shutdown GOAWAY":
				return "http2_replay_required", true
			}
			if strings.HasPrefix(inner, "stream error: stream ID ") && strings.HasSuffix(inner, "; REFUSED_STREAM; received from peer") {
				return "http2_refused_stream", true
			}
			return "http2_replay_unclassified", false
		}
		if strings.HasPrefix(msg, "http: ContentLength=") || strings.Contains(msg, "http: ContentLength=") && strings.HasPrefix(msg, "net/http: HTTP/1.x transport connection broken: ") {
			return "http1_request_body_length", false
		}
	}
	return "unclassified", false
}

type s3RetryableTransportError struct {
	class string
}

func (e *s3RetryableTransportError) Error() string {
	return "S3 conditional PUT transport: " + e.class
}

// Mark retryable failures only at the HTTP transport boundary, not SDK
// serialization, auth or provider HTTP errors. The SDK retryer stays off.
type s3ConditionalTransport struct {
	base http.RoundTripper
}

func (t s3ConditionalTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil && resp == nil && req.Method == http.MethodPut && req.Header.Get("If-None-Match") == "*" && req.Context().Err() == nil {
		if class, retry := s3TransportErrorClass(err); retry {
			return nil, &s3RetryableTransportError{class: class}
		}
	}
	return resp, err
}
