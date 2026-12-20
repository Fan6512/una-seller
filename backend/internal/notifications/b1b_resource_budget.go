package notifications

import "fmt"

// B1B-05 isolated resource-budget gate. Counts represent certified peak
// demand, not a pg_stat_activity snapshot. Session Pooler clients and
// retained PostgreSQL backends are budgeted independently. The inventory and
// enforceable process limits must be established externally before activation.
type b1bSessionPoolBudget struct {
	User, Database string
	Peak           *int // concurrent clients, including pool-local client reserve
	BackendPeak    *int // independent bound, including idle server connections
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
		if pool.User == "" || pool.Database == "" || pool.Peak == nil || pool.BackendPeak == nil || *pool.Peak < 0 ||
			*pool.BackendPeak < *pool.Peak || seen[key] {
			return fmt.Errorf("%w: missing or duplicate Session Pooler budget", ErrB1BInvalidInput)
		}
		seen[key] = true
		if *pool.Peak > b.PoolSize || *pool.BackendPeak > b.PoolSize {
			return fmt.Errorf("%w: user/database pool budget", ErrCapacity)
		}
		if *pool.Peak > b.MaxClients-clients || *pool.BackendPeak > ordinary-backends {
			return fmt.Errorf("%w: shared client/backend budget", ErrCapacity)
		}
		clients += *pool.Peak
		backends += *pool.BackendPeak
	}
	return nil
}

// b1bSingleHostBudget reserves the full server-side pool limit for each
// known login even when the foreground client ceiling is only three.
// Other pooled callers must be explicitly listed and PlatformPeak must
// cover platform backends not already counted in Pools. Backup needs one
// direct slot even when maintenance and backup are normally serialized.
// This derives a candidate budget, not a certification of host enforcement.
func b1bSingleHostBudget(b b1bConnectionBudget, apiRole, maintenanceRole, database string) (b1bConnectionBudget, error) {
	if apiRole == "" || maintenanceRole == "" || apiRole == maintenanceRole || database == "" ||
		b.DirectPeak == nil || *b.DirectPeak < 1 || b.PoolSize < 3 {
		return b1bConnectionBudget{}, ErrB1BInvalidInput
	}
	clients, servers := 3, b.PoolSize
	b.Pools = append(append([]b1bSessionPoolBudget(nil), b.Pools...),
		b1bSessionPoolBudget{User: apiRole, Database: database, Peak: &clients, BackendPeak: &servers},
		b1bSessionPoolBudget{User: maintenanceRole, Database: database, Peak: &clients, BackendPeak: &servers})
	if err := b1bValidateConnectionBudget(b); err != nil {
		return b1bConnectionBudget{}, err
	}
	return b, nil
}
