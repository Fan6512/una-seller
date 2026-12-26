package notifications

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Stage-2 isolated candidate implementation. It is deliberately not wired to
// the live Receiver, Worker, Replay, Discovery or Compensation paths and its
// DDL is not registered as a production migration while #283 owns 0048.
// Production roles, writer permissions and the global resource sign-off are
// separate B1B gates.

const (
	b1bGlobalLimit           = 20000
	b1bLeaseDuration         = 45 * time.Second
	b1bOfficialRetention     = 7 * 24 * time.Hour
	b1bCompensationRetention = 2 * time.Hour
	b1bDeadRetention         = 30 * 24 * time.Hour
	b1bProofRetention        = 30 * 24 * time.Hour
	b1bMaxAttempts           = 8

	// One proof row is the metering unit. A claim round can write one claim
	// credential and one outcome credential (finish/retry/terminal), so a
	// normal claim reserves 2 units before obtaining a lease.
	b1bProofRowUnits        = 1
	b1bClaimProofUnits      = 1
	b1bOutcomeProofUnits    = 1
	b1bClaimReserveUnits    = b1bClaimProofUnits + b1bOutcomeProofUnits
	b1bRecoveryReserveUnits = 1 // terminal/recovery guarantee for each active job

	// C_min is the smallest additional proof space needed by one legal
	// recovery operation. A recovery that changes state consumes the claim's
	// already reserved outcome unit (or the job's recovery reserve) and writes
	// one recovery proof. An unknown claim with no committed proof still needs
	// one durable recovery result row, which is the actual worst path for
	// unreserved writes. Therefore C_min = 1 row, not the #287 fixture value.
	b1bCMinUnits = b1bProofRowUnits

	b1bAdvisoryNamespace = 132500
	b1bRankWriter        = 0
	b1bRankOperation     = 1
	b1bRankResource      = 3
)

var (
	ErrB1BNoBucket          = errors.New("B1B active capacity bucket missing")
	ErrB1BProofCapacity     = fmt.Errorf("%w: B1B proof budget exhausted", ErrCapacity)
	ErrB1BBucketState       = errors.New("B1B bucket state does not allow this operation")
	ErrB1BVersionConflict   = errors.New("B1B bucket allocation version conflict")
	ErrB1BRetentionConflict = errors.New("B1B cross-retention receipt identity conflict")
	ErrB1BLeaseLost         = fmt.Errorf("B1B lease lost: %w", errLeaseLost)
	ErrB1BStaleGeneration   = errors.New("B1B job generation changed")
	ErrB1BAuthChanged       = errors.New("B1B authorization revision changed")
	ErrB1BReconcileRequired = errors.New("B1B reconciliation mismatch blocks unsafe operation")
	ErrB1BNoEligibleJob     = errors.New("B1B no eligible job")
	ErrB1BInvalidSource     = errors.New("B1B invalid receipt source")
	ErrB1BProofUnresolved   = errors.New("B1B unresolved proof cannot be removed")
	ErrB1BOperationConflict = errors.New("B1B operation identity conflict")
	ErrB1BRecoveryFenceBusy = errors.New("B1B recovery writer fence busy")
	ErrB1BInvalidInput      = errors.New("B1B invalid input")
	ErrB1BProofExpired      = errors.New("B1B proof evidence expired or outside retention window")
)

type b1bBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

type B1BCommitState string

const (
	B1BCommitted         B1BCommitState = "COMMITTED"
	B1BConfirmedRollback B1BCommitState = "CONFIRMED_ROLLBACK"
	B1BCommitUnknown     B1BCommitState = "COMMIT_UNKNOWN"
)

type B1BExecution struct {
	State B1BCommitState
	Err   error
}

func b1bRun(ctx context.Context, db b1bBeginner, fn func(pgx.Tx) error) B1BExecution {
	d1TraceStage(ctx, "pool_wait")
	tx, err := db.Begin(ctx)
	if err != nil {
		d1TraceStage(ctx, "begin_error")
		return B1BExecution{State: B1BConfirmedRollback, Err: err}
	}
	d1TraceStage(ctx, "tx_begin")
	err = fn(tx)
	if err == nil {
		// Do not send COMMIT with a deadline already exhausted. The transaction
		// is still ours to roll back; only its confirmed rollback is retryable.
		err = ctx.Err()
	}
	if err != nil {
		rbCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if rbErr := tx.Rollback(rbCtx); rbErr != nil {
			d1TraceState(ctx, "rollback_unknown")
			return B1BExecution{State: B1BCommitUnknown, Err: errors.Join(err, rbErr)}
		}
		d1TraceState(ctx, "rollback")
		return B1BExecution{State: B1BConfirmedRollback, Err: err}
	}
	if err := tx.Commit(ctx); err != nil {
		if b1bCommitRejected(err) {
			d1TraceState(ctx, "commit_rejected")
			return B1BExecution{State: B1BConfirmedRollback, Err: err}
		}
		// A lost response, cancelled COMMIT, or server-reported unknown
		// outcome cannot prove rollback. Preserve the original operation.
		d1TraceState(ctx, "commit_unknown")
		return B1BExecution{State: B1BCommitUnknown, Err: err}
	}
	d1TraceState(ctx, "commit_ok")
	return B1BExecution{State: B1BCommitted}
}

// COMMIT may return a PostgreSQL error that does not establish the result
// (e.g. 40003 statement_completion_unknown or a fatal connection failure).
// Only an explicit rollback outcome or a known transaction-aborting server
// rejection can authorize the confirmed-rollback path. All others need proof.
func b1bCommitRejected(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return true
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	severity := pgErr.SeverityUnlocalized
	if severity == "" {
		severity = pgErr.Severity
	}
	if severity != "ERROR" {
		return false
	}
	return pgErr.Code == "40001" || pgErr.Code == "40P01" || strings.HasPrefix(pgErr.Code, "23")
}

func b1bHashKey(s string) int32 {
	h := uint32(2166136261)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return int32(h)
}

func b1bLock(ctx context.Context, tx pgx.Tx, rank int, key string, mode string) (bool, error) {
	d1TraceStage(ctx, fmt.Sprintf("lock:%d", rank))
	keyHash := b1bHashKey(key)
	switch mode {
	case "shared":
		_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1::int,$2::int)`, b1bAdvisoryNamespace+rank, keyHash)
		return true, err
	case "exclusive":
		_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int,$2::int)`, b1bAdvisoryNamespace+rank, keyHash)
		return true, err
	case "try":
		var ok bool
		err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1::int,$2::int)`, b1bAdvisoryNamespace+rank, keyHash).Scan(&ok)
		return ok, err
	default:
		return false, fmt.Errorf("invalid lock mode %q", mode)
	}
}

func b1bLockWriter(ctx context.Context, tx pgx.Tx) error {
	_, err := b1bLock(ctx, tx, b1bRankWriter, "wh-perf-v131-writer", "shared")
	return err
}

func b1bLockOperation(ctx context.Context, tx pgx.Tx, opID string) error {
	_, err := b1bLock(ctx, tx, b1bRankOperation, "op:"+opID, "exclusive")
	return err
}

// Verification of absence must exclude every writer, including one that has
// started a transaction but has not yet taken its operation lock. Normal
// writers hold the writer fence in SHARE mode, so a try-exclusive acquisition
// proves no writer is in flight.
func b1bLockWriterExclusiveTry(ctx context.Context, tx pgx.Tx) (bool, error) {
	return b1bLock(ctx, tx, b1bRankWriter, "wh-perf-v131-writer", "try")
}

func b1bProofLive(ctx context.Context, tx pgx.Tx, expiresAt time.Time) (bool, error) {
	var live bool
	err := tx.QueryRow(ctx, `SELECT $1::timestamptz > clock_timestamp()`, expiresAt).Scan(&live)
	return live, err
}

// A missing proof is meaningful for absence/recovery only when the caller's
// operation started inside the evidence retention window.
func b1bOpWindowOK(ctx context.Context, tx pgx.Tx, startedAt time.Time, retention time.Duration) (bool, error) {
	if startedAt.IsZero() {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT $1::timestamptz <= clock_timestamp() + interval '5 minutes'
		AND clock_timestamp() <= $1::timestamptz + make_interval(secs => $2::double precision)`,
		startedAt, retention.Seconds()).Scan(&ok)
	return ok, err
}

type B1BScope struct {
	StoreID, OwnerID, ParentID, ChildID, ApplicationID string
}

func b1bValidateScope(s B1BScope) error {
	if !b1bValidUUID(s.StoreID) || !b1bValidUUID(s.OwnerID) || s.ParentID == "" ||
		s.ChildID == "" || !idPattern.MatchString(s.ApplicationID) {
		return ErrB1BInvalidInput
	}
	return nil
}

func b1bValidUUID(s string) bool {
	var u pgtype.UUID
	return u.Scan(s) == nil && u.Valid
}

func b1bValidSource(source string) bool {
	switch source {
	case "webhook", "compensation", "missed_feed":
		return true
	}
	return false
}

type b1bBucket struct {
	ID, Epoch, StoreID, OwnerID, AppID, Status string
	AllocationVersion                          int64
	OfficialLimit, CompensationLimit           int
	ActiveLimit, Envelope, ProofLimit          int
	OfficialUsed, CompensationUsed             int
	ActiveUsed, DeadUsed                       int
	ProofUsed, ProofNormal, ProofRecovery      int
}

const b1bBucketColumns = `id::text,epoch::text,store_id::text,owner_user_id::text,
	application_id,status,allocation_version,official_limit,compensation_limit,
	active_limit,envelope,proof_limit,official_used,compensation_used,active_used,
	dead_used,proof_used,proof_normal_reserved,proof_recovery_reserved`

func b1bScanBucket(row pgx.Row) (b1bBucket, error) {
	var b b1bBucket
	err := row.Scan(&b.ID, &b.Epoch, &b.StoreID, &b.OwnerID, &b.AppID, &b.Status,
		&b.AllocationVersion, &b.OfficialLimit, &b.CompensationLimit,
		&b.ActiveLimit, &b.Envelope, &b.ProofLimit, &b.OfficialUsed, &b.CompensationUsed,
		&b.ActiveUsed, &b.DeadUsed, &b.ProofUsed, &b.ProofNormal, &b.ProofRecovery)
	return b, err
}

func b1bGetBucket(ctx context.Context, tx pgx.Tx, bucketID string) (b1bBucket, error) {
	return b1bScanBucket(tx.QueryRow(ctx, `SELECT `+b1bBucketColumns+` FROM app.wh_b1b_bucket WHERE id=$1`, bucketID))
}

func b1bLockBucket(ctx context.Context, tx pgx.Tx, bucketID string) (b1bBucket, error) {
	return b1bScanBucket(tx.QueryRow(ctx, `SELECT `+b1bBucketColumns+` FROM app.wh_b1b_bucket WHERE id=$1 FOR UPDATE`, bucketID))
}

func b1bLockStoreShared(ctx context.Context, tx pgx.Tx, storeID, ownerID string) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM app.meli_store_connections
		WHERE id=$1 AND owner_user_id=$2 FOR SHARE`, storeID, ownerID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrScope
	}
	return err
}

func b1bStoreReady(ctx context.Context, tx pgx.Tx, scope B1BScope, expectedAuth int64) (int64, bool, error) {
	var auth int64
	var ready bool
	err := tx.QueryRow(ctx, `SELECT wh_b1b_auth_revision,
		(status='connected' AND marketplaces_status='verified' AND seller_id=$3
		 AND ($4=$3 OR EXISTS (SELECT 1 FROM jsonb_array_elements(marketplaces) m(value)
		   WHERE m.value->>'user_id'=$4)))
		FROM app.meli_store_connections WHERE id=$1 AND owner_user_id=$2`,
		scope.StoreID, scope.OwnerID, scope.ParentID, scope.ChildID).Scan(&auth, &ready)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, ErrScope
	}
	if err != nil {
		return 0, false, err
	}
	if !ready {
		return auth, false, ErrScopeUnavailable
	}
	if expectedAuth > 0 && auth != expectedAuth {
		return auth, false, ErrB1BAuthChanged
	}
	return auth, true, nil
}

// Candidate DDL: isolated contract only. It is applied by the isolated
// notification tests, never by migrations.Apply or production startup.
const b1bCandidateDDL = `
CREATE TABLE IF NOT EXISTS app.wh_b1b_global (
    resource_kind text PRIMARY KEY CHECK (resource_kind IN ('official','compensation','job')),
    global_limit integer NOT NULL CHECK (global_limit BETWEEN 0 AND 20000),
    allocated integer NOT NULL DEFAULT 0 CHECK (allocated >= 0),
    unallocated integer NOT NULL CHECK (unallocated >= 0),
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    CHECK (allocated + unallocated = global_limit)
);
INSERT INTO app.wh_b1b_global(resource_kind,global_limit,allocated,unallocated)
VALUES ('official',20000,0,20000),('compensation',20000,0,20000),('job',20000,0,20000)
ON CONFLICT (resource_kind) DO NOTHING;
CREATE TABLE IF NOT EXISTS app.wh_b1b_bucket (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    epoch uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    application_id text NOT NULL CHECK (application_id ~ '^[1-9][0-9]{0,29}$'),
    status text NOT NULL DEFAULT 'active' CHECK (status IN ('active','retired')),
    allocation_version bigint NOT NULL DEFAULT 1 CHECK (allocation_version >= 1),
    official_limit integer NOT NULL CHECK (official_limit BETWEEN 0 AND 20000),
    compensation_limit integer NOT NULL CHECK (compensation_limit BETWEEN 0 AND 20000),
    active_limit integer NOT NULL CHECK (active_limit BETWEEN 0 AND envelope),
    envelope integer NOT NULL CHECK (envelope BETWEEN 0 AND 20000),
    proof_limit integer NOT NULL CHECK (proof_limit BETWEEN 0 AND 20000),
    official_used integer NOT NULL DEFAULT 0,
    compensation_used integer NOT NULL DEFAULT 0,
    active_used integer NOT NULL DEFAULT 0,
    dead_used integer NOT NULL DEFAULT 0,
    proof_used integer NOT NULL DEFAULT 0,
    proof_normal_reserved integer NOT NULL DEFAULT 0,
    proof_recovery_reserved integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retired_at timestamptz,
    CONSTRAINT b1b_global_owner_scope FOREIGN KEY (store_id,owner_user_id)
        REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE RESTRICT,
    CONSTRAINT b1b_official_bound CHECK (official_used BETWEEN 0 AND official_limit),
    CONSTRAINT b1b_compensation_bound CHECK (compensation_used BETWEEN 0 AND compensation_limit),
    CONSTRAINT b1b_active_bound CHECK (active_used BETWEEN 0 AND active_limit),
    CONSTRAINT b1b_dead_bound CHECK (dead_used >= 0),
    CONSTRAINT b1b_envelope_bound CHECK (active_used + dead_used <= envelope),
    CONSTRAINT b1b_proof_counters_nonnegative CHECK (proof_used >= 0 AND proof_normal_reserved >= 0 AND proof_recovery_reserved >= 0),
    CONSTRAINT b1b_proof_budget_bound CHECK (proof_used + proof_normal_reserved + proof_recovery_reserved <= proof_limit),
    CONSTRAINT b1b_retired_zero CHECK (status='active' OR (
        official_used=0 AND compensation_used=0 AND active_used=0 AND dead_used=0 AND
        proof_used=0 AND proof_normal_reserved=0 AND proof_recovery_reserved=0 AND
        official_limit=0 AND compensation_limit=0 AND active_limit=0 AND envelope=0 AND
        proof_limit=0 AND retired_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS wh_b1b_bucket_active_scope
    ON app.wh_b1b_bucket(store_id,owner_user_id,application_id) WHERE status='active';
CREATE TABLE IF NOT EXISTS app.wh_b1b_bucket_version (
    bucket_id uuid NOT NULL REFERENCES app.wh_b1b_bucket(id) ON DELETE RESTRICT,
    version bigint NOT NULL CHECK (version >= 1),
    state text NOT NULL CHECK (state IN ('active','retired')),
    official_limit integer NOT NULL CHECK (official_limit BETWEEN 0 AND 20000),
    compensation_limit integer NOT NULL CHECK (compensation_limit BETWEEN 0 AND 20000),
    active_limit integer NOT NULL CHECK (active_limit BETWEEN 0 AND envelope),
    envelope integer NOT NULL CHECK (envelope BETWEEN 0 AND 20000),
    proof_limit integer NOT NULL CHECK (proof_limit BETWEEN 0 AND 20000),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (bucket_id,version)
);
CREATE TABLE IF NOT EXISTS app.wh_b1b_proof (
    operation_id uuid PRIMARY KEY,
    original_operation_id uuid,
    kind text NOT NULL CHECK (kind IN ('claim','finish','retry','repair','recovery','admission')),
    result text NOT NULL CHECK (length(result) BETWEEN 1 AND 64),
    bucket_id uuid NOT NULL REFERENCES app.wh_b1b_bucket(id) ON DELETE RESTRICT,
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    application_id text NOT NULL,
    parent_seller_id text,
    notification_user_id text,
    topic text,
    resource_id text,
    job_id uuid,
    job_generation bigint,
    lease_token uuid,
    lease_until timestamptz,
    event_key text CHECK (event_key IS NULL OR length(event_key)=64),
    source text CHECK (source IS NULL OR source IN ('webhook','compensation','missed_feed')),
    resolved boolean NOT NULL DEFAULT false,
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    CHECK (expires_at > recorded_at)
);
-- Upgrade the stage-2 candidate table in place, preserving existing proofs.
ALTER TABLE app.wh_b1b_proof
    ADD COLUMN IF NOT EXISTS event_key text CHECK (event_key IS NULL OR length(event_key)=64),
    ADD COLUMN IF NOT EXISTS source text CHECK (source IS NULL OR source IN ('webhook','compensation','missed_feed'));
ALTER TABLE app.wh_b1b_proof DROP CONSTRAINT IF EXISTS wh_b1b_proof_kind_check;
ALTER TABLE app.wh_b1b_proof ADD CONSTRAINT wh_b1b_proof_kind_check
    CHECK (kind IN ('claim','finish','retry','repair','recovery','admission'));
CREATE INDEX IF NOT EXISTS wh_b1b_proof_bucket_idx ON app.wh_b1b_proof(bucket_id);
CREATE INDEX IF NOT EXISTS wh_b1b_proof_expiry_idx ON app.wh_b1b_proof(resolved,expires_at);
ALTER TABLE app.meli_notification_inbox
    ADD COLUMN IF NOT EXISTS wh_b1b_bucket_id uuid REFERENCES app.wh_b1b_bucket(id) ON DELETE RESTRICT;
ALTER TABLE app.meli_notification_jobs
    ADD COLUMN IF NOT EXISTS wh_b1b_bucket_id uuid REFERENCES app.wh_b1b_bucket(id) ON DELETE RESTRICT,
    ADD COLUMN IF NOT EXISTS wh_b1b_auth_revision bigint CHECK (wh_b1b_auth_revision IS NULL OR wh_b1b_auth_revision > 0);
ALTER TABLE app.meli_order_discovery
    ADD COLUMN IF NOT EXISTS wh_d1_auth_revision bigint CHECK (wh_d1_auth_revision IS NULL OR wh_d1_auth_revision > 0);
ALTER TABLE app.meli_store_connections
    ADD COLUMN IF NOT EXISTS wh_b1b_auth_revision bigint NOT NULL DEFAULT 1
        CHECK (wh_b1b_auth_revision > 0);

-- D2 stage-3 isolated control-plane tables. The intent row is the single
-- bounded per-application background control record (no unbounded history).
CREATE TABLE IF NOT EXISTS app.wh_b1b_app_config (
    application_id text PRIMARY KEY CHECK (application_id ~ '^[1-9][0-9]{0,29}$'),
    active_limit integer NOT NULL DEFAULT 32 CHECK (active_limit BETWEEN 1 AND 32),
    version bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE IF NOT EXISTS app.wh_b1b_intent (
    application_id text PRIMARY KEY CHECK (application_id ~ '^[1-9][0-9]{0,29}$'),
    epoch bigint NOT NULL DEFAULT 0 CHECK (epoch >= 0),
    token uuid,
    owner text NOT NULL DEFAULT '',
    operation text NOT NULL DEFAULT '',
    page_key text NOT NULL DEFAULT '',
    state text NOT NULL DEFAULT 'IDLE'
        CHECK (state IN ('IDLE','PENDING','EXECUTING','DONE','DEFER','EXPIRED')),
    config_version bigint NOT NULL DEFAULT 0 CHECK (config_version >= 0),
    created_at timestamptz,
    deadline timestamptz,
    next_eligible_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (state IN ('IDLE','DONE','DEFER','EXPIRED') OR (token IS NOT NULL AND created_at IS NOT NULL AND deadline IS NOT NULL)),
    CHECK (created_at IS NULL OR deadline IS NULL OR deadline > created_at)
);
-- Candidate-only eligibility hints. Serialize changes with the per-app
-- intent row; never update this table from realtime admission.
CREATE TABLE IF NOT EXISTS app.wh_b1b_intent_waiter (
    application_id text NOT NULL REFERENCES app.wh_b1b_app_config(application_id) ON DELETE RESTRICT,
    owner text NOT NULL CHECK (owner IN ('replay','discovery','compensation')),
    operation text NOT NULL CHECK (length(operation) BETWEEN 1 AND 256),
    page_key text NOT NULL CHECK (length(page_key) BETWEEN 1 AND 512),
    eligible_since timestamptz NOT NULL,
    observed_until timestamptz NOT NULL,
    config_version bigint NOT NULL CHECK (config_version >= 1),
    PRIMARY KEY(application_id,owner,operation),
    CHECK (observed_until > eligible_since)
);
CREATE INDEX IF NOT EXISTS wh_b1b_intent_waiter_order
    ON app.wh_b1b_intent_waiter(application_id,eligible_since,owner COLLATE "C",operation COLLATE "C");
ALTER TABLE app.wh_b1b_intent_waiter ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.wh_b1b_intent_waiter FROM PUBLIC;
ALTER TABLE app.wh_b1b_app_config ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.wh_b1b_intent ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.wh_b1b_app_config, app.wh_b1b_intent FROM PUBLIC;

-- Authorization generation advances atomically with any authority-field
-- change, including updates performed by an old program that does not know
-- the revision column. A candidate auth writer may supply an explicit higher
-- revision (same-value reconnect) without double incrementing.
CREATE OR REPLACE FUNCTION app.wh_b1b_auth_revision_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.wh_b1b_auth_revision < OLD.wh_b1b_auth_revision THEN
        RAISE EXCEPTION 'B1B authorization revision must not decrease' USING ERRCODE='23514';
    END IF;
    IF NEW.wh_b1b_auth_revision = OLD.wh_b1b_auth_revision AND
       (OLD.status,OLD.marketplaces_status,OLD.marketplaces,OLD.seller_id,OLD.owner_user_id)
       IS DISTINCT FROM (NEW.status,NEW.marketplaces_status,NEW.marketplaces,NEW.seller_id,NEW.owner_user_id) THEN
        NEW.wh_b1b_auth_revision := OLD.wh_b1b_auth_revision + 1;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS wh_b1b_auth_revision_guard ON app.meli_store_connections;
CREATE TRIGGER wh_b1b_auth_revision_guard BEFORE UPDATE ON app.meli_store_connections
    FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_auth_revision_guard();

CREATE OR REPLACE FUNCTION app.wh_b1b_assert_global() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE o bigint; c bigint; j bigint; go_ bigint; gc bigint; gj bigint;
BEGIN
    SELECT COALESCE(sum(official_limit),0), COALESCE(sum(compensation_limit),0), COALESCE(sum(envelope),0)
      INTO o,c,j FROM app.wh_b1b_bucket;
    SELECT COALESCE((SELECT allocated FROM app.wh_b1b_global WHERE resource_kind='official'),0),
           COALESCE((SELECT allocated FROM app.wh_b1b_global WHERE resource_kind='compensation'),0),
           COALESCE((SELECT allocated FROM app.wh_b1b_global WHERE resource_kind='job'),0)
      INTO go_,gc,gj;
    IF o<>go_ OR c<>gc OR j<>gj THEN
        RAISE EXCEPTION 'B1B global allocation mismatch o=% c=% j=%', o,c,j USING ERRCODE='23514';
    END IF;
    IF o+c > 20000 OR j > 20000 THEN
        RAISE EXCEPTION 'B1B global capacity envelope exceeded' USING ERRCODE='23514';
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION app.wh_b1b_protect_bucket() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        RAISE EXCEPTION 'B1B bucket identity cannot be deleted' USING ERRCODE='23514';
    END IF;
    IF NEW.id<>OLD.id OR NEW.epoch<>OLD.epoch OR NEW.store_id<>OLD.store_id
       OR NEW.owner_user_id<>OLD.owner_user_id OR NEW.application_id<>OLD.application_id
       OR NEW.created_at<>OLD.created_at THEN
        RAISE EXCEPTION 'B1B bucket identity is immutable' USING ERRCODE='23514';
    END IF;
    IF OLD.status='retired' THEN
        RAISE EXCEPTION 'B1B retired bucket is immutable' USING ERRCODE='23514';
    END IF;
    IF NEW.official_limit<>OLD.official_limit OR NEW.compensation_limit<>OLD.compensation_limit
       OR NEW.active_limit<>OLD.active_limit OR NEW.envelope<>OLD.envelope
       OR NEW.proof_limit<>OLD.proof_limit OR NEW.status<>OLD.status THEN
        IF NEW.allocation_version<>OLD.allocation_version+1 THEN
            RAISE EXCEPTION 'B1B bucket allocation change requires version CAS' USING ERRCODE='23514';
        END IF;
    ELSIF NEW.allocation_version<>OLD.allocation_version THEN
        RAISE EXCEPTION 'B1B bucket usage change cannot alter allocation version' USING ERRCODE='23514';
    END IF;
    IF NEW.status='retired' AND OLD.status<>'retired' AND NEW.retired_at IS NULL THEN
        RAISE EXCEPTION 'B1B retired bucket requires retired_at' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION app.wh_b1b_protect_version() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'B1B bucket version history is immutable' USING ERRCODE='23514';
END $$;

CREATE OR REPLACE FUNCTION app.wh_b1b_protect_proof() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN
        IF NOT OLD.resolved THEN
            RAISE EXCEPTION 'B1B unresolved proof cannot be removed' USING ERRCODE='23514';
        END IF;
        RETURN OLD;
    END IF;
    IF NEW.operation_id<>OLD.operation_id OR NEW.kind<>OLD.kind OR NEW.result<>OLD.result
       OR NEW.original_operation_id IS DISTINCT FROM OLD.original_operation_id
       OR NEW.bucket_id<>OLD.bucket_id OR NEW.store_id<>OLD.store_id OR NEW.owner_user_id<>OLD.owner_user_id
       OR NEW.application_id<>OLD.application_id
       OR NEW.parent_seller_id IS DISTINCT FROM OLD.parent_seller_id
       OR NEW.notification_user_id IS DISTINCT FROM OLD.notification_user_id
       OR NEW.topic IS DISTINCT FROM OLD.topic
       OR NEW.resource_id IS DISTINCT FROM OLD.resource_id
       OR NEW.job_id IS DISTINCT FROM OLD.job_id
       OR NEW.job_generation IS DISTINCT FROM OLD.job_generation
       OR NEW.lease_token IS DISTINCT FROM OLD.lease_token
       OR NEW.lease_until IS DISTINCT FROM OLD.lease_until
       OR NEW.event_key IS DISTINCT FROM OLD.event_key
       OR NEW.source IS DISTINCT FROM OLD.source
       OR NEW.recorded_at<>OLD.recorded_at OR NEW.expires_at<>OLD.expires_at THEN
        RAISE EXCEPTION 'B1B proof evidence is immutable' USING ERRCODE='23514';
    END IF;
    IF OLD.resolved OR NOT NEW.resolved THEN
        RAISE EXCEPTION 'B1B proof resolution is one-way' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS wh_b1b_protect_bucket ON app.wh_b1b_bucket;
CREATE TRIGGER wh_b1b_protect_bucket BEFORE UPDATE OR DELETE ON app.wh_b1b_bucket
    FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_protect_bucket();
DROP TRIGGER IF EXISTS wh_b1b_protect_version ON app.wh_b1b_bucket_version;
CREATE TRIGGER wh_b1b_protect_version BEFORE UPDATE OR DELETE ON app.wh_b1b_bucket_version
    FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_protect_version();
DROP TRIGGER IF EXISTS wh_b1b_protect_proof ON app.wh_b1b_proof;
CREATE TRIGGER wh_b1b_protect_proof BEFORE UPDATE OR DELETE ON app.wh_b1b_proof
    FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_protect_proof();
DROP TRIGGER IF EXISTS wh_b1b_global_guard ON app.wh_b1b_global;
CREATE CONSTRAINT TRIGGER wh_b1b_global_guard AFTER INSERT OR UPDATE OR DELETE ON app.wh_b1b_global
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_assert_global();
DROP TRIGGER IF EXISTS wh_b1b_bucket_global_guard ON app.wh_b1b_bucket;
CREATE CONSTRAINT TRIGGER wh_b1b_bucket_global_guard AFTER INSERT OR UPDATE OR DELETE ON app.wh_b1b_bucket
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_assert_global();
ALTER TABLE app.wh_b1b_global ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.wh_b1b_bucket ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.wh_b1b_bucket_version ENABLE ROW LEVEL SECURITY;
ALTER TABLE app.wh_b1b_proof ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.wh_b1b_global, app.wh_b1b_bucket, app.wh_b1b_bucket_version, app.wh_b1b_proof FROM PUBLIC;
`

func b1bApplyCandidate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, b1bCandidateDDL, pgx.QueryExecModeSimpleProtocol)
	return err
}

func (p B1BAllocator) Allocate(ctx context.Context, req B1BAllocateRequest) (B1BAllocateResult, error) {
	db := p.DB
	var out B1BAllocateResult
	exec := b1bRun(ctx, db, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if err := b1bValidateScope(req.Scope); err != nil {
			return err
		}
		if req.OfficialLimit < 0 || req.CompensationLimit < 0 || req.ActiveLimit < 0 ||
			req.Envelope < 0 || req.ProofLimit < 0 || req.ActiveLimit > req.Envelope ||
			req.OfficialLimit > b1bGlobalLimit || req.CompensationLimit > b1bGlobalLimit ||
			req.Envelope > b1bGlobalLimit || req.ProofLimit > b1bGlobalLimit {
			return ErrB1BInvalidInput
		}
		// Establish the parent scope (Rank 2) before the ledger (Rank 5c).
		if err := d1LockAliases(ctx, tx, []string{req.Scope.ParentID, req.Scope.ChildID}, d1LockShared); err != nil {
			return err
		}
		if err := b1bLockStoreShared(ctx, tx, req.Scope.StoreID, req.Scope.OwnerID); err != nil {
			return err
		}
		if _, _, err := b1bStoreReady(ctx, tx, req.Scope, 0); err != nil {
			return err
		}
		globals, err := b1bLockGlobals(ctx, tx)
		if err != nil {
			return err
		}
		if err := b1bApplyGlobalDelta(globals, req.OfficialLimit, req.CompensationLimit, req.Envelope); err != nil {
			return err
		}
		if err := b1bUpdateGlobals(ctx, tx, globals, req.OfficialLimit, req.CompensationLimit, req.Envelope); err != nil {
			return err
		}
		if err := b1bEnsureAppConfig(ctx, tx, req.Scope.ApplicationID); err != nil {
			return err
		}
		var bucketID, epoch string
		err = tx.QueryRow(ctx, `INSERT INTO app.wh_b1b_bucket
			(store_id,owner_user_id,application_id,official_limit,compensation_limit,active_limit,envelope,proof_limit)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8)
			RETURNING id::text,epoch::text`, req.Scope.StoreID, req.Scope.OwnerID, req.Scope.ApplicationID,
			req.OfficialLimit, req.CompensationLimit, req.ActiveLimit, req.Envelope, req.ProofLimit).Scan(&bucketID, &epoch)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_bucket_version
			(bucket_id,version,state,official_limit,compensation_limit,active_limit,envelope,proof_limit)
			VALUES($1,1,'active',$2,$3,$4,$5,$6)`, bucketID, req.OfficialLimit, req.CompensationLimit,
			req.ActiveLimit, req.Envelope, req.ProofLimit)
		if err != nil {
			return err
		}
		out.BucketID, out.Epoch = bucketID, epoch
		return nil
	})
	if exec.Err != nil {
		return out, exec.Err
	}
	return out, nil
}

type B1BAllocator struct{ DB *pgxpool.Pool }

type B1BAllocateRequest struct {
	Scope                                                               B1BScope
	OfficialLimit, CompensationLimit, ActiveLimit, Envelope, ProofLimit int
}

type B1BAllocateResult struct {
	BucketID, Epoch string
}

type b1bGlobal struct {
	Kind        string
	Limit       int
	Allocated   int
	Unallocated int
	Version     int64
}

func b1bLockGlobals(ctx context.Context, tx pgx.Tx) (map[string]b1bGlobal, error) {
	rows, err := tx.Query(ctx, `SELECT resource_kind,global_limit,allocated,unallocated,version
		FROM app.wh_b1b_global WHERE resource_kind IN ('official','compensation','job')
		ORDER BY resource_kind FOR UPDATE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]b1bGlobal, 3)
	for rows.Next() {
		var g b1bGlobal
		if err := rows.Scan(&g.Kind, &g.Limit, &g.Allocated, &g.Unallocated, &g.Version); err != nil {
			return nil, err
		}
		out[g.Kind] = g
	}
	if len(out) != 3 {
		return nil, errors.New("B1B global capacity rows missing")
	}
	return out, rows.Err()
}

func b1bApplyGlobalDelta(globals map[string]b1bGlobal, do, dc, dj int) error {
	no := globals["official"].Allocated + do
	nc := globals["compensation"].Allocated + dc
	nj := globals["job"].Allocated + dj
	if no < 0 || nc < 0 || nj < 0 ||
		no > globals["official"].Limit || nc > globals["compensation"].Limit ||
		nj > globals["job"].Limit || no+nc > b1bGlobalLimit || nj > b1bGlobalLimit {
		return fmt.Errorf("%w: B1B global capacity envelope", ErrCapacity)
	}
	return nil
}

func b1bUpdateGlobals(ctx context.Context, tx pgx.Tx, _ map[string]b1bGlobal, do, dc, dj int) error {
	for _, d := range []struct {
		kind  string
		delta int
	}{{"official", do}, {"compensation", dc}, {"job", dj}} {
		tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_global
			SET allocated=allocated+$2, unallocated=unallocated-$2, version=version+1
			WHERE resource_kind=$1
			  AND (($2 >= 0 AND unallocated >= $2) OR ($2 < 0 AND allocated >= -$2))`, d.kind, d.delta)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("%w: B1B global allocation update", ErrCapacity)
		}
	}
	return nil
}

func (p B1BAllocator) Adjust(ctx context.Context, req B1BAdjustRequest) (b1bBucket, error) {
	var out b1bBucket
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.BucketID) || req.ExpectedVersion <= 0 ||
			req.OfficialLimit < 0 || req.CompensationLimit < 0 || req.ActiveLimit < 0 ||
			req.Envelope < 0 || req.ProofLimit < 0 || req.ActiveLimit > req.Envelope ||
			req.OfficialLimit > b1bGlobalLimit || req.CompensationLimit > b1bGlobalLimit ||
			req.Envelope > b1bGlobalLimit || req.ProofLimit > b1bGlobalLimit {
			return ErrB1BInvalidInput
		}
		globals, err := b1bLockGlobals(ctx, tx)
		if err != nil {
			return err
		}
		b, err := b1bLockBucket(ctx, tx, req.BucketID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoBucket
			}
			return err
		}
		if b.Status != "active" {
			return ErrB1BBucketState
		}
		if b.AllocationVersion != req.ExpectedVersion {
			return ErrB1BVersionConflict
		}
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
		if req.OfficialLimit < b.OfficialUsed || req.CompensationLimit < b.CompensationUsed ||
			req.ActiveLimit < b.ActiveUsed || req.Envelope < b.ActiveUsed+b.DeadUsed ||
			req.ProofLimit < b.ProofUsed+b.ProofNormal+b.ProofRecovery {
			return fmt.Errorf("%w: B1B adjustment below existing occupancy", ErrCapacity)
		}
		if b.ProofRecovery > 0 && req.ProofLimit < b.ProofUsed+b.ProofNormal+b.ProofRecovery+b1bCMinUnits {
			return ErrB1BProofCapacity
		}
		do := req.OfficialLimit - b.OfficialLimit
		dc := req.CompensationLimit - b.CompensationLimit
		dj := req.Envelope - b.Envelope
		if err := b1bApplyGlobalDelta(globals, do, dc, dj); err != nil {
			return err
		}
		if err := b1bUpdateGlobals(ctx, tx, globals, do, dc, dj); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
			official_limit=$2,compensation_limit=$3,active_limit=$4,envelope=$5,proof_limit=$6,
			allocation_version=allocation_version+1
			WHERE id=$1 AND allocation_version=$7 AND status='active'`,
			b.ID, req.OfficialLimit, req.CompensationLimit, req.ActiveLimit, req.Envelope, req.ProofLimit, req.ExpectedVersion)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrB1BVersionConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_bucket_version
			(bucket_id,version,state,official_limit,compensation_limit,active_limit,envelope,proof_limit)
			VALUES($1,$2,'active',$3,$4,$5,$6,$7)`, b.ID, req.ExpectedVersion+1,
			req.OfficialLimit, req.CompensationLimit, req.ActiveLimit, req.Envelope, req.ProofLimit)
		if err != nil {
			return err
		}
		out, err = b1bGetBucket(ctx, tx, b.ID)
		return err
	})
	if exec.Err != nil {
		return b1bBucket{}, exec.Err
	}
	return out, nil
}

type B1BAdjustRequest struct {
	BucketID                                                            string
	ExpectedVersion                                                     int64
	OfficialLimit, CompensationLimit, ActiveLimit, Envelope, ProofLimit int
}

func (p B1BAllocator) Retire(ctx context.Context, req B1BRetireRequest) (b1bBucket, error) {
	var out b1bBucket
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.BucketID) || req.ExpectedVersion <= 0 {
			return ErrB1BInvalidInput
		}
		globals, err := b1bLockGlobals(ctx, tx)
		if err != nil {
			return err
		}
		b, err := b1bLockBucket(ctx, tx, req.BucketID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoBucket
			}
			return err
		}
		if b.Status != "active" {
			return ErrB1BBucketState
		}
		if b.AllocationVersion != req.ExpectedVersion {
			return ErrB1BVersionConflict
		}
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
		if b.OfficialUsed != 0 || b.CompensationUsed != 0 || b.ActiveUsed != 0 || b.DeadUsed != 0 ||
			b.ProofUsed != 0 || b.ProofNormal != 0 || b.ProofRecovery != 0 {
			return fmt.Errorf("%w: B1B bucket still occupied", ErrCapacity)
		}
		var refs bool
		if err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id=$1)
			OR EXISTS (SELECT 1 FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1)
			OR EXISTS (SELECT 1 FROM app.wh_b1b_proof WHERE bucket_id=$1)`, b.ID).Scan(&refs); err != nil {
			return err
		}
		if refs {
			return fmt.Errorf("%w: B1B bucket retains historical rows", ErrCapacity)
		}
		if err := b1bUpdateGlobals(ctx, tx, globals, -b.OfficialLimit, -b.CompensationLimit, -b.Envelope); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
			status='retired',retired_at=clock_timestamp(),allocation_version=allocation_version+1,
			official_limit=0,compensation_limit=0,active_limit=0,envelope=0,proof_limit=0
			WHERE id=$1 AND allocation_version=$2 AND status='active'`, b.ID, req.ExpectedVersion)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrB1BVersionConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_bucket_version
			(bucket_id,version,state,official_limit,compensation_limit,active_limit,envelope,proof_limit)
			VALUES($1,$2,'retired',0,0,0,0,0)`, b.ID, req.ExpectedVersion+1)
		if err != nil {
			return err
		}
		out, err = b1bGetBucket(ctx, tx, b.ID)
		return err
	})
	if exec.Err != nil {
		return b1bBucket{}, exec.Err
	}
	return out, nil
}

type B1BRetireRequest struct {
	BucketID        string
	ExpectedVersion int64
}

type B1BAdmission struct {
	Scope                B1BScope
	Topic                string
	ResourceID           string
	EventKey             string
	Source               string
	ReceivedAt           time.Time
	AttemptID            string // optional independent per-attempt credential
	ExpectedAuthRevision int64  // optional bound authorization generation
}

type B1BAdmitResult struct {
	B1BExecution
	Status         string // new, merged, duplicate
	BucketID       string
	Epoch          string
	ReceiptNew     bool
	JobNew         bool
	Generation     int64
	NotificationID string
}

func (p PostgresInbox) B1BAdmit(ctx context.Context, a B1BAdmission) B1BAdmitResult {
	var out B1BAdmitResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		return b1bAdmitInTx(ctx, tx, a, &out)
	})
	return out
}

// b1bAdmitInTx is the single receipt/job/ledger mutation used by the isolated
// joint candidate. Caller owns the transaction and holds the writer fence.
// Never report the returned SQL outcome as an ACK before confirmed COMMIT.
type b1bAdmitAppMode struct {
	Exclusive   bool
	IntentToken string
	IntentEpoch int64
}

func b1bAdmitInTx(ctx context.Context, tx pgx.Tx, a B1BAdmission, out *B1BAdmitResult) error {
	return b1bAdmitInTxMode(ctx, tx, a, out, b1bAdmitAppMode{})
}

// b1bAdmitInTxMode is the single receipt/job/ledger mutation used by the
// isolated joint candidate. Caller owns the transaction and holds the writer
// fence. Background callers hold the app guard X and pass Exclusive with the
// already-consumed intent token; realtime callers acquire S only for a real
// new active job. Never report the returned SQL outcome as an ACK before
// confirmed COMMIT.
func b1bAdmitInTxMode(ctx context.Context, tx pgx.Tx, a B1BAdmission, out *B1BAdmitResult, appMode b1bAdmitAppMode) error {
	if err := b1bPrepareAdmission(ctx, tx, a, out, false); err != nil {
		return err
	}
	if err := b1bChargeAdmission(ctx, tx, a, out, appMode); err != nil {
		return err
	}
	if out.Status == "duplicate" && a.AttemptID == "" {
		return nil
	}
	return b1bAssertBucketConsistent(ctx, tx, out.BucketID)
}

type d1PreparedAdmission struct {
	admission B1BAdmission
	outcome   B1BAdmitResult
}

func d1PrepareBatch(ctx context.Context, tx pgx.Tx, admissions []B1BAdmission) ([]d1PreparedAdmission, error) {
	prepared := make([]d1PreparedAdmission, 0, len(admissions))
	for _, a := range admissions {
		item := d1PreparedAdmission{admission: a}
		if err := b1bPrepareAdmission(ctx, tx, a, &item.outcome, true); err != nil {
			return nil, err
		}
		prepared = append(prepared, item)
	}
	return prepared, nil
}

func d1ChargeBatch(ctx context.Context, tx pgx.Tx, prepared []d1PreparedAdmission, mode b1bAdmitAppMode) error {
	// Pages are scoped to one store/app. Refuse a changed bucket set rather
	// than taking additional ledger locks after the first.
	bucketID := ""
	dirty := false
	for _, item := range prepared {
		dirty = dirty || item.outcome.Status != "duplicate" || item.admission.AttemptID != ""
		if bucketID == "" {
			bucketID = item.outcome.BucketID
		} else if item.outcome.BucketID != bucketID {
			return ErrB1BReconcileRequired
		}
	}
	for _, item := range prepared {
		if err := b1bChargeAdmission(ctx, tx, item.admission, &item.outcome, mode); err != nil {
			return err
		}
	}
	if bucketID != "" && dirty {
		return b1bAssertBucketConsistent(ctx, tx, bucketID)
	}
	return nil
}

// b1bPrepareAdmission performs all lower-rank receipt/job mutations before the
// app guard. For a page, the caller already holds the entire sorted resource
// plan plus the store/alias set. It must charge all deltas and reconcile before commit.
func b1bPrepareAdmission(ctx context.Context, tx pgx.Tx, a B1BAdmission, out *B1BAdmitResult, locksHeld bool) error {
	if err := b1bValidateScope(a.Scope); err != nil {
		return err
	}
	if !b1bValidSource(a.Source) {
		return ErrB1BInvalidSource
	}
	if !ValidResourceID(a.Topic, a.ResourceID) || len(a.EventKey) != 64 {
		return ErrB1BInvalidInput
	}
	if !d1ValidAttemptID(a.AttemptID) || a.ExpectedAuthRevision < 0 {
		return ErrB1BInvalidInput
	}
	if a.ReceivedAt.IsZero() {
		a.ReceivedAt = time.Now().UTC()
	}
	if !locksHeld {
		if err := d1LockAliases(ctx, tx, []string{a.Scope.ParentID, a.Scope.ChildID}, d1LockShared); err != nil {
			return err
		}
		if err := b1bLockStoreShared(ctx, tx, a.Scope.StoreID, a.Scope.OwnerID); err != nil {
			return err
		}
		if _, _, err := b1bStoreReady(ctx, tx, a.Scope, a.ExpectedAuthRevision); err != nil {
			return err
		}
		if err := d1LockResource(ctx, tx, a.Scope, a.Topic, a.ResourceID); err != nil {
			return err
		}
	} else if _, _, err := b1bStoreReady(ctx, tx, a.Scope, a.ExpectedAuthRevision); err != nil {
		return err
	}
	var bucketID, epoch string
	err := tx.QueryRow(ctx, `SELECT id::text,epoch::text FROM app.wh_b1b_bucket
		WHERE store_id=$1 AND owner_user_id=$2 AND application_id=$3 AND status='active'`,
		a.Scope.StoreID, a.Scope.OwnerID, a.Scope.ApplicationID).Scan(&bucketID, &epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrB1BNoBucket
	}
	if err != nil {
		return err
	}
	out.BucketID, out.Epoch = bucketID, epoch
	out.NotificationID = a.Scope.ChildID

	tag, err := tx.Exec(ctx, `INSERT INTO app.meli_notification_inbox
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,
		 topic,resource_id,event_key,source_received_at,source,wh_b1b_bucket_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT (store_id,owner_user_id,application_id,notification_user_id,topic,resource_id,event_key)
		DO NOTHING`, a.Scope.StoreID, a.Scope.OwnerID, a.Scope.ParentID, a.Scope.ApplicationID,
		a.Scope.ChildID, a.Topic, a.ResourceID, a.EventKey, a.ReceivedAt, a.Source, bucketID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var existingSource, existingBucket string
		err := tx.QueryRow(ctx, `SELECT source,COALESCE(wh_b1b_bucket_id::text,'')
			FROM app.meli_notification_inbox
			WHERE store_id=$1 AND owner_user_id=$2 AND application_id=$3
			  AND notification_user_id=$4 AND topic=$5 AND resource_id=$6 AND event_key=$7`,
			a.Scope.StoreID, a.Scope.OwnerID, a.Scope.ApplicationID, a.Scope.ChildID,
			a.Topic, a.ResourceID, a.EventKey).Scan(&existingSource, &existingBucket)
		if err != nil {
			return err
		}
		if (existingSource == "compensation") != (a.Source == "compensation") {
			return ErrB1BRetentionConflict
		}
		if existingBucket != bucketID {
			return ErrB1BReconcileRequired
		}

		out.Status = "duplicate"
		return nil
	}
	out.ReceiptNew = true

	tag, err = tx.Exec(ctx, `INSERT INTO app.meli_notification_jobs
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,
		 topic,resource_id,wh_b1b_bucket_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id)
		WHERE dead_at IS NULL DO NOTHING`, a.Scope.StoreID, a.Scope.OwnerID, a.Scope.ParentID,
		a.Scope.ApplicationID, a.Scope.ChildID, a.Topic, a.ResourceID, bucketID)
	if err != nil {
		return err
	}
	jobNew := tag.RowsAffected()
	if jobNew == 1 {
		out.JobNew = true
		out.Status = "new"
		out.Generation = 1
	} else {
		err = tx.QueryRow(ctx, `UPDATE app.meli_notification_jobs
			SET generation=generation+1,notification_user_id=$5,attempts=0,
			    pending_since=clock_timestamp(),last_failure=NULL
			WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
			  AND application_id=$4 AND topic=$6 AND resource_id=$7
			  AND dead_at IS NULL AND wh_b1b_bucket_id=$8
			RETURNING generation`, a.Scope.StoreID, a.Scope.OwnerID, a.Scope.ParentID,
			a.Scope.ApplicationID, a.Scope.ChildID, a.Topic, a.ResourceID, bucketID).Scan(&out.Generation)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrB1BReconcileRequired
		}
		if err != nil {
			return err
		}
		out.Status = "merged"
	}
	return nil
}

func b1bChargeAdmission(ctx context.Context, tx pgx.Tx, a B1BAdmission, out *B1BAdmitResult, appMode b1bAdmitAppMode) error {
	bucketID, epoch := out.BucketID, out.Epoch
	attemptUnit := 0
	if a.AttemptID != "" {
		attemptUnit = 1
	}
	insertAttemptProof := func(result string, b b1bBucket, jobID string, generation int64) error {
		if a.AttemptID == "" {
			return nil
		}
		var jobArg any
		if jobID != "" {
			jobArg = jobID
		}
		var genArg any
		if generation > 0 {
			genArg = generation
		}
		_, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
			(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,parent_seller_id,
			 notification_user_id,topic,resource_id,job_id,job_generation,event_key,source,resolved,expires_at)
			VALUES($1,'admission',$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,true,clock_timestamp()+interval '30 days')`,
			a.AttemptID, result, b.ID, b.StoreID, b.OwnerID, b.AppID, a.Scope.ParentID,
			a.Scope.ChildID, a.Topic, a.ResourceID, jobArg, genArg, a.EventKey, a.Source)
		if err == nil {
			d1TraceProof(ctx, result)
		}
		return err
	}

	if out.Status == "duplicate" {
		if a.AttemptID != "" {
			b, err := b1bLockBucket(ctx, tx, bucketID)
			if err != nil {
				return err
			}
			if b.Status != "active" || b.Epoch != epoch {
				return ErrB1BBucketState
			}
			if appMode.Exclusive {
				if err := b1bRecheckIntentLedger(ctx, tx, a.Scope.ApplicationID, appMode.IntentToken, appMode.IntentEpoch); err != nil {
					return err
				}
			}
			tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET proof_used=proof_used+1
				WHERE id=$1 AND status='active' AND epoch=$2
				  AND proof_limit >= proof_used + proof_normal_reserved + proof_recovery_reserved + 1
				      + CASE WHEN proof_recovery_reserved > 0 THEN $3::integer ELSE 0 END`,
				b.ID, b.Epoch, b1bCMinUnits)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BProofCapacity
			}
			if err := insertAttemptProof("duplicate", b, "", 0); err != nil {
				return err
			}

		}
		return nil
	}
	newJob := 0
	if out.JobNew {
		newJob = 1
	}
	// App32 guard belongs before the rank-5c ledger lock. Only a real A delta
	// takes the shared guard; pure duplicate/merge never updates A.
	if newJob == 1 && !appMode.Exclusive {
		if err := b1bGuardAppShared(ctx, tx, a.Scope.ApplicationID); err != nil {
			return err
		}
	}
	b, err := b1bLockBucket(ctx, tx, bucketID)
	if err != nil {
		return err
	}
	if b.Status != "active" || b.Epoch != epoch {
		return ErrB1BBucketState
	}
	if appMode.Exclusive {
		if err := b1bRecheckIntentLedger(ctx, tx, a.Scope.ApplicationID, appMode.IntentToken, appMode.IntentEpoch); err != nil {
			return err
		}
	}
	officialDelta := 0
	compDelta := 0
	if a.Source == "compensation" {
		compDelta = 1
	} else {
		officialDelta = 1
	}
	tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
		official_used=official_used+$2,
		compensation_used=compensation_used+$3,
		active_used=active_used+$4,
		proof_used=proof_used+$6,
		proof_recovery_reserved=proof_recovery_reserved+$4
		WHERE id=$1 AND status='active' AND epoch=$5
		  AND official_limit >= official_used + $2
		  AND compensation_limit >= compensation_used + $3
		  AND active_limit >= active_used + $4
		  AND envelope >= active_used + dead_used + $4
		  AND proof_limit >= proof_used + proof_normal_reserved + proof_recovery_reserved + $4 + $6
		      + CASE WHEN $4 > 0 OR proof_recovery_reserved > 0 THEN $7::integer ELSE 0 END`,
		bucketID, officialDelta, compDelta, newJob, epoch, attemptUnit, b1bCMinUnits)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		bNow, gerr := b1bGetBucket(ctx, tx, bucketID)
		if gerr != nil {
			return gerr
		}
		if bNow.Status != "active" || bNow.Epoch != epoch {
			return ErrB1BBucketState
		}
		if officialDelta == 1 && bNow.OfficialUsed >= bNow.OfficialLimit {
			return fmt.Errorf("%w: B1B official receipt capacity", ErrCapacity)
		}
		if compDelta == 1 && bNow.CompensationUsed >= bNow.CompensationLimit {
			return fmt.Errorf("%w: B1B compensation receipt capacity", ErrCapacity)
		}
		if newJob == 1 && (bNow.ActiveUsed >= bNow.ActiveLimit || bNow.ActiveUsed+bNow.DeadUsed >= bNow.Envelope) {
			return fmt.Errorf("%w: B1B active/envelope capacity", ErrCapacity)
		}
		return ErrB1BProofCapacity
	}
	jobID := ""
	generation := int64(0)
	if newJob == 1 {
		jobID = b1bJobIDByScope(ctx, tx, a.Scope, a.Topic, a.ResourceID)
		generation = 1
	} else {
		jobID = b1bJobIDByScope(ctx, tx, a.Scope, a.Topic, a.ResourceID)
		generation = out.Generation
	}
	if err := insertAttemptProof(out.Status, b, jobID, generation); err != nil {
		return err
	}

	return nil
}

func b1bJobIDByScope(ctx context.Context, tx pgx.Tx, scope B1BScope, topic, resourceID string) string {
	var id string
	_ = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_notification_jobs
		WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
		  AND application_id=$4 AND topic=$5 AND resource_id=$6 AND dead_at IS NULL`,
		scope.StoreID, scope.OwnerID, scope.ParentID, scope.ApplicationID, topic, resourceID).Scan(&id)
	return id
}

// b1bAssertBucketConsistent verifies actual rows against the bucket ledger
// while the bucket row is held by this transaction. Any difference blocks the
// transaction instead of overwriting the ledger.
func b1bAssertBucketConsistent(ctx context.Context, tx pgx.Tx, bucketID string) error {
	issues, err := b1bBucketIssues(ctx, tx, bucketID)
	if err != nil {
		return err
	}
	if len(issues) > 0 {
		return fmt.Errorf("%w: %s", ErrB1BReconcileRequired, strings.Join(issues, ","))
	}
	return nil
}

func b1bBucketIssues(ctx context.Context, tx pgx.Tx, bucketID string) ([]string, error) {
	b, err := b1bGetBucket(ctx, tx, bucketID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return []string{"missing_bucket"}, nil
		}
		return nil, err
	}
	var actualOfficial, actualComp, actualActive, actualDead, actualProof, wrongRows, orphans, proofWrong, retiredRefs int
	err = tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id=$1 AND source<>'compensation'),
		(SELECT count(*) FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id=$1 AND source='compensation'),
		(SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1 AND dead_at IS NULL),
		(SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1 AND dead_at IS NOT NULL),
		(SELECT count(*) FROM app.wh_b1b_proof WHERE bucket_id=$1),
		(SELECT count(*) FROM app.meli_notification_inbox i WHERE i.wh_b1b_bucket_id=$1
		   AND (i.store_id<>$2::uuid OR i.owner_user_id<>$3::uuid OR i.application_id<>$4))
		  + (SELECT count(*) FROM app.meli_notification_jobs j WHERE j.wh_b1b_bucket_id=$1
		   AND (j.store_id<>$2::uuid OR j.owner_user_id<>$3::uuid OR j.application_id<>$4)),
		(SELECT count(*) FROM app.meli_notification_inbox i WHERE i.store_id=$2::uuid
		   AND i.owner_user_id=$3::uuid AND i.application_id=$4 AND i.wh_b1b_bucket_id IS NULL)
		  + (SELECT count(*) FROM app.meli_notification_jobs j WHERE j.store_id=$2::uuid
		   AND j.owner_user_id=$3::uuid AND j.application_id=$4 AND j.wh_b1b_bucket_id IS NULL),
		(SELECT count(*) FROM app.wh_b1b_proof p WHERE p.bucket_id=$1
		   AND (p.store_id<>$2::uuid OR p.owner_user_id<>$3::uuid OR p.application_id<>$4)),
		(SELECT count(*) FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id=$1)
		  + (SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1)
		  + (SELECT count(*) FROM app.wh_b1b_proof WHERE bucket_id=$1)`,
		bucketID, b.StoreID, b.OwnerID, b.AppID).Scan(&actualOfficial, &actualComp, &actualActive,
		&actualDead, &actualProof, &wrongRows, &orphans, &proofWrong, &retiredRefs)
	if err != nil {
		return nil, err
	}
	var issues []string
	if b.OfficialUsed > actualOfficial {
		issues = append(issues, "official_over_count")
	} else if b.OfficialUsed < actualOfficial {
		issues = append(issues, "official_under_count_or_illegal_release")
	}
	if b.CompensationUsed > actualComp {
		issues = append(issues, "compensation_over_count")
	} else if b.CompensationUsed < actualComp {
		issues = append(issues, "compensation_under_count_or_illegal_release")
	}
	if b.ActiveUsed > actualActive {
		issues = append(issues, "active_over_count")
	} else if b.ActiveUsed < actualActive {
		issues = append(issues, "active_under_count_or_illegal_release")
	}
	if b.DeadUsed > actualDead {
		issues = append(issues, "dead_over_count")
	} else if b.DeadUsed < actualDead {
		issues = append(issues, "dead_under_count_or_illegal_release")
	}
	if b.ProofUsed > actualProof {
		issues = append(issues, "proof_over_count")
	} else if b.ProofUsed < actualProof {
		issues = append(issues, "proof_under_count_or_illegal_release")
	}
	var leased int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_notification_jobs
		WHERE wh_b1b_bucket_id=$1 AND dead_at IS NULL AND lease_token IS NOT NULL`, bucketID).Scan(&leased); err != nil {
		return nil, err
	}
	if b.ProofNormal != leased {
		issues = append(issues, "normal_reserve_mismatch")
	}
	if b.ProofRecovery != actualActive {
		issues = append(issues, "recovery_reserve_mismatch")
	}
	if wrongRows > 0 {
		issues = append(issues, "wrong_bucket_attribution")
	}
	if orphans > 0 {
		issues = append(issues, "orphan_scope_rows")
	}
	if proofWrong > 0 {
		issues = append(issues, "proof_scope_mismatch")
	}
	if b.Status == "retired" && retiredRefs > 0 {
		issues = append(issues, "retired_bucket_has_rows")
	}
	var histCount int
	var histMax int64
	var histState string
	var ho, hc, ha, he, hp int
	err = tx.QueryRow(ctx, `SELECT count(*),COALESCE(max(version),0),
		COALESCE((SELECT state FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=$2),''),
		COALESCE((SELECT official_limit FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=$2),-1),
		COALESCE((SELECT compensation_limit FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=$2),-1),
		COALESCE((SELECT active_limit FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=$2),-1),
		COALESCE((SELECT envelope FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=$2),-1),
		COALESCE((SELECT proof_limit FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=$2),-1)
		FROM app.wh_b1b_bucket_version WHERE bucket_id=$1`,
		bucketID, b.AllocationVersion).Scan(&histCount, &histMax, &histState, &ho, &hc, &ha, &he, &hp)
	if err != nil {
		return nil, err
	}
	if histCount != int(b.AllocationVersion) || histMax != b.AllocationVersion ||
		histState != b.Status || ho != b.OfficialLimit || hc != b.CompensationLimit ||
		ha != b.ActiveLimit || he != b.Envelope || hp != b.ProofLimit {
		issues = append(issues, "history_or_epoch_attribution_mismatch")
	}
	var go_, gc_, gj_, bo, bc, bj int
	err = tx.QueryRow(ctx, `SELECT
		(SELECT allocated FROM app.wh_b1b_global WHERE resource_kind='official'),
		(SELECT allocated FROM app.wh_b1b_global WHERE resource_kind='compensation'),
		(SELECT allocated FROM app.wh_b1b_global WHERE resource_kind='job'),
		(SELECT COALESCE(sum(official_limit),0)::int FROM app.wh_b1b_bucket),
		(SELECT COALESCE(sum(compensation_limit),0)::int FROM app.wh_b1b_bucket),
		(SELECT COALESCE(sum(envelope),0)::int FROM app.wh_b1b_bucket)`).Scan(&go_, &gc_, &gj_, &bo, &bc, &bj)
	if err != nil {
		return nil, err
	}
	if go_ != bo || gc_ != bc || gj_ != bj || go_+gc_ > b1bGlobalLimit || gj_ > b1bGlobalLimit {
		issues = append(issues, "global_allocation_mismatch")
	}
	return issues, nil
}

type B1BReconcileReport struct {
	BucketID                                         string
	Bucket                                           b1bBucket
	ActualOfficial, ActualCompensation, ActualActive int
	ActualDead, ActualProof                          int
	Issues                                           []string
}

func (r B1BReconcileReport) Consistent() bool { return len(r.Issues) == 0 }

func (p PostgresInbox) B1BReconcile(ctx context.Context, bucketID string) (B1BReconcileReport, error) {
	var report B1BReconcileReport
	err := pgx.BeginTxFunc(ctx, p.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		b, err := b1bScanBucket(tx.QueryRow(ctx, `SELECT `+b1bBucketColumns+`
			FROM app.wh_b1b_bucket WHERE id=$1 FOR SHARE`, bucketID))
		if err != nil {
			return err
		}
		report.BucketID = b.ID
		report.Bucket = b
		issues, err := b1bBucketIssues(ctx, tx, bucketID)
		if err != nil {
			return err
		}
		report.Issues = issues
		if err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id=$1 AND source<>'compensation'),
			(SELECT count(*) FROM app.meli_notification_inbox WHERE wh_b1b_bucket_id=$1 AND source='compensation'),
			(SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1 AND dead_at IS NULL),
			(SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1 AND dead_at IS NOT NULL),
			(SELECT count(*) FROM app.wh_b1b_proof WHERE bucket_id=$1)`, bucketID).Scan(
			&report.ActualOfficial, &report.ActualCompensation, &report.ActualActive,
			&report.ActualDead, &report.ActualProof); err != nil {
			return err
		}
		return nil
	})
	return report, err
}

type B1BProof struct {
	OperationID         string
	OriginalOperationID *string
	Kind, Result        string
	BucketID            string
	StoreID, OwnerID    string
	AppID               string
	ParentID            *string
	ChildID             *string
	Topic               *string
	ResourceID          *string
	JobID               *string
	JobGeneration       *int64
	LeaseToken          *string
	LeaseUntil          *time.Time
	EventKey            *string
	Source              *string
	Resolved            bool
	RecordedAt          time.Time
	ExpiresAt           time.Time
}

func b1bScanProof(row pgx.Row) (B1BProof, error) {
	var p B1BProof
	err := row.Scan(&p.OperationID, &p.OriginalOperationID, &p.Kind, &p.Result, &p.BucketID, &p.StoreID, &p.OwnerID, &p.AppID,
		&p.ParentID, &p.ChildID, &p.Topic, &p.ResourceID, &p.JobID, &p.JobGeneration,
		&p.LeaseToken, &p.LeaseUntil, &p.EventKey, &p.Source, &p.Resolved, &p.RecordedAt, &p.ExpiresAt)
	return p, err
}

const b1bProofColumns = `operation_id::text,original_operation_id::text,kind,result,bucket_id::text,store_id::text,owner_user_id::text,
	application_id,parent_seller_id,notification_user_id,topic,resource_id,job_id::text,
	job_generation,lease_token::text,lease_until,event_key,source,resolved,recorded_at,expires_at`

func b1bGetProof(ctx context.Context, tx pgx.Tx, opID string) (B1BProof, error) {
	return b1bScanProof(tx.QueryRow(ctx, `SELECT `+b1bProofColumns+`
		FROM app.wh_b1b_proof WHERE operation_id=$1`, opID))
}

type B1BVerifyRequest struct {
	OpID               string
	OperationStartedAt time.Time
}

type B1BVerifyResult struct {
	B1BExecution
	Status string // committed, not_committed, writer_active, expired
	Proof  *B1BProof
}

func (p PostgresInbox) B1BVerifyOperation(ctx context.Context, req B1BVerifyRequest) B1BVerifyResult {
	var out B1BVerifyResult
	if !b1bValidUUID(req.OpID) {
		return B1BVerifyResult{B1BExecution: B1BExecution{State: B1BConfirmedRollback, Err: ErrB1BInvalidInput}}
	}
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		ok, err := b1bLockWriterExclusiveTry(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			out.Status = "writer_active"
			return nil
		}
		// Honours an operation lock held outside the writer protocol too.
		opOK, err := b1bLock(ctx, tx, b1bRankOperation, "op:"+req.OpID, "try")
		if err != nil {
			return err
		}
		if !opOK {
			out.Status = "writer_active"
			return nil
		}
		proof, err := b1bGetProof(ctx, tx, req.OpID)
		if errors.Is(err, pgx.ErrNoRows) {
			ok, err := b1bOpWindowOK(ctx, tx, req.OperationStartedAt, b1bProofRetention)
			if err != nil {
				return err
			}
			if !ok {
				out.Status = "expired"
				return nil
			}
			out.Status = "not_committed"
			out.Proof = nil
			return nil
		}
		if err != nil {
			return err
		}
		live, err := b1bProofLive(ctx, tx, proof.ExpiresAt)
		if err != nil {
			return err
		}
		if !live {
			out.Status = "expired"
			out.Proof = nil
			return nil
		}
		out.Status = "committed"
		out.Proof = &proof
		return nil
	})
	if out.State != B1BCommitted {
		return out
	}
	switch out.Status {
	case "writer_active":
		out.State = B1BCommitUnknown
		out.Err = ErrB1BRecoveryFenceBusy
	case "expired":
		out.State = B1BCommitUnknown
		out.Err = ErrB1BProofExpired
	}
	return out
}

type B1BClaimRequest struct {
	OpID                  string
	AppID                 string
	Topics                []string
	JobID                 string // optional targeted claim
	Scope                 B1BScope
	BucketID, BucketEpoch string
	ExpectedAuthRevision  int64
}

type B1BClaimResult struct {
	B1BExecution
	JobID, BucketID, Epoch, LeaseToken string
	OpID                               string
	StoreID, OwnerID, ParentID, AppID  string
	ChildID, Topic, ResourceID         string
	Generation                         int64
	Attempts                           int
	AuthRevision                       int64
	LeaseUntil                         time.Time
	Status                             string
}

func (p PostgresInbox) B1BClaim(ctx context.Context, req B1BClaimRequest) B1BClaimResult {
	var out B1BClaimResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.OpID) || !idPattern.MatchString(req.AppID) || len(req.Topics) == 0 ||
			req.ExpectedAuthRevision <= 0 {
			return ErrB1BInvalidInput
		}
		if err := b1bLockOperation(ctx, tx, req.OpID); err != nil {
			return err
		}
		if existing, err := b1bGetProof(ctx, tx, req.OpID); err == nil {
			// Historical proof is not a renewed permission to fetch. Match the
			// request first, then revalidate the actual live lease under the
			// same scope/job/bucket lock order as a fresh claim.
			scope := B1BScope{StoreID: existing.StoreID, OwnerID: existing.OwnerID,
				ParentID: ptrVal(existing.ParentID), ChildID: ptrVal(existing.ChildID), ApplicationID: existing.AppID}
			if existing.Kind != "claim" || existing.Result != "claimed" ||
				existing.AppID != req.AppID ||
				(req.JobID != "" && ptrVal(existing.JobID) != req.JobID) ||
				(req.Scope != (B1BScope{}) && req.Scope != scope) ||
				(req.BucketID != "" && req.BucketID != existing.BucketID) {
				return ErrB1BOperationConflict
			}
			topicAllowed := false
			for _, topic := range req.Topics {
				if topic == ptrVal(existing.Topic) {
					topicAllowed = true
					break
				}
			}
			if !topicAllowed || (req.JobID != "" && req.Scope != scope) {
				return ErrB1BOperationConflict
			}
			if existing.Resolved || existing.LeaseUntil == nil ||
				!b1bValidUUID(ptrVal(existing.JobID)) || !b1bValidUUID(ptrVal(existing.LeaseToken)) {
				return ErrB1BLeaseLost
			}
			live, err := b1bProofLive(ctx, tx, existing.ExpiresAt)
			if err != nil {
				return err
			}
			if !live {
				return ErrB1BProofExpired
			}
			if err := d1LockAliases(ctx, tx, []string{scope.ParentID, scope.ChildID}, d1LockShared); err != nil {
				return err
			}
			if err := b1bLockStoreShared(ctx, tx, scope.StoreID, scope.OwnerID); err != nil {
				return err
			}
			job, auth, err := b1bLoadLeasedJobMeta(ctx, tx, B1BLeaseRequest{
				OpID: req.OpID, JobID: ptrVal(existing.JobID), LeaseToken: ptrVal(existing.LeaseToken),
				BucketID: existing.BucketID, BucketEpoch: req.BucketEpoch, Scope: scope,
				ClaimedGeneration: ptrVal64(existing.JobGeneration), ExpectedAuthRevision: req.ExpectedAuthRevision,
			})
			if err != nil {
				return err
			}
			if job.Generation != ptrVal64(existing.JobGeneration) ||
				job.Topic != ptrVal(existing.Topic) || job.ResourceID != ptrVal(existing.ResourceID) {
				return ErrB1BStaleGeneration
			}
			if err := d1LockReadCoordination(ctx, tx); err != nil {
				return err
			}
			b, err := b1bLockLeasedBucket(ctx, tx, B1BLeaseRequest{
				OpID: req.OpID, JobID: ptrVal(existing.JobID), LeaseToken: ptrVal(existing.LeaseToken),
				BucketID: existing.BucketID, BucketEpoch: req.BucketEpoch, Scope: scope,
				ClaimedGeneration: ptrVal64(existing.JobGeneration), ExpectedAuthRevision: req.ExpectedAuthRevision,
			}, job)
			if err != nil {
				return err
			}
			var eligible bool
			if err := tx.QueryRow(ctx, `SELECT j.lease_until=$2::timestamptz
				AND j.lease_until > clock_timestamp()
				AND NOT EXISTS (SELECT 1 FROM app.meli_order_read_coordination c
					WHERE c.application_id=j.application_id AND c.retry_until > clock_timestamp())
				AND NOT EXISTS (SELECT 1 FROM app.meli_notification_cooldowns c
					WHERE (c.store_id,c.owner_user_id,c.parent_seller_id,c.application_id)
						=(j.store_id,j.owner_user_id,j.parent_seller_id,j.application_id)
					AND c.available_at > clock_timestamp())
				FROM app.meli_notification_jobs j WHERE j.id=$1`, job.ID, *existing.LeaseUntil).Scan(&eligible); err != nil {
				return err
			}
			if !eligible {
				return ErrB1BLeaseLost
			}
			out.JobID, out.BucketID, out.Epoch = job.ID, b.ID, b.Epoch
			out.OpID, out.LeaseToken = req.OpID, ptrVal(existing.LeaseToken)
			out.StoreID, out.OwnerID, out.AppID = job.StoreID, job.OwnerID, job.AppID
			out.ParentID, out.ChildID = job.ParentID, job.ChildID
			out.Topic, out.ResourceID = job.Topic, job.ResourceID
			out.Generation, out.Attempts, out.AuthRevision = job.Generation, int(job.Attempts), auth
			out.LeaseUntil = *existing.LeaseUntil
			out.Status = "idempotent"
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		var job b1bClaimedRow
		// Resolve a candidate without a lock, then acquire locks in rank order:
		// scope row (rank 2) before the job/resource row (rank 3).
		candidateSQL := `SELECT j.id::text,j.store_id::text,j.owner_user_id::text,j.parent_seller_id,
			j.application_id,j.notification_user_id,j.topic,j.resource_id,j.generation,j.attempts,
			COALESCE(j.wh_b1b_bucket_id::text,'')
			FROM app.meli_notification_jobs j
			JOIN app.wh_b1b_bucket b ON b.id=j.wh_b1b_bucket_id AND b.status='active'
			WHERE j.application_id=$1 AND j.topic=ANY($2::text[]) AND j.dead_at IS NULL
			  AND j.lease_token IS NULL AND j.lease_until IS NULL
			  AND j.available_at <= clock_timestamp() AND j.attempts < $3
			  AND NOT EXISTS (SELECT 1 FROM app.meli_order_read_coordination c
			      WHERE c.application_id=j.application_id AND c.retry_until > clock_timestamp())
			  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_cooldowns c
			      WHERE (c.store_id,c.owner_user_id,c.parent_seller_id,c.application_id)
			        =(j.store_id,j.owner_user_id,j.parent_seller_id,j.application_id)
			        AND c.available_at > clock_timestamp())`
		// The query above is built explicitly per path to avoid nullable args.
		var cancelErr error
		if req.JobID != "" {
			if err := b1bValidateScope(req.Scope); err != nil {
				return err
			}
			if err := d1LockAliases(ctx, tx, []string{req.Scope.ParentID, req.Scope.ChildID}, d1LockShared); err != nil {
				return err
			}
			if err := b1bLockStoreShared(ctx, tx, req.Scope.StoreID, req.Scope.OwnerID); err != nil {
				return err
			}
			cancelErr = tx.QueryRow(ctx, `SELECT j.id::text,j.store_id::text,j.owner_user_id::text,j.parent_seller_id,
				j.application_id,j.notification_user_id,j.topic,j.resource_id,j.generation,j.attempts,
				COALESCE(j.wh_b1b_bucket_id::text,'')
				FROM app.meli_notification_jobs j
				WHERE j.id=$1 AND j.store_id=$2 AND j.owner_user_id=$3 AND j.parent_seller_id=$4
				  AND j.application_id=$5 AND j.topic=ANY($6::text[]) AND j.dead_at IS NULL
				  AND j.lease_token IS NULL AND j.lease_until IS NULL
				  AND j.available_at <= clock_timestamp() AND j.attempts < $7
				  AND NOT EXISTS (SELECT 1 FROM app.meli_order_read_coordination c
				      WHERE c.application_id=j.application_id AND c.retry_until > clock_timestamp())
				  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_cooldowns c
				      WHERE (c.store_id,c.owner_user_id,c.parent_seller_id,c.application_id)
				        =(j.store_id,j.owner_user_id,j.parent_seller_id,j.application_id)
				        AND c.available_at > clock_timestamp())
				  FOR UPDATE SKIP LOCKED`,
				req.JobID, req.Scope.StoreID, req.Scope.OwnerID, req.Scope.ParentID,
				req.AppID, req.Topics, b1bMaxAttempts).Scan(&job.ID, &job.StoreID, &job.OwnerID,
				&job.ParentID, &job.AppID, &job.ChildID, &job.Topic, &job.ResourceID,
				&job.Generation, &job.Attempts, &job.BucketID)
		} else {
			type candidate struct {
				id, store, owner, parent, app, child, topic, resource, bucket string
				gen, attempts                                                 int64
			}
			var c candidate
			err := tx.QueryRow(ctx, candidateSQL+` ORDER BY j.available_at,j.pending_since,j.id LIMIT 1`,
				req.AppID, req.Topics, b1bMaxAttempts).Scan(&c.id, &c.store, &c.owner, &c.parent,
				&c.app, &c.child, &c.topic, &c.resource, &c.gen, &c.attempts, &c.bucket)
			if errors.Is(err, pgx.ErrNoRows) {
				out.Status = "none"
				return nil
			}
			if err != nil {
				return err
			}
			req.Scope = B1BScope{StoreID: c.store, OwnerID: c.owner, ParentID: c.parent, ChildID: c.child, ApplicationID: c.app}
			if err := d1LockAliases(ctx, tx, []string{c.parent, c.child}, d1LockShared); err != nil {
				return err
			}
			if err := b1bLockStoreShared(ctx, tx, c.store, c.owner); err != nil {
				return err
			}
			err = tx.QueryRow(ctx, `SELECT j.id::text,j.store_id::text,j.owner_user_id::text,j.parent_seller_id,
				j.application_id,j.notification_user_id,j.topic,j.resource_id,j.generation,j.attempts,
				COALESCE(j.wh_b1b_bucket_id::text,'')
				FROM app.meli_notification_jobs j
				WHERE j.id=$1 AND j.dead_at IS NULL AND j.lease_token IS NULL AND j.lease_until IS NULL
				  AND j.available_at <= clock_timestamp() AND j.generation=$2
				  AND j.attempts < $3
				  AND NOT EXISTS (SELECT 1 FROM app.meli_order_read_coordination c
				      WHERE c.application_id=j.application_id AND c.retry_until > clock_timestamp())
				  AND NOT EXISTS (SELECT 1 FROM app.meli_notification_cooldowns c
				      WHERE (c.store_id,c.owner_user_id,c.parent_seller_id,c.application_id)
				        =(j.store_id,j.owner_user_id,j.parent_seller_id,j.application_id)
				        AND c.available_at > clock_timestamp())
				  FOR UPDATE SKIP LOCKED`,
				c.id, c.gen, b1bMaxAttempts).Scan(&job.ID, &job.StoreID, &job.OwnerID,
				&job.ParentID, &job.AppID, &job.ChildID, &job.Topic, &job.ResourceID,
				&job.Generation, &job.Attempts, &job.BucketID)
			if errors.Is(err, pgx.ErrNoRows) {
				out.Status = "none"
				return nil
			}
			if err != nil {
				return err
			}
		}
		if cancelErr != nil {
			if errors.Is(cancelErr, pgx.ErrNoRows) {
				out.Status = "none"
				return nil
			}
			return cancelErr
		}
		// Read coordination is a rank-4 dependency. Take its SHARE fence only
		// after the job row (rank 3) is locked, then re-check cooldown/current
		// retry window under that fence before issuing a lease.
		if err := d1LockReadCoordination(ctx, tx); err != nil {
			return err
		}
		var claimBlocked bool
		if err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM app.meli_order_read_coordination
			  WHERE application_id=$1 AND retry_until > clock_timestamp())
			OR EXISTS (SELECT 1 FROM app.meli_notification_cooldowns
			  WHERE store_id=$2 AND owner_user_id=$3 AND parent_seller_id=$4
			    AND application_id=$1 AND available_at > clock_timestamp())`,
			job.AppID, job.StoreID, job.OwnerID, job.ParentID).Scan(&claimBlocked); err != nil {
			return err
		}
		if claimBlocked {
			out.Status = "none"
			return nil
		}
		// Final scope/auth verification while holding scope SHARE and job X.
		scope := B1BScope{StoreID: job.StoreID, OwnerID: job.OwnerID, ParentID: job.ParentID,
			ChildID: job.ChildID, ApplicationID: job.AppID}
		if req.JobID != "" {
			scope = req.Scope
		}
		if req.JobID != "" && (req.Scope.StoreID != job.StoreID || req.Scope.OwnerID != job.OwnerID ||
			req.Scope.ParentID != job.ParentID || req.Scope.ApplicationID != job.AppID ||
			req.Scope.ChildID != job.ChildID) {
			return ErrScope
		}
		auth, ready, err := b1bStoreReady(ctx, tx, scope, req.ExpectedAuthRevision)
		if err != nil {
			return err
		}
		if !ready {
			return ErrScopeUnavailable
		}
		if req.JobID != "" && req.ExpectedAuthRevision > 0 && auth != req.ExpectedAuthRevision {
			return ErrB1BAuthChanged
		}
		if job.BucketID == "" {
			return ErrB1BNoBucket
		}
		if req.JobID != "" && req.BucketID != "" && req.BucketID != job.BucketID {
			return ErrB1BBucketState
		}
		b, err := b1bLockBucket(ctx, tx, job.BucketID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoBucket
			}
			return err
		}
		if b.Status != "active" || (req.JobID != "" && req.BucketEpoch != "" && b.Epoch != req.BucketEpoch) ||
			b.StoreID != job.StoreID || b.OwnerID != job.OwnerID || b.AppID != job.AppID {
			return ErrB1BBucketState
		}
		var token string
		var leaseUntil time.Time
		var attempts int
		err = tx.QueryRow(ctx, `UPDATE app.meli_notification_jobs SET
			lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '45 seconds',
			attempts=attempts+1,wh_b1b_auth_revision=$4
			WHERE id=$1 AND generation=$2 AND dead_at IS NULL
			  AND lease_token IS NULL AND lease_until IS NULL AND attempts < $3
			  AND wh_b1b_bucket_id=$5
			RETURNING lease_token::text,lease_until,attempts`,
			job.ID, job.Generation, b1bMaxAttempts, auth, job.BucketID).Scan(&token, &leaseUntil, &attempts)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrB1BNoEligibleJob
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
			proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved+1
			WHERE id=$1 AND status='active' AND epoch=$2
			  AND proof_limit >= proof_used + proof_normal_reserved + 2 + proof_recovery_reserved
			      + CASE WHEN proof_recovery_reserved > 0 THEN $3::integer ELSE 0 END`,
			b.ID, b.Epoch, b1bCMinUnits)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrB1BProofCapacity
		}
		_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
			(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,parent_seller_id,
			 notification_user_id,topic,resource_id,job_id,job_generation,lease_token,lease_until,resolved,expires_at)
			VALUES($1,'claim','claimed',$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::uuid,$13,false,clock_timestamp()+interval '30 days')`,
			req.OpID, b.ID, job.StoreID, job.OwnerID, job.AppID, job.ParentID, job.ChildID,
			job.Topic, job.ResourceID, job.ID, job.Generation, token, leaseUntil)
		if err != nil {
			return err
		}
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
		out.JobID = job.ID
		out.BucketID, out.Epoch = b.ID, b.Epoch
		out.LeaseToken = token
		out.StoreID, out.OwnerID, out.ParentID, out.AppID = job.StoreID, job.OwnerID, job.ParentID, job.AppID
		out.ChildID, out.Topic, out.ResourceID = job.ChildID, job.Topic, job.ResourceID
		out.Generation, out.Attempts, out.AuthRevision = job.Generation, attempts, auth
		out.LeaseUntil = leaseUntil
		out.OpID = req.OpID
		out.Status = "claimed"
		return nil
	})
	return out
}

type b1bClaimedRow struct {
	ID, StoreID, OwnerID, ParentID, AppID, ChildID, Topic, ResourceID, BucketID string
	Generation, Attempts                                                        int64
	DeferredExpired                                                             bool
}

func ptrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func ptrVal64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

type B1BLeaseRequest struct {
	OpID                  string
	JobID                 string
	LeaseToken            string
	BucketID, BucketEpoch string
	Scope                 B1BScope
	ClaimedGeneration     int64
	ExpectedAuthRevision  int64
}

type B1BFinishRequest struct {
	B1BLeaseRequest
	VerifiedSellerID string // required by D1 worker; legacy isolated callers may omit
	Apply            func(context.Context, pgx.Tx) error
}

type B1BFinishResult struct {
	B1BExecution
	Status string // finished, superseded, idempotent
}

func b1bJobMetadata(ctx context.Context, tx pgx.Tx, jobID string) (b1bClaimedRow, error) {
	var job b1bClaimedRow
	err := tx.QueryRow(ctx, `SELECT j.id::text,j.store_id::text,j.owner_user_id::text,j.parent_seller_id,
		j.application_id,j.notification_user_id,j.topic,j.resource_id,j.generation,j.attempts,
		COALESCE(j.wh_b1b_bucket_id::text,'')
		FROM app.meli_notification_jobs j WHERE j.id=$1`, jobID).Scan(&job.ID, &job.StoreID,
		&job.OwnerID, &job.ParentID, &job.AppID, &job.ChildID, &job.Topic, &job.ResourceID,
		&job.Generation, &job.Attempts, &job.BucketID)
	return job, err
}

func b1bLoadLeasedJobMeta(ctx context.Context, tx pgx.Tx, req B1BLeaseRequest) (b1bClaimedRow, int64, error) {
	var job b1bClaimedRow
	var token *string
	var leaseUntil *time.Time
	var deadAt *time.Time
	var claimedAuth *int64
	var bucketID string
	err := tx.QueryRow(ctx, `SELECT j.id::text,j.store_id::text,j.owner_user_id::text,j.parent_seller_id,
		j.application_id,j.notification_user_id,j.topic,j.resource_id,j.generation,j.attempts,
		j.lease_token::text,j.lease_until,j.dead_at,j.wh_b1b_auth_revision,
		COALESCE(j.wh_b1b_bucket_id::text,''),
		j.lease_until > clock_timestamp(),
		j.pending_since <= clock_timestamp()-interval '24 hours'
		FROM app.meli_notification_jobs j
		WHERE j.id=$1 FOR UPDATE`, req.JobID).Scan(&job.ID, &job.StoreID, &job.OwnerID,
		&job.ParentID, &job.AppID, &job.ChildID, &job.Topic, &job.ResourceID, &job.Generation,
		&job.Attempts, &token, &leaseUntil, &deadAt, &claimedAuth, &bucketID, new(bool), &job.DeferredExpired)
	if errors.Is(err, pgx.ErrNoRows) {
		return job, 0, ErrB1BLeaseLost
	}
	if err != nil {
		return job, 0, err
	}
	job.BucketID = bucketID
	if deadAt != nil || token == nil || leaseUntil == nil || *token != req.LeaseToken {
		return job, 0, ErrB1BLeaseLost
	}
	if req.BucketID != "" && req.BucketID != bucketID {
		return job, 0, ErrB1BBucketState
	}
	scope := req.Scope
	if scope.StoreID == "" {
		scope = B1BScope{StoreID: job.StoreID, OwnerID: job.OwnerID, ParentID: job.ParentID,
			ChildID: job.ChildID, ApplicationID: job.AppID}
	}
	if scope.StoreID != job.StoreID || scope.OwnerID != job.OwnerID || scope.ParentID != job.ParentID ||
		scope.ChildID != job.ChildID || scope.ApplicationID != job.AppID {
		return job, 0, ErrScope
	}
	auth, ready, err := b1bStoreReady(ctx, tx, scope, req.ExpectedAuthRevision)
	if err != nil {
		return job, 0, err
	}
	if !ready {
		return job, 0, ErrScopeUnavailable
	}
	if claimedAuth == nil || *claimedAuth != auth || auth != req.ExpectedAuthRevision {
		return job, 0, ErrB1BAuthChanged
	}
	var leaseLive bool
	if err := tx.QueryRow(ctx, `SELECT lease_until > clock_timestamp() FROM app.meli_notification_jobs WHERE id=$1`, job.ID).Scan(&leaseLive); err != nil {
		return job, 0, err
	}
	if !leaseLive {
		return job, 0, ErrB1BLeaseLost
	}
	return job, auth, nil
}

func b1bLockLeasedBucket(ctx context.Context, tx pgx.Tx, req B1BLeaseRequest, job b1bClaimedRow) (b1bBucket, error) {
	b, err := b1bLockBucket(ctx, tx, job.BucketID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return b1bBucket{}, ErrB1BNoBucket
		}
		return b1bBucket{}, err
	}
	if b.Status != "active" || (req.BucketEpoch != "" && b.Epoch != req.BucketEpoch) ||
		b.StoreID != job.StoreID || b.OwnerID != job.OwnerID || b.AppID != job.AppID {
		return b1bBucket{}, ErrB1BBucketState
	}
	return b, nil
}

func b1bLoadLeasedJob(ctx context.Context, tx pgx.Tx, req B1BLeaseRequest) (b1bBucket, b1bClaimedRow, int64, error) {
	job, auth, err := b1bLoadLeasedJobMeta(ctx, tx, req)
	if err != nil {
		return b1bBucket{}, job, auth, err
	}
	b, err := b1bLockLeasedBucket(ctx, tx, req, job)
	if err != nil {
		return b1bBucket{}, job, auth, err
	}
	return b, job, auth, nil
}

// A durable outcome confirms only the operation's original identity. Unlike
// a replayed claim, it does not re-authorize work or require a live job.
func b1bCheckOutcomeReplay(ctx context.Context, tx pgx.Tx, proof B1BProof, req B1BLeaseRequest) error {
	scope := B1BScope{StoreID: proof.StoreID, OwnerID: proof.OwnerID,
		ParentID: ptrVal(proof.ParentID), ChildID: ptrVal(proof.ChildID), ApplicationID: proof.AppID}
	if !proof.Resolved || (req.Scope != (B1BScope{}) && req.Scope != scope) ||
		(req.BucketID != "" && req.BucketID != proof.BucketID) {
		return ErrB1BOperationConflict
	}
	live, err := b1bProofLive(ctx, tx, proof.ExpiresAt)
	if err != nil {
		return err
	}
	if !live {
		return ErrB1BProofExpired
	}
	if req.BucketEpoch != "" {
		b, err := b1bGetBucket(ctx, tx, proof.BucketID)
		if err != nil {
			return err
		}
		if b.Epoch != req.BucketEpoch {
			return ErrB1BBucketState
		}
	}
	return nil
}

// b1bLockJobOrder acquires the full rank-2/rank-3 dependency set for a known
// leased job before any rank-4/5 lock: alias guards and parent row, resource
// guard, then the job row itself. It returns metadata read without a lock for
// planning; the locked loader revalidates every identity field.
func b1bLockJobOrder(ctx context.Context, tx pgx.Tx, req B1BLeaseRequest, verifiedSeller ...string) (b1bClaimedRow, error) {
	meta, err := b1bJobMetadata(ctx, tx, req.JobID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return meta, ErrB1BLeaseLost
		}
		return meta, err
	}
	scope := B1BScope{StoreID: meta.StoreID, OwnerID: meta.OwnerID, ParentID: meta.ParentID,
		ChildID: meta.ChildID, ApplicationID: meta.AppID}
	if req.Scope.StoreID != "" && req.Scope != scope {
		return meta, ErrScope
	}
	aliases := []string{meta.ParentID, meta.ChildID}
	if len(verifiedSeller) > 0 && verifiedSeller[0] != "" {
		if !idPattern.MatchString(verifiedSeller[0]) {
			return meta, ErrScope
		}
		aliases = append(aliases, verifiedSeller[0])
	}
	if err := d1LockAliases(ctx, tx, aliases, d1LockShared); err != nil {
		return meta, err
	}
	if len(verifiedSeller) > 0 && verifiedSeller[0] != "" {
		// Fail closed if the isolated role cannot see all candidate scopes.
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return meta, err
		}
		for _, seller := range []string{meta.ChildID, verifiedSeller[0]} {
			found, err := resolveScope(ctx, tx, seller)
			if err != nil {
				return meta, err
			}
			if found != (storeScope{meta.StoreID, meta.OwnerID, meta.ParentID}) {
				return meta, ErrScope
			}
		}
	}
	if err := b1bLockStoreShared(ctx, tx, meta.StoreID, meta.OwnerID); err != nil {
		return meta, err
	}
	if err := d1LockResource(ctx, tx, scope, meta.Topic, meta.ResourceID); err != nil {
		return meta, err
	}
	return meta, nil
}

func (p PostgresInbox) B1BFinish(ctx context.Context, req B1BFinishRequest) B1BFinishResult {
	var out B1BFinishResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.OpID) || !b1bValidUUID(req.JobID) || !b1bValidUUID(req.LeaseToken) ||
			req.ClaimedGeneration <= 0 || req.ExpectedAuthRevision <= 0 {
			return ErrB1BInvalidInput
		}
		if err := b1bLockOperation(ctx, tx, req.OpID); err != nil {
			return err
		}
		if existing, err := b1bGetProof(ctx, tx, req.OpID); err == nil {
			if existing.Kind != "finish" || ptrVal(existing.JobID) != req.JobID ||
				ptrVal(existing.LeaseToken) != req.LeaseToken || ptrVal64(existing.JobGeneration) != req.ClaimedGeneration {
				return ErrB1BOperationConflict
			}
			if err := b1bCheckOutcomeReplay(ctx, tx, existing, req.B1BLeaseRequest); err != nil {
				return err
			}
			out.Status = "idempotent"
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := b1bLockJobOrder(ctx, tx, req.B1BLeaseRequest, req.VerifiedSellerID); err != nil {
			return err
		}
		job, _, err := b1bLoadLeasedJobMeta(ctx, tx, req.B1BLeaseRequest)
		if err != nil {
			return err
		}
		if job.Generation < req.ClaimedGeneration {
			return ErrB1BStaleGeneration
		}
		if job.Generation > req.ClaimedGeneration {
			// Newer generation exists. Old finish is stale/no-op for the new
			// work: release only the old token and keep A unchanged.
			b, err := b1bLockLeasedBucket(ctx, tx, req.B1BLeaseRequest, job)
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
				attempts=0,lease_token=NULL,lease_until=NULL,last_failure=NULL,
				pending_since=clock_timestamp(),available_at=clock_timestamp()
				WHERE id=$1 AND lease_token=$2::uuid AND lease_until > clock_timestamp()
				  AND generation=$3 AND generation > $4 AND dead_at IS NULL AND wh_b1b_bucket_id=$5`,
				job.ID, req.LeaseToken, job.Generation, req.ClaimedGeneration, b.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BLeaseLost
			}
			job.Generation = req.ClaimedGeneration
			if err := b1bResolveClaimAndWriteOutcome(ctx, tx, req.OpID, "finish", "superseded", b, job,
				req.LeaseToken, false); err != nil {
				return err
			}
			out.Status = "superseded"
			return nil
		}
		// Rank 4 business write is prepared before rank 5a/5c locks.
		if req.Apply != nil {
			if err := req.Apply(ctx, tx); err != nil {
				return err
			}
		}
		if err := b1bGuardAppShared(ctx, tx, job.AppID); err != nil {
			return err
		}
		b, err := b1bLockLeasedBucket(ctx, tx, req.B1BLeaseRequest, job)
		if err != nil {
			return err
		}
		var deleted string
		err = tx.QueryRow(ctx, `DELETE FROM app.meli_notification_jobs
			WHERE id=$1 AND lease_token=$2::uuid AND lease_until > clock_timestamp()
			  AND generation=$3 AND dead_at IS NULL AND wh_b1b_bucket_id=$4
			RETURNING wh_b1b_bucket_id::text`, job.ID, req.LeaseToken, req.ClaimedGeneration, b.ID).Scan(&deleted)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrB1BLeaseLost
		}
		if err != nil {
			return err
		}
		if err := b1bResolveClaimAndWriteOutcome(ctx, tx, req.OpID, "finish", "finished", b, job,
			req.LeaseToken, true); err != nil {
			return err
		}
		out.Status = "finished"
		return nil
	})
	return out
}

func b1bResolveClaimAndWriteOutcome(ctx context.Context, tx pgx.Tx, opID, kind, result string,
	b b1bBucket, job b1bClaimedRow, token string, jobDeleted bool) error {
	// Insert outcome proof row first (same transaction as entity/ledger).
	_, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
		(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,parent_seller_id,
		 notification_user_id,topic,resource_id,job_id,job_generation,lease_token,resolved,expires_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::uuid,true,clock_timestamp()+interval '30 days')`,
		opID, kind, result, b.ID, job.StoreID, job.OwnerID, job.AppID, job.ParentID, job.ChildID,
		job.Topic, job.ResourceID, job.ID, job.Generation, token)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_proof SET resolved=true
		WHERE job_id=$1 AND job_generation=$2 AND lease_token=$3::uuid AND kind='claim' AND NOT resolved`,
		job.ID, job.Generation, token)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: open claim proof missing or duplicated", ErrB1BReconcileRequired)
	}
	if jobDeleted {
		// A-1, D unchanged, release job recovery guarantee, consume one normal reserve.
		tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
			active_used=active_used-1,proof_used=proof_used+1,
			proof_normal_reserved=proof_normal_reserved-1,
			proof_recovery_reserved=proof_recovery_reserved-1
			WHERE id=$1 AND status='active' AND epoch=$2 AND active_used>=1 AND dead_used>=0
			  AND proof_normal_reserved>=1 AND proof_recovery_reserved>=1`, b.ID, b.Epoch)
	} else {
		tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
			proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved-1
			WHERE id=$1 AND status='active' AND epoch=$2 AND proof_normal_reserved>=1`, b.ID, b.Epoch)
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("%w: B1B outcome ledger update", ErrCapacity)
	}
	return b1bAssertBucketConsistent(ctx, tx, b.ID)
}

type B1BRetryRequest struct {
	B1BLeaseRequest
	Reason        string
	Delay         time.Duration
	RefundAttempt bool
	Terminal      bool
	Cooldown      time.Duration
}

type B1BRetryResult struct {
	B1BExecution
	Status string // retried, terminal, superseded_retry, idempotent
}

func (p PostgresInbox) B1BRetry(ctx context.Context, req B1BRetryRequest) B1BRetryResult {
	var out B1BRetryResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.OpID) || !b1bValidUUID(req.JobID) || !b1bValidUUID(req.LeaseToken) ||
			req.ClaimedGeneration <= 0 || req.ExpectedAuthRevision <= 0 || req.Reason == "" {
			return ErrB1BInvalidInput
		}
		if err := b1bLockOperation(ctx, tx, req.OpID); err != nil {
			return err
		}
		if existing, err := b1bGetProof(ctx, tx, req.OpID); err == nil {
			if existing.Kind != "retry" || ptrVal(existing.JobID) != req.JobID ||
				ptrVal(existing.LeaseToken) != req.LeaseToken || ptrVal64(existing.JobGeneration) != req.ClaimedGeneration {
				return ErrB1BOperationConflict
			}
			if err := b1bCheckOutcomeReplay(ctx, tx, existing, req.B1BLeaseRequest); err != nil {
				return err
			}
			out.Status = "idempotent"
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := b1bLockJobOrder(ctx, tx, req.B1BLeaseRequest); err != nil {
			return err
		}
		job, _, err := b1bLoadLeasedJobMeta(ctx, tx, req.B1BLeaseRequest)
		if err != nil {
			return err
		}
		if job.Generation < req.ClaimedGeneration {
			return ErrB1BStaleGeneration
		}
		if job.Generation > req.ClaimedGeneration {
			b, err := b1bLockLeasedBucket(ctx, tx, req.B1BLeaseRequest, job)
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
				attempts=0,lease_token=NULL,lease_until=NULL,last_failure=NULL,
				available_at=clock_timestamp()
				WHERE id=$1 AND lease_token=$2::uuid AND lease_until > clock_timestamp()
				  AND generation=$3 AND generation > $4 AND dead_at IS NULL AND wh_b1b_bucket_id=$5`,
				job.ID, req.LeaseToken, job.Generation, req.ClaimedGeneration, b.ID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BLeaseLost
			}
			job.Generation = req.ClaimedGeneration
			if err := b1bResolveClaimAndWriteOutcome(ctx, tx, req.OpID, "retry", "superseded_retry",
				b, job, req.LeaseToken, false); err != nil {
				return err
			}
			out.Status = "superseded_retry"
			return nil
		}
		// Rank 4 cooldown dependency is written before rank 5a/5c locks.
		if req.Cooldown > 0 {
			if err := d1LockCooldown(ctx, tx, job.StoreID, job.OwnerID, job.ParentID, job.AppID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO app.meli_notification_cooldowns
				(store_id,owner_user_id,parent_seller_id,application_id,available_at)
				VALUES($1,$2,$3,$4,clock_timestamp()+($5*interval '1 second'))
				ON CONFLICT (store_id,owner_user_id,parent_seller_id,application_id)
				DO UPDATE SET available_at=greatest(app.meli_notification_cooldowns.available_at,EXCLUDED.available_at)`,
				job.StoreID, job.OwnerID, job.ParentID, job.AppID, req.Cooldown.Seconds())
			if err != nil {
				return err
			}
		}
		terminal := req.Terminal || (req.RefundAttempt && job.DeferredExpired) ||
			(!req.RefundAttempt && job.Attempts >= b1bMaxAttempts)
		if terminal {
			if err := b1bGuardAppShared(ctx, tx, job.AppID); err != nil {
				return err
			}
		}
		b, err := b1bLockLeasedBucket(ctx, tx, req.B1BLeaseRequest, job)
		if err != nil {
			return err
		}
		if terminal {
			tag, err := tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
				lease_token=NULL,lease_until=NULL,dead_at=clock_timestamp(),last_failure=$5
				WHERE id=$1 AND lease_token=$2::uuid AND lease_until > clock_timestamp()
				  AND generation=$3 AND dead_at IS NULL AND wh_b1b_bucket_id=$4`,
				job.ID, req.LeaseToken, req.ClaimedGeneration, b.ID, req.Reason)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BLeaseLost
			}
			// terminal: A-1, D+1, release recovery guarantee, consume normal provision.
			_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
				(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,parent_seller_id,
				 notification_user_id,topic,resource_id,job_id,job_generation,lease_token,resolved,expires_at)
				VALUES($1,'retry','terminal',$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12::uuid,true,clock_timestamp()+interval '30 days')`,
				req.OpID, b.ID, job.StoreID, job.OwnerID, job.AppID, job.ParentID, job.ChildID,
				job.Topic, job.ResourceID, job.ID, job.Generation, req.LeaseToken)
			if err != nil {
				return err
			}
			if tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_proof SET resolved=true
				WHERE job_id=$1 AND job_generation=$2 AND lease_token=$3::uuid AND kind='claim' AND NOT resolved`,
				job.ID, job.Generation, req.LeaseToken); err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BReconcileRequired
			}
			tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				active_used=active_used-1,dead_used=dead_used+1,proof_used=proof_used+1,
				proof_normal_reserved=proof_normal_reserved-1,proof_recovery_reserved=proof_recovery_reserved-1
				WHERE id=$1 AND status='active' AND epoch=$2 AND active_used>=1
				  AND proof_normal_reserved>=1 AND proof_recovery_reserved>=1`, b.ID, b.Epoch)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("%w: B1B terminal ledger update", ErrCapacity)
			}
			if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
				return err
			}
			out.Status = "terminal"
			return nil
		}
		delaySeconds := req.Delay.Seconds()
		if delaySeconds < 0 {
			return ErrB1BInvalidInput
		}
		tag, err := tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
			lease_token=NULL,lease_until=NULL,last_failure=$5,
			available_at=clock_timestamp()+($6*interval '1 second'),
			attempts=CASE WHEN $7::boolean THEN greatest(attempts-1,0) ELSE attempts END
			WHERE id=$1 AND lease_token=$2::uuid AND lease_until > clock_timestamp()
			  AND generation=$3 AND dead_at IS NULL AND wh_b1b_bucket_id=$4`,
			job.ID, req.LeaseToken, req.ClaimedGeneration, b.ID, req.Reason, delaySeconds, req.RefundAttempt)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrB1BLeaseLost
		}
		if err := b1bResolveClaimAndWriteOutcome(ctx, tx, req.OpID, "retry", "retried",
			b, job, req.LeaseToken, false); err != nil {
			return err
		}
		out.Status = "retried"
		return nil
	})
	return out
}

type B1BExpireRequest struct {
	AppID  string
	Topics []string
	Limit  int
}

type B1BExpireResult struct {
	B1BExecution
	Expired int
}

func (p PostgresInbox) B1BExpireExhaustedLeases(ctx context.Context, req B1BExpireRequest) B1BExpireResult {
	var out B1BExpireResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !idPattern.MatchString(req.AppID) || len(req.Topics) == 0 {
			return ErrB1BInvalidInput
		}
		limit := req.Limit
		if limit <= 0 || limit > 500 {
			limit = 500
		}
		// F-03: declare every referenced operation (rank 1) before locking
		// job rows (rank 3). Discovery is non-locking; after locking, any drift
		// from the declared candidate set rolls back the whole transaction
		// instead of acquiring another rank-1 key late.
		type expiredCandidate struct {
			generation int64
			token      string
			opID       string
		}
		declared := map[string]expiredCandidate{}
		var declaredOps []string
		drows, err := tx.Query(ctx, `SELECT j.id::text,j.generation,j.lease_token::text,
			COALESCE((SELECT p.operation_id::text FROM app.wh_b1b_proof p
			  WHERE p.job_id=j.id AND p.job_generation=j.generation AND p.lease_token=j.lease_token
			    AND p.kind='claim' AND NOT p.resolved
			  ORDER BY p.recorded_at DESC LIMIT 1),'')
			FROM app.meli_notification_jobs j
			JOIN app.wh_b1b_bucket b ON b.id=j.wh_b1b_bucket_id
			WHERE j.application_id=$1 AND j.topic=ANY($2::text[]) AND j.dead_at IS NULL
			  AND j.attempts >= $3 AND j.lease_token IS NOT NULL AND j.lease_until <= clock_timestamp()
			  AND b.status='active'
			ORDER BY j.lease_until,j.id LIMIT $4`,
			req.AppID, req.Topics, b1bMaxAttempts, limit)
		if err != nil {
			return err
		}
		for drows.Next() {
			var id, token, opID string
			var gen int64
			if err := drows.Scan(&id, &gen, &token, &opID); err != nil {
				drows.Close()
				return err
			}
			declared[id] = expiredCandidate{generation: gen, token: token, opID: opID}
			if opID != "" {
				declaredOps = append(declaredOps, opID)
			}
		}
		drows.Close()
		if err := drows.Err(); err != nil {
			return err
		}
		if err := d1LockOperationIDs(ctx, tx, declaredOps); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT j.id::text,j.wh_b1b_bucket_id::text,j.store_id::text,
			j.owner_user_id::text,j.application_id,j.parent_seller_id,j.notification_user_id,
			j.topic,j.resource_id,j.generation,j.lease_token::text,
			COALESCE((SELECT p.operation_id::text FROM app.wh_b1b_proof p
			  WHERE p.job_id=j.id AND p.job_generation=j.generation AND p.lease_token=j.lease_token
			    AND p.kind='claim' AND NOT p.resolved
			  ORDER BY p.recorded_at DESC LIMIT 1),'')
			FROM app.meli_notification_jobs j
			JOIN app.wh_b1b_bucket b ON b.id=j.wh_b1b_bucket_id
			WHERE j.application_id=$1 AND j.topic=ANY($2::text[]) AND j.dead_at IS NULL
			  AND j.attempts >= $3 AND j.lease_token IS NOT NULL AND j.lease_until <= clock_timestamp()
			  AND b.status='active'
			ORDER BY j.lease_until,j.id LIMIT $4 FOR UPDATE OF j SKIP LOCKED`,
			req.AppID, req.Topics, b1bMaxAttempts, limit)
		if err != nil {
			return err
		}
		type expiredRow struct {
			job   b1bClaimedRow
			token string
		}
		var jobs []expiredRow
		bucketSet := map[string]bool{}
		for rows.Next() {
			var e expiredRow
			var bucketID, currentOp string
			if err := rows.Scan(&e.job.ID, &bucketID, &e.job.StoreID, &e.job.OwnerID,
				&e.job.AppID, &e.job.ParentID, &e.job.ChildID, &e.job.Topic, &e.job.ResourceID,
				&e.job.Generation, &e.token, &currentOp); err != nil {
				rows.Close()
				return err
			}
			dc, ok := declared[e.job.ID]
			if !ok || dc.generation != e.job.Generation || dc.token != e.token || dc.opID != currentOp {
				rows.Close()
				return ErrB1BReconcileRequired
			}
			delete(declared, e.job.ID)
			e.job.BucketID = bucketID
			jobs = append(jobs, e)
			bucketSet[bucketID] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(declared) != 0 {
			return ErrB1BReconcileRequired
		}
		if len(jobs) == 0 {
			return nil
		}
		if err := b1bGuardAppShared(ctx, tx, req.AppID); err != nil {
			return err
		}
		bucketIDs := make([]string, 0, len(bucketSet))
		for id := range bucketSet {
			bucketIDs = append(bucketIDs, id)
		}
		sort.Strings(bucketIDs)
		buckets := map[string]b1bBucket{}
		for _, id := range bucketIDs {
			b, err := b1bLockBucket(ctx, tx, id)
			if err != nil {
				return err
			}
			if b.Status != "active" {
				return ErrB1BBucketState
			}
			buckets[id] = b
		}
		counts := map[string]int{}
		for _, e := range jobs {
			var bid string
			err := tx.QueryRow(ctx, `UPDATE app.meli_notification_jobs SET
				dead_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,last_failure='lease_expired'
				WHERE id=$1 AND lease_token=$2::uuid AND lease_until <= clock_timestamp()
				  AND generation=$3 AND dead_at IS NULL AND wh_b1b_bucket_id=$4
				RETURNING wh_b1b_bucket_id::text`, e.job.ID, e.token, e.job.Generation, e.job.BucketID).Scan(&bid)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			b := buckets[bid]
			_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
				(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,parent_seller_id,
				 notification_user_id,topic,resource_id,job_id,job_generation,lease_token,resolved,expires_at)
				VALUES(gen_random_uuid(),'recovery','expired_terminal',$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::uuid,true,clock_timestamp()+interval '30 days')`,
				b.ID, e.job.StoreID, e.job.OwnerID, e.job.AppID, e.job.ParentID, e.job.ChildID,
				e.job.Topic, e.job.ResourceID, e.job.ID, e.job.Generation, e.token)
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_proof SET resolved=true
				WHERE job_id=$1 AND job_generation=$2 AND lease_token=$3::uuid AND kind='claim' AND NOT resolved`,
				e.job.ID, e.job.Generation, e.token)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BReconcileRequired
			}
			counts[bid]++
			out.Expired++
		}
		for _, bid := range bucketIDs {
			n := counts[bid]
			if n == 0 {
				continue
			}
			b := buckets[bid]
			tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				active_used=active_used-$3,dead_used=dead_used+$3,proof_used=proof_used+$3,
				proof_normal_reserved=proof_normal_reserved-$3,proof_recovery_reserved=proof_recovery_reserved-$3
				WHERE id=$1 AND status='active' AND epoch=$2 AND active_used>=$3
				  AND proof_normal_reserved>=$3 AND proof_recovery_reserved>=$3`, b.ID, b.Epoch, n)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("%w: B1B multi-row terminal ledger update", ErrCapacity)
			}
			if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return out
}

type B1BPruneRequest struct {
	Batch int
}

type B1BPruneResult struct {
	B1BExecution
	ReceiptsDeleted int
	DeadDeleted     int
	ProofsDeleted   int
}

func (p PostgresInbox) B1BPrune(ctx context.Context, req B1BPruneRequest) B1BPruneResult {
	var out B1BPruneResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		limit := req.Batch
		if limit <= 0 || limit > 500 {
			limit = 500
		}
		type delta struct{ official, compensation, dead, proof int }
		deltas := map[string]*delta{}
		var deadApps []string
		get := func(id string) *delta {
			d := deltas[id]
			if d == nil {
				d = &delta{}
				deltas[id] = d
			}
			return d
		}
		// F-03: declare every operation referenced by the cleanup set (rank 1)
		// before deleting job/proof rows. The DELETE statements below recheck
		// the same predicates and reject any drift outside the declared set.
		deadJobIDs := map[string]bool{}
		expiredProofOps := map[string]bool{}
		opAdded := map[string]bool{}
		var declaredOps []string
		addOp := func(id string) {
			if id == "" || opAdded[id] {
				return
			}
			opAdded[id] = true
			declaredOps = append(declaredOps, id)
		}
		drows, err := tx.Query(ctx, `SELECT d.id::text, COALESCE(p.operation_id::text,''),
			COALESCE(p.original_operation_id::text,'')
			FROM (SELECT j.id FROM app.meli_notification_jobs j
			      WHERE j.wh_b1b_bucket_id IS NOT NULL AND j.dead_at IS NOT NULL
			        AND j.dead_at < clock_timestamp()-interval '30 days'
			        AND NOT EXISTS (SELECT 1 FROM app.wh_b1b_proof q WHERE q.job_id=j.id AND NOT q.resolved)
			      ORDER BY j.dead_at,j.id LIMIT $1) d
			LEFT JOIN app.wh_b1b_proof p ON p.job_id=d.id`, limit)
		if err != nil {
			return err
		}
		for drows.Next() {
			var jobID, opID, origOpID string
			if err := drows.Scan(&jobID, &opID, &origOpID); err != nil {
				drows.Close()
				return err
			}
			deadJobIDs[jobID] = true
			addOp(opID)
			addOp(origOpID)
		}
		drows.Close()
		if err := drows.Err(); err != nil {
			return err
		}
		prows, err := tx.Query(ctx, `SELECT operation_id::text,COALESCE(original_operation_id::text,'')
			FROM app.wh_b1b_proof
			WHERE resolved AND expires_at <= clock_timestamp()
			ORDER BY expires_at,operation_id LIMIT $1`, limit)
		if err != nil {
			return err
		}
		for prows.Next() {
			var opID, origOpID string
			if err := prows.Scan(&opID, &origOpID); err != nil {
				prows.Close()
				return err
			}
			expiredProofOps[opID] = true
			addOp(opID)
			addOp(origOpID)
		}
		prows.Close()
		if err := prows.Err(); err != nil {
			return err
		}
		if err := d1LockOperationIDs(ctx, tx, declaredOps); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH doomed AS (
			SELECT id FROM app.meli_notification_inbox
			WHERE wh_b1b_bucket_id IS NOT NULL
			  AND ((source='compensation' AND enqueued_at < clock_timestamp()-interval '2 hours')
			    OR (source<>'compensation' AND enqueued_at < clock_timestamp()-interval '7 days'))
			ORDER BY enqueued_at,id LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		DELETE FROM app.meli_notification_inbox i USING doomed d WHERE i.id=d.id
		RETURNING i.wh_b1b_bucket_id::text,i.source`, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var bucketID, source string
			if err := rows.Scan(&bucketID, &source); err != nil {
				rows.Close()
				return err
			}
			d := get(bucketID)
			if source == "compensation" {
				d.compensation++
			} else {
				d.official++
			}
			out.ReceiptsDeleted++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// Unresolved proofs permanently block dead-job cleanup for that job.
		rows, err = tx.Query(ctx, `WITH doomed AS (
			SELECT j.id FROM app.meli_notification_jobs j
			WHERE j.wh_b1b_bucket_id IS NOT NULL AND j.dead_at IS NOT NULL
			  AND j.dead_at < clock_timestamp()-interval '30 days'
			  AND NOT EXISTS (SELECT 1 FROM app.wh_b1b_proof p WHERE p.job_id=j.id AND NOT p.resolved)
			ORDER BY j.dead_at,j.id LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		DELETE FROM app.meli_notification_jobs j USING doomed d WHERE j.id=d.id
		RETURNING j.id::text,j.wh_b1b_bucket_id::text,j.application_id`, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var jobID, bucketID, appID string
			if err := rows.Scan(&jobID, &bucketID, &appID); err != nil {
				rows.Close()
				return err
			}
			if !deadJobIDs[jobID] {
				rows.Close()
				return ErrB1BReconcileRequired
			}
			delete(deadJobIDs, jobID)
			get(bucketID).dead++
			deadApps = append(deadApps, appID)
			out.DeadDeleted++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(deadJobIDs) != 0 {
			return ErrB1BReconcileRequired
		}
		rows, err = tx.Query(ctx, `WITH doomed AS (
			SELECT operation_id FROM app.wh_b1b_proof
			WHERE resolved AND expires_at <= clock_timestamp()
			ORDER BY expires_at,operation_id LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		DELETE FROM app.wh_b1b_proof p USING doomed d WHERE p.operation_id=d.operation_id
		RETURNING p.operation_id::text,p.bucket_id::text`, limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var opID, bucketID string
			if err := rows.Scan(&opID, &bucketID); err != nil {
				rows.Close()
				return err
			}
			if !expiredProofOps[opID] {
				rows.Close()
				return ErrB1BReconcileRequired
			}
			delete(expiredProofOps, opID)
			get(bucketID).proof++
			out.ProofsDeleted++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(expiredProofOps) != 0 {
			return ErrB1BReconcileRequired
		}
		ids := make([]string, 0, len(deltas))
		for id := range deltas {
			ids = append(ids, id)
		}
		if err := b1bGuardAppsShared(ctx, tx, deadApps); err != nil {
			return err
		}
		sort.Strings(ids)
		for _, id := range ids {
			d := deltas[id]
			b, err := b1bLockBucket(ctx, tx, id)
			if err != nil {
				return err
			}
			if b.Status != "active" {
				return ErrB1BBucketState
			}
			tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				official_used=official_used-$2,compensation_used=compensation_used-$3,
				dead_used=dead_used-$4,proof_used=proof_used-$5
				WHERE id=$1 AND status='active' AND epoch=$6
				  AND official_used>=$2 AND compensation_used>=$3 AND dead_used>=$4 AND proof_used>=$5`,
				b.ID, d.official, d.compensation, d.dead, d.proof, b.Epoch)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("%w: B1B prune ledger update", ErrCapacity)
			}
			if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return out
}

type B1BRepairRequest struct {
	OpID        string
	Kind        string // dead_job or receipt
	TargetID    string
	BucketID    string
	BucketEpoch string
	Reason      string
}

type B1BRepairResult struct {
	B1BExecution
	Status string
}

func (p PostgresInbox) B1BRepair(ctx context.Context, req B1BRepairRequest) B1BRepairResult {
	var out B1BRepairResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.OpID) || !b1bValidUUID(req.TargetID) || !b1bValidUUID(req.BucketID) ||
			!b1bValidUUID(req.BucketEpoch) || (req.Kind != "dead_job" && req.Kind != "receipt") {
			return ErrB1BInvalidInput
		}
		if err := b1bLockOperation(ctx, tx, req.OpID); err != nil {
			return err
		}
		if existing, err := b1bGetProof(ctx, tx, req.OpID); err == nil {
			if existing.Kind != "repair" || ptrVal(existing.JobID) != req.TargetID {
				return ErrB1BOperationConflict
			}
			out.Status = "idempotent"
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		b0, err := b1bGetBucket(ctx, tx, req.BucketID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoBucket
			}
			return err
		}
		if b0.Status != "active" || b0.Epoch != req.BucketEpoch {
			return ErrB1BBucketState
		}
		// Lock target first (rank 3), then bucket/ledger (rank 5c).
		var targetBucket string
		var source string
		var dead bool
		if req.Kind == "dead_job" {
			err = tx.QueryRow(ctx, `SELECT COALESCE(wh_b1b_bucket_id::text,''),dead_at IS NOT NULL
				FROM app.meli_notification_jobs WHERE id=$1 FOR UPDATE`, req.TargetID).Scan(&targetBucket, &dead)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoEligibleJob
			}
			if err != nil {
				return err
			}
			if !dead || targetBucket != req.BucketID {
				return ErrB1BBucketState
			}
		} else {
			err = tx.QueryRow(ctx, `SELECT COALESCE(wh_b1b_bucket_id::text,''),source,
				((source='compensation' AND enqueued_at < clock_timestamp()-interval '2 hours')
				 OR (source<>'compensation' AND enqueued_at < clock_timestamp()-interval '7 days'))
				FROM app.meli_notification_inbox WHERE id=$1 FOR UPDATE`, req.TargetID).Scan(&targetBucket, &source, &dead)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoEligibleJob
			}
			if err != nil {
				return err
			}
			if !dead || targetBucket != req.BucketID {
				return ErrB1BBucketState
			}
		}
		if req.Kind == "dead_job" {
			if err := b1bGuardAppShared(ctx, tx, b0.AppID); err != nil {
				return err
			}
		}
		b, err := b1bLockBucket(ctx, tx, req.BucketID)
		if err != nil {
			return err
		}
		if b.Status != "active" || b.Epoch != req.BucketEpoch {
			return ErrB1BBucketState
		}
		// Refuse to "repair" while the snapshot disagrees with the ledger.
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
		// Reserve one normal proof unit, preserving C_min recovery headroom.
		tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET proof_normal_reserved=proof_normal_reserved+1
			WHERE id=$1 AND status='active' AND epoch=$2
			  AND proof_limit >= proof_used + proof_normal_reserved + 1 + proof_recovery_reserved + $3::integer`,
			b.ID, b.Epoch, b1bCMinUnits)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrB1BProofCapacity
		}
		var deletedBucket string
		if req.Kind == "dead_job" {
			err = tx.QueryRow(ctx, `DELETE FROM app.meli_notification_jobs j
				WHERE j.id=$1 AND j.wh_b1b_bucket_id=$2 AND j.dead_at IS NOT NULL
				  AND NOT EXISTS (SELECT 1 FROM app.wh_b1b_proof p WHERE p.job_id=j.id AND NOT p.resolved)
				RETURNING j.wh_b1b_bucket_id::text`, req.TargetID, req.BucketID).Scan(&deletedBucket)
		} else {
			err = tx.QueryRow(ctx, `DELETE FROM app.meli_notification_inbox i
				WHERE i.id=$1 AND i.wh_b1b_bucket_id=$2
				  AND ((i.source='compensation' AND i.enqueued_at < clock_timestamp()-interval '2 hours')
				    OR (i.source<>'compensation' AND i.enqueued_at < clock_timestamp()-interval '7 days'))
				RETURNING i.wh_b1b_bucket_id::text`, req.TargetID, req.BucketID).Scan(&deletedBucket)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrB1BReconcileRequired
		}
		if err != nil {
			return err
		}
		// Write the repair proof and convert the reservation into used.
		_, err = tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
			(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,
			 job_id,resolved,expires_at)
			VALUES($1,'repair','deleted',$2,$3,$4,$5,$6,true,clock_timestamp()+interval '30 days')`,
			req.OpID, b.ID, b.StoreID, b.OwnerID, b.AppID, req.TargetID)
		if err != nil {
			return err
		}
		if req.Kind == "dead_job" {
			tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				dead_used=dead_used-1,proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved-1
				WHERE id=$1 AND status='active' AND epoch=$2 AND dead_used>=1 AND proof_normal_reserved>=1`, b.ID, b.Epoch)
		} else if source == "compensation" {
			tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				compensation_used=compensation_used-1,proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved-1
				WHERE id=$1 AND status='active' AND epoch=$2 AND compensation_used>=1 AND proof_normal_reserved>=1`, b.ID, b.Epoch)
		} else {
			tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				official_used=official_used-1,proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved-1
				WHERE id=$1 AND status='active' AND epoch=$2 AND official_used>=1 AND proof_normal_reserved>=1`, b.ID, b.Epoch)
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("%w: B1B repair ledger update", ErrCapacity)
		}
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
		out.Status = "deleted"
		return nil
	})
	return out
}

type B1BRecoverRequest struct {
	OpID                string
	OriginalOperationID string
	OriginalStartedAt   time.Time
	BucketID            string
	BucketEpoch         string
	JobID               string
	JobGeneration       int64
	LeaseToken          string
}

type B1BRecoverResult struct {
	B1BExecution
	Status string
	Proof  *B1BProof
}

func (p PostgresInbox) B1BRecoverOperation(ctx context.Context, req B1BRecoverRequest) B1BRecoverResult {
	var out B1BRecoverResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if !b1bValidUUID(req.OpID) || !b1bValidUUID(req.OriginalOperationID) ||
			!b1bValidUUID(req.BucketID) || !b1bValidUUID(req.BucketEpoch) {
			return ErrB1BInvalidInput
		}
		// Acquire both rank-1 keys in physical order before reading either
		// proof. A collision must retain the original operation's non-blocking
		// fence, even though the new operation can normally wait.
		newKey, originalKey := "op:"+req.OpID, "op:"+req.OriginalOperationID
		opPlan := newD1LockPlan()
		if b1bHashKey(newKey) != b1bHashKey(originalKey) {
			opPlan.add(b1bRankOperation, newKey, d1LockExclusive)
		}
		opPlan.add(b1bRankOperation, originalKey, d1LockTryExclusive)
		ok, err := opPlan.apply(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			return ErrB1BRecoveryFenceBusy
		}
		if existing, err := b1bGetProof(ctx, tx, req.OpID); err == nil {
			if existing.Kind != "recovery" ||
				ptrVal(existing.OriginalOperationID) != req.OriginalOperationID ||
				existing.BucketID != req.BucketID ||
				(req.JobID != "" && ptrVal(existing.JobID) != req.JobID) ||
				(req.JobGeneration > 0 && ptrVal64(existing.JobGeneration) != req.JobGeneration) ||
				(req.LeaseToken != "" && ptrVal(existing.LeaseToken) != req.LeaseToken) {
				return ErrB1BOperationConflict
			}
			live, err := b1bProofLive(ctx, tx, existing.ExpiresAt)
			if err != nil {
				return err
			}
			if !live {
				return ErrB1BProofExpired
			}
			b, err := b1bGetBucket(ctx, tx, req.BucketID)
			if err != nil {
				return err
			}
			if b.Epoch != req.BucketEpoch {
				return ErrB1BBucketState
			}
			out.Status = "idempotent"
			out.Proof = &existing
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// The original operation is now fenced. Read its proof to discover the
		// lock keys, then acquire store (rank 2), job (rank 3), and only then
		// the bucket/ledger (rank 5c).
		original, origErr := b1bGetProof(ctx, tx, req.OriginalOperationID)
		if origErr != nil && !errors.Is(origErr, pgx.ErrNoRows) {
			return origErr
		}
		if origErr == nil {
			live, err := b1bProofLive(ctx, tx, original.ExpiresAt)
			if err != nil {
				return err
			}
			if !live {
				return ErrB1BProofExpired
			}
			if err := b1bLockStoreShared(ctx, tx, original.StoreID, original.OwnerID); err != nil {
				return err
			}
			if original.JobID != nil && b1bValidUUID(*original.JobID) {
				var one int
				err := tx.QueryRow(ctx, `SELECT 1 FROM app.meli_notification_jobs WHERE id=$1 FOR UPDATE`,
					*original.JobID).Scan(&one)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
			}
		} else {
			b0, err := b1bGetBucket(ctx, tx, req.BucketID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrB1BNoBucket
				}
				return err
			}
			if b0.Status != "active" || b0.Epoch != req.BucketEpoch {
				return ErrB1BBucketState
			}
			if err := b1bLockStoreShared(ctx, tx, b0.StoreID, b0.OwnerID); err != nil {
				return err
			}
			if req.JobID != "" {
				if !b1bValidUUID(req.JobID) {
					return ErrB1BInvalidInput
				}
				var one int
				err := tx.QueryRow(ctx, `SELECT 1 FROM app.meli_notification_jobs WHERE id=$1 FOR UPDATE`,
					req.JobID).Scan(&one)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
			}
		}
		if origErr == nil && original.Kind == "claim" && !original.Resolved {
			if err := b1bGuardAppShared(ctx, tx, original.AppID); err != nil {
				return err
			}
		}
		b, err := b1bLockBucket(ctx, tx, req.BucketID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoBucket
			}
			return err
		}
		if b.Status != "active" || b.Epoch != req.BucketEpoch {
			return ErrB1BBucketState
		}
		if errors.Is(origErr, pgx.ErrNoRows) {
			// Absence is meaningful only inside the retention window; after
			// cleanup a missing proof can no longer prove non-commitment.
			ok, err := b1bOpWindowOK(ctx, tx, req.OriginalStartedAt, b1bProofRetention)
			if err != nil {
				return err
			}
			if !ok {
				return ErrB1BProofExpired
			}
			tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET proof_used=proof_used+1
				WHERE id=$1 AND status='active' AND epoch=$2
				  AND proof_used + proof_normal_reserved + proof_recovery_reserved < proof_limit
				  AND proof_limit >= proof_used + proof_normal_reserved + proof_recovery_reserved + 1`, b.ID, b.Epoch)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BProofCapacity
			}
			proof, err := b1bInsertRecoveryProof(ctx, tx, req.OpID, req.OriginalOperationID, "not_committed", b,
				req.JobID, req.JobGeneration, req.LeaseToken)
			if err != nil {
				return err
			}
			if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
				return err
			}
			out.Status = "not_committed"
			out.Proof = &proof
			return nil
		}
		if original.BucketID != b.ID || original.StoreID != b.StoreID ||
			original.OwnerID != b.OwnerID || original.AppID != b.AppID {
			return ErrB1BReconcileRequired
		}
		if original.Kind != "claim" {
			out.Status = original.Result
			out.Proof = &original
			return nil
		}
		if original.Resolved {
			out.Status = "already_resolved"
			out.Proof = &original
			return nil
		}
		if original.JobID == nil || original.JobGeneration == nil || original.LeaseToken == nil {
			return ErrB1BReconcileRequired
		}
		jobID, gen, token := *original.JobID, *original.JobGeneration, *original.LeaseToken
		if (req.JobID != "" && req.JobID != jobID) ||
			(req.JobGeneration > 0 && req.JobGeneration != gen) ||
			(req.LeaseToken != "" && req.LeaseToken != token) {
			return ErrB1BOperationConflict
		}
		var job b1bClaimedRow
		var currentToken *string
		var leaseUntil *time.Time
		var currentGen int64
		var deadAt *time.Time
		err = tx.QueryRow(ctx, `SELECT j.id::text,j.store_id::text,j.owner_user_id::text,j.parent_seller_id,
			j.application_id,j.notification_user_id,j.topic,j.resource_id,j.generation,j.attempts,
			j.lease_token::text,j.lease_until,j.dead_at,COALESCE(j.wh_b1b_bucket_id::text,'')
			FROM app.meli_notification_jobs j WHERE j.id=$1 FOR UPDATE`, jobID).Scan(
			&job.ID, &job.StoreID, &job.OwnerID, &job.ParentID, &job.AppID, &job.ChildID,
			&job.Topic, &job.ResourceID, &currentGen, &job.Attempts, &currentToken, &leaseUntil,
			&deadAt, &job.BucketID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrB1BReconcileRequired
		}
		if err != nil {
			return err
		}
		if job.BucketID != b.ID {
			return ErrB1BReconcileRequired
		}
		job.Generation = currentGen
		if deadAt != nil || currentToken == nil || *currentToken != token {
			return ErrB1BReconcileRequired
		}
		var status string
		if currentGen > gen {
			tag, err := tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
				lease_token=NULL,lease_until=NULL,attempts=0,last_failure=NULL,
				pending_since=clock_timestamp(),available_at=clock_timestamp()
				WHERE id=$1 AND lease_token=$2::uuid AND generation=$3 AND dead_at IS NULL`,
				job.ID, token, currentGen)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrB1BLeaseLost
			}
			status = "superseded_requeued"
			// Ordinary claim outcome unit covers this recovery result.
			tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
				proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved-1
				WHERE id=$1 AND status='active' AND epoch=$2 AND proof_normal_reserved>=1`, b.ID, b.Epoch)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("%w: B1B recovery outcome ledger", ErrCapacity)
			}
		} else if currentGen != gen {
			return ErrB1BStaleGeneration
		} else {
			var leaseLive bool
			if err := tx.QueryRow(ctx, `SELECT lease_until > clock_timestamp() FROM app.meli_notification_jobs WHERE id=$1`, job.ID).Scan(&leaseLive); err != nil {
				return err
			}
			if leaseLive {
				// Still a valid lease: no state change is legal. Return the
				// existing claim result read-only (no new durable write).
				if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
					return err
				}
				proof := original
				proof.Kind = "recovery"
				out.Status = "claimed"
				out.Proof = &proof
				return nil
			}
			terminal := job.Attempts >= b1bMaxAttempts
			var tag pgconn.CommandTag
			if terminal {
				tag, err = tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
					dead_at=clock_timestamp(),lease_token=NULL,lease_until=NULL,last_failure='lease_expired'
					WHERE id=$1 AND lease_token=$2::uuid AND lease_until <= clock_timestamp()
					  AND generation=$3 AND dead_at IS NULL`, job.ID, token, gen)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return ErrB1BLeaseLost
				}
				status = "expired_terminal"
				tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
					active_used=active_used-1,dead_used=dead_used+1,proof_used=proof_used+1,
					proof_normal_reserved=proof_normal_reserved-1,
					proof_recovery_reserved=proof_recovery_reserved-1
					WHERE id=$1 AND status='active' AND epoch=$2 AND active_used>=1
					  AND proof_normal_reserved>=1 AND proof_recovery_reserved>=1`, b.ID, b.Epoch)
			} else {
				tag, err = tx.Exec(ctx, `UPDATE app.meli_notification_jobs SET
					lease_token=NULL,lease_until=NULL,last_failure='lease_expired',
					available_at=clock_timestamp()
					WHERE id=$1 AND lease_token=$2::uuid AND lease_until <= clock_timestamp()
					  AND generation=$3 AND dead_at IS NULL`, job.ID, token, gen)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return ErrB1BLeaseLost
				}
				status = "expired_requeued"
				tag, err = tx.Exec(ctx, `UPDATE app.wh_b1b_bucket SET
					proof_used=proof_used+1,proof_normal_reserved=proof_normal_reserved-1
					WHERE id=$1 AND status='active' AND epoch=$2 AND proof_normal_reserved>=1`, b.ID, b.Epoch)
			}
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("%w: B1B recovery ledger update", ErrCapacity)
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_proof SET resolved=true
			WHERE operation_id=$1 AND NOT resolved`, req.OriginalOperationID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrB1BReconcileRequired
		}
		proof, err := b1bInsertRecoveryProof(ctx, tx, req.OpID, req.OriginalOperationID, status, b, job.ID, gen, token)
		if err != nil {
			return err
		}
		if err := b1bAssertBucketConsistent(ctx, tx, b.ID); err != nil {
			return err
		}
		out.Status = status
		out.Proof = &proof
		return nil
	})
	return out
}

func b1bInsertRecoveryProof(ctx context.Context, tx pgx.Tx, opID, originalOpID, result string, b b1bBucket,
	jobID string, gen int64, token string) (B1BProof, error) {
	var jobArg, genArg, tokenArg any
	if b1bValidUUID(jobID) {
		jobArg = jobID
		genArg = gen
	}
	if b1bValidUUID(token) {
		tokenArg = token
	}
	_, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_proof
		(operation_id,original_operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,job_id,job_generation,
		 lease_token,resolved,expires_at)
		VALUES($1,$2::uuid,'recovery',$3,$4,$5,$6,$7,$8,$9,$10::uuid,true,clock_timestamp()+interval '30 days')`,
		opID, originalOpID, result, b.ID, b.StoreID, b.OwnerID, b.AppID, jobArg, genArg, tokenArg)
	if err != nil {
		return B1BProof{}, err
	}
	return b1bGetProof(ctx, tx, opID)
}

type B1BAdmissionVerifyResult struct {
	B1BExecution
	Status   string // committed, not_committed, writer_active, expired
	BucketID string
	Source   string
}

func (p PostgresInbox) B1BVerifyAdmission(ctx context.Context, a B1BAdmission) B1BAdmissionVerifyResult {
	var out B1BAdmissionVerifyResult
	out.B1BExecution = b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bValidateScope(a.Scope); err != nil {
			return err
		}
		if !b1bValidSource(a.Source) {
			return ErrB1BInvalidSource
		}
		ok, err := b1bLockWriterExclusiveTry(ctx, tx)
		if err != nil {
			return err
		}
		if !ok {
			out.Status = "writer_active"
			return nil
		}
		ok, err = b1bLock(ctx, tx, b1bRankResource,
			"receipt:"+a.Scope.StoreID+":"+a.Scope.OwnerID+":"+a.Scope.ParentID+":"+a.Scope.ApplicationID+":"+a.Topic+":"+a.ResourceID, "try")
		if err != nil {
			return err
		}
		if !ok {
			out.Status = "writer_active"
			return nil
		}
		var bucketID string
		err = tx.QueryRow(ctx, `SELECT COALESCE(wh_b1b_bucket_id::text,''),source
			FROM app.meli_notification_inbox
			WHERE store_id=$1 AND owner_user_id=$2 AND application_id=$3
			  AND notification_user_id=$4 AND topic=$5 AND resource_id=$6 AND event_key=$7`,
			a.Scope.StoreID, a.Scope.OwnerID, a.Scope.ApplicationID, a.Scope.ChildID,
			a.Topic, a.ResourceID, a.EventKey).Scan(&bucketID, &out.Source)
		if errors.Is(err, pgx.ErrNoRows) {
			retention := b1bOfficialRetention
			if a.Source == "compensation" {
				retention = b1bCompensationRetention
			}
			ok, err := b1bOpWindowOK(ctx, tx, a.ReceivedAt, retention)
			if err != nil {
				return err
			}
			if !ok {
				out.Status = "expired"
				return nil
			}
			out.Status = "not_committed"
			return nil
		}
		if err != nil {
			return err
		}
		out.Status = "committed"
		out.BucketID = bucketID
		return nil
	})
	if out.State != B1BCommitted {
		return out
	}
	switch out.Status {
	case "writer_active":
		out.State = B1BCommitUnknown
		out.Err = ErrB1BRecoveryFenceBusy
	case "expired":
		out.State = B1BCommitUnknown
		out.Err = ErrB1BProofExpired
	}
	return out
}
