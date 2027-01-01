package meli

import (
	"context"
	"time"
)

// A single read-only pass over a bounded owner queue. Windows are explicit
// absolute instants. Missing receipts, deadlines or policy fail closed.
// This does not grant a write permit or schedule another pass.
type recoveryJob struct {
	product, request, logistic string
	originalRevision           int64
	confirmation               PublicationConfirmation
	retryAfter                 time.Time
}
type recoveryOutcome struct {
	original PublicationRecord
	decision string
	result   PublicationResult
}

func (s *Service) recoveryBatch(ctx context.Context, owner string, now, start, end time.Time, jobs []recoveryJob) ([]recoveryOutcome, error) {
	if len(jobs) > 500 || now.IsZero() || start.IsZero() || !end.After(start) || end.Sub(start) > 24*time.Hour {
		return nil, ErrPublicationNotReady
	}
	out := make([]recoveryOutcome, len(jobs))
	inputs := make([]recoveryPreviewInput, len(jobs))
	cache := make(map[string][]PublicationRecord)
	for i, j := range jobs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := j.confirmation
		records, ok := cache[j.product]
		var err error
		if !ok {
			records, err = s.PublicationRecords(ctx, owner, j.product)
			if len(cache) < 32 && len(records) <= 100 {
				cache[j.product] = records
			}
		}
		if err != nil {
			return nil, err
		}
		for _, r := range records {
			if r.StoreID != c.StoreID || r.Site != c.Site || r.Logistic != j.logistic {
				continue
			}
			out[i].original = r
			x := recoveryPreviewInput{owner: owner, product: j.product, record: r, revision: j.originalRevision, idleStart: start, idleEnd: end, retryAfter: j.retryAfter}
			inputs[i] = x
			if r.State != "confirmed_not_created" || r.RequestID != j.request || r.Revision != j.originalRevision || j.retryAfter.IsZero() || c.Revision <= r.Revision {
				break
			}
			// The privileged recovery function records the operator's evidence
			// reference. Raw HTTP status, missing hints and a search miss never do.
			var count int
			err = s.db.QueryRow(ctx, `
 SELECT (SELECT count(*) FROM app.cbt_publication_attempts h WHERE h.owner_user_id=a.owner_user_id AND h.own_product_id=a.own_product_id AND h.store_id=a.store_id AND h.site_id=a.site_id AND h.logistic_type=a.logistic_type)
 FROM app.cbt_publication_attempts a
 JOIN app.own_products p ON p.id=a.own_product_id AND p.owner_user_id=a.owner_user_id
 JOIN app.cbt_reviewed_publication_inputs i ON i.owner_user_id=p.owner_user_id AND i.own_product_id=p.id AND i.store_id=a.store_id AND i.site_id=a.site_id
 AND i.parent_seller_id=a.parent_seller_id AND i.site_seller_id=a.site_seller_id
 AND i.product_revision=p.revision AND i.approved_until>clock_timestamp()
 WHERE a.owner_user_id=$1::uuid AND a.request_id=$2::uuid AND p.revision=$3
 AND a.title_mode=$4 AND a.released_at IS NOT NULL AND a.state='pending_verify'
 AND a.recovery_audit->-1->>'action'='confirmed_not_created'
 AND a.recovery_audit->-1->>'evidence_ref' ~ '^[a-zA-Z0-9][a-zA-Z0-9._/-]{2,119}$'
 AND NOT EXISTS (SELECT 1 FROM app.cbt_publication_attempts b WHERE b.owner_user_id=a.owner_user_id AND b.own_product_id=a.own_product_id AND b.store_id=a.store_id AND b.released_at IS NULL)`, owner, r.RequestID, c.Revision, c.TitleMode).Scan(&count)
			if err != nil || count < 1 || s.requireStoreAction(ctx, owner, c.StoreID, storePublish, false) != nil {
				break
			}
			inputs[i].absenceRequest = r.RequestID
			inputs[i].retries = count - 1
			break
		}
	}
	for i, d := range previewRecovery(now, inputs) {
		out[i].decision = d
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
