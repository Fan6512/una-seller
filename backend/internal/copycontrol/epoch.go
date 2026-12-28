package copycontrol

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WorkerContractVersion is the B1 execution-contract version. The foundation
// migration intentionally leaves version zero in maintenance. Production
// must not publish version one until every runtime fence has been wired.
const WorkerContractVersion = 1

var (
	ErrSessionMode          = errors.New("copy worker requires a verified direct or session-pooled connection")
	ErrWorkerContractClosed = errors.New("copy worker execution contract is closed")
	ErrWorkerEpochStale     = errors.New("copy worker epoch is no longer current")
)

// SessionMode is an explicit assertion from deployment preflight, not a
// connection-string heuristic. No unknown/transaction mode may acquire a
// session advisory lock. Actual target affinity is a separate release gate.
type SessionMode string

const (
	SessionDirect   SessionMode = "direct"
	SessionVerified SessionMode = "verified_session"
)

// Epoch identifies one immutable ownership reservation. It does not by itself
// authorize a provider GET, a task claim, or a product write.
type Epoch struct {
	Number   int64
	Identity SessionIdentity
}

// WorkerSession owns a single hijacked connection. Its methods serialize access
// because pgx.Conn is not safe for concurrent use. Never reconnect this object.
type WorkerSession struct {
	mu     sync.Mutex
	conn   *pgx.Conn
	epoch  Epoch
	closed bool
}

// AcquireWorkerSession reserves a new epoch only after the migration contract
// is open. Acquisition never sets healthy_until or enables batch admission.
// The caller must prove old-process isolation and session affinity before use.
func AcquireWorkerSession(ctx context.Context, pool *pgxpool.Pool, mode SessionMode) (*WorkerSession, error) {
	return acquireSession(ctx, pool, mode, 0, ExecutionPolicy{})
}

// RecoverWorkerSession is only for a retired, previously healthy generation.
// A different owner, policy, maintenance window or unresolved send fences it.
func RecoverWorkerSession(ctx context.Context, pool *pgxpool.Pool, mode SessionMode, previous int64, policy ExecutionPolicy) (*WorkerSession, error) {
	if previous <= 0 || !policy.valid() {
		return nil, ErrWorkerPolicyStale
	}
	return acquireSession(ctx, pool, mode, previous, policy)
}

func acquireSession(ctx context.Context, pool *pgxpool.Pool, mode SessionMode, previous int64, policy ExecutionPolicy) (*WorkerSession, error) {
	if mode != SessionDirect && mode != SessionVerified {
		return nil, ErrSessionMode
	}
	if pool == nil {
		return nil, ErrWorkerContractClosed
	}
	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire dedicated copy worker connection: %w", err)
	}
	conn := pooled.Hijack()
	success := false
	defer func() {
		if !success {
			closeWorkerConnection(conn)
		}
	}()
	id, err := TryWorkerLock(ctx, conn)
	if err != nil {
		return nil, err
	}
	var number int64
	query := `UPDATE app.meli_copy_worker_epoch
 SET epoch=epoch+1,holder_pid=$1,holder_backend_start=$2,
 mode='off',healthy_until=NULL
 WHERE singleton AND NOT maintenance AND contract_version=$3`
	args := []any{id.PID, id.BackendStart, WorkerContractVersion}
	if previous > 0 {
		query += ` AND epoch=$4 AND policy_version=$5 AND policy_digest=$6 AND mode=$7
 AND pending_attempt_id IS NULL AND pending_epoch IS NULL AND pending_lane IS NULL
 AND pending_task_id IS NULL AND pending_started_at IS NULL`
		args = append(args, previous, policy.Version, policy.Digest, policy.Mode)
	}
	err = conn.QueryRow(ctx, query+" RETURNING epoch", args...).Scan(&number)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrWorkerContractClosed
	}
	if err != nil {
		return nil, fmt.Errorf("reserve copy worker epoch: %w", err)
	}
	if err := VerifyWorkerLock(ctx, conn, id); err != nil {
		return nil, err
	}
	success = true
	return &WorkerSession{conn: conn, epoch: Epoch{Number: number, Identity: id}}, nil
}

func closeWorkerConnection(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = conn.Close(ctx)
}

func (s *WorkerSession) Epoch() Epoch {
	return s.epoch
}

// Verify is monotonic fail-closed. On any uncertain lock observation the
// session is retired; subsequent successful probes cannot revive it. The
// orchestrator must cancel all lanes and isolate in-flight requests separately.
func (s *WorkerSession) Verify(ctx context.Context) error {
	return s.VerifyWithRetirement(ctx, nil)
}

// VerifyWithRetirement notifies the orchestrator immediately on an uncertain
// lock observation, before a potentially slow physical connection close.
// retire must be nonblocking and must not call methods on this session.
func (s *WorkerSession) VerifyWithRetirement(ctx context.Context, retire func(error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		if retire != nil {
			retire(ErrWorkerLockLost)
		}
		return ErrWorkerLockLost
	}
	if err := VerifyWorkerLock(ctx, s.conn, s.epoch.Identity); err != nil {
		s.closed = true
		if retire != nil {
			retire(err)
		}
		closeWorkerConnection(s.conn)
		return err
	}
	return nil
}

// Close retires this reservation. The caller must stop and join all in-flight
// work before closing. An expired or closed session must never be reused.
func (s *WorkerSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	closeWorkerConnection(s.conn)
}

// LockEpoch takes the common first lock in the transaction order. It verifies
// the immutable captured epoch, contract and current holder's live session lock.
// Keep the transaction short, roll back on any error, and never span network
// operations. No caller may substitute the currently observed epoch for its own.
// Policy, readiness, pending-slot and task-lease checks are additional fences.
func LockEpoch(ctx context.Context, tx pgx.Tx, expected Epoch) error {
	return lockEpoch(ctx, tx, expected, false)
}

// LockEpochExclusive takes the same first lock in exclusive mode from the
// outset. Never upgrade a shared runtime lock while holding store/task locks.
func LockEpochExclusive(ctx context.Context, tx pgx.Tx, expected Epoch) error {
	return lockEpoch(ctx, tx, expected, true)
}

func lockEpoch(ctx context.Context, tx pgx.Tx, expected Epoch, exclusive bool) error {
	if expected.Number <= 0 || expected.Identity.PID <= 0 || expected.Identity.BackendStart.IsZero() {
		return ErrWorkerEpochStale
	}
	var matched bool
	lockClause := " FOR SHARE"
	if exclusive {
		lockClause = " FOR UPDATE"
	}
	err := tx.QueryRow(ctx, `SELECT epoch=$1 AND holder_pid IS NOT DISTINCT FROM $2::integer
 AND holder_backend_start IS NOT DISTINCT FROM $3::timestamptz
 AND NOT maintenance AND contract_version=$4
 FROM app.meli_copy_worker_epoch WHERE singleton`+lockClause,
		expected.Number, expected.Identity.PID, expected.Identity.BackendStart, WorkerContractVersion).Scan(&matched)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrWorkerEpochStale
	}
	if err != nil {
		return fmt.Errorf("lock copy worker epoch: %w", err)
	}
	if !matched {
		return ErrWorkerEpochStale
	}
	// Check after taking the row lock. Takeover must update that same row, so
	// an old transaction cannot commit after a new epoch has been published.
	var held bool
	err = tx.QueryRow(ctx, `SELECT EXISTS (
 SELECT 1 FROM pg_stat_activity a JOIN pg_locks l ON l.pid=a.pid
 WHERE a.pid=$1 AND a.backend_start=$2 AND a.datid=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND l.locktype='advisory' AND l.granted AND l.mode='ExclusiveLock'
 AND l.database=a.datid
 AND l.classid=(($3::bigint >> 32) & 4294967295)::oid
 AND l.objid=($3::bigint & 4294967295)::oid AND l.objsubid=1
 )`, expected.Identity.PID, expected.Identity.BackendStart, WorkerLockKey).Scan(&held)
	if err != nil {
		return fmt.Errorf("verify copy worker epoch holder: %w", err)
	}
	if !held {
		return ErrWorkerLockLost
	}
	return nil
}
