package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

type health struct {
	Status  string `json:"status"`
	Service string `json:"service"`
}

// Handler serves a local-only health endpoint; no account or platform API exists yet.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Browser origins used by the local Vite server and Tauri on Windows/macOS.
		origin := r.Header.Get("Origin")
		switch origin {
		case "http://127.0.0.1:1420", "http://localhost:1420", "http://tauri.localhost", "tauri://localhost", "https://tauri.localhost":
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(health{Status: "ok", Service: "una-seller-api"})
	})
	return mux
}

// readinessHandler is a dependency check, not liveness. Errors and DSNs are
// never returned. The database Ping must respect the request deadline.
func readinessHandler(ping func(context.Context) error, lifecycle context.Context) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		status := "unavailable"
		code := http.StatusServiceUnavailable
		if ping != nil && (lifecycle == nil || lifecycle.Err() == nil) {
			ctx, cancel := context.WithTimeout(r.Context(), time.Second)
			defer cancel()
			if err := ping(ctx); err == nil && ctx.Err() == nil && (lifecycle == nil || lifecycle.Err() == nil) {
				status, code = "ready", http.StatusOK
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(health{Status: status, Service: "una-seller-api"})
	}
}
