package notifications

import (
	"errors"
	"testing"
)

func TestWHPerfB1B05SessionPoolBudget(t *testing.T) {
	// Only the platform caps represent the recorded Nano settings. Demand
	// numbers below are synthetic negative/positive fixtures, not sign-off.
	peak := func(n int) *int { return &n }
	valid := func() b1bConnectionBudget {
		return b1bConnectionBudget{
			PoolSize:            15,
			MaxClients:          200,
			MaxConnections:      60,
			ReservedConnections: 3,
			Pools:               []b1bSessionPoolBudget{{User: "api", Database: "fixture", Peak: peak(12)}},
			DirectPeak:          peak(1),
			PlatformPeak:        peak(6),
			BackendReserve:      peak(4),
		}
	}
	if err := b1bValidateConnectionBudget(valid()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*b1bConnectionBudget)
		want   error
	}{
		{"unknown platform peak", func(b *b1bConnectionBudget) { b.PlatformPeak = nil }, ErrB1BInvalidInput},
		{"missing recovery margin", func(b *b1bConnectionBudget) { b.BackendReserve = peak(0) }, ErrB1BInvalidInput},
		{"unknown pool peak", func(b *b1bConnectionBudget) { b.Pools[0].Peak = nil }, ErrB1BInvalidInput},
		{"duplicate pool", func(b *b1bConnectionBudget) { b.Pools = append(b.Pools, b.Pools[0]) }, ErrB1BInvalidInput},
		{"17 sessions on pool 15", func(b *b1bConnectionBudget) { b.Pools[0].Peak = peak(17) }, ErrCapacity},
		{"global pooled clients", func(b *b1bConnectionBudget) { b.MaxClients = 11 }, ErrCapacity},
		{"shared backend reserve", func(b *b1bConnectionBudget) { b.PlatformPeak = peak(45) }, ErrCapacity},
		{"separate pools share database cap", func(b *b1bConnectionBudget) {
			for _, role := range []string{"other1", "other2", "other3"} {
				b.Pools = append(b.Pools, b1bSessionPoolBudget{User: role, Database: "fixture", Peak: peak(15)})
			}
		}, ErrCapacity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := valid()
			tc.mutate(&b)
			if err := b1bValidateConnectionBudget(b); !errors.Is(err, tc.want) {
				t.Fatalf("budget err=%v want=%v", err, tc.want)
			}
		})
	}
}
