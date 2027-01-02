package meli

import (
	"context"
	"time"
)

// PublicationRecord is read-only historical evidence, never a submission
// target. The active product/store reservation is deliberately unchanged.
type PublicationRecord struct {
	BatchID            string            `json:"batch_id,omitempty"`
	Generation         *int              `json:"generation,omitempty"`
	Verification       string            `json:"verification,omitempty"`
	Checks             int               `json:"checks,omitempty"`
	PendingUPs         []string          `json:"pending_ups,omitempty"`
	SingleSiteFailure  bool              `json:"single_site_failure,omitempty"`
	SkipReason         string            `json:"skip_reason,omitempty"`
	RetryVersion       int               `json:"retry_version,omitempty"`
	SiteErrors         map[string]string `json:"site_errors,omitempty"`
	ProductID          string            `json:"product_id"`
	ProductNumber      string            `json:"product_number"`
	MainImageURL       string            `json:"main_image_url,omitempty"`
	ProductTitle       string            `json:"product_title"`
	RequestID          string            `json:"request_id"`
	StoreID            string            `json:"store_id"`
	StoreName          string            `json:"store_name"`
	Site               string            `json:"site_id"`
	Logistic           string            `json:"logistic_type"`
	ParentSeller       string            `json:"parent_seller_id"`
	SiteSeller         string            `json:"site_seller_id"`
	Revision           int64             `json:"product_revision"`
	State              string            `json:"state"`
	Guidance           string            `json:"guidance"`
	ScopeCurrent       bool              `json:"scope_current"`
	PlatformHTTPStatus int               `json:"platform_http_status,omitempty"`
	PlatformErrorCode  string            `json:"platform_error_code,omitempty"`
	SubmittedAt        time.Time         `json:"submitted_at"`
	CompletedAt        *time.Time        `json:"completed_at,omitempty"`
}

// Latest durable record per exact target. A currently active attempt wins over
// released history even if a prior revision had a different timestamp.
func (s *Service) PublicationRecords(ctx context.Context, owner, product string) ([]PublicationRecord, error) {
	return s.readPublicationRecords(ctx, publicationColumns+`, ''::text, ''::text FROM (SELECT DISTINCT ON (store_id,site_id,logistic_type) * FROM app.cbt_publication_attempts
 WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid
 ORDER BY store_id,site_id,logistic_type,(released_at IS NULL) DESC,submitted_at DESC,request_id DESC) a
`+publicationJoins+` ORDER BY 3,4,5,2`, owner, product)
}

const targetSuccess = `EXISTS (SELECT FROM app.cbt_publication_attempts ok
 WHERE ok.owner_user_id=a.owner_user_id AND ok.own_product_id=a.own_product_id AND ok.store_id=a.store_id
 AND ok.site_id=a.site_id AND ok.logistic_type='remote' AND ok.state='success' AND ok.released_at IS NULL)`

// PublicationHistory includes previous attempts, with no new platform reads.
func (s *Service) PublicationHistory(ctx context.Context, owner, query, state string, offset int) ([]PublicationRecord, error) {
	return s.readPublicationRecords(ctx, publicationColumns+`,
 COALESCE(CASE WHEN p.collected_images_managed THEN NULL WHEN p.listing_fields ? 'images' THEN p.listing_fields->'images'->0->>'url'
               ELSE p.images->0->>'url' END,''), ''::text
 FROM app.cbt_publication_attempts a `+publicationJoins+`
 WHERE a.owner_user_id=$1::uuid AND ($2='' OR strpos(lower(concat_ws(' ',p.title,p.product_number,c.display_name,c.nickname,a.site_id,a.logistic_type,a.request_id,a.own_product_id,a.store_id)),lower($2))>0)
 AND NOT EXISTS (SELECT FROM app.cbt_publication_jobs j WHERE j.owner_user_id=a.owner_user_id
 AND j.batch_id=a.batch_id AND j.own_product_id=p.id AND j.store_id=a.store_id AND NOT j.done AND j.targets ? a.site_id
 AND a.state<>'success' AND (j.lease IS NULL OR (`+publicationState+`) IN ('site_failed','confirmed_not_created','failed_locked')))
 AND ($3 NOT IN ('failed','publishing') OR NOT (`+targetSuccess+`))
 AND ($3='' OR (`+publicationState+`)=$3 OR ($3='failed' AND (`+publicationState+`) IN ('site_failed','confirmed_not_created','failed_locked'))
 OR ($3='publishing' AND (`+publicationState+`) IN ('pending_verify','unknown','submitting')))
 UNION ALL
 SELECT a.request_id::text,a.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),
 a.site_id,'remote','','',a.product_revision,'not_submitted',false,0,'',a.submitted_at,a.submitted_at,
 p.id::text,p.title,p.product_number::text,0,'{}'::jsonb,false,'',0,COALESCE(a.batch_id::text,''),(
 SELECT j.generation FROM app.cbt_publication_jobs j
 WHERE j.owner_user_id=a.owner_user_id AND j.store_id=a.store_id AND j.batch_id=a.batch_id AND j.own_product_id=p.id
 AND j.done AND NOT (`+activeJob+`) AND NOT EXISTS (SELECT FROM app.cbt_publication_attempts taken
 WHERE taken.owner_user_id=j.owner_user_id AND taken.store_id=j.store_id AND taken.own_product_id=p.id AND taken.site_id=a.site_id AND taken.released_at IS NULL)
 AND j.settings->'site_ids' ? a.site_id AND NOT EXISTS (
 SELECT FROM app.cbt_publication_skips newer WHERE newer.batch_id=j.batch_id AND newer.own_product_id=p.id
 AND newer.site_id=a.site_id AND newer.submitted_at>a.submitted_at)), ARRAY[]::text[],false,'',a.reason
 FROM app.cbt_publication_skips a `+publicationJoins+`
 WHERE a.owner_user_id=$1::uuid AND ($3 IN ('','not_submitted','failed')) AND ($3<>'failed' OR NOT (`+targetSuccess+`))
 AND NOT EXISTS (SELECT FROM app.cbt_publication_jobs j WHERE j.owner_user_id=a.owner_user_id AND j.batch_id=a.batch_id
 AND j.own_product_id=p.id AND j.store_id=a.store_id AND NOT j.done AND j.targets ? a.site_id)
 AND NOT EXISTS (SELECT FROM app.cbt_publication_attempts b WHERE b.owner_user_id=a.owner_user_id AND b.batch_id=a.batch_id
 AND b.own_product_id=p.id AND b.store_id=a.store_id AND b.site_id=a.site_id AND b.submitted_at>=a.submitted_at)
 AND ($2='' OR strpos(lower(concat_ws(' ',p.title,p.product_number,c.display_name,c.nickname,a.site_id,'remote',a.request_id,a.own_product_id,a.store_id)),lower($2))>0)
 UNION ALL
 SELECT j.batch_id::text||':'||p.id::text||':'||d.site,j.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),
 d.site,'remote','','',(j.settings->>'expected_revision')::bigint,CASE WHEN j.done THEN 'not_submitted' WHEN j.lease IS NULL THEN 'queued' ELSE 'submitting' END,
 true,0,'',j.created_at,NULL,p.id::text,p.title,p.product_number::text,0,'{}'::jsonb,false,'',0,j.batch_id::text,CASE WHEN j.done AND eligible=-1 THEN j.generation END,ARRAY[]::text[],false,'',
 CASE WHEN j.done THEN COALESCE(j.reasons->>d.site,'后台任务已结束，未找到平台提交记录，请核实商品版本和店铺配置') ELSE '' END
 `+jobTargets+`
 WHERE j.owner_user_id=$1 AND c.unbound_at IS NULL AND NOT (`+otherReservation+`) AND outcome<>'success' AND (NOT j.done AND j.targets ? d.site AND (j.lease IS NULL OR outcome IN ('site_failed','confirmed_not_created','failed_locked')) OR a.request_id IS NULL AND (j.done OR j.targets ? d.site))
 AND (NOT j.done OR NOT EXISTS (SELECT FROM app.cbt_publication_skips s WHERE s.owner_user_id=j.owner_user_id AND s.batch_id=j.batch_id AND s.own_product_id=p.id AND s.site_id=d.site))
 AND ($3='' OR $3=CASE WHEN j.done THEN 'failed' ELSE 'publishing' END)
 AND ($2='' OR strpos(lower(concat_ws(' ',p.title,p.product_number,c.display_name,c.nickname,d.site,'remote',j.batch_id,p.id,j.store_id)),lower($2))>0)
 ORDER BY 13 DESC,1 DESC LIMIT 51 OFFSET $4`, owner, query, state, offset)
}

// These outcomes require an explicit user action. A failed search does not
// establish that a second platform create is safe.
const manualVerification = `a.verification IN ('missing','limited','unavailable','timeout','candidate','authorization')`

const publicationState = `CASE WHEN a.released_at IS NOT NULL THEN CASE WHEN a.recovery_audit @> '[{"action":"confirmed_not_created"}]'::jsonb THEN 'confirmed_not_created' ELSE 'unknown' END
 WHEN a.state='pending_verify' AND a.site_errors<>'{}'::jsonb THEN 'site_failed'
 WHEN a.state='pending_verify' AND (a.verify_count>=5 OR ` + manualVerification + ` OR (a.platform_http_status IN (400,401,403,422,429) AND a.verification IN ('','empty'))) THEN 'failed_locked'
 WHEN a.state='submitting' AND a.active_request_deadline<=now() THEN CASE WHEN a.verify_count>=5 THEN 'failed_locked' ELSE 'pending_verify' END ELSE a.state END`

// A consumed send stays unresolved until a rejection or an exact identity is recorded.
const pendingSiteUPs = `ARRAY(SELECT DISTINCT e->>'up' FROM jsonb_array_elements(a.recovery_audit) e
 WHERE e->>'action'='add_site' AND NOT (a.site_errors ? (e->>'up'))
 AND NOT EXISTS (SELECT FROM app.cbt_publication_identities i WHERE i.request_id=a.request_id
 AND i.verified_listing->>'SitelessUPID'=e->>'up') ORDER BY 1)`

const retrySiteEligible = `a.state='pending_verify' AND a.released_at IS NULL AND a.site_errors<>'{}'::jsonb
 AND p.archived_at IS NULL AND p.revision=a.product_revision
 AND cardinality(` + pendingSiteUPs + `)=0
 AND EXISTS (SELECT FROM app.cbt_reviewed_publication_inputs t WHERE t.owner_user_id=a.owner_user_id AND t.store_id=a.store_id
 AND t.own_product_id=a.own_product_id AND t.product_revision=a.product_revision AND t.site_id=a.site_id
 AND t.parent_seller_id=a.parent_seller_id AND t.site_seller_id=a.site_seller_id AND t.approved_until>now())
 AND NOT EXISTS (SELECT FROM jsonb_object_keys(a.site_errors) f(up) WHERE NOT EXISTS (
 SELECT FROM app.cbt_publication_attempts b JOIN app.cbt_publication_identities i ON i.request_id=b.request_id
 WHERE COALESCE(b.primary_request,b.request_id)=COALESCE(a.primary_request,a.request_id)
 AND b.owner_user_id=a.owner_user_id AND b.store_id=a.store_id AND b.own_product_id=a.own_product_id
 AND b.parent_seller_id=a.parent_seller_id AND b.site_id<>a.site_id AND b.released_at IS NULL
 AND i.verified_listing->>'SitelessUPID'=f.up)
 AND NOT (a.site_errors->>f.up<>'local.not_submitted' AND EXISTS (
 SELECT FROM jsonb_array_elements(a.candidates->'Candidates') h WHERE h->>'SitelessUPID'=f.up
 AND h->>'SitelessFamilyID' ~ '^[1-9][0-9]*$' AND h->>'ItemID'='' AND h->>'SiteUPID'='')))`

const publicationColumns = `SELECT a.request_id::text,a.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),a.site_id,a.logistic_type,a.parent_seller_id,a.site_seller_id,a.product_revision,
 ` + publicationState + `,
 c.status='connected' AND c.marketplaces_status='verified' AND c.seller_id=a.parent_seller_id
 AND (SELECT count(*) FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=a.site_id AND m->>'logistic_type'=a.logistic_type)=1
 AND EXISTS (SELECT 1 FROM jsonb_array_elements(c.marketplaces) m WHERE m->>'site_id'=a.site_id AND m->>'logistic_type'=a.logistic_type AND m->>'user_id'=a.site_seller_id),
 COALESCE(a.platform_http_status,0),COALESCE(a.platform_error_code,''),a.submitted_at,a.completed_at
,p.id::text,p.title,p.product_number::text,a.retry_version,a.site_errors,
 a.site_errors<>'{}'::jsonb AND a.primary_request IS NULL AND NOT EXISTS
 (SELECT 1 FROM app.cbt_publication_attempts b WHERE b.primary_request=a.request_id AND b.owner_user_id=a.owner_user_id),a.verification,a.verify_count,COALESCE(a.batch_id::text,''),NULL::integer, ` + pendingSiteUPs + `, ` + retrySiteEligible
const publicationJoins = ` JOIN app.own_products p ON p.id=a.own_product_id AND p.owner_user_id=a.owner_user_id
 JOIN app.meli_store_connections c ON c.id=a.store_id AND c.owner_user_id=a.owner_user_id AND c.unbound_at IS NULL
`

func (s *Service) readPublicationRecords(ctx context.Context, query string, args ...any) ([]PublicationRecord, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []PublicationRecord{}
	for rows.Next() {
		var r PublicationRecord
		var eligible bool
		if err = rows.Scan(&r.RequestID, &r.StoreID, &r.StoreName, &r.Site, &r.Logistic, &r.ParentSeller, &r.SiteSeller, &r.Revision, &r.State, &r.ScopeCurrent, &r.PlatformHTTPStatus, &r.PlatformErrorCode, &r.SubmittedAt, &r.CompletedAt, &r.ProductID, &r.ProductTitle, &r.ProductNumber, &r.RetryVersion, &r.SiteErrors, &r.SingleSiteFailure, &r.Verification, &r.Checks, &r.BatchID, &r.Generation, &r.PendingUPs, &eligible, &r.MainImageURL, &r.SkipReason); err != nil {
			return nil, err
		}
		// Guidance is informational; even confirmed absence is not an approval.
		switch r.State {
		case "success":
			r.Guidance = "do_not_resend"
		case "site_failed":
			r.Guidance = "verify_only"
			if eligible {
				r.Guidance = "retry_destination_only"
			}
		case "confirmed_not_created":
			r.Guidance = "new_approval_required"
		case "submitting":
			r.Guidance = "wait"
		case "pending_verify", "failed_locked":
			r.Guidance = "verify_only"
		default:
			r.Guidance = "operator_review"
		}
		if !r.ScopeCurrent && r.State != "success" {
			r.Guidance = "operator_review"
		}
		r.PlatformErrorCode = publicationCode(r.PlatformErrorCode)
		records = append(records, r)
	}
	return records, rows.Err()
}
