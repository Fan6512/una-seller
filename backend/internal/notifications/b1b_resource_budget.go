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
	pool := func(role string) b1bSessionPoolBudget {
		clients, servers := 3, b.PoolSize
		return b1bSessionPoolBudget{User: role, Database: database, Peak: &clients, BackendPeak: &servers}
	}
	b.Pools = append(append([]b1bSessionPoolBudget(nil), b.Pools...), pool(apiRole), pool(maintenanceRole))
	if err := b1bValidateConnectionBudget(b); err != nil {
		return b1bConnectionBudget{}, err
	}
	return b, nil
}

// b1bValidateCutoverBudget requires the approved runtime and maintenance
// pools, and an explicit entry for each old writer identity in this database.
// Zero legacy backend demand is a certified drain/no-reconnect assertion by
// the caller, not an inference from a disconnected client or a snapshot.
// Until that assertion can be made, charge the entire retained pool.
func b1bValidateCutoverBudget(b b1bConnectionBudget, runtimeRole, maintenanceRole, database string, legacyRoles []string) error {
	if err := b1bValidateConnectionBudget(b); err != nil {
		return err
	}
	if runtimeRole == "" || maintenanceRole == "" || runtimeRole == maintenanceRole || database == "" || len(legacyRoles) == 0 {
		return ErrB1BInvalidInput
	}
	find := func(role string) *b1bSessionPoolBudget {
		for i := range b.Pools {
			if b.Pools[i].User == role && b.Pools[i].Database == database {
				return &b.Pools[i]
			}
		}
		return nil
	}
	for _, role := range []string{runtimeRole, maintenanceRole} {
		pool := find(role)
		if pool == nil || *pool.Peak != 3 || *pool.BackendPeak != b.PoolSize {
			return fmt.Errorf("%w: missing approved runtime or maintenance pool", ErrB1BInvalidInput)
		}
	}
	seen := make(map[string]bool, len(legacyRoles))
	for _, role := range legacyRoles {
		if role == "" || role == runtimeRole || role == maintenanceRole || seen[role] {
			return ErrB1BInvalidInput
		}
		seen[role] = true
		pool := find(role)
		if pool == nil || (*pool.BackendPeak != 0 && *pool.BackendPeak != b.PoolSize) {
			return fmt.Errorf("%w: missing or uncertified legacy retained-pool bound", ErrB1BInvalidInput)
		}
	}
	return nil
}
