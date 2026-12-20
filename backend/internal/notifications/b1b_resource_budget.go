package notifications

import "fmt"

// B1B-05 isolated resource-budget gate. Counts represent certified peak
// demand, not a pg_stat_activity snapshot. One Session Pooler client is
// charged conservatively as one PostgreSQL backend. The inventory and
// enforceable process limits must be established externally before activation.
type b1bSessionPoolBudget struct {
	User, Database string
	Peak           *int // includes overlapping API/CLI/DBA clients and pool-local reserve
}

type b1bConnectionBudget struct {
	PoolSize, MaxClients, MaxConnections, ReservedConnections int
	Pools                                                     []b1bSessionPoolBudget
	DirectPeak, PlatformPeak, BackendReserve                  *int
}

func b1bValidateConnectionBudget(b b1bConnectionBudget) error {
	if b.PoolSize <= 0 || b.MaxClients <= 0 || b.MaxConnections <= 0 ||
		b.ReservedConnections < 0 || b.ReservedConnections >= b.MaxConnections ||
		len(b.Pools) == 0 || b.DirectPeak == nil || b.PlatformPeak == nil || b.BackendReserve == nil || *b.BackendReserve <= 0 {
		return fmt.Errorf("%w: incomplete B1B connection budget", ErrB1BInvalidInput)
	}
	ordinary := b.MaxConnections - b.ReservedConnections
	backends := 0
	for _, n := range []*int{b.DirectPeak, b.PlatformPeak, b.BackendReserve} {
		if *n < 0 {
			return ErrB1BInvalidInput
		}
		if *n > ordinary-backends {
			return fmt.Errorf("%w: shared PostgreSQL budget", ErrCapacity)
		}
		backends += *n
	}
	// No double-counting or separate claims against the same user+database.
	type poolKey struct{ user, database string }
	seen := make(map[poolKey]bool, len(b.Pools))
	clients := 0
	for _, pool := range b.Pools {
		key := poolKey{pool.User, pool.Database}
		if pool.User == "" || pool.Database == "" || pool.Peak == nil || *pool.Peak < 0 || seen[key] {
			return fmt.Errorf("%w: missing or duplicate Session Pooler budget", ErrB1BInvalidInput)
		}
		seen[key] = true
		if *pool.Peak > b.PoolSize {
			return fmt.Errorf("%w: user/database pool budget", ErrCapacity)
		}
		if *pool.Peak > b.MaxClients-clients || *pool.Peak > ordinary-backends {
			return fmt.Errorf("%w: shared client/backend budget", ErrCapacity)
		}
		clients += *pool.Peak
		backends += *pool.Peak
	}
	return nil
}
