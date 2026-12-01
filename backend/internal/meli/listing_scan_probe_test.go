package meli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListingScanProbeScopePaginatesAndDeduplicates(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/marketplace/users/12345/items/search" ||
			r.URL.Query().Get("search_type") != "scan" {
			t.Errorf("unexpected scan request: %s %s", r.Method, r.URL.String())
			http.Error(w, "unexpected scan request", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Bearer probe-token" {
			t.Errorf("scan request did not use the supplied in-memory token")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("scroll_id") {
		case "":
			_, _ = w.Write([]byte(`{"scroll_id":"s1","seller_id":"12345","results":["MLB100","MLB101"],"paging":{"total":3,"limit":50}}`))
		case "s1":
			_, _ = w.Write([]byte(`{"scroll_id":"s2","seller_id":"12345","results":["MLB101","MLB102"],"paging":{"total":3,"limit":50}}`))
		case "s2":
			_, _ = w.Write([]byte(`{"seller_id":"12345","results":[],"paging":{"total":3,"limit":50}}`))
		default:
			http.Error(w, "unexpected cursor", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	service := &Service{client: server.Client(), apiURL: server.URL}
	got, err := service.scanListingProbeScope(context.Background(), "probe-token", "MLB", "remote", "12345", 0)
	if err != nil {
		t.Fatalf("scan probe failed: %v", err)
	}
	if !got.Complete || !got.TerminalEmptyPage || got.Pages != 3 ||
		got.ReturnedIDs != 4 || got.UniqueIDs != 3 || got.DuplicateIDs != 1 ||
		got.ReportedTotal == nil || *got.ReportedTotal != 3 {
		raw, _ := json.Marshal(got)
		t.Fatalf("unexpected scan report: %s", raw)
	}
}

func TestListingScanProbeScopeRejectsNonemptyPageWithoutCursor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"seller_id":"12345","results":["MLB100"],"paging":{"total":1,"limit":50}}`))
	}))
	defer server.Close()

	service := &Service{client: server.Client(), apiURL: server.URL}
	got, err := service.scanListingProbeScope(context.Background(), "probe-token", "MLB", "remote", "12345", 0)
	if err == nil || got.Complete || got.ErrorCode != "invalid_scan_response" {
		t.Fatalf("scan without continuation cursor must stop, got report=%+v err=%v", got, err)
	}
}
