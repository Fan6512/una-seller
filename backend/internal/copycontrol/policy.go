package copycontrol

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrWorkerPolicyStale = errors.New("copy worker policy or health is no longer current")

var policyDigestPattern = regexp.MustCompile("^[0-9a-f]{64}$")

// ExecutionPolicy is the immutable version/digest/mode captured by an
// initialized worker. It is a fence, not a substitute for store authorization.
type ExecutionPolicy struct {
	Version int64
	Digest  string
	Mode    string
}

func (p ExecutionPolicy) valid() bool {
	return p.Version > 0 && policyDigestPattern.MatchString(p.Digest) &&
		(p.Mode == "on" || p.Mode == "drain")
}

// LockExecution checks the runtime row before any business locks. A permit
// transaction must take the exclusive lock from the outset.
func LockExecution(ctx context.Context, tx pgx.Tx, epoch Epoch, policy ExecutionPolicy, exclusive bool) error {
	if err := lockEpoch(ctx, tx, epoch, exclusive); err != nil {
		return err
	}
	return checkExecutionPolicy(ctx, tx, policy)
}

func checkExecutionPolicy(ctx context.Context, tx pgx.Tx, policy ExecutionPolicy) error {
	if !policy.valid() {
		return ErrWorkerPolicyStale
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT COALESCE(policy_version=$1 AND policy_digest=$2
 AND mode=$3 AND healthy_until>clock_timestamp(),false)
 FROM app.meli_copy_worker_epoch WHERE singleton`,
		policy.Version, policy.Digest, policy.Mode).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrWorkerPolicyStale
	}
	return nil
}

// InstallPolicyVersion publishes the exact configured policy version/digest
// under the already-held exclusive worker session lock. Deployment config is
// authoritative, but the runtime row stays monotonic: a stale version or a
// digest change without the next version is rejected. It never changes mode,
// health or the worker epoch.
func (s *WorkerSession) InstallPolicyVersion(ctx context.Context, version int64, digest string) error {
	if version <= 0 || !policyDigestPattern.MatchString(digest) {
		return ErrWorkerPolicyStale
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrWorkerLockLost
	}
	if err := VerifyWorkerLock(ctx, s.conn, s.epoch.Identity); err != nil {
		s.closed = true
		closeWorkerConnection(s.conn)
		return err
	}
	var currentVersion int64
	var currentDigest string
	err := s.conn.QueryRow(ctx, `SELECT policy_version,policy_digest FROM app.meli_copy_worker_epoch WHERE singleton`).Scan(&currentVersion, &currentDigest)
	if err != nil {
		return err
	}
	if currentVersion == version {
		if currentDigest != digest {
			return ErrWorkerPolicyStale
		}
		return nil
	}
	if version != currentVersion+1 {
		return ErrWorkerPolicyStale
	}
	tag, err := s.conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET policy_version=$1,policy_digest=$2
 WHERE singleton AND epoch=$3 AND holder_pid=$4 AND holder_backend_start=$5
 AND NOT maintenance AND contract_version=$6
 AND policy_version=$7 AND policy_digest=$8 AND mode='off' AND healthy_until IS NULL
 AND pending_attempt_id IS NULL`,
		version, digest, s.epoch.Number, s.epoch.Identity.PID, s.epoch.Identity.BackendStart,
		WorkerContractVersion, currentVersion, currentDigest)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrWorkerPolicyStale
	}
	return nil
}

// PublishHealth is an isolation primitive for a caller that has already
// established lane readiness. It cannot change mode or policy, cannot extend
// the lease beyond 15 seconds, and an expired heartbeat cannot be resurrected
// by renewal. The orchestrator must retire the entire run on any error.
// Initial publication is separate from renewal; it is allowed only on a
// never-published (NULL health) runtime row under its captured epoch.
func (s *WorkerSession) PublishHealth(ctx context.Context, policy ExecutionPolicy, ttl time.Duration, initial bool) error {
	return s.PublishHealthWithRetirement(ctx, policy, ttl, initial, nil)
}

// PublishHealthWithRetirement notifies the root before a possibly slow close.
func (s *WorkerSession) PublishHealthWithRetirement(ctx context.Context, policy ExecutionPolicy, ttl time.Duration, initial bool, retire func(error)) error {
	if !policy.valid() || ttl < time.Millisecond || ttl > 15*time.Second {
		return ErrWorkerPolicyStale
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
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
	tag, err := s.conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET healthy_until=clock_timestamp()+$7::bigint*interval '1 millisecond'
 WHERE singleton AND epoch=$1 AND holder_pid=$2 AND holder_backend_start=$3
 AND NOT maintenance AND contract_version=$4
 AND policy_version=$5 AND policy_digest=$6 AND mode=$8
 AND (($9::boolean AND healthy_until IS NULL)
      OR (NOT $9::boolean AND healthy_until>clock_timestamp()))`,
		s.epoch.Number, s.epoch.Identity.PID, s.epoch.Identity.BackendStart,
		WorkerContractVersion, policy.Version, policy.Digest, ttl.Milliseconds(), policy.Mode, initial)
	if err != nil || tag.RowsAffected() != 1 {
		s.closed = true
		if err == nil {
			err = ErrWorkerPolicyStale
		}
		if retire != nil {
			retire(err)
		}
		closeWorkerConnection(s.conn)
		return err
	}
	return nil
}

// StartPolicyHealth publishes the first readiness lease for the explicitly
// armed, isolated runtime. The captured policy must have been independently
// installed before acquisition; no policy is inferred from the runtime row.
// Refuse unresolved prior sends. Production configuration never calls this.
func (s *WorkerSession) StartPolicyHealth(ctx context.Context, policy ExecutionPolicy, ttl time.Duration) error {
	if !policy.valid() || ttl < time.Millisecond || ttl > 15*time.Second {
		return ErrWorkerPolicyStale
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrWorkerLockLost
	}
	if err := VerifyWorkerLock(ctx, s.conn, s.epoch.Identity); err != nil {
		s.closed = true
		closeWorkerConnection(s.conn)
		return err
	}
	tag, err := s.conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch
 SET mode=$7,healthy_until=clock_timestamp()+$8::bigint*interval '1 millisecond'
 WHERE singleton AND epoch=$1 AND holder_pid=$2 AND holder_backend_start=$3
 AND NOT maintenance AND contract_version=$4 AND policy_version=$5 AND policy_digest=$6
 AND mode='off' AND healthy_until IS NULL AND pending_attempt_id IS NULL`,
		s.epoch.Number, s.epoch.Identity.PID, s.epoch.Identity.BackendStart,
		WorkerContractVersion, policy.Version, policy.Digest, policy.Mode, ttl.Milliseconds())
	if err != nil || tag.RowsAffected() != 1 {
		s.closed = true
		closeWorkerConnection(s.conn)
		if err != nil {
			return err
		}
		return ErrWorkerPolicyStale
	}
	return nil
}

// LockExecutionCleanup allows the explicitly bounded local settlement
// transaction to use a still-live epoch and unchanged policy after readiness
// withdrawal. The caller MUST validate the exact unexpired task lease.
// It is not a claim, admission or send-permit function.
func LockExecutionCleanup(ctx context.Context, tx pgx.Tx, epoch Epoch, policy ExecutionPolicy) error {
	if err := LockEpoch(ctx, tx, epoch); err != nil {
		return err
	}
	if !policy.valid() {
		return ErrWorkerPolicyStale
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT policy_version=$1 AND policy_digest=$2 AND mode=$3
 FROM app.meli_copy_worker_epoch WHERE singleton`, policy.Version, policy.Digest, policy.Mode).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrWorkerPolicyStale
	}
	return nil
}

// WithdrawPolicyHealth stops new admission without extending a task lease.
// Never clear another policy's or epoch's health.
func (s *WorkerSession) WithdrawPolicyHealth(ctx context.Context, policy ExecutionPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrWorkerLockLost
	}
	if err := VerifyWorkerLock(ctx, s.conn, s.epoch.Identity); err != nil {
		return err
	}
	tag, err := s.conn.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET healthy_until=NULL
 WHERE singleton AND epoch=$1 AND holder_pid=$2 AND holder_backend_start=$3
 AND policy_version=$4 AND policy_digest=$5 AND mode=$6 AND NOT maintenance AND contract_version=$7`,
		s.epoch.Number, s.epoch.Identity.PID, s.epoch.Identity.BackendStart,
		policy.Version, policy.Digest, policy.Mode, WorkerContractVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrWorkerPolicyStale
	}
	return nil
}
