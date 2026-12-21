package notifications

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Isolation parameters, not approved production throughput or wait SLA.
// Each observation must be renewed by the existing background caller;
// expired/non-observed candidates must not hold the app hostage. The cap
// is a hard control-plane memory/storage bound, not an admission quota.
const d1IntentWaiterLimit = 4096
const d1IntentObservationSeconds = 30

// Caller holds the per-app intent row lock. This records eligibility hints,
// not authority: the page transaction still rechecks scope, configuration,
// water level, cooldown and intent token under its original locks. It does
// not create a second executable queue or store payloads.
func d1RegisterEligibility(ctx context.Context, tx pgx.Tx, req d1IntentRequest, version int64) (bool, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM app.wh_b1b_intent_waiter
		WHERE application_id=$1 AND (observed_until<=clock_timestamp() OR config_version<>$2)`, req.AppID, version); err != nil {
		return false, err
	}
	var exists bool
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*)::int,COALESCE(bool_or(owner=$2 AND operation=$3),false)
		FROM app.wh_b1b_intent_waiter WHERE application_id=$1`,
		req.AppID, req.Owner, req.Operation).Scan(&count, &exists); err != nil {
		return false, err
	}
	if !exists && count >= d1IntentWaiterLimit {
		return false, ErrCapacity
	}
	// All ages come from database time. Re-observing the same page cannot
	// move it forward; a changed page/config is a new candidate.
	if _, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_intent_waiter
		(application_id,owner,operation,page_key,eligible_since,observed_until,config_version)
		SELECT $1,$2,$3,$4,n,n+make_interval(secs=>$5),$6 FROM (SELECT clock_timestamp() AS n) AS db
		ON CONFLICT(application_id,owner,operation) DO UPDATE SET
		eligible_since=CASE WHEN wh_b1b_intent_waiter.page_key=EXCLUDED.page_key
			THEN wh_b1b_intent_waiter.eligible_since ELSE EXCLUDED.eligible_since END,
		page_key=EXCLUDED.page_key, observed_until=EXCLUDED.observed_until,
		config_version=EXCLUDED.config_version`, req.AppID, req.Owner, req.Operation, req.PageKey,
		float64(d1IntentObservationSeconds), version); err != nil {
		return false, err
	}
	var owner, operation string
	if err := tx.QueryRow(ctx, `SELECT owner,operation FROM app.wh_b1b_intent_waiter
		WHERE application_id=$1 ORDER BY eligible_since,owner COLLATE "C",operation COLLATE "C" LIMIT 1`,
		req.AppID).Scan(&owner, &operation); err != nil {
		return false, err
	}
	return owner == req.Owner && operation == req.Operation, nil
}
