package httpapi

import (
	"net/url"
	"testing"
)

func TestOperationsDashboardFilters(t *testing.T) {
	for _, raw := range []string{"", "days=1", "days=7", "days=30", "days=90&site=MLB"} {
		q, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, ok := operationsDashboardFilters(q); !ok {
			t.Fatalf("rejected %s", raw)
		}
	}
	for _, raw := range []string{"days=0", "days=91", "days=1&days=90", "days=", "days=30.0", "site=CBT", "site=mlb", "store_id=not-uuid", "extra=1"} {
		q, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, _, ok := operationsDashboardFilters(q); ok {
			t.Fatalf("accepted %s", raw)
		}
	}
}
