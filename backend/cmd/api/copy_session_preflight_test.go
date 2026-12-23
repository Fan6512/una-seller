package main

import "testing"

func TestCopyProbeEndpointHint(t *testing.T) {
	for _, tc := range []struct {
		host string
		port uint16
		want string
	}{
		{"db.example.supabase.co", 5432, "direct"},
		{"AWS-0-region.pooler.supabase.com.", 5432, "verified_session"},
		{"aws-0-region.pooler.supabase.com", 6543, "transaction"},
		{"proxy.example", 5432, "unknown"},
		{"db.example.supabase.co", 6543, "unknown"},
		{"aws-0-region.pooler.supabase.com.example", 5432, "unknown"},
	} {
		if got := copyProbeEndpointHint(tc.host, tc.port); got != tc.want {
			t.Errorf("endpoint hint for %s:%d: got %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}
}
