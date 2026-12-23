package meli

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type CopyBatchCapabilities struct {
	History  bool     `json:"history"`
	Control  bool     `json:"control"`
	Admit    bool     `json:"admit"`
	Execute  bool     `json:"execute"`
	StoreIDs []string `json:"store_ids"`
	Reason   string   `json:"reason_code,omitempty"`
}

// Policy and readiness are sampled from one snapshot. This is a hint only;
// every individual mutation repeats its own authorization and health checks.
func (s *Service) CopyBatchCapabilities(ctx context.Context, owner string) (CopyBatchCapabilities, error) {
	out := CopyBatchCapabilities{StoreIDs: []string{}, Reason: "copy_batch_api_disabled"}
	if s == nil || s.db == nil || !validUUID(owner) {
		return out, nil
	}
	// Legacy isolated endpoints remain for QA, not the new desktop workflow.
	// Do not advertise formal history/admission without a policy.
	if s.copyWorkerAccess == nil {
		if s.CopyBatchCoordinatorEnabled() {
			out.Reason = "copy_batch_legacy_isolated"
		}
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	p := s.copyWorkerAccess
	if err := p.lock(ctx, tx, false, ErrCopyBatchesDisabled); err != nil {
		out.Reason = "copy_batch_unavailable"
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT id::text FROM app.meli_store_connections
      WHERE owner_user_id=$1::uuid AND status='connected' AND marketplaces_status='verified' AND operations_enabled
      AND (owner_user_id::text||'/'||id::text)=ANY($2::text[]) ORDER BY id`, owner, p.keys)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return out, err
		}
		out.StoreIDs = append(out.StoreIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()
	out.History, out.Control = true, true
	out.Reason = "copy_batch_execution_unavailable"
	if s.copyBatchUnavailable.Load() || len(out.StoreIDs) == 0 {
		return out, nil
	}
	out.Execute = p.lockExecution(ctx, tx, true, ErrCopyBatchesDisabled) == nil
	out.Admit = out.Execute && p.lock(ctx, tx, true, ErrCopyBatchesDisabled) == nil
	if out.Admit {
		out.Reason = ""
	} else if out.Execute {
		out.Reason = "copy_batch_admission_closed"
	}
	return out, nil
}
