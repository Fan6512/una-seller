package notifications

import (
	"context"
	"crypto/rand"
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

// Stage-3 isolated D1/D2 shared contracts. These helpers are used only by the
// isolated candidate entrypoints and tests. They are deliberately not wired
// into API startup, production configuration, migrations or the live Worker.

const (
	b1bRankScope      = 2
	b1bRankDependency = 4
	b1bRankAppGuard   = 5

	d1IntentMaxWindow = 5 * time.Second
)

var (
	ErrD1OutcomeUnknown = errors.New("D1 transaction outcome or intent cleanup unconfirmed")
	ErrD1IntentBusy     = errors.New("D1 background intent is already active")
	ErrD1IntentYield    = errors.New("D1 realtime write yields to active background intent")
	ErrD1AppGuardBusy   = errors.New("D1 application guard is busy")
	ErrD1IntentConflict = errors.New("D1 background intent token, epoch or configuration changed")
	ErrD1IntentExpired  = errors.New("D1 background intent deadline expired")
	ErrD1Water          = fmt.Errorf("%w: App32 background water level", ErrCapacity)
)

// A joined rollback error can contain a retryable business cause. Never
// let an unconfirmed transaction cross an error-only boundary as that cause.
func d1ExecutionError(exec B1BExecution) error {
	switch exec.State {
	case B1BCommitted:
		return nil
	case B1BConfirmedRollback:
		return exec.Err
	default:
		return ErrD1OutcomeUnknown
	}
}

// Abort only after a confirmed rollback; an uncertain outcome must retain
// its original intent for fenced recovery/expiry, not release it to retries.
func d1PageExecutionError(exec B1BExecution, abort func() error) error {
	if exec.State == B1BConfirmedRollback {
		if err := abort(); err != nil {
			return ErrD1OutcomeUnknown
		}
	}
	return d1ExecutionError(exec)
}

type d1LockMode uint8

const (
	d1LockShared d1LockMode = iota + 1
	d1LockExclusive
	d1LockTryShared
	d1LockTryExclusive
)

func (m d1LockMode) exclusive() bool { return m == d1LockExclusive || m == d1LockTryExclusive }
func (m d1LockMode) try() bool       { return m == d1LockTryShared || m == d1LockTryExclusive }

// d1LockRequest is a logical request before physical collision normalization.
// The physical key is the two-int advisory pair (namespace+rank, hash(key)).
// Two logical keys that collide at the same physical pair are merged with the
// strongest mode before acquisition; they never upgrade after being taken.
type d1LockRequest struct {
	Rank int
	Key  string
	Mode d1LockMode
}

type d1PhysicalKey struct {
	Rank int
	ID   int32
}

type d1LockPlan struct {
	modes map[d1PhysicalKey]d1LockMode
}

func newD1LockPlan() *d1LockPlan {
	return &d1LockPlan{modes: make(map[d1PhysicalKey]d1LockMode)}
}

func (p *d1LockPlan) add(rank int, key string, mode d1LockMode) {
	if mode == 0 {
		mode = d1LockExclusive
	}
	k := d1PhysicalKey{Rank: rank, ID: b1bHashKey(key)}
	old, ok := p.modes[k]
	if !ok {
		p.modes[k] = mode
		return
	}
	p.modes[k] = d1StrongerMode(old, mode)
}

func d1StrongerMode(a, b d1LockMode) d1LockMode {
	strength := func(m d1LockMode) int {
		switch m {
		case d1LockExclusive:
			return 4
		case d1LockTryExclusive:
			return 3
		case d1LockShared:
			return 2
		case d1LockTryShared:
			return 1
		}
		return 0
	}
	if strength(b) > strength(a) {
		return b
	}
	return a
}

func (p *d1LockPlan) sorted() []d1LockRequest {
	keys := make([]d1PhysicalKey, 0, len(p.modes))
	for k := range p.modes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Rank != keys[j].Rank {
			return keys[i].Rank < keys[j].Rank
		}
		return keys[i].ID < keys[j].ID
	})
	out := make([]d1LockRequest, 0, len(keys))
	for _, k := range keys {
		out = append(out, d1LockRequest{Rank: k.Rank, Key: fmt.Sprintf("id:%d", k.ID), Mode: p.modes[k]})
	}
	return out
}

// apply takes the full sorted plan. A failed try returns (false, nil) so the
// caller must roll back the entire transaction; no partial plan survives.
func (p *d1LockPlan) apply(ctx context.Context, tx pgx.Tx) (bool, error) {
	keys := make([]d1PhysicalKey, 0, len(p.modes))
	for k := range p.modes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Rank != keys[j].Rank {
			return keys[i].Rank < keys[j].Rank
		}
		return keys[i].ID < keys[j].ID
	})
	for _, k := range keys {
		mode := p.modes[k]
		ns := int32(b1bAdvisoryNamespace + k.Rank)
		d1TraceStage(ctx, fmt.Sprintf("lock:%d", k.Rank))
		var ok bool
		var err error
		switch mode {
		case d1LockShared:
			_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock_shared($1::int,$2::int)`, ns, k.ID)
			ok = true
		case d1LockExclusive:
			_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int,$2::int)`, ns, k.ID)
			ok = true
		case d1LockTryShared:
			err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock_shared($1::int,$2::int)`, ns, k.ID).Scan(&ok)
		case d1LockTryExclusive:
			err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1::int,$2::int)`, ns, k.ID).Scan(&ok)
		}
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

func d1LockKey(ctx context.Context, tx pgx.Tx, rank int, key string, mode d1LockMode) (bool, error) {
	plan := newD1LockPlan()
	plan.add(rank, key, mode)
	return plan.apply(ctx, tx)
}

func d1LockAlias(ctx context.Context, tx pgx.Tx, alias string, mode d1LockMode) error {
	if alias == "" {
		return ErrB1BInvalidInput
	}
	ok, err := d1LockKey(ctx, tx, b1bRankScope, "alias:"+alias, mode)
	if err != nil {
		return err
	}
	if !ok {
		return ErrScopeUnavailable
	}
	return nil
}

func d1LockAliases(ctx context.Context, tx pgx.Tx, aliases []string, mode d1LockMode) error {
	plan := newD1LockPlan()
	for _, alias := range aliases {
		if alias == "" {
			return ErrB1BInvalidInput
		}
		plan.add(b1bRankScope, "alias:"+alias, mode)
	}
	ok, err := plan.apply(ctx, tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrScopeUnavailable
	}
	return nil
}

// d1LockOperationIDs declares the complete rank-1 operation set before any
// lower-rank target row is locked. Callers must pass every referenced
// operation up front; never acquire another rank-1 key after this call.
func d1LockOperationIDs(ctx context.Context, tx pgx.Tx, opIDs []string) error {
	plan := newD1LockPlan()
	seen := map[string]bool{}
	for _, id := range opIDs {
		if id == "" || seen[id] {
			continue
		}
		if !b1bValidUUID(id) {
			return ErrB1BInvalidInput
		}
		seen[id] = true
		plan.add(b1bRankOperation, "op:"+id, d1LockExclusive)
	}
	if len(plan.modes) == 0 {
		return nil
	}
	if _, err := plan.apply(ctx, tx); err != nil {
		return err
	}
	return nil
}

func d1LockCooldown(ctx context.Context, tx pgx.Tx, storeID, ownerID, parentID, appID string) error {
	key := "cooldown:" + storeID + ":" + ownerID + ":" + parentID + ":" + appID
	ok, err := d1LockKey(ctx, tx, b1bRankDependency, key, d1LockExclusive)
	if err != nil {
		return err
	}
	if !ok {
		return ErrD1AppGuardBusy
	}
	return nil
}

func d1ResourceKey(scope B1BScope, topic, resourceID string) string {
	return "receipt:" + scope.StoreID + ":" + scope.OwnerID + ":" + scope.ParentID + ":" +
		scope.ApplicationID + ":" + topic + ":" + resourceID
}

func d1AddResourcePlan(plan *d1LockPlan, scope B1BScope, topic, resourceID string) {
	plan.add(b1bRankResource, d1ResourceKey(scope, topic, resourceID), d1LockExclusive)
}

func d1LockResource(ctx context.Context, tx pgx.Tx, scope B1BScope, topic, resourceID string) error {
	plan := newD1LockPlan()
	d1AddResourcePlan(plan, scope, topic, resourceID)
	ok, err := plan.apply(ctx, tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrD1AppGuardBusy
	}
	return nil
}

// d1TentativeScope is deliberately nonlocking. The production resolver
// includes FOR SHARE, which must not precede the rank-2 advisory plan.
func d1TentativeScope(ctx context.Context, tx pgx.Tx, alias string) (storeScope, error) {
	rows, err := tx.Query(ctx, strings.TrimSuffix(scopeCandidatesSQL, " FOR SHARE"), alias)
	if err != nil {
		return storeScope{}, err
	}
	matches, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (storeScope, error) {
		var scope storeScope
		var ready bool
		err := row.Scan(&scope.storeID, &scope.ownerID, &scope.parentID, &ready)
		return scope, err
	})
	if err != nil {
		return storeScope{}, err
	}
	if len(matches) != 1 {
		return storeScope{}, ErrScope
	}
	return matches[0], nil
}

// d1ResolveScopeGuarded uses a tentative lookup solely to construct the
// complete rank-2 plan. The authorization decision is repeated under the
// alias and store guards; a changed mapping rolls back rather than adding
// a lower physical key to a partially acquired plan.
func d1ResolveScopeGuarded(ctx context.Context, tx pgx.Tx, alias, appID string) (B1BScope, int64, error) {
	tentative, err := d1TentativeScope(ctx, tx, alias)
	if err != nil {
		return B1BScope{}, 0, err
	}
	plan := newD1LockPlan()
	if err := d1AddAliasScopePlan(plan, []string{alias, tentative.parentID}, tentative.storeID, d1LockShared); err != nil {
		return B1BScope{}, 0, err
	}
	if ok, err := plan.apply(ctx, tx); err != nil {
		return B1BScope{}, 0, err
	} else if !ok {
		return B1BScope{}, 0, ErrScopeUnavailable
	}
	scope, err := resolveScope(ctx, tx, alias)
	if err != nil {
		return B1BScope{}, 0, err
	}
	if scope != tentative {
		return B1BScope{}, 0, ErrScopeUnavailable
	}
	if err := b1bLockStoreShared(ctx, tx, scope.storeID, scope.ownerID); err != nil {
		return B1BScope{}, 0, err
	}
	full := B1BScope{StoreID: scope.storeID, OwnerID: scope.ownerID, ParentID: scope.parentID,
		ChildID: alias, ApplicationID: appID}
	auth, ready, err := b1bStoreReady(ctx, tx, full, 0)
	if err != nil {
		return B1BScope{}, 0, err
	}
	if !ready {
		return B1BScope{}, 0, ErrScopeUnavailable
	}
	return full, auth, nil
}

// d1LockReadCoordination is an isolated, fail-closed rank-4 fence. SHARE
// conflicts with every INSERT/UPDATE/DELETE, including insertion of a
// previously absent app row. NOWAIT avoids extending admission waits.
// Replace this conservative table-wide fence with a jointly enforced
// per-app writer contract before production activation.
func d1LockReadCoordination(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `LOCK TABLE app.meli_order_read_coordination IN SHARE MODE NOWAIT`)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
		return ErrCapacity
	}
	return err
}

func d1StoreAliases(ctx context.Context, tx pgx.Tx, storeID string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT seller_id,
		COALESCE((SELECT array_agg(m.value->>'user_id') FROM jsonb_array_elements(marketplaces) m(value)),'{}')
		FROM app.meli_store_connections WHERE id=$1`, storeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, ErrScope
	}
	var parent string
	var children []string
	if err := rows.Scan(&parent, &children); err != nil {
		return nil, err
	}
	out := append([]string{parent}, children...)
	sort.Strings(out)
	// dedupe
	if len(out) > 1 {
		j := 1
		for i := 1; i < len(out); i++ {
			if out[i] != out[j-1] {
				out[j] = out[i]
				j++
			}
		}
		out = out[:j]
	}
	return out, rows.Err()
}

// d1AdvanceAuthRevision is the isolated authorization transition writer. It
// locks the complete old/new/parent alias set exclusively and advances the
// non-reusable generation in the same transaction. It has no production caller.
func d1AdvanceAuthRevision(ctx context.Context, p PostgresInbox, storeID string, newMarketplaces string, status string) (int64, error) {
	var out int64
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		oldAliases, err := d1StoreAliases(ctx, tx, storeID)
		if err != nil {
			return err
		}
		aliases := append([]string{}, oldAliases...)
		if newMarketplaces != "" {
			// Parse candidate new aliases conservatively from the JSONB array
			// using the database's own text projection.
			rows, err := tx.Query(ctx, `SELECT m.value->>'user_id' FROM jsonb_array_elements($1::jsonb) m(value)
				WHERE m.value->>'user_id' IS NOT NULL`, newMarketplaces)
			if err != nil {
				return err
			}
			for rows.Next() {
				var alias string
				if err := rows.Scan(&alias); err != nil {
					rows.Close()
					return err
				}
				aliases = append(aliases, alias)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		plan := newD1LockPlan()
		plan.add(b1bRankScope, "scope:store:"+storeID, d1LockExclusive)
		for _, alias := range aliases {
			if alias != "" {
				plan.add(b1bRankScope, "alias:"+alias, d1LockExclusive)
			}
		}
		if ok, err := plan.apply(ctx, tx); err != nil {
			return err
		} else if !ok {
			return ErrScopeUnavailable
		}
		if newMarketplaces != "" {
			err = tx.QueryRow(ctx, `UPDATE app.meli_store_connections SET
				marketplaces=$2::jsonb,
				status=CASE WHEN $3::text<>'' THEN $3::text ELSE status END,
				wh_b1b_auth_revision=wh_b1b_auth_revision+1,
				updated_at=clock_timestamp()
				WHERE id=$1 RETURNING wh_b1b_auth_revision`, storeID, newMarketplaces, status).Scan(&out)
		} else {
			err = tx.QueryRow(ctx, `UPDATE app.meli_store_connections SET
				status=CASE WHEN $2::text<>'' THEN $2::text ELSE status END,
				wh_b1b_auth_revision=wh_b1b_auth_revision+1,
				updated_at=clock_timestamp()
				WHERE id=$1 RETURNING wh_b1b_auth_revision`, storeID, status).Scan(&out)
		}
		return err
	})
	if err := d1ExecutionError(exec); err != nil {
		return 0, err
	}
	return out, nil
}

func b1bEnsureAppConfig(ctx context.Context, tx pgx.Tx, appID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_app_config(application_id)
		VALUES($1) ON CONFLICT (application_id) DO NOTHING`, appID)
	return err
}

type d1AppConfig struct {
	ActiveLimit int
	Version     int64
}

func d1LoadAppConfig(ctx context.Context, tx pgx.Tx, appID string) (d1AppConfig, error) {
	var cfg d1AppConfig
	err := tx.QueryRow(ctx, `SELECT active_limit,version FROM app.wh_b1b_app_config WHERE application_id=$1`, appID).
		Scan(&cfg.ActiveLimit, &cfg.Version)
	return cfg, err
}

func d1AppActiveSum(ctx context.Context, tx pgx.Tx, appID string) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT COALESCE(sum(active_used),0)::int
		FROM app.wh_b1b_bucket WHERE application_id=$1 AND status='active'`, appID).Scan(&n)
	return n, err
}

type d1IntentRequest struct {
	AppID     string
	Owner     string
	Operation string
	PageKey   string
	Window    time.Duration
}

type d1Intent struct {
	AppID         string
	Token         string
	Epoch         int64
	State         string
	ConfigVersion int64
	CreatedAt     time.Time
	Deadline      time.Time
}

func d1ValidateIntentRequest(req d1IntentRequest) (time.Duration, error) {
	if !idPattern.MatchString(req.AppID) || (req.Owner != "replay" && req.Owner != "discovery" && req.Owner != "compensation") ||
		len(req.Operation) == 0 || len(req.Operation) > 256 || len(req.PageKey) == 0 || len(req.PageKey) > 512 {
		return 0, ErrB1BInvalidInput
	}
	w := req.Window
	if w == 0 {
		w = 2 * time.Second
	}
	if w < 20*time.Millisecond || w > d1IntentMaxWindow {
		return 0, ErrB1BInvalidInput
	}
	return w, nil
}

// D1IntentRegister is a short control transaction. It locks only the bounded
// per-app intent row and never waits for business or ledger locks. A live
// PENDING/EXECUTING intent is never renewed; an expired one is recovered by
// the database clock before a new epoch/token may be registered.
func (p PostgresInbox) D1IntentRegister(ctx context.Context, req d1IntentRequest) (d1Intent, error) {
	var out d1Intent
	var deferred bool
	window, err := d1ValidateIntentRequest(req)
	if err != nil {
		return out, err
	}
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL synchronous_commit=on`); err != nil {
			return err
		}
		cfg, err := d1LoadAppConfig(ctx, tx, req.AppID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrB1BNoBucket
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_intent(application_id)
			VALUES($1) ON CONFLICT (application_id) DO NOTHING`, req.AppID); err != nil {
			return err
		}
		var state string
		var epoch int64
		var token *string
		var deadline *time.Time
		var cfgVersion int64
		var owner, operation string
		if err := tx.QueryRow(ctx, `SELECT state,epoch,token::text,deadline,config_version,owner,operation
			FROM app.wh_b1b_intent WHERE application_id=$1 FOR UPDATE NOWAIT`, req.AppID).
			Scan(&state, &epoch, &token, &deadline, &cfgVersion, &owner, &operation); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "55P03" {
				return ErrD1IntentBusy
			}
			return err
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT $1 IN ('PENDING','EXECUTING') AND $2::timestamptz > clock_timestamp()`,
			state, deadline).Scan(&active); err != nil {
			return err
		}
		// An executing operation cannot reserve a second turn, even with a different page.
		if active && owner == req.Owner && operation == req.Operation {
			return ErrD1IntentBusy
		}
		// Commit the waiting observation even when another intent is active.
		// A busy caller must release its connection; it retries from its
		// existing durable page/cursor rather than parking a DB transaction.
		winner, err := d1RegisterEligibility(ctx, tx, req, cfg.Version)
		if err != nil {
			return err
		}
		if active || !winner {
			deferred = true
			return nil
		}
		if state == "PENDING" || state == "EXECUTING" {
			// Expired by DB clock: recover before registering a new epoch.
			if _, err := tx.Exec(ctx, `UPDATE app.wh_b1b_intent SET state='EXPIRED',updated_at=clock_timestamp()
				WHERE application_id=$1 AND epoch=$2 AND state=$3`, req.AppID, epoch, state); err != nil {
				return err
			}
			state = "EXPIRED"
		}
		if err := tx.QueryRow(ctx, `UPDATE app.wh_b1b_intent SET
			epoch=epoch+1,token=gen_random_uuid(),state='PENDING',owner=$2,operation=$3,page_key=$4,
			config_version=$5,created_at=clock_timestamp(),
			deadline=clock_timestamp()+make_interval(secs => $6::double precision),
			next_eligible_at=clock_timestamp(),
			updated_at=clock_timestamp()
			WHERE application_id=$1 AND epoch=$7 AND state=$8
			RETURNING token::text,epoch,state,config_version,created_at,deadline`,
			req.AppID, req.Owner, req.Operation, req.PageKey, cfg.Version, window.Seconds(), epoch, state).
			Scan(&out.Token, &out.Epoch, &out.State, &out.ConfigVersion, &out.CreatedAt, &out.Deadline); err != nil {
			return ErrD1IntentConflict
		}
		// Grant consumes this observation, so a subsequent eligible page
		// joins the back of the waiting set instead of preserving old age.
		if _, err := tx.Exec(ctx, `DELETE FROM app.wh_b1b_intent_waiter
			WHERE application_id=$1 AND owner=$2 AND operation=$3`, req.AppID, req.Owner, req.Operation); err != nil {
			return err
		}
		out.AppID = req.AppID
		return nil
	})
	if err := d1ExecutionError(exec); err != nil {
		return d1Intent{}, err
	}
	if deferred {
		return d1Intent{}, ErrD1IntentBusy
	}
	return out, nil
}

type d1AppWater struct {
	PreActive     int
	ActiveLimit   int
	ConfigVersion int64
}

// b1bAcquireAppExclusive is the background water-level gate. It starts with
// try-X (never S->X), rechecks intent/config/water with independent READ
// COMMITTED statements, then consumes the PENDING intent once with a DB-clock
// conditional row update at rank 5b.
func b1bAcquireAppExclusive(ctx context.Context, tx pgx.Tx, appID, token string, epoch int64) (d1AppWater, error) {
	var w d1AppWater
	if !b1bValidUUID(token) || epoch <= 0 {
		return w, ErrB1BInvalidInput
	}
	ok, err := d1LockKey(ctx, tx, b1bRankAppGuard, "app:"+appID, d1LockTryExclusive)
	if err != nil {
		return w, err
	}
	if !ok {
		return w, ErrD1AppGuardBusy
	}
	var state string
	var curEpoch, cfgVersion int64
	var curToken *string
	var live bool
	if err := tx.QueryRow(ctx, `SELECT state,epoch,token::text,config_version,deadline>clock_timestamp()
		FROM app.wh_b1b_intent WHERE application_id=$1`, appID).
		Scan(&state, &curEpoch, &curToken, &cfgVersion, &live); err != nil {
		return w, err
	}
	if state != "PENDING" || curToken == nil || *curToken != token || curEpoch != epoch || !live {
		return w, ErrD1IntentConflict
	}
	cfg, err := d1LoadAppConfig(ctx, tx, appID)
	if err != nil {
		return w, err
	}
	if cfg.Version != cfgVersion {
		return w, ErrD1IntentConflict
	}
	pre, err := d1AppActiveSum(ctx, tx, appID)
	if err != nil {
		return w, err
	}
	var consumed string
	err = tx.QueryRow(ctx, `UPDATE app.wh_b1b_intent SET state='EXECUTING',updated_at=clock_timestamp()
		WHERE application_id=$1 AND token=$2::uuid AND epoch=$3 AND state='PENDING'
		  AND deadline>clock_timestamp()
		RETURNING state`, appID, token, epoch).Scan(&consumed)
	if errors.Is(err, pgx.ErrNoRows) {
		return w, ErrD1IntentConflict
	}
	if err != nil {
		return w, err
	}
	w = d1AppWater{PreActive: pre, ActiveLimit: cfg.ActiveLimit, ConfigVersion: cfg.Version}
	return w, nil
}

// b1bRecheckIntentLedger is called after all rank-5c ledger rows are locked
// and before any ledger delta is applied. A lock wait that crosses the intent
// deadline rolls the whole transaction back.
func b1bRecheckIntentLedger(ctx context.Context, tx pgx.Tx, appID, token string, epoch int64) error {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.wh_b1b_intent i
			JOIN app.wh_b1b_app_config c USING (application_id)
			WHERE i.application_id=$1 AND i.token=$2::uuid AND i.epoch=$3
			  AND i.state='EXECUTING' AND i.deadline>clock_timestamp()
			  AND i.config_version=c.version)`, appID, token, epoch).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrD1IntentExpired
	}
	return nil
}

func b1bCheckAppWater(ctx context.Context, tx pgx.Tx, appID string, delta int) error {
	cfg, err := d1LoadAppConfig(ctx, tx, appID)
	if err != nil {
		return err
	}
	pre, err := d1AppActiveSum(ctx, tx, appID)
	if err != nil {
		return err
	}
	if pre+delta > cfg.ActiveLimit {
		return ErrD1Water
	}
	return nil
}

func b1bFinalizeIntentTx(ctx context.Context, tx pgx.Tx, appID, token string, epoch int64, state string) error {
	switch state {
	case "DONE", "DEFER", "EXPIRED":
	default:
		return ErrB1BInvalidInput
	}
	tag, err := tx.Exec(ctx, `UPDATE app.wh_b1b_intent SET state=$4,updated_at=clock_timestamp()
		WHERE application_id=$1 AND token=$2::uuid AND epoch=$3 AND state='EXECUTING'`,
		appID, token, epoch, state)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrD1IntentConflict
	}
	return nil
}

// D1IntentAbort recovers an intent whose business transaction rolled back or
// whose process failed before finalization. It is bounded to the exact token
// and epoch and uses the database clock for expiry.
func (p PostgresInbox) D1IntentAbort(ctx context.Context, appID, token string, epoch int64) error {
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT state FROM app.wh_b1b_intent
			WHERE application_id=$1 FOR UPDATE`, appID).Scan(&state); err != nil {
			return err
		}
		if state != "PENDING" && state != "EXECUTING" {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE app.wh_b1b_intent SET
			state=CASE WHEN deadline<=clock_timestamp() THEN 'EXPIRED' ELSE 'DEFER' END,
			updated_at=clock_timestamp()
			WHERE application_id=$1 AND token=$2::uuid AND epoch=$3 AND state IN ('PENDING','EXECUTING')`,
			appID, token, epoch)
		return err
	})
	return d1ExecutionError(exec)
}

// D1IntentRecover runs bounded control-plane recovery: expired active intents
// become EXPIRED; old terminal rows return to IDLE without creating history.
func (p PostgresInbox) D1IntentRecover(ctx context.Context, appID string) error {
	exec := b1bRun(ctx, p.DB, func(tx pgx.Tx) error {
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE app.wh_b1b_intent SET
			state=CASE
				WHEN state IN ('PENDING','EXECUTING') AND deadline<=clock_timestamp() THEN 'EXPIRED'
				WHEN state IN ('DONE','DEFER','EXPIRED') THEN 'IDLE'
				ELSE state END,
			updated_at=clock_timestamp()
			WHERE application_id=$1`, appID)
		return err
	})
	return d1ExecutionError(exec)
}

// b1bGuardAppShared is used by realtime transactions that actually change A.
// It prechecks intent, takes a bounded try-S app guard, then rechecks intent
// with an independent statement. Any conflict requires full rollback.
func b1bGuardAppShared(ctx context.Context, tx pgx.Tx, appID string) error {
	return b1bGuardAppsShared(ctx, tx, []string{appID})
}

// Acquire the full physical rank-5 plan before any bucket lock. Both sides
// of the try-lock check the durable intent; rollback on any busy app.
func b1bGuardAppsShared(ctx context.Context, tx pgx.Tx, appIDs []string) error {
	if len(appIDs) == 0 {
		return nil
	}
	check := func() error {
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM app.wh_b1b_intent
			WHERE application_id=ANY($1::text[]) AND state IN ('PENDING','EXECUTING')
			  AND deadline > clock_timestamp())`, appIDs).Scan(&active); err != nil {
			return err
		}
		if active {
			return ErrD1IntentYield
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	plan := newD1LockPlan()
	for _, appID := range appIDs {
		plan.add(b1bRankAppGuard, "app:"+appID, d1LockTryShared)
	}
	ok, err := plan.apply(ctx, tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrD1AppGuardBusy
	}
	return check()
}

// d1ValidateAttemptID validates an optional per-attempt admission proof id.
func d1ValidAttemptID(s string) bool {
	if s == "" {
		return true
	}
	var u pgtype.UUID
	return u.Scan(s) == nil && u.Valid
}

func d1NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("d1 uuid entropy unavailable")
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

type B1BAdmissionAttemptVerifyRequest struct {
	AttemptID string
	StartedAt time.Time
	Admission *B1BAdmission
}

type B1BAdmissionAttemptVerifyResult struct {
	B1BExecution
	Status string // committed, not_committed, writer_active, expired
	Proof  *B1BProof
}

// B1BVerifyAdmissionAttempt verifies one admission attempt independently of
// every other attempt or later successful delivery of the same event. A
// missing attempt row is meaningful only inside the retention window and
// after excluding every writer with the exclusive try-fence.
func (p PostgresInbox) B1BVerifyAdmissionAttempt(ctx context.Context, req B1BAdmissionAttemptVerifyRequest) B1BAdmissionAttemptVerifyResult {
	var out B1BAdmissionAttemptVerifyResult
	if !b1bValidUUID(req.AttemptID) {
		return B1BAdmissionAttemptVerifyResult{B1BExecution: B1BExecution{State: B1BConfirmedRollback, Err: ErrB1BInvalidInput}}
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
		opOK, err := b1bLock(ctx, tx, b1bRankOperation, "op:"+req.AttemptID, "try")
		if err != nil {
			return err
		}
		if !opOK {
			out.Status = "writer_active"
			return nil
		}
		proof, err := b1bGetProof(ctx, tx, req.AttemptID)
		if errors.Is(err, pgx.ErrNoRows) {
			ok, err := b1bOpWindowOK(ctx, tx, req.StartedAt, b1bProofRetention)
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
		if proof.Kind != "admission" {
			return ErrB1BOperationConflict
		}
		if a := req.Admission; a != nil {
			if proof.StoreID != a.Scope.StoreID || proof.OwnerID != a.Scope.OwnerID ||
				ptrVal(proof.ParentID) != a.Scope.ParentID || ptrVal(proof.ChildID) != a.Scope.ChildID ||
				proof.AppID != a.Scope.ApplicationID || ptrVal(proof.Topic) != a.Topic ||
				ptrVal(proof.ResourceID) != a.ResourceID || ptrVal(proof.EventKey) != a.EventKey ||
				ptrVal(proof.Source) != a.Source {
				return ErrB1BOperationConflict
			}
		}
		live, err := b1bProofLive(ctx, tx, proof.ExpiresAt)
		if err != nil {
			return err
		}
		if !live {
			out.Status = "expired"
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

// D1ApplyIsolatedSchema applies the isolated stage-3 candidate DDL. It is
// exported only for cross-package isolated tests; production migrations never
// call it.
func D1ApplyIsolatedSchema(ctx context.Context, db *pgxpool.Pool) error {
	return b1bApplyCandidate(ctx, db)
}
