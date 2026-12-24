package collections

import (
	"context"
	"strings"
	"testing"
)

func TestOpenDatabaseErrorsArePhaseSpecificAndRedacted(t *testing.T) {
	const sensitive = "test-secret-password"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		dsn   string
		max   int32
		phase string
	}{
		{"postgres://fixture:" + sensitive + "@[", 3, "phase=config category=invalid_config"},
		{"", 3, "phase=config"},
		{"postgres://fixture:" + sensitive + "@127.0.0.1:1/fixture?sslmode=disable", 1, "phase=config"},
		{"postgres://fixture:" + sensitive + "@127.0.0.1:1/fixture?sslmode=disable&pool_min_conns=5", 3, "phase=config"},
		{"postgres://fixture:" + sensitive + "@127.0.0.1:1/fixture?sslmode=disable", 3, "phase=connect category=cancelled"},
	} {
		store, err := OpenWithMaxConns(ctx, tc.dsn, tc.max)
		if store != nil {
			store.DB.Close()
			t.Fatal("unexpected database open")
		}
		if err == nil || !strings.Contains(err.Error(), tc.phase) {
			t.Fatalf("missing safe phase: %v", err)
		}
		if strings.Contains(err.Error(), sensitive) || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "fixture") {
			t.Fatal("sensitive configuration leaked")
		}
	}
}
