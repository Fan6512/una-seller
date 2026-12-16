// Package copycontrol contains the shared PostgreSQL session-lock contract
// for copy workers and migration maintenance. It does not enable any worker.
package copycontrol

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// WorkerLockKey must match the bigint lock inspected by migration 0047.
const WorkerLockKey int64 = 0x554e415f434f5059

var (
	ErrWorkerLockBusy = errors.New("copy worker session lock is occupied")
	ErrWorkerLockLost = errors.New("copy worker session lock ownership is not confirmed")
)

// SessionIdentity includes backend_start because a PID can be reused.
type SessionIdentity struct {
	PID          int32
	BackendStart time.Time
}

// TryWorkerLock takes the common lock on a dedicated connection. The caller
// must establish session affinity (direct or verified session pool) separately.
// Never return this connection to a pool, even on an ambiguous error. The
// caller must close it on all error paths and must not transparently reconnect.
func TryWorkerLock(ctx context.Context, conn *pgx.Conn) (SessionIdentity, error) {
	var id SessionIdentity
	var acquired bool
	err := conn.QueryRow(ctx, `SELECT pg_backend_pid(),backend_start,pg_try_advisory_lock($1::bigint)
 FROM pg_stat_activity WHERE pid=pg_backend_pid()`, WorkerLockKey).Scan(&id.PID, &id.BackendStart, &acquired)
	if err != nil {
		return SessionIdentity{}, fmt.Errorf("acquire copy worker lock: %w", err)
	}
	if !acquired {
		return SessionIdentity{}, ErrWorkerLockBusy
	}
	if err := VerifyWorkerLock(ctx, conn, id); err != nil {
		return SessionIdentity{}, err
	}
	return id, nil
}

// VerifyWorkerLock checks current backend identity and lock ownership, not just
// connection liveness. A successful observation is not proof of future session
// affinity or proof that an older, non-cooperating binary has stopped.
func VerifyWorkerLock(ctx context.Context, conn *pgx.Conn, id SessionIdentity) error {
	var held bool
	err := conn.QueryRow(ctx, `SELECT EXISTS (
 SELECT 1 FROM pg_stat_activity a
 JOIN pg_locks l ON l.pid=a.pid
 WHERE a.pid=pg_backend_pid() AND a.pid=$1 AND a.backend_start=$2
 AND l.locktype='advisory' AND l.granted AND l.mode='ExclusiveLock'
 AND l.database=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND l.classid=(($3::bigint >> 32) & 4294967295)::oid
 AND l.objid=($3::bigint & 4294967295)::oid AND l.objsubid=1
 )`, id.PID, id.BackendStart, WorkerLockKey).Scan(&held)
	if err != nil {
		return fmt.Errorf("verify copy worker lock: %w", err)
	}
	if !held {
		return ErrWorkerLockLost
	}
	return nil
}
