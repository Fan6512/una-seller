package meli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListingLifecycleDetailProjection(t *testing.T) {
	cases := []struct {
		name, sub string
		code      int
		want      string
	}{
		{"explicit unknown code", `,"sub_status":["warning","future_reason"]`, 200, `["warning","future_reason"]`},
		{"missing partial", ``, 206, `["warning"]`},
		{"explicit empty partial", `,"sub_status":[]`, 206, `[]`},
		{"null partial", `,"sub_status":null`, 206, `["warning"]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/marketplace/items/MLB123" {
					t.Error("unexpected read")
				}
				w.WriteHeader(tc.code)
				fmt.Fprint(w, `{"id":"MLB123","site_id":"MLB","seller_id":123,"status":"active"`+tc.sub+`}`)
			}))
			defer server.Close()
			s := Service{apiURL: server.URL, client: server.Client()}
			item, _, err := s.fetchListingDetail(context.Background(), "synthetic", "123", ListingScope{Site: "MLB", Logistic: "remote"}, "MLB123", &listingGETTiming{})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			if item.Partial {
				raw, err = mergePartialListing(json.RawMessage(`{"id":"MLB123","status":"paused","sub_status":["warning"]}`), raw)
				if err != nil {
					t.Fatal(err)
				}
			}
			if !strings.Contains(string(raw), `"status":"active"`) || !strings.Contains(string(raw), `"sub_status":`+tc.want) {
				t.Fatalf("wrong platform evidence: %s", raw)
			}
		})
	}
}
