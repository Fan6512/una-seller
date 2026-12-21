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
			Pools:               []b1bSessionPoolBudget{{User: "api", Database: "fixture", Peak: peak(12), BackendPeak: peak(15)}},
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
		{"unknown backend peak", func(b *b1bConnectionBudget) { b.Pools[0].BackendPeak = nil }, ErrB1BInvalidInput},
		{"unknown pool peak", func(b *b1bConnectionBudget) { b.Pools[0].Peak = nil }, ErrB1BInvalidInput},
		{"duplicate pool", func(b *b1bConnectionBudget) { b.Pools = append(b.Pools, b.Pools[0]) }, ErrB1BInvalidInput},
		{"17 sessions on pool 15", func(b *b1bConnectionBudget) { b.Pools[0].Peak = peak(17); b.Pools[0].BackendPeak = peak(17) }, ErrCapacity},
		{"global pooled clients", func(b *b1bConnectionBudget) { b.MaxClients = 11 }, ErrCapacity},
		{"shared backend reserve", func(b *b1bConnectionBudget) { b.PlatformPeak = peak(45) }, ErrCapacity},
		{"separate pools share database cap", func(b *b1bConnectionBudget) {
			for _, role := range []string{"other1", "other2", "other3"} {
				b.Pools = append(b.Pools, b1bSessionPoolBudget{User: role, Database: "fixture", Peak: peak(15), BackendPeak: peak(15)})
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

func TestWHPerfB1B05SingleHostBudget(t *testing.T) {
	peak := func(n int) *int { return &n }
	b := b1bConnectionBudget{
		PoolSize:            15,
		MaxClients:          200,
		MaxConnections:      60,
		ReservedConnections: 3,
		DirectPeak:          peak(1),
		PlatformPeak:        peak(20),
		BackendReserve:      peak(6),
	}
	got, err := b1bSingleHostBudget(b, "runtime", "maintenance", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pools) != 2 || *got.Pools[0].Peak != 3 || *got.Pools[1].Peak != 3 ||
		*got.Pools[0].BackendPeak != 15 || *got.Pools[1].BackendPeak != 15 {
		t.Fatalf("unexpected single-host budget: %+v", got)
	}
	b.PlatformPeak = peak(21)
	if _, err := b1bSingleHostBudget(b, "runtime", "maintenance", "fixture"); !errors.Is(err, ErrCapacity) {
		t.Fatalf("retained backends must count toward 57 slots: %v", err)
	}
	b.PlatformPeak = nil
	if _, err := b1bSingleHostBudget(b, "runtime", "maintenance", "fixture"); !errors.Is(err, ErrB1BInvalidInput) {
		t.Fatalf("unknown platform peak must block: %v", err)
	}
}

func TestWHPerfB1B05CutoverRetainedLegacyPool(t *testing.T) {
	peak := func(n int) *int { return &n }
	// Approved target allocation; not evidence that the platform peak is 18.
	b := b1bConnectionBudget{
		PoolSize:            15,
		MaxClients:          200,
		MaxConnections:      60,
		ReservedConnections: 3,
		DirectPeak:          peak(1),
		PlatformPeak:        peak(18),
		BackendReserve:      peak(8),
	}
	budget, err := b1bSingleHostBudget(b, "runtime", "maintenance", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	check := func(b b1bConnectionBudget, want error) {
		t.Helper()
		if err := b1bValidateCutoverBudget(b, "runtime", "maintenance", "fixture", []string{"postgres"}); !errors.Is(err, want) {
			t.Fatalf("cutover budget error=%v want=%v", err, want)
		}
	}
	check(budget, ErrB1BInvalidInput)
	legacy := b1bSessionPoolBudget{User: "postgres", Database: "fixture", Peak: peak(0), BackendPeak: peak(15)}
	budget.Pools = append(budget.Pools, legacy)
	check(budget, ErrCapacity) // zero clients still leave retained backends
	budget.Pools[2].BackendPeak = peak(0)
	check(budget, nil) // only when independently certified drained/no reconnect
	budget.Pools[2].BackendPeak = peak(1)
	check(budget, ErrCapacity)
	budget.PlatformPeak = peak(8)
	check(budget, ErrB1BInvalidInput) // a partial retained-pool bound is not accepted
}
