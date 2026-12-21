package meli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type CopyBatchHistory struct {
	Items      []CopyBatchStatus `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

type copyBatchHistoryCursor struct {
	CreatedAt time.Time
	ID        string
	Active    bool
}

func (s *Service) encodeCopyBatchHistoryCursor(owner string, c copyBatchHistoryCursor) (string, error) {
	if s.cipher == nil {
		return "", ErrCopyBatchesDisabled
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sealed, err := s.cipher.Seal(string(raw), []byte("copy-batch-history|v1|"+strings.ToLower(owner)))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *Service) decodeCopyBatchHistoryCursor(owner, value string) (copyBatchHistoryCursor, error) {
	var c copyBatchHistoryCursor
	if value == "" {
		return c, nil
	}
	if s.cipher == nil || len(value) > 512 {
		return c, ErrCopyBatchInvalid
	}
	sealed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return c, ErrCopyBatchInvalid
	}
	raw, err := s.cipher.Open(sealed, []byte("copy-batch-history|v1|"+strings.ToLower(owner)))
	if err != nil || json.Unmarshal([]byte(raw), &c) != nil || c.CreatedAt.IsZero() || !validUUID(c.ID) {
		return c, ErrCopyBatchInvalid
	}
	return c, nil
}

// Select authorized batches before pagination, then aggregate the bounded
// page within the same snapshot. Never read each batch via another API call.
func (s *Service) ListCopyBatches(ctx context.Context, owner string, limit int, cursor, requestID string) (CopyBatchHistory, error) {
	return s.listCopyBatches(ctx, owner, limit, cursor, requestID, false)
}

// Active batches use the same authorization and pagination as history, but
// omit terminal rows before pagination. The cursor is bound to this scope.
func (s *Service) ListActiveCopyBatches(ctx context.Context, owner string, limit int, cursor string) (CopyBatchHistory, error) {
	return s.listCopyBatches(ctx, owner, limit, cursor, "", true)
}

func (s *Service) listCopyBatches(ctx context.Context, owner string, limit int, cursor, requestID string, active bool) (CopyBatchHistory, error) {
	var out CopyBatchHistory
	if s == nil || s.db == nil || s.copyWorkerAccess == nil {
		return out, ErrCopyBatchesDisabled
	}
	if !validUUID(owner) || limit < 1 || limit > 50 || (requestID != "" && (!validUUID(requestID) || cursor != "")) {
		return out, ErrCopyBatchInvalid
	}
	c, err := s.decodeCopyBatchHistoryCursor(owner, cursor)
	if err != nil {
		return out, err
	}
	if cursor != "" && c.Active != active {
		return out, ErrCopyBatchInvalid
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
		return out, err
	}
	var created *time.Time
	var id *string
	if cursor != "" {
		created = &c.CreatedAt
		id = &c.ID
	}
	var req *string
	if requestID != "" {
		req = &requestID
	}
	rows, err := tx.Query(ctx, `WITH page AS MATERIALIZED (
 SELECT b.* FROM app.meli_copy_batches b WHERE b.owner_user_id=$1::uuid
 AND ($2::timestamptz IS NULL OR b.created_at<$2 OR (b.created_at=$2 AND b.id>$3::uuid))
 AND ($4::uuid IS NULL OR b.request_id=$4)
 AND (NOT $7::boolean OR b.state IN ('resolving','copying'))
 AND EXISTS (SELECT 1 FROM app.meli_copy_batch_selections a WHERE a.owner_user_id=b.owner_user_id AND a.batch_id=b.id)
 AND NOT EXISTS (
 WITH RECURSIVE chain AS (
 SELECT b.id,b.parent_batch_id,0 depth
 UNION ALL SELECT ancestor.id,ancestor.parent_batch_id,c.depth+1 FROM chain c
 JOIN app.meli_copy_batches ancestor ON ancestor.id=c.parent_batch_id AND ancestor.owner_user_id=b.owner_user_id WHERE c.depth<4
 ) SELECT 1 FROM app.meli_copy_batch_selections a JOIN chain c ON c.id=a.batch_id
 LEFT JOIN app.meli_store_connections st ON st.id=a.store_id AND st.owner_user_id=a.owner_user_id
 WHERE a.owner_user_id=b.owner_user_id
 AND (st.id IS NULL OR NOT ((a.owner_user_id::text||'/'||a.store_id::text)=ANY($5::text[]))))
 ORDER BY b.created_at DESC,b.id LIMIT $6
)
SELECT b.id::text,b.request_id::text,b.state,b.plan_revision,b.control_version,b.paused_at,
 b.created_at,b.updated_at,b.finished_at,b.cancelled_at,COALESCE(coordinator.state,''),b.parent_batch_id::text,
 (SELECT id::text FROM app.meli_copy_batches child WHERE child.owner_user_id=b.owner_user_id AND child.parent_batch_id=b.id),
 (SELECT count(*) FROM app.meli_copy_batch_selections a WHERE a.owner_user_id=b.owner_user_id AND a.batch_id=b.id)::int,
 counts.completed,counts.active,counts.review,counts.rejected,counts.cancelled,
 groups.completed,groups.active,groups.review, timing.running,timing.waiting,timing.active,timing.due
FROM page b
LEFT JOIN app.meli_copy_tasks coordinator ON coordinator.owner_user_id=b.owner_user_id AND coordinator.batch_id=b.id AND coordinator.task_kind='batch_resolve'
CROSS JOIN LATERAL (
 SELECT count(*) FILTER (WHERE bucket='completed')::int completed,
 count(*) FILTER (WHERE bucket='active')::int active,count(*) FILTER (WHERE bucket='needs_review')::int review,
 count(*) FILTER (WHERE bucket='rejected')::int rejected,count(*) FILTER (WHERE bucket='cancelled')::int cancelled
 FROM (
 SELECT CASE WHEN g.state='completed' THEN 'completed'
 WHEN a.state='rejected' THEN 'rejected' WHEN a.state='cancelled' THEN 'cancelled'
 WHEN a.state IN ('unresolved','needs_review') OR g.state IN ('blocked','needs_review') THEN 'needs_review'
 WHEN (a.state IN ('pending_identity','resolved') AND coordinator.state IN ('queued','running','retry_wait'))
 OR (a.state='grouped' AND t.state IN ('queued','running','retry_wait')) THEN 'active' ELSE 'needs_review' END bucket
 FROM app.meli_copy_batch_selections a
 LEFT JOIN app.meli_copy_batch_groups g ON g.owner_user_id=a.owner_user_id AND g.batch_id=a.batch_id AND g.id=a.group_id
 LEFT JOIN app.meli_copy_tasks t ON t.owner_user_id=a.owner_user_id AND t.batch_id=a.batch_id AND t.batch_group_id=a.group_id AND t.task_kind='batch_group_copy'
 WHERE a.owner_user_id=b.owner_user_id AND a.batch_id=b.id
 ) buckets
) counts
CROSS JOIN LATERAL (
 SELECT count(*) FILTER(WHERE state='completed')::int completed,count(*) FILTER(WHERE state='released')::int active,
 count(*) FILTER(WHERE state IN ('blocked','needs_review'))::int review
 FROM app.meli_copy_batch_groups WHERE owner_user_id=b.owner_user_id AND batch_id=b.id
 ) groups
CROSS JOIN LATERAL (
 SELECT count(*) FILTER(WHERE state='running' AND lease_until>clock_timestamp())::int running,
 count(*) FILTER(WHERE state='retry_wait' AND next_due_at>clock_timestamp() AND COALESCE(error_code,'')<>'segment_pending')::int waiting,
 count(*) FILTER(WHERE state IN ('queued','running','retry_wait'))::int active,
 min(next_due_at) FILTER(WHERE state='retry_wait' AND next_due_at>clock_timestamp() AND COALESCE(error_code,'')<>'segment_pending') due
 FROM app.meli_copy_tasks WHERE owner_user_id=b.owner_user_id AND batch_id=b.id
) timing ORDER BY b.created_at DESC,b.id`, owner, created, id, req, p.keys, limit+1, active)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Items = make([]CopyBatchStatus, 0, limit)
	for rows.Next() {
		var b CopyBatchStatus
		st := &b.Stats
		if err := rows.Scan(&b.ID, &b.RequestID, &b.State, &b.PlanRevision, &b.ControlVersion, &b.PausedAt, &b.CreatedAt, &b.UpdatedAt, &b.FinishedAt, &b.CancelledAt, &b.CoordinatorState, &b.ParentBatchID, &b.SuccessorID, &st.SelectionCount, &st.CompletedRows, &st.ActiveRows, &st.NeedsReviewRows, &st.RejectedRows, &st.CancelledRows, &st.CompletedProducts, &st.ActiveGroups, &st.NeedsReviewGroups, &b.RunningTasks, &b.WaitingTasks, &b.ActiveTasks, &b.NextDueAt); err != nil {
			return CopyBatchHistory{}, err
		}
		st.DeduplicatedRows = st.CompletedRows - st.CompletedProducts
		if b.CoordinatorState == "" || st.DeduplicatedRows < 0 || st.SelectionCount != st.CompletedRows+st.ActiveRows+st.NeedsReviewRows+st.RejectedRows+st.CancelledRows {
			return CopyBatchHistory{}, ErrCopyBatchInvalid
		}
		b.DisplayState = copyBatchDisplay(b)
		out.Items = append(out.Items, b)
	}
	if err := rows.Err(); err != nil {
		return CopyBatchHistory{}, err
	}
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
		last := out.Items[limit-1]
		out.NextCursor, err = s.encodeCopyBatchHistoryCursor(owner, copyBatchHistoryCursor{CreatedAt: last.CreatedAt, ID: last.ID, Active: active})
		if err != nil {
			return CopyBatchHistory{}, err
		}
	}
	return out, nil
}

func copyBatchDisplay(b CopyBatchStatus) string {
	if b.FinishedAt != nil {
		return b.State
	}
	if b.PausedAt != nil {
		if b.RunningTasks > 0 {
			return "pausing"
		}
		return "paused"
	}
	if b.RunningTasks > 0 {
		return "running"
	}
	if b.ActiveTasks > 0 && b.WaitingTasks == b.ActiveTasks {
		return "retry_wait"
	}
	return "queued"
}
func copyBatchReason(code string) (string, string) {
	switch code {
	case "":
		return "", ""
	case "user_cancelled":
		return "用户已取消", "核对剩余商品的安全续接资格"
	case "rate_limited":
		return "平台限流", "等待系统自动重试"
	case "authorization_changed", "authorization_unavailable", "site_not_authorized", "marketplace_mapping_unverified":
		return "店铺授权或站点信息变化", "核实店铺和站点授权"
	case "identity_conflict":
		return "商品同款身份无法确认", "核实商品身份，不要重复复制"
	case "batch_capacity_exceeded":
		return "批次读取或证据达到上限", "人工核实未完成商品"
	case "transient", "segment_pending":
		return "等待继续处理", "等待系统恢复"
	default:
		return "结果待核实", "请勿重复复制，先核对任务状态"
	}
}
