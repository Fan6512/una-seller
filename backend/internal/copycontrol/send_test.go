package copycontrol

import (
	"net/http"
	"testing"
	"time"
)

func TestWB06E1B1RetryAfterParts(t *testing.T) {
	for _, tc := range []struct {
		value    string
		delta    int64
		infinite bool
	}{
		{"", 0, false},
		{" 60 ", 60, false},
		{"0", 0, false},
		{"-1", 0, false},
		{"1.5", 0, false},
		{"999999999999999999999999999999999", 0, true},
		{"2147483648", 0, true},
	} {
		seconds, absolute, indefinite := retryAfterParts(tc.value)
		if seconds != tc.delta || absolute != nil || indefinite != tc.infinite {
			t.Fatalf("Retry-After %q: %d %v %t", tc.value, seconds, absolute, indefinite)
		}
	}
	when := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
	seconds, absolute, indefinite := retryAfterParts(when.Format(http.TimeFormat))
	if seconds != 0 || absolute == nil || !absolute.Equal(when) || indefinite {
		t.Fatalf("absolute Retry-After: %d %v %t", seconds, absolute, indefinite)
	}
}
