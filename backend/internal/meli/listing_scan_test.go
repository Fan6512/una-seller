package meli

import (
	"encoding/json"
	"errors"
	"net/url"
	"testing"
)

func TestListingScanPath(t *testing.T) {
	for _, scroll := range []string{"", "opaque+/= &?你好"} {
		path, err := listingScanPath("12345", scroll)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		if u.Path != "/marketplace/users/12345/items/search" ||
			u.Query().Get("search_type") != "scan" ||
			u.Query().Get("scroll_id") != scroll ||
			u.Query().Has("offset") ||
			u.Query().Has("scroll_id") != (scroll != "") {
			t.Fatal("unexpected scan request")
		}
	}
	if _, err := listingScanPath("../wrong", ""); !errors.Is(err, ErrListingIdentity) {
		t.Fatal("invalid seller accepted")
	}
}

func TestListingScanPageValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want error
	}{
		{"first page", `{"seller_id":"12345","scroll_id":"next","results":["CBT123"],"paging":{"limit":50,"total":1250}}`, nil},
		{"numeric seller", `{"seller_id":12345,"scroll_id":"next","results":["MLM123"]}`, nil},
		{"unknown total", `{"seller_id":"12345","scroll_id":"next","results":["CBT123"]}`, nil},
		{"empty page shape; worker checks reported total", `{"seller_id":"12345","results":[]}`, nil},
		{"duplicate IDs for worker dedup", `{"seller_id":"12345","scroll_id":"next","results":["CBT123","CBT123"]}`, nil},
		{"different seller", `{"seller_id":"54321","results":[]}`, ErrListingIdentity},
		{"missing seller", `{"results":[]}`, ErrListingIdentity},
		{"null results", `{"seller_id":"12345","results":null}`, ErrListingResponse},
		{"missing results", `{"seller_id":"12345"}`, ErrListingResponse},
		{"no continuation", `{"seller_id":"12345","results":["CBT123"]}`, ErrListingResponse},
		{"invalid ID", `{"seller_id":"12345","scroll_id":"next","results":["bad"]}`, ErrListingResponse},
		{"invalid total", `{"seller_id":"12345","results":[],"paging":{"total":-1}}`, ErrListingResponse},
		{"invalid limit", `{"seller_id":"12345","scroll_id":"next","results":["CBT123","CBT456"],"paging":{"limit":1}}`, ErrListingResponse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var page listingScanPage
			if err := json.Unmarshal([]byte(tc.body), &page); err != nil {
				t.Fatal(err)
			}
			if err := page.validate("12345"); !errors.Is(err, tc.want) {
				t.Fatalf("validation error = %v; want %v", err, tc.want)
			}
		})
	}
}
