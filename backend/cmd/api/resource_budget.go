package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Controlled/isolated copy has a dedicated physical connection hijacked from
// the pool. Keep its certified three pooled slots unchanged pending a new
// runtime resource sign-off; neither shrinking nor growing bypasses preflight.
func runtimePoolMax(raw string, controlledCopy bool) (int32, error) {
	if raw == "" {
		return 3, nil
	}
	n, e := strconv.Atoi(raw)
	if e != nil || n < 2 || n > 5 {
		return 0, errors.New("UNA_SELLER_DB_MAX_CONNS must be an integer 2–5")
	}
	if controlledCopy && n != 3 {
		return 0, errors.New("controlled copy requires the existing 3-connection budget")
	}
	return int32(n), nil
}

type poolObservation struct {
	acquired, empty, cancelled int64
	acquireTime, emptyWait     time.Duration
	active, idle, total, max   int32
}

func snapshotPool(s *pgxpool.Stat) poolObservation {
	return poolObservation{s.AcquireCount(), s.EmptyAcquireCount(), s.CanceledAcquireCount(), s.AcquireDuration(), s.EmptyAcquireWaitTime(), s.AcquiredConns(), s.IdleConns(), s.TotalConns(), s.MaxConns()}
}

// Aggregate interval counters, not a latency histogram or production SLO.
// Dedicated hijacked sessions are not counted by pgxpool.Stat; no endpoint,
// customer identity, query, credentials or database address is logged.
func observePool(log *log.Logger, before, after poolObservation, window time.Duration) {
	if log == nil {
		return
	}
	n := after.acquired - before.acquired
	empty := after.empty - before.empty
	cancelled := after.cancelled - before.cancelled
	if n == 0 && empty == 0 && cancelled == 0 {
		return
	}
	log.Printf("db_pool window_ms=%d max=%d total=%d active=%d idle=%d acquired=%d empty_acquired=%d cancelled=%d acquire_total_ms=%d empty_wait_ms=%d", window.Milliseconds(), after.max, after.total, after.active, after.idle, n, empty, cancelled, (after.acquireTime - before.acquireTime).Milliseconds(), (after.emptyWait - before.emptyWait).Milliseconds())
}
func runPoolObservation(ctx context.Context, pool *pgxpool.Pool, logger *log.Logger) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	before, now := snapshotPool(pool.Stat()), time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			after := snapshotPool(pool.Stat())
			observePool(logger, before, after, t.Sub(now))
			before, now = after, t
		}
	}
}
