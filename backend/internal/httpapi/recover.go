package httpapi

import (
	"log"
	"net/http"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

const OperationOutcomeUnknown = "OPERATION_OUTCOME_UNKNOWN"

// No panic value, path, query, headers, IDs or request body enter the log.
// A write panic is not evidence that the write was rejected. If the response
// has started, abort the connection (net/http's sentinel) rather than append a
// misleading JSON failure/success to a partial body.
func RecoverHTTP(next http.Handler, logger *log.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := &panicResponse{ResponseWriter: w}
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				safeRead := (r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions) && r.URL.Path != meli.CallbackPath
				if logger != nil {
					logger.Printf("http_panic read_only_method=%t response_started=%t", safeRead, response.started)
				}
				if response.started {
					panic(http.ErrAbortHandler)
				}
				// A handler may have populated success headers before a panic.
				w.Header().Del("Content-Length")
				w.Header().Del("Content-Encoding")
				w.Header().Del("ETag")
				w.Header().Del("Location")
				w.Header().Del("Set-Cookie")
				w.Header().Set("Cache-Control", "no-store")
				if safeRead {
					writeJSON(w, 503, map[string]string{"error": "读取暂不可用，请稍后重试", "code": "READ_TEMPORARILY_UNAVAILABLE"})
					return
				}
				writeJSON(w, 503, map[string]string{"error": "操作结果待核实，请先重新读取或到平台核对，勿重复提交", "code": OperationOutcomeUnknown})
			}
		}()
		next.ServeHTTP(response, r)
	})
}

type panicResponse struct {
	http.ResponseWriter
	started bool
}

func (w *panicResponse) WriteHeader(code int) { w.started = true; w.ResponseWriter.WriteHeader(code) }
func (w *panicResponse) Write(p []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(p)
}
func (w *panicResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *panicResponse) FlushError() error {
	w.started = true
	return http.NewResponseController(w.ResponseWriter).Flush()
}
func (w *panicResponse) Flush() { _ = w.FlushError() }
