package httpapi

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func TestRecoverHTTPUncertainWritesAndSanitizedLogs(t *testing.T) {
	for _, c := range []struct{ method, path, code string }{{"POST", "/api/v1/products/secret", "OPERATION_OUTCOME_UNKNOWN"}, {"GET", meli.CallbackPath, "OPERATION_OUTCOME_UNKNOWN"}, {"GET", "/healthz", "READ_TEMPORARILY_UNAVAILABLE"}} {
		var b bytes.Buffer
		handler := RecoverHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "123")
			w.Header().Set("Location", "https://secret.invalid")
			panic(map[string]string{"token": "secret-token"})
		}), log.New(&b, "", 0))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(c.method, c.path+"?token=secret-token", nil))
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), c.code) || rec.Header().Get("Location") != "" || rec.Header().Get("Content-Length") != "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("incorrect panic response")
		}
		if strings.Contains(b.String(), "secret") || strings.Contains(rec.Body.String(), "secret") {
			t.Fatal("panic detail leaked")
		}
	}
}
func TestRecoverHTTPPartialResponseAbortsWithoutAppending(t *testing.T) {
	rec := httptest.NewRecorder()
	handler := RecoverHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("partial"))
		panic("sensitive")
	}), nil)
	defer func() {
		if recover() != http.ErrAbortHandler {
			t.Fatal("partial response not aborted")
		}
		if rec.Body.String() != "partial" || rec.Code != 200 {
			t.Fatal("appended fabricated response")
		}
	}()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/api/v1/products", nil))
}

func TestRecoverHTTPNetworkPartialResponseIsTruncated(t *testing.T) {
	server := httptest.NewServer(RecoverHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "20")
		_, _ = w.Write([]byte("partial"))
		if e := http.NewResponseController(w).Flush(); e != nil {
			panic(e)
		}
		panic("do not log")
	}), nil))
	defer server.Close()
	response, err := server.Client().Post(server.URL, "text/plain", strings.NewReader("write"))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if response.StatusCode != 200 || string(body) != "partial" || err == nil {
		t.Fatal("network response appeared complete or fabricated an outcome")
	}
}
