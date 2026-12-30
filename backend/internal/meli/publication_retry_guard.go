package meli

import (
	"context"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

// Called under store and product locks before inserting a new reservation.
// Only the two existing release paths count: the classified global rejection
// or the privileged 0022 reconciliation with an external evidence reference.
// The reference is an operator attestation, never an automatic retry signal.
// A prohibited destination has no reservation to release. Return its skip ID
// only when every active reservation is a different, successful destination
// using an older revision and a different category.
func checkPublicationRetry(ctx context.Context, tx pgx.Tx, owner, product, store string, revision int64, scope publication.ReadbackScope) (string, error) {
	return checkPublicationHistory(ctx, tx, owner, product, store, revision, scope, false)
}

// Existing-UP appends check exactly the same release proof for a target's
// historical attempts. Their active source/family checks are separate.
func checkPublicationHistory(ctx context.Context, tx pgx.Tx, owner, product, store string, revision int64, scope publication.ReadbackScope, releasedOnly bool) (string, error) {
	var correction string
	rows, err := tx.Query(ctx, `
 SELECT a.request_id::text,a.store_id::text,a.site_id,a.logistic_type,a.parent_seller_id,a.site_seller_id,
 a.product_revision,a.state,
 COALESCE((SELECT k.request_id::text FROM app.cbt_publication_skips k
 JOIN app.own_products p ON p.id=k.own_product_id AND p.owner_user_id=k.owner_user_id
 WHERE a.released_at IS NULL AND a.state='success' AND a.site_id<>$6 AND a.logistic_type=$7
 AND a.parent_seller_id=$8 AND a.product_revision<$9 AND p.revision=$9
 AND k.owner_user_id=a.owner_user_id AND k.own_product_id=a.own_product_id AND k.store_id=a.store_id AND k.site_id=$6
 AND k.product_revision<$9 AND k.prohibited_category<>p.listing_fields->>'category_id'
 AND p.listing_fields->>'category_id'<>COALESCE(convert_from(a.payload,'UTF8')::jsonb->>'category_id',
 convert_from(a.payload,'UTF8')::jsonb#>>'{0,category_id}')
 ORDER BY k.submitted_at DESC LIMIT 1),''),
 COALESCE(a.released_at IS NOT NULL AND a.completed_at IS NOT NULL AND a.state='pending_verify'
 AND a.recovery_audit->-1->>'action'='confirmed_not_created'
 AND CASE WHEN pg_input_is_valid(a.recovery_audit->-1->>'at','timestamptz')
 THEN (a.recovery_audit->-1->>'at')::timestamptz=a.released_at ELSE false END
 AND CASE WHEN a.recovery_audit->-1->>'operator'='service_global_rejection' THEN
   a.platform_http_status=400 AND a.platform_error_code IN ('body.required_fields','body.invalid_fields')
   AND a.recovery_audit->-1->>'error_code'=a.platform_error_code
   AND a.recovery_audit->-1->>'contract'='global-request-error-2026-10-16'
   AND a.recovery_audit->-1->>'response_sha256' ~ '^[0-9a-f]{64}$'
   AND a.recovery_audit->-1->>'endpoint' IN ($4,$5)
 ELSE length(btrim(a.recovery_audit->-1->>'operator'))>0
   AND a.recovery_audit->-1->>'evidence_ref' ~ '^[a-zA-Z0-9][a-zA-Z0-9._/-]{2,119}$'
   AND a.recovery_audit->-1->'siteless_up_id'='null'::jsonb END
 AND COALESCE(a.candidates->'Candidates','null'::jsonb) IN ('null'::jsonb,'[]'::jsonb)
 AND NOT EXISTS (SELECT 1 FROM app.cbt_publication_identities i WHERE i.request_id=a.request_id AND i.verified_listing IS NOT NULL),false)
 FROM app.cbt_publication_attempts a
 WHERE a.owner_user_id=$1::uuid AND a.own_product_id=$2::uuid AND a.store_id=$3::uuid
 AND (NOT $10::boolean OR a.released_at IS NOT NULL)
 AND (a.released_at IS NULL OR (a.site_id=$6 AND a.logistic_type=$7))
 LIMIT 501`, owner, product, store, publication.SinglePath, publication.FamilyPath, scope.Site, scope.Logistic, scope.ParentSellerID, revision, releasedOnly)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for n := 0; rows.Next(); n++ {
		var r PublicationRecord
		var proven bool
		var skip string
		if err := rows.Scan(&r.RequestID, &r.StoreID, &r.Site, &r.Logistic, &r.ParentSeller, &r.SiteSeller, &r.Revision, &r.State, &skip, &proven); err != nil {
			return "", err
		}
		if n < 500 && skip != "" {
			correction = skip
			continue
		}
		if n >= 500 || !proven || revision <= r.Revision {
			return "", ErrPublicationConflict
		}
		r.ScopeCurrent = r.Site == scope.Site && r.Logistic == scope.Logistic && r.ParentSeller == scope.ParentSellerID && r.SiteSeller == scope.SiteSellerID
		r.State = "confirmed_not_created"
		// The evidence belongs to the old revision. The new approval is checked
		// independently by the reservation INSERT on the strictly newer revision.
		decision := previewRecovery(time.Now(), []recoveryPreviewInput{{owner: owner, product: product, record: r, revision: r.Revision}})
		if decision[0] != "new_approval_required" {
			return "", ErrPublicationConflict
		}
	}
	return correction, rows.Err()
}
