package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

var (
	errProhibitedCategory  = PublicationInputError{errors.New(categoryRestrictionProhibited)}
	ErrPublicationConflict = errors.New("saved product or publication target changed")
	ErrPublicationNotReady = errors.New("publication target, capacity or verified pictures are unavailable")
	ErrPublicationReadback = errors.New("publication outcome is unknown; check the existing attempt")
)

type PublicationInputError struct{ error }

type PublicationConfirmation struct {
	batchID, lease, source string
	frozenRules            *StorePublicationRules
	AllowPartial           bool                  `json:"allow_partial,omitempty"`
	Sites                  []string              `json:"site_ids,omitempty"`
	Warranty               *publication.Warranty `json:"warranty,omitempty"`
	Chart                  *ChartSelection       `json:"chart"`
	RulesRevision          int64                 `json:"rules_revision"`
	Stock                  *int                  `json:"stock_override"`
	Brand                  *string               `json:"brand_override"`
	StoreID                string                `json:"store_id"`
	Site                   string                `json:"site_id"`
	Revision               int64                 `json:"expected_revision"`
	TitleMode              publication.TitleMode `json:"title_mode"`
}

type PublicationTarget struct {
	StoreID            string `json:"store_id"`
	StoreName          string `json:"store_name"`
	Site               string `json:"site_id"`
	ListingType        string `json:"listing_type_id,omitempty"`
	State              string `json:"state,omitempty"`
	PlatformHTTPStatus int    `json:"platform_http_status,omitempty"`
	PlatformErrorCode  string `json:"platform_error_code,omitempty"`
}

type PublicationResult struct {
	verification       string
	SkipReason         string                       `json:"skip_reason,omitempty"`
	Results            []PublicationResult          `json:"site_results,omitempty"`
	RequestID          string                       `json:"request_id"`
	Site               string                       `json:"site_id"`
	State              string                       `json:"state"`
	Variants           []publication.MatchedVariant `json:"variants"`
	Pending            []string                     `json:"pending"`
	PlatformHTTPStatus int                          `json:"platform_http_status,omitempty"`
	PlatformErrorCode  string                       `json:"platform_error_code,omitempty"`
}

func (s *Service) PublicationTargets(ctx context.Context, owner string, p collections.OwnProduct) ([]PublicationTarget, error) {
	rows, err := s.db.Query(ctx, `
 SELECT i.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),i.site_id,i.listing_type_id,'',0,'' FROM app.cbt_reviewed_publication_inputs i
 JOIN app.meli_store_connections c ON c.id=i.store_id AND c.owner_user_id=i.owner_user_id AND c.unbound_at IS NULL
 WHERE i.owner_user_id=$1::uuid AND i.own_product_id=$2::uuid AND i.product_revision=$3
 AND NOT EXISTS (SELECT FROM app.cbt_publication_jobs j WHERE j.owner_user_id=i.owner_user_id
 AND j.store_id=i.store_id AND j.own_product_id=i.own_product_id AND NOT j.done)
 AND i.approved_until>now() AND c.seller_id=i.parent_seller_id AND c.status='connected' AND c.marketplaces_status='verified' AND c.operations_enabled AND NOT c.read_only_protection AND c.publication_enabled
 AND NOT EXISTS (SELECT 1 FROM app.cbt_publication_attempts a
 WHERE a.owner_user_id=i.owner_user_id AND a.own_product_id=i.own_product_id AND a.store_id=i.store_id AND a.released_at IS NULL
 AND (a.site_id=i.site_id OR a.state<>'success' OR a.parent_seller_id<>i.parent_seller_id
 OR (a.product_revision<>i.product_revision AND NOT EXISTS (
 SELECT FROM app.cbt_publication_skips k WHERE k.owner_user_id=i.owner_user_id AND k.own_product_id=i.own_product_id
 AND k.store_id=i.store_id AND k.site_id=i.site_id AND k.product_revision<i.product_revision AND k.prohibited_category<>$4))))
 UNION ALL
 SELECT a.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),a.site_id,'',CASE WHEN a.state='submitting'
 AND a.active_request_deadline<=now() THEN 'pending_verify' ELSE a.state END,
 COALESCE(a.platform_http_status,0),COALESCE(a.platform_error_code,'')
 FROM app.cbt_publication_attempts a JOIN app.meli_store_connections c ON c.id=a.store_id AND c.owner_user_id=a.owner_user_id AND c.unbound_at IS NULL
 WHERE a.owner_user_id=$1::uuid AND a.own_product_id=$2::uuid AND a.released_at IS NULL
 UNION ALL
 SELECT h.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),h.site_id,'','rejected',
 COALESCE(h.platform_http_status,0),COALESCE(h.platform_error_code,'')
 FROM (
 SELECT DISTINCT ON (a.store_id,a.site_id) a.*
 FROM app.cbt_publication_attempts a
 WHERE a.owner_user_id=$1::uuid AND a.own_product_id=$2::uuid AND a.released_at IS NOT NULL
 AND a.recovery_audit @> '[{"action":"confirmed_not_created","operator":"service_global_rejection"}]'::jsonb
 ORDER BY a.store_id,a.site_id,a.released_at DESC,a.request_id DESC
 ) h JOIN app.meli_store_connections c ON c.id=h.store_id AND c.owner_user_id=h.owner_user_id AND c.unbound_at IS NULL
 WHERE NOT EXISTS (SELECT 1 FROM app.cbt_publication_attempts a WHERE a.owner_user_id=h.owner_user_id
 AND a.own_product_id=h.own_product_id AND a.store_id=h.store_id AND a.released_at IS NULL)
 AND NOT EXISTS (SELECT 1 FROM app.cbt_reviewed_publication_inputs i WHERE i.owner_user_id=h.owner_user_id
 AND i.own_product_id=h.own_product_id AND i.store_id=h.store_id AND i.site_id=h.site_id
 AND i.product_revision=$3 AND i.approved_until>now() AND c.seller_id=i.parent_seller_id
 AND c.status='connected' AND c.marketplaces_status='verified' AND c.operations_enabled AND NOT c.read_only_protection AND c.publication_enabled)
 ORDER BY 2,3,1`, owner, p.ID, p.Revision, p.ListingFields.CategoryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := []PublicationTarget{}
	for rows.Next() {
		var t PublicationTarget
		if err := rows.Scan(&t.StoreID, &t.StoreName, &t.Site, &t.ListingType, &t.State, &t.PlatformHTTPStatus, &t.PlatformErrorCode); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

type publicationAttempt struct {
	revision           int64
	retryVersion       int
	siblings           []publicationAttempt
	failures           map[string]string
	id, state          string
	scope              publication.ReadbackScope
	prepared           publication.Prepared
	hints              publication.CreateHints
	platformHTTPStatus int
	platformErrorCode  string
}

func (s *Service) publicationAttempt(ctx context.Context, owner, product, store, site string) (publicationAttempt, error) {
	var a publicationAttempt
	var hints, failures []byte
	err := s.db.QueryRow(ctx, `SELECT request_id::text,
 CASE WHEN state='submitting' AND active_request_deadline<=now() THEN 'pending_verify' ELSE state END,
 parent_seller_id,site_seller_id,site_id,logistic_type,title_mode,site_family_name,candidates,
 COALESCE(platform_http_status,0),COALESCE(platform_error_code,''),payload,site_errors,retry_version,product_revision
 FROM app.cbt_publication_attempts WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND store_id=$3::uuid AND released_at IS NULL ORDER BY (site_id=$4) DESC LIMIT 1`,
		owner, product, store, site).Scan(&a.id, &a.state, &a.scope.ParentSellerID, &a.scope.SiteSellerID, &a.scope.Site,
		&a.scope.Logistic, &a.prepared.Copy.Mode, &a.prepared.Copy.SiteFamilyName, &hints, &a.platformHTTPStatus, &a.platformErrorCode, &a.prepared.Body, &failures, &a.retryVersion, &a.revision)
	if err != nil {
		return a, err
	}
	if err = json.Unmarshal(failures, &a.failures); err != nil {
		return a, err
	}
	if hints != nil {
		if err = json.Unmarshal(hints, &a.hints); err != nil {
			return a, err
		}
	}
	a.prepared.Target = publication.Target{Site: a.scope.Site, Logistic: a.scope.Logistic}
	return a, nil
}

func (s *Service) publicationResult(ctx context.Context, owner string, a publicationAttempt) (PublicationResult, error) {
	result := PublicationResult{RequestID: a.id, Site: a.scope.Site, State: a.state,
		Variants: []publication.MatchedVariant{}, Pending: []string{},
		PlatformHTTPStatus: a.platformHTTPStatus, PlatformErrorCode: a.platformErrorCode}
	rows, err := s.db.Query(ctx, `SELECT i.variant_key,i.verified_listing,i.title_verified
 FROM app.cbt_publication_identities i JOIN app.cbt_publication_attempts a USING (request_id,store_id)
 WHERE a.request_id=$1::uuid AND a.owner_user_id=$2::uuid ORDER BY i.variant_key`, a.id, owner)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var v publication.MatchedVariant
		var raw []byte
		if err = rows.Scan(&v.Key, &raw, &v.TitleVerified); err != nil {
			return result, err
		}
		if raw == nil {
			result.Pending = append(result.Pending, v.Key)
			continue
		}
		if err = json.Unmarshal(raw, &v.Listing); err != nil {
			return result, err
		}
		result.Variants = append(result.Variants, v)
	}
	if len(a.failures) > 0 {
		result.State = "site_failed"
	}
	if a.state != "submitting" && len(result.Pending) == 0 {
		result.State = "success"
	}
	return result, rows.Err()
}

type publicationPictures map[string][]string

type publicationApproval struct {
	parent, child, listingType string
	pictures                   publicationPictures
}

type sitePlan struct {
	auth     AuthorizedStore
	scope    publication.ReadbackScope
	approval publicationApproval
	pictures []byte
	prepared publication.Prepared
}

func (s *Service) planSite(ctx context.Context, owner string, p collections.OwnProduct, in PublicationConfirmation) (sitePlan, error) {
	var plan sitePlan
	if err := s.requireStoreAction(ctx, owner, in.StoreID, storePublish, false); err != nil {
		return plan, err
	}
	preflight := withStoreActionScope(ctx, owner, in.StoreID, storePublish, false)
	var approval publicationApproval
	var pictures []byte
	err := s.db.QueryRow(preflight, `SELECT parent_seller_id,site_seller_id,listing_type_id,pictures_by_variant
 FROM app.cbt_reviewed_publication_inputs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND store_id=$3::uuid
 AND product_revision=$4 AND site_id=$5 AND approved_until>now()`, owner, p.ID, in.StoreID, in.Revision, in.Site).
		Scan(&approval.parent, &approval.child, &approval.listingType, &pictures)
	if errors.Is(err, pgx.ErrNoRows) {
		if in.AllowPartial {
			return plan, PublicationInputError{errors.New("当前版本在该站点没有有效刊登审批，请重新核对审批和图片")}
		}
		return plan, ErrPublicationNotReady
	}
	if err != nil {
		return plan, err
	}
	if err = json.Unmarshal(pictures, &approval.pictures); err != nil {
		return plan, err
	}

	const remote = "remote"
	auth, child, err := s.RequireSiteConnection(preflight, owner, in.StoreID, in.Site, remote)
	if err != nil {
		return plan, err
	}
	if auth.SellerID != approval.parent || child != approval.child {
		if in.AllowPartial {
			return plan, PublicationInputError{errors.New("店铺或站点卖家与审批记录不符，请重新确认授权")}
		}
		return plan, ErrPublicationNotReady
	}
	var settings StorePublicationRules
	if in.batchID != "" && in.frozenRules != nil {
		settings = *in.frozenRules
	} else {
		settings, err = s.PublicationRules(preflight, owner, in.StoreID, nil)
		if err != nil {
			return plan, err
		}
	}
	if settings.Revision != in.RulesRevision || !settings.Valid() {
		return plan, PublicationInputError{errors.New("店铺文案规则已变化，请重新读取规则并核对后再提交")}
	}
	p.ListingFields, err = settings.Rules.apply(p.ListingFields, in)
	if err != nil {
		return plan, err
	}
	if err := validatePublicationDraft(p.ListingFields, in); err != nil {
		return plan, err
	}
	scope := publication.ReadbackScope{ParentSellerID: auth.SellerID, SiteSellerID: child, Site: in.Site, Logistic: remote}
	evidence, err := s.collectPublicationEvidence(preflight, auth)
	if err != nil {
		if in.AllowPartial {
			return plan, PublicationInputError{errors.New("未能从平台读取店铺刊登权限，请检查授权后再试")}
		}
		return plan, ErrPublicationNotReady
	}
	if evidence.Mode != "standard_up" || evidence.SellAllowed != "enabled" ||
		!slices.ContainsFunc(evidence.Sites, func(site PublicationSiteEvidence) bool {
			return site.SiteID == in.Site && site.LogisticType == remote && site.PricingModel == "net_proceeds" && site.UserProduct == "enabled"
		}) {
		if in.AllowPartial {
			return plan, PublicationInputError{errors.New("该站点未确认销售权限、UP 刊登或净收益资格，请核对店铺设置")}
		}
		return plan, ErrPublicationNotReady
	}

	if err := s.checkPublicationCategory(preflight, owner, in.StoreID, auth, scope, evidence, p.ListingFields.CategoryID); err != nil {
		return plan, err
	}
	prepared, err := s.prepareProductPublication(preflight, auth, p.ListingFields, in, approval)
	if err != nil {
		return plan, err
	}
	if !s.publicationCapacity(preflight, auth.AccessToken, scope, len(prepared.Variants)) {
		if in.AllowPartial {
			return plan, PublicationInputError{errors.New("无法确认本站剩余刊登额度足够，请核对可用额度和变体数量")}
		}
		return plan, ErrPublicationNotReady
	}

	return sitePlan{auth, scope, approval, pictures, prepared}, nil
}

func (s *Service) SubmitPublication(ctx context.Context, owner string, p collections.OwnProduct, in PublicationConfirmation) (PublicationResult, error) {
	if !validUUID(in.StoreID) || in.Revision < 1 || (in.TitleMode != publication.PlatformAuto && in.TitleMode != publication.Localized) {
		return PublicationResult{}, PublicationInputError{errors.New("invalid publication confirmation")}
	}
	a, err := s.publicationAttempt(ctx, owner, p.ID, in.StoreID, in.Site)
	if err == nil && (a.scope.Site == in.Site || a.state != "success") {
		if len(in.Sites) > 1 || a.scope.Site != in.Site {
			return PublicationResult{}, ErrPublicationConflict
		}
		return s.publicationResult(ctx, owner, a)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return PublicationResult{}, err
	}
	if p.Revision != in.Revision || (p.ListingFields.Variants == nil && len(p.Variants) != 0) {
		return PublicationResult{}, ErrPublicationConflict
	}

	sites := in.Sites
	if sites == nil {
		sites = []string{in.Site}
	}
	if len(sites) == 0 || len(sites) > 5 || sites[0] != in.Site || (in.source != "" && (len(sites) != 1 || in.batchID == "")) {
		return PublicationResult{}, ErrPublicationConflict
	}
	for i, site := range sites {
		if !slices.Contains([]string{"MLA", "MLB", "MLC", "MLM", "MCO"}, site) || slices.Contains(sites[:i], site) {
			return PublicationResult{}, PublicationInputError{errors.New("目标站点无效或重复")}
		}
	}
	// An additional site cannot change existing UP sale terms. Reject at the
	// public entry as well as in the worker, before writing preflight skips.
	if in.Warranty != nil && (in.source != "" || (a.state == "success" && a.scope.Site != in.Site)) {
		return PublicationResult{}, PublicationInputError{errors.New("追加站点请将保修设为由平台决定，再重新提交")}
	}
	// Reject a stale mixed selection before recording skips or appending any destination.
	if a.state == "success" && len(sites) > 1 {
		var overlap bool
		if err = s.db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_attempts
 WHERE owner_user_id=$1 AND own_product_id=$2 AND store_id=$3 AND released_at IS NULL AND site_id=ANY($4::text[]))`, owner, p.ID, in.StoreID, sites).Scan(&overlap); err != nil {
			return PublicationResult{}, err
		}
		if overlap {
			return PublicationResult{}, ErrPublicationConflict
		}
	}
	preflight, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var plans []sitePlan
	var preparedSites []publication.Prepared
	var skipped []PublicationResult
	for i, site := range sites {
		input := in
		input.Site = site
		// Leave a share of the verification deadline for every remaining destination.
		deadline, _ := preflight.Deadline()
		check, stop := context.WithTimeout(preflight, time.Until(deadline)/time.Duration(len(sites)-i))
		plan, e := s.planSite(check, owner, p, input)
		stop()
		if e == nil && len(plans) > 0 {
			if !bytes.Equal(plan.auth.accessCipher, plans[0].auth.accessCipher) || !bytes.Equal(plan.auth.marketsJSON, plans[0].auth.marketsJSON) || plan.scope.ParentSellerID != plans[0].scope.ParentSellerID {
				return PublicationResult{}, ErrPublicationConflict
			}
			if _, mismatch := publication.JoinSites([]publication.Prepared{preparedSites[0], plan.prepared}); mismatch != nil {
				e = PublicationInputError{mismatch}
			}
		}
		if e != nil {
			var invalid PublicationInputError
			if !in.AllowPartial && !errors.Is(e, errProhibitedCategory) {
				if len(sites) > 1 && errors.Is(e, ErrPublicationNotReady) {
					return PublicationResult{}, PublicationInputError{fmt.Errorf("%s · 请检查站点授权、额度及图片，全部站点均未提交", site)}
				}
				if len(sites) > 1 && errors.As(e, &invalid) {
					return PublicationResult{}, PublicationInputError{fmt.Errorf("%s · %w", site, e)}
				}
				return PublicationResult{}, e
			}
			if errors.Is(e, ErrStoreReadOnly) || errors.Is(e, ErrStorePublicationDisabled) || errors.Is(e, ErrStoreOperationsPaused) || errors.Is(e, ErrStoreNotFound) {
				return PublicationResult{}, e
			}
			reason := "站点核验未完成"
			var prohibited string
			switch {
			case errors.Is(e, errProhibitedCategory):
				prohibited = p.ListingFields.CategoryID
				reason = fmt.Sprintf("%s · %s · %s。请修改为符合商品实际且该站点允许的类目后重新刊登", site, prohibited, categoryRestrictionProhibited)
			case errors.As(e, &invalid):
				reason = invalid.Error()
			case errors.Is(e, ErrPublicationNotReady):
				reason = "请检查站点授权、刊登额度、图片及类目规则"
			case errors.Is(e, ErrSiteNotAuthorized), errors.Is(e, ErrReauthorizationRequired):
				reason = "站点授权不可用"
			case errors.Is(e, ErrPublicationConflict):
				reason = "商品版本或站点资料已变化"
			}
			r := PublicationResult{Site: site, State: "not_submitted", SkipReason: reason, Variants: []publication.MatchedVariant{}, Pending: []string{}}
			err = s.db.QueryRow(ctx, `WITH skipped AS (INSERT INTO app.cbt_publication_skips(owner_user_id,own_product_id,store_id,product_revision,site_id,reason,batch_id,prohibited_category)
 SELECT p.owner_user_id,p.id,c.id,p.revision,$5,left($6,500),NULLIF($7,'')::uuid,NULLIF($9,'') FROM app.own_products p
 JOIN app.meli_store_connections c ON c.owner_user_id=p.owner_user_id AND c.id=$3 AND c.unbound_at IS NULL
 WHERE p.owner_user_id=$1 AND p.id=$2 AND p.archived_at IS NULL AND p.revision=$4
 AND (NULLIF($7,'') IS NULL OR EXISTS (SELECT FROM app.cbt_publication_jobs j
 WHERE j.owner_user_id=p.owner_user_id AND j.own_product_id=p.id AND j.store_id=c.id AND j.batch_id=NULLIF($7,'')::uuid
 AND j.lease=NULLIF($8,'')::uuid AND j.lease_until>clock_timestamp() AND NOT j.done AND j.targets ? $5 FOR UPDATE))
 RETURNING request_id::text,reason), checkpoint AS (
 UPDATE app.cbt_publication_jobs SET targets=targets-$5::text,reasons=reasons||jsonb_build_object($5::text,skipped.reason)
 FROM skipped WHERE owner_user_id=$1 AND own_product_id=$2 AND batch_id=NULLIF($7,'')::uuid AND lease=NULLIF($8,'')::uuid AND NOT done)
 SELECT request_id FROM skipped`, owner, p.ID, in.StoreID, p.Revision, site, reason, in.batchID, in.lease, prohibited).Scan(&r.RequestID)
			if err != nil {
				return PublicationResult{}, err
			}
			skipped = append(skipped, r)
			continue
		}
		plans = append(plans, plan)
		preparedSites = append(preparedSites, plan.prepared)
	}
	// Existing products can only gain destinations through their original UPs.
	if in.source == "" && a.state == "success" && a.scope.Site != in.Site && a.revision == p.Revision {
		for _, plan := range plans {
			next := in
			next.Site = plan.scope.Site
			next.Sites = []string{next.Site}
			next.source = a.id
			result, e := s.submitPlannedSites(ctx, owner, p, next, []sitePlan{plan}, nil)
			if e != nil {
				return PublicationResult{}, e
			}
			skipped = append(skipped, result)
		}
		plans = nil
	}
	if len(skipped) == 0 {
		return s.submitPlannedSites(ctx, owner, p, in, plans, preparedSites)
	}
	results := skipped
	if len(plans) > 0 {
		in.Site = plans[0].scope.Site
		sent, e := s.submitPlannedSites(ctx, owner, p, in, plans, preparedSites)
		if e != nil {
			return PublicationResult{}, e
		}
		if len(plans) == 1 {
			results = append(results, sent)
		} else {
			results = append(results, sent.Results...)
		}
	}
	slices.SortFunc(results, func(a, b PublicationResult) int { return slices.Index(sites, a.Site) - slices.Index(sites, b.Site) })
	result := results[0]
	result.Results = results
	return result, nil
}

func (s *Service) submitPlannedSites(ctx context.Context, owner string, p collections.OwnProduct, in PublicationConfirmation, plans []sitePlan, preparedSites []publication.Prepared) (PublicationResult, error) {
	first := plans[0]
	if len(plans) > 1 {
		body, e := publication.JoinSites(preparedSites)
		if e != nil {
			return PublicationResult{}, PublicationInputError{e}
		}
		first.prepared.Body = body
	}
	auth := first.auth
	a, err := s.reservePublication(ctx, owner, p.ID, in, auth, first.scope, first.approval, first.pictures, first.prepared, plans[1:]...)
	if errors.Is(err, ErrPublicationConflict) {
		existing, readErr := s.publicationAttempt(ctx, owner, p.ID, in.StoreID, in.Site)
		if len(in.Sites) <= 1 && readErr == nil && existing.scope.Site == in.Site {
			return s.publicationResult(ctx, owner, existing)
		}
	}
	if err != nil {
		return PublicationResult{}, err
	}

	// A verified source is only for adding one destination to an existing UP.
	if in.source != "" {
		return s.RetryPublicationSite(ctx, owner, p, in.StoreID, in.Site, a.id, 0)
	}

	// The only creation call. The durable reservation survives cancellation,
	// process exit and any response that could have created remote identities.
	status, platformCode, body, proof := s.createProductPublication(ctx, auth.AccessToken, a)
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFinish()
	attempts := append([]publicationAttempt{a}, a.siblings...)
	if proof != nil {
		result, e := s.releaseGlobalPublicationRejection(finish, owner, p.ID, in.StoreID, a, *proof, publication.CreateHints{Incomplete: true})
		if e == nil && len(attempts) > 1 {
			for _, current := range attempts {
				r := result
				r.Results = nil
				r.Site = current.scope.Site
				r.RequestID = current.id
				result.Results = append(result.Results, r)
			}
		}
		return result, e
	}
	// Persist every destination before the first readback, including missing results.
	tx, err := s.db.Begin(finish)
	if err != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	defer tx.Rollback(finish)
	for i := range attempts {
		current := &attempts[i]
		hints, e := publication.ExtractCreateHints(current.prepared, current.scope, body)
		if e != nil {
			hints = publication.CreateHints{Incomplete: true}
		}
		current.failures = map[string]string{}
		if status >= 200 && status < 300 {
			current.failures = publication.SiteFailures(current.prepared, current.scope, body)
		}
		encoded, _ := json.Marshal(hints)
		failures, _ := json.Marshal(current.failures)
		tag, e := tx.Exec(finish, `UPDATE app.cbt_publication_attempts
 SET candidates=$3::jsonb,platform_http_status=NULLIF($4,0),platform_error_code=NULLIF($5,''),state='pending_verify',completed_at=now(),site_errors=$6::jsonb
 WHERE request_id=$1::uuid AND owner_user_id=$2::uuid AND state IN ('submitting','pending_verify') AND candidates IS NULL AND released_at IS NULL`, current.id, owner, string(encoded), status, platformCode, string(failures))
		if e != nil || tag.RowsAffected() != 1 {
			return PublicationResult{}, ErrPublicationReadback
		}
		current.state, current.hints = "pending_verify", hints
		current.platformHTTPStatus, current.platformErrorCode = status, platformCode
	}
	if tx.Commit(finish) != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	if len(attempts) == 1 {
		return s.readProductPublication(ctx, owner, in.StoreID, attempts[0], auth)
	}
	results := make([]PublicationResult, 0, len(attempts))
	for _, current := range attempts {
		result, e := s.readProductPublication(ctx, owner, in.StoreID, current, auth)
		if e != nil {
			result = PublicationResult{RequestID: current.id, Site: current.scope.Site, State: "pending_verify"}
		}
		results = append(results, result)
	}
	result := results[0]
	result.Results = results
	return result, nil
}

func (s *Service) reservePublication(ctx context.Context, owner, product string, in PublicationConfirmation, auth AuthorizedStore,
	scope publication.ReadbackScope, approval publicationApproval, pictures []byte, p publication.Prepared, additional ...sitePlan) (publicationAttempt, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return publicationAttempt{}, err
	}
	defer tx.Rollback(ctx)
	// Match import and listing-worker transactions: lock the merchant row first,
	// then the product. Never acquire these locks in the opposite order.
	var lockedStore string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND seller_id=$3 AND status='connected'
 AND access_token_ciphertext=$4 AND marketplaces_status='verified' AND marketplaces=$5::jsonb
 AND access_token_expires_at>clock_timestamp() AND (publication_rules_revision=$6 OR $7::boolean)
 FOR UPDATE`, in.StoreID, owner, scope.ParentSellerID, auth.accessCipher, string(auth.marketsJSON), in.RulesRevision, in.batchID != "" && in.frozenRules != nil).Scan(&lockedStore)
	if errors.Is(err, pgx.ErrNoRows) {
		return publicationAttempt{}, ErrPublicationConflict
	}
	if err != nil {
		return publicationAttempt{}, err
	}
	if err := checkLockedStoreAction(ctx, tx, owner, in.StoreID, storePublish, false); err != nil {
		return publicationAttempt{}, err
	}
	var revision int64
	err = tx.QueryRow(ctx, `SELECT revision FROM app.own_products
 WHERE id=$1::uuid AND owner_user_id=$2::uuid AND archived_at IS NULL FOR UPDATE`, product, owner).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && revision != in.Revision) {
		return publicationAttempt{}, ErrPublicationConflict
	}
	if err != nil {
		return publicationAttempt{}, err
	}

	if in.batchID != "" {
		var ok bool
		if err = tx.QueryRow(ctx, `SELECT true FROM app.cbt_publication_jobs WHERE owner_user_id=$1 AND batch_id=$2 AND own_product_id=$3 AND store_id=$4 AND lease=$5 AND NOT done AND lease_until>clock_timestamp()
 AND settings->'frozen_rules' IS NOT DISTINCT FROM $6::jsonb FOR UPDATE`, owner, in.batchID, product, in.StoreID, in.lease, in.frozenRules).Scan(&ok); err != nil {
			return publicationAttempt{}, ErrPublicationConflict
		}
	} else {
		var queued bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_jobs
 WHERE owner_user_id=$1 AND own_product_id=$2 AND store_id=$3 AND NOT done)`, owner, product, in.StoreID).Scan(&queued); err != nil {
			return publicationAttempt{}, err
		}
		if queued {
			return publicationAttempt{}, ErrPublicationConflict
		}
	}
	var root, correction string
	var hints publication.CreateHints
	var missing = map[string]string{}
	if in.source != "" {
		if _, err = checkPublicationHistory(ctx, tx, owner, product, in.StoreID, revision, scope, true); err != nil {
			return publicationAttempt{}, err
		}
		var body []byte
		err = tx.QueryRow(ctx, `SELECT COALESCE(primary_request,request_id)::text,payload FROM app.cbt_publication_attempts
 WHERE request_id=$1 AND ($2::text='' OR EXISTS (SELECT FROM app.cbt_publication_jobs j WHERE j.batch_id=NULLIF($2,'')::uuid AND j.owner_user_id=$3 AND j.own_product_id=$4 AND j.store_id=$5 AND j.targets ? $8 AND NOT j.done))
 AND logistic_type='remote' AND owner_user_id=$3 AND own_product_id=$4 AND store_id=$5 AND product_revision=$6 AND state='success' AND released_at IS NULL AND parent_seller_id=$7 AND site_id<>$8
 AND NOT EXISTS(SELECT FROM app.cbt_publication_attempts WHERE owner_user_id=$3 AND own_product_id=$4 AND store_id=$5 AND site_id=$8 AND released_at IS NULL)
 AND NOT EXISTS(SELECT FROM app.cbt_publication_attempts x WHERE x.owner_user_id=$3 AND x.own_product_id=$4 AND x.store_id=$5 AND x.released_at IS NULL
 AND (x.parent_seller_id<>$7 OR x.product_revision<>$6 OR COALESCE(x.primary_request,x.request_id)<>COALESCE(cbt_publication_attempts.primary_request,cbt_publication_attempts.request_id)))
 FOR UPDATE`, in.source, in.batchID, owner, product, in.StoreID, revision, scope.ParentSellerID, scope.Site).Scan(&root, &body)
		if err != nil {
			return publicationAttempt{}, ErrPublicationConflict
		}
		if _, err = publication.JoinSites([]publication.Prepared{{Path: p.Path, Body: body}, p}); err != nil {
			return publicationAttempt{}, PublicationInputError{err}
		}
		for _, v := range p.Variants {
			var h publication.CreateCandidate
			err = tx.QueryRow(ctx, `SELECT verified_listing->>'SitelessUPID',verified_listing->>'SitelessFamilyID' FROM app.cbt_publication_identities WHERE request_id=$1 AND store_id=$2 AND variant_key=$3 AND seller_sku=$4`, in.source, in.StoreID, v.Key, v.SKU).Scan(&h.SitelessUPID, &h.SitelessFamilyID)
			if err != nil || h.SitelessUPID == "" {
				return publicationAttempt{}, ErrPublicationConflict
			}
			missing[h.SitelessUPID] = "local.not_submitted"
			hints.Candidates = append(hints.Candidates, h)
		}
	} else if correction, err = checkPublicationRetry(ctx, tx, owner, product, in.StoreID, revision, scope); err != nil {
		return publicationAttempt{}, err
	}

	for _, other := range additional {
		if _, err := checkPublicationRetry(ctx, tx, owner, product, in.StoreID, revision, other.scope); err != nil {
			return publicationAttempt{}, err
		}
	}
	digest := p.PayloadSHA256()
	var a publicationAttempt
	for i, plan := range append([]sitePlan{{auth, scope, approval, pictures, p}}, additional...) {
		scope, approval, pictures := plan.scope, plan.approval, plan.pictures
		current := publicationAttempt{state: "submitting", scope: scope, prepared: plan.prepared}
		current.prepared.Body = p.Body
		if i > 0 {
			root = a.id
			correction = ""
		}
		err = tx.QueryRow(ctx, `WITH approved AS (
 SELECT c.id FROM app.meli_store_connections c JOIN app.cbt_reviewed_publication_inputs i ON i.store_id=c.id AND i.owner_user_id=c.owner_user_id
 WHERE c.id=$3::uuid AND c.owner_user_id=$1::uuid AND c.seller_id=$7 AND c.status='connected'
 AND c.access_token_ciphertext=$13 AND c.marketplaces_status='verified' AND c.marketplaces=$14::jsonb
 AND i.own_product_id=$2::uuid AND i.product_revision=$4 AND i.site_id=$5 AND i.parent_seller_id=$7 AND i.site_seller_id=$8
 AND i.listing_type_id=$15 AND i.pictures_by_variant=$16::jsonb AND i.approved_until>clock_timestamp()
 FOR UPDATE OF i
 )
 INSERT INTO app.cbt_publication_attempts (owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,
 parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256,primary_request,category_retry_of)
 SELECT $1,$2,id,$4,$5,$6,$7,$8,$9,$10,$11,decode($12,'hex'),NULLIF($17::text,'')::uuid,NULLIF($18::text,'')::uuid FROM approved
 ON CONFLICT DO NOTHING RETURNING request_id::text`,
			owner, product, in.StoreID, in.Revision, scope.Site, scope.Logistic, scope.ParentSellerID, scope.SiteSellerID,
			in.TitleMode, plan.prepared.Copy.SiteFamilyName, p.Body, digest, auth.accessCipher, string(auth.marketsJSON), approval.listingType, string(pictures), root, correction).Scan(&current.id)
		if errors.Is(err, pgx.ErrNoRows) {
			return publicationAttempt{}, ErrPublicationConflict
		}
		if err != nil {
			return publicationAttempt{}, err
		}
		if in.batchID != "" {
			_, err = tx.Exec(ctx, `UPDATE app.cbt_publication_attempts SET batch_id=$2 WHERE request_id=$1`, current.id, in.batchID)
			if err != nil {
				return publicationAttempt{}, err
			}
		}
		if in.source != "" {
			_, err = tx.Exec(ctx, `UPDATE app.cbt_publication_attempts SET state='pending_verify',completed_at=now(),candidates=$2,site_errors=$3 WHERE request_id=$1`, current.id, hints, missing)
			if err != nil {
				return publicationAttempt{}, err
			}
		}
		batch := &pgx.Batch{}
		for _, v := range p.Variants {
			batch.Queue(`INSERT INTO app.cbt_publication_identities(request_id,store_id,variant_key,seller_sku)
 VALUES($1::uuid,$2::uuid,$3,$4)`, current.id, in.StoreID, v.Key, v.SKU)
		}
		if err = tx.SendBatch(ctx, batch).Close(); err != nil {
			return publicationAttempt{}, err
		}
		if i == 0 {
			a = current
		} else {
			a.siblings = append(a.siblings, current)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return publicationAttempt{}, ErrPublicationReadback
	}
	return a, nil
}

func (s *Service) publicationCapacity(ctx context.Context, token string, scope publication.ReadbackScope, count int) bool {
	var caps []listingCapacityRow
	if status, err := s.listingGET(ctx, token, listingCapacityPath, &caps, nil); err != nil || status != http.StatusOK {
		return false
	}
	c, ok := matchListingCapacity(caps, scope.Site, scope.Logistic, scope.SiteSellerID)
	return ok && (*c.Quota == 0 || *c.Quota-*c.Total >= int64(count))
}

func (s *Service) createProductPublication(ctx context.Context, token string, a publicationAttempt) (int, string, []byte, *globalPublicationRejection) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var incomplete []byte
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+a.prepared.Path, bytes.NewReader(a.prepared.Body))
	if err != nil {
		return 0, "", incomplete, nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Request-ID", a.id)
	// No redirects or transport replay of the create body.
	req.GetBody = nil
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", incomplete, nil
	}
	defer resp.Body.Close()
	const maxBody = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return resp.StatusCode, "", incomplete, nil
	}
	classify := classifyGlobalPublicationRejection
	if strings.HasPrefix(a.prepared.Path, "/global/user-products/U") {
		classify = classifyPublicationBodyRejection
	}
	proof := classify(a.prepared.Path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
	var rejected struct {
		Cause []struct {
			Code string `json:"code"`
			Type string `json:"type"`
		} `json:"cause"`
		Code string `json:"error"`
	}
	if resp.StatusCode >= 400 && json.Unmarshal(body, &rejected) == nil {
		for _, c := range rejected.Cause {
			if (c.Type == "error" || c.Type == "") && publicationCode(c.Code) != "" {
				return resp.StatusCode, c.Code, body, proof
			}
		}
		return resp.StatusCode, publicationCode(rejected.Code), body, proof
	}
	return resp.StatusCode, "", body, proof
}

func publicationCode(code string) string {
	switch code {
	case "validation_error", "bad_request", "invalid_token", "forbidden", "user.quota_exceeded",
		"item.price.invalid", "item.price.below_minimum", "item.max_limit_publish", "item.attribute.product_identifier.invalid_format",
		"item.attribute.product_identifier.invalid", "item.attribute.product_identifier.invalid_by_domain_catalog", "item.pictures.max", "item.title.empty", "item.title.length.invalid",
		"item.category_id.invalid", "invalid.title.gender", "item.size_chart_resolution.domain_chart_mismatch", "item.size_chart_resolution.invalid_input", "body.required_fields", "body.invalid_fields":
		return code
	}
	return ""
}

type publicationAttributeRule struct {
	ID        string          `json:"id"`
	Hierarchy string          `json:"hierarchy"`
	Type      string          `json:"value_type"`
	MaxLength int             `json:"value_max_length"`
	Tags      map[string]bool `json:"tags"`
	Values    []struct {
		ID   json.Number `json:"id"`
		Name string      `json:"name"`
	} `json:"values"`
	Units []struct {
		ID string `json:"id"`
	} `json:"allowed_units"`
	DefaultUnit string `json:"default_unit"`
}

func isPackagePublicationAttribute(id string) bool {
	switch id {
	case "PACKAGE_WEIGHT", "PACKAGE_LENGTH", "PACKAGE_WIDTH", "PACKAGE_HEIGHT":
		return true
	default:
		return false
	}
}

func buildPackagePublicationAttributes(f collections.ListingFields, rules map[string]publicationAttributeRule) ([]publication.Attribute, error) {
	specs := []struct {
		id, raw, baseUnit string
	}{
		{id: "PACKAGE_WEIGHT", raw: f.WeightG, baseUnit: "g"},
		{id: "PACKAGE_LENGTH", raw: f.LengthCM, baseUnit: "cm"},
		{id: "PACKAGE_WIDTH", raw: f.WidthCM, baseUnit: "cm"},
		{id: "PACKAGE_HEIGHT", raw: f.HeightCM, baseUnit: "cm"},
	}
	result := make([]publication.Attribute, 0, len(specs))
	for _, spec := range specs {
		raw := strings.TrimSpace(spec.raw)
		if raw == "" {
			continue
		}
		rule, ok := rules[spec.id]
		if !ok {
			return nil, PublicationInputError{fmt.Errorf("current category does not expose %s; package data cannot be mapped safely", spec.id)}
		}
		if rule.Hierarchy == "CHILD_PK" || rule.Hierarchy == "CHILD_DEPENDENT" {
			return nil, PublicationInputError{fmt.Errorf("%s cannot be a SKU-dependent package attribute", spec.id)}
		}
		// Some official CBT category schemas omit allowed_units when only the
		// declared default_unit is exposed. Trust that one official unit only.
		if rule.Type == "number_unit" && len(rule.Units) == 0 && rule.DefaultUnit != "" {
			rule.Units = append(rule.Units, struct {
				ID string `json:"id"`
			}{ID: rule.DefaultUnit})
		}
		value, unitID, err := convertPackageMetric(raw, spec.baseUnit, rule)
		if err != nil {
			return nil, PublicationInputError{fmt.Errorf("%s: %w", spec.id, err)}
		}
		field := collections.ListingCategoryAttribute{
			CategoryID: f.CategoryID,
			ID:         spec.id,
			Value:      value,
			UnitID:     unitID,
		}
		// PACKAGE_* is deliberately hidden from the generic category editor;
		// its values come from the dedicated package-measurement fields.
		// Preserve all other official restrictions while allowing that hidden tag.
		mappingRule := rule
		if rule.Tags["hidden"] {
			mappingRule.Tags = make(map[string]bool, len(rule.Tags))
			for tag, enabled := range rule.Tags {
				if tag != "hidden" {
					mappingRule.Tags[tag] = enabled
				}
			}
		}
		converted, err := mappingRule.publicationValue(field)
		if err != nil {
			return nil, PublicationInputError{err}
		}
		result = append(result, publication.Attribute{ID: rule.ID, Values: []publication.Value{converted}})
	}
	return result, nil
}

func convertPackageMetric(raw, baseUnit string, rule publicationAttributeRule) (string, string, error) {
	if !publicationDecimal.MatchString(raw) {
		return "", "", errors.New("package measurement must be a plain decimal")
	}
	amount, ok := new(big.Rat).SetString(raw)
	if !ok || amount.Sign() <= 0 {
		return "", "", errors.New("package measurement must be a positive decimal")
	}
	if rule.Type == "number" {
		return formatPackageRational(amount), "", nil
	}
	if rule.Type != "number_unit" {
		return "", "", errors.New("official package attribute is not a supported numeric field")
	}
	unitID, factor, ok := choosePackageMetricUnit(baseUnit, rule)
	if !ok {
		return "", "", errors.New("official package attribute has no supported metric unit")
	}
	converted := new(big.Rat).Mul(amount, factor)
	return formatPackageRational(converted), unitID, nil
}

func choosePackageMetricUnit(baseUnit string, rule publicationAttributeRule) (string, *big.Rat, bool) {
	candidates := []string{rule.DefaultUnit, baseUnit}
	if baseUnit == "g" {
		candidates = append(candidates, "kg")
	} else if baseUnit == "cm" {
		candidates = append(candidates, "mm", "m")
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		for _, allowed := range rule.Units {
			if !strings.EqualFold(allowed.ID, candidate) {
				continue
			}
			factor, ok := packageMetricUnitFactor(baseUnit, allowed.ID)
			if ok {
				return allowed.ID, factor, true
			}
		}
	}
	return "", nil, false
}

func packageMetricUnitFactor(baseUnit, targetUnit string) (*big.Rat, bool) {
	switch baseUnit {
	case "g":
		switch strings.ToLower(targetUnit) {
		case "g":
			return big.NewRat(1, 1), true
		case "kg":
			return big.NewRat(1, 1000), true
		}
	case "cm":
		switch strings.ToLower(targetUnit) {
		case "cm":
			return big.NewRat(1, 1), true
		case "mm":
			return big.NewRat(10, 1), true
		case "m":
			return big.NewRat(1, 100), true
		}
	}
	return nil, false
}

func formatPackageRational(value *big.Rat) string {
	formatted := value.FloatString(24)
	if strings.Contains(formatted, ".") {
		formatted = strings.TrimRight(formatted, "0")
		formatted = strings.TrimRight(formatted, ".")
	}
	if formatted == "" || formatted == "-0" {
		return "0"
	}
	return formatted
}

var publicationDecimal = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)
var publicationNumericID = regexp.MustCompile(`^[1-9][0-9]{0,29}$`)

// validatePublicationDraft checks completeness only at explicit publication time.
// Approval, current category rules, capacity, durable reservation and readback
// are still mandatory; this never grants permission to create.
func validatePublicationDraft(f collections.ListingFields, in PublicationConfirmation) error {
	if missing := publicationMissingFields(f, in); len(missing) > 0 {
		return PublicationInputError{errors.New(strings.Join(missing, "；"))}
	}
	return nil
}

// PublicationDraftIssues is read-only. Site language and stock overrides
// still depend on the later, explicit publication confirmation.
func PublicationDraftIssues(f collections.ListingFields) []string {
	return publicationMissingFields(f, PublicationConfirmation{})
}

func publicationMissingFields(f collections.ListingFields, in PublicationConfirmation) []string {
	var missing []string
	if strings.TrimSpace(f.Titles.English) == "" {
		missing = append(missing, "缺少英文商品标题")
	}
	if f.Descriptions == nil || strings.TrimSpace(f.Descriptions.English) == "" {
		missing = append(missing, "缺少英文商品描述")
	}
	if in.TitleMode == publication.Localized {
		if in.Site == "MLB" && strings.TrimSpace(f.Titles.Portuguese) == "" {
			missing = append(missing, "缺少葡语站点标题")
		} else if in.Site != "MLB" && strings.TrimSpace(f.Titles.Spanish) == "" {
			missing = append(missing, "缺少西语站点标题")
		}
	}
	if strings.TrimSpace(f.CategoryID) == "" {
		missing = append(missing, "缺少类目")
	}
	check := func(label, sku string, quantity *int, net *string) {
		if strings.TrimSpace(sku) == "" {
			missing = append(missing, label+"缺少 SKU")
		}
		if quantity == nil {
			missing = append(missing, label+"缺少库存")
		}
		if net == nil || strings.TrimSpace(*net) == "" {
			missing = append(missing, label+"缺少目标净回款")
		}
	}
	if f.Variants == nil || len(*f.Variants) == 0 {
		check("", f.SellerSKU, f.AvailableQuantity, f.TargetNetProceedsUSD)
	} else {
		for i, row := range *f.Variants {
			check(fmt.Sprintf("规格 %d：", i+1), row.SellerSKU, row.AvailableQuantity, row.TargetNetProceedsUSD)
		}
	}
	return missing
}

func (s *Service) prepareProductPublication(ctx context.Context, auth AuthorizedStore, f collections.ListingFields,
	in PublicationConfirmation, approval publicationApproval) (publication.Prepared, error) {
	token := auth.AccessToken
	mode := publication.Target{Site: in.Site, Logistic: "remote", Mode: "standard_up", Pricing: "net_proceeds", ListingType: approval.listingType}
	var desc collections.LocalizedDescriptions
	if f.Descriptions != nil {
		desc = *f.Descriptions
	}
	copy, err := publication.SelectCopy(in.Site, in.TitleMode, publication.LocalizedText(f.Titles), publication.LocalizedText(desc))
	if err != nil {
		return publication.Prepared{}, PublicationInputError{err}
	}
	if !cbtCategoryID.MatchString(f.CategoryID) {
		return publication.Prepared{}, PublicationInputError{ErrCategoryInvalid}
	}
	// The CBT category provides the published copy limits. The English family
	// name is a separate UP field, while a supplied localized name becomes the site title.
	var categoryInfo struct {
		ID       string `json:"id"`
		Settings struct {
			Title       int `json:"max_title_length"`
			Description int `json:"max_description_length"`
		} `json:"settings"`
	}
	status, err := s.listingGET(ctx, token, "/categories/"+f.CategoryID, &categoryInfo, nil)
	if err != nil || status != http.StatusOK || categoryInfo.ID != f.CategoryID || categoryInfo.Settings.Title <= 0 || categoryInfo.Settings.Description <= 0 {
		return publication.Prepared{}, PublicationInputError{errors.New("无法读取平台类目的文案长度限制，请稍后重试")}
	}
	if err := copy.ValidateCategoryLimits(categoryInfo.Settings.Title, categoryInfo.Settings.Description); err != nil {
		return publication.Prepared{}, PublicationInputError{err}
	}
	var metadata []publicationAttributeRule
	status, err = s.listingGET(ctx, token, "/categories/"+f.CategoryID+"/attributes", &metadata, nil)
	if err != nil || status != http.StatusOK || len(metadata) == 0 {
		return publication.Prepared{}, ErrPublicationNotReady
	}
	category, status := s.readCBTTechnicalRequirements(ctx, token, CategoryRules{CategoryID: f.CategoryID})
	if status != http.StatusOK || !category.TechnicalSpecsVerified || category.otherSpecial {
		return publication.Prepared{}, ErrPublicationNotReady
	}
	var sizes map[string]string
	if in.Chart != nil {
		c, e := s.chartCatalog(ctx, auth, f, false)
		if e != nil {
			return publication.Prepared{}, e
		}
		sizes, e = c.bind(f, in.Site, *in.Chart)
		if e != nil {
			return publication.Prepared{}, e
		}
	} else if category.chartRequired {
		return publication.Prepared{}, chartError("当前类目需要手动选择尺码表和尺码行")
	}
	input := publication.Input{Copy: copy, Target: mode, CategoryID: f.CategoryID, Warranty: in.Warranty}
	fields := make(map[string]publicationAttributeRule, len(metadata))
	technical := make(map[string]bool, len(category.TechnicalRequirements))
	for _, key := range category.TechnicalRequirements {
		technical[key] = true
	}
	for _, rule := range metadata {
		required := technical[rule.ID] || rule.Tags["required"] || rule.Tags["new_required"]
		delete(technical, rule.ID)
		if rule.Tags["size_grid_required"] && in.Chart == nil {
			return publication.Prepared{}, chartError("请先手动选择尺码表和尺码行")
		}
		if in.Chart != nil && (rule.ID == "SIZE_GRID_ID" || rule.ID == "SIZE_GRID_ROW_ID" || rule.ID == "SIZE") {
			continue
		}
		if rule.Tags["conditional_required"] {
			return publication.Prepared{}, ErrPublicationNotReady
		}
		if _, duplicate := fields[rule.ID]; duplicate {
			return publication.Prepared{}, ErrPublicationNotReady
		}
		fields[rule.ID] = rule
		input.Rules = append(input.Rules, publication.Rule{ID: rule.ID, Hierarchy: rule.Hierarchy, Required: required,
			Enumerated: rule.Type == "list" || rule.Type == "boolean"})
	}
	if in.Chart != nil {
		for _, id := range []string{"SIZE_GRID_ID", "SIZE_GRID_ROW_ID", "SIZE"} {
			delete(technical, id)
			rule := publication.Rule{ID: id, Required: true}
			if id == "SIZE" {
				rule.Hierarchy = "CHILD_PK"
			}
			input.Rules = append(input.Rules, rule)
		}
	}
	if len(technical) != 0 {
		return publication.Prepared{}, ErrPublicationNotReady
	}
	if in.Brand != nil {
		brand := fields["BRAND"]
		if brand.Type != "string" || brand.Hierarchy == "CHILD_PK" {
			return publication.Prepared{}, PublicationInputError{errors.New("该类目不支持自由填写品牌，请关闭品牌替换并使用官方属性")}
		}
	}
	packageAttributes, err := buildPackagePublicationAttributes(f, fields)
	if err != nil {
		return publication.Prepared{}, err
	}
	makeVariant := func(key, sku string, quantity *int, net *string, child *[]collections.ListingCategoryAttribute, packageAttributes []publication.Attribute) (publication.Variant, error) {
		var v publication.Variant
		if net == nil || len(approval.pictures[key]) == 0 {
			return v, ErrPublicationNotReady
		}
		v = publication.Variant{Key: key, SKU: sku, Quantity: quantity, NetProceeds: *net, PictureIDs: approval.pictures[key]}
		for index, attributes := range []*[]collections.ListingCategoryAttribute{f.CategoryAttributes, child} {
			if attributes == nil {
				continue
			}
			for _, attribute := range *attributes {
				if attribute.CategoryID != f.CategoryID {
					continue
				}
				if attribute.ID == "SIZE_GRID_ID" || attribute.ID == "SIZE_GRID_ROW_ID" {
					if in.Chart == nil {
						return v, chartError("请手动选择本店尺码表，不能沿用来源尺码表")
					}
					continue
				}
				if in.Chart != nil && attribute.ID == "SIZE" {
					continue
				}
				if isPackagePublicationAttribute(attribute.ID) {
					continue
				}
				rule, ok := fields[attribute.ID]
				if ok && index == 0 && f.Variants != nil && len(*f.Variants) != 0 && rule.Hierarchy == "CHILD_PK" {
					continue
				}
				if !ok || (index == 1 && rule.Hierarchy != "CHILD_PK") {
					return v, PublicationInputError{fmt.Errorf("attribute %s is not valid for the saved category or variant", attribute.ID)}
				}
				value, err := rule.publicationValue(attribute)
				if err != nil {
					return v, PublicationInputError{err}
				}
				v.Attributes = append(v.Attributes, publication.Attribute{ID: rule.ID, Values: []publication.Value{value}})
			}
		}
		if in.Chart != nil {
			v.Attributes = append(v.Attributes, publication.Attribute{ID: "SIZE_GRID_ID", Values: []publication.Value{{ID: in.Chart.ID, Name: in.Chart.ID}}}, publication.Attribute{ID: "SIZE_GRID_ROW_ID", Values: []publication.Value{{ID: in.Chart.Rows[key], Name: in.Chart.Rows[key]}}}, publication.Attribute{ID: "SIZE", Values: []publication.Value{{Name: sizes[key]}}})
		}
		v.Attributes = append(v.Attributes, packageAttributes...)
		return v, nil
	}
	if f.Variants == nil || len(*f.Variants) == 0 {
		v, err := makeVariant(publication.SingleKey, f.SellerSKU, f.AvailableQuantity, f.TargetNetProceedsUSD, nil, packageAttributes)
		if err != nil {
			return publication.Prepared{}, err
		}
		input.Variants = append(input.Variants, v)
	} else {
		if f.VariantIdentityVersion != 1 {
			return publication.Prepared{}, ErrPublicationConflict
		}
		for _, entry := range *f.Variants {
			attrs := packageAttributes
			if entry.WeightG != "" || entry.LengthCM != "" || entry.WidthCM != "" || entry.HeightCM != "" {
				metrics := f
				if entry.WeightG != "" {
					metrics.WeightG = entry.WeightG
				}
				if entry.LengthCM != "" {
					metrics.LengthCM = entry.LengthCM
				}
				if entry.WidthCM != "" {
					metrics.WidthCM = entry.WidthCM
				}
				if entry.HeightCM != "" {
					metrics.HeightCM = entry.HeightCM
				}
				own, err := buildPackagePublicationAttributes(metrics, fields)
				if err != nil {
					return publication.Prepared{}, err
				}
				attrs = own
			}
			v, err := makeVariant(entry.VariantID, entry.SellerSKU, entry.AvailableQuantity, entry.TargetNetProceedsUSD, entry.CategoryAttributes, attrs)
			if err != nil {
				return publication.Prepared{}, err
			}
			input.Variants = append(input.Variants, v)
		}
	}
	if len(approval.pictures) != len(input.Variants) {
		return publication.Prepared{}, ErrPublicationNotReady
	}
	prepared, err := publication.Prepare(input)
	if err != nil {
		return publication.Prepared{}, PublicationInputError{err}
	}
	return prepared, nil
}

func (rule publicationAttributeRule) publicationValue(field collections.ListingCategoryAttribute) (publication.Value, error) {
	invalid := fmt.Errorf("attribute %s requires a supported official value and unit", rule.ID)
	if rule.Hierarchy == "CHILD_DEPENDENT" || rule.Tags["read_only"] || rule.Tags["hidden"] || rule.Tags["fixed"] || rule.Tags["multivalued"] {
		return publication.Value{}, invalid
	}
	value := strings.Join(strings.Fields(field.Value), " ")
	switch rule.Type {
	case "string", "list", "boolean", "number", "number_unit":
	default:
		return publication.Value{}, invalid
	}
	if field.ValueID != "" {
		if field.UnitID != "" || rule.Type == "number" || rule.Type == "number_unit" {
			return publication.Value{}, invalid
		}
		for _, official := range rule.Values {
			if official.ID.String() == field.ValueID && strings.TrimSpace(official.Name) != "" {
				return publication.Value{ID: field.ValueID, Name: official.Name}, nil
			}
		}
		return publication.Value{}, invalid
	}
	if value == "" || (rule.MaxLength > 0 && utf8.RuneCountInString(value) > rule.MaxLength) ||
		rule.Type == "list" || rule.Type == "boolean" || (rule.Type != "number_unit" && field.UnitID != "") {
		return publication.Value{}, invalid
	}
	if rule.Type == "number" || rule.Type == "number_unit" {
		if !publicationDecimal.MatchString(value) {
			return publication.Value{}, invalid
		}
		integer, fraction, _ := strings.Cut(strings.TrimPrefix(value, "-"), ".")
		integer = strings.TrimLeft(integer, "0")
		if integer == "" {
			integer = "0"
		}
		valueSign := strings.HasPrefix(value, "-")
		value = integer
		if fraction = strings.TrimRight(fraction, "0"); fraction != "" {
			value += "." + fraction
		}
		if valueSign && value != "0" {
			value = "-" + value
		}
	}
	if rule.Type == "number_unit" {
		if !slices.ContainsFunc(rule.Units, func(unit struct {
			ID string `json:"id"`
		}) bool {
			return unit.ID == field.UnitID
		}) || field.UnitID == "" {
			return publication.Value{}, invalid
		}
		// Use one official unit for group keys where several are available.
		if len(rule.Units) > 1 && (rule.Hierarchy == "PARENT_PK" || rule.Hierarchy == "CHILD_PK") && field.UnitID != rule.DefaultUnit {
			return publication.Value{}, invalid
		}
		value += " " + field.UnitID
	}
	return publication.Value{Name: value}, nil
}

func (s *Service) VerifyPublication(ctx context.Context, owner, product, store, site string) (PublicationResult, error) {
	if !validUUID(store) {
		return PublicationResult{}, ErrPublicationConflict
	}
	a, err := s.publicationAttempt(ctx, owner, product, store, site)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && a.scope.Site != site) {
		return PublicationResult{}, ErrPublicationConflict
	}
	if err != nil {
		return PublicationResult{}, err
	}
	if a.state == "pending_verify" && len(a.hints.Candidates) == 0 {
		if _, err := s.db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET state='pending_verify',completed_at=now()
 WHERE request_id=$1::uuid AND owner_user_id=$2::uuid AND state='submitting' AND active_request_deadline<=now()`,
			a.id, owner); err != nil {
			return PublicationResult{}, err
		}
	}
	if a.state == "submitting" {
		return s.publicationResult(ctx, owner, a)
	}
	if a.state == "success" {
		result, err := s.publicationResult(ctx, owner, a)
		if err != nil {
			return result, err
		}
		if !slices.ContainsFunc(result.Variants, func(v publication.MatchedVariant) bool { return !v.TitleVerified }) {
			return result, nil
		}
	}
	auth, child, err := s.RequireSiteConnection(ctx, owner, store, site, a.scope.Logistic)
	if err != nil {
		return PublicationResult{}, err
	}
	if auth.SellerID != a.scope.ParentSellerID || child != a.scope.SiteSellerID {
		return PublicationResult{}, ErrPublicationConflict
	}
	result, err := s.readProductPublication(ctx, owner, store, a, auth)
	if err != nil || result.State != "pending_verify" || len(result.Pending) == 0 {
		return result, err
	}
	reason := result.verification
	if reason == "" {
		reason = "identity"
	}
	if len(a.hints.Candidates) == 0 || (a.hints.Incomplete && reason == "identity") {
		reason, err = s.searchPendingPublication(withStoreOperationScope(ctx, owner, store, false), auth.AccessToken, a, owner)
		if err != nil {
			return result, err
		}
	}
	_, err = s.db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET
 verification=CASE WHEN $3='empty' AND verification IN ('empty','missing') AND checked_at<=now()-interval '1 minute' THEN 'missing'
 WHEN $3='empty' AND verification='missing' THEN 'missing' ELSE $3 END,
 checked_at=CASE WHEN $3='empty' AND verification='empty' THEN COALESCE(checked_at,now()) ELSE now() END,verify_after=now()+CASE WHEN verify_count<=1 THEN interval '2 minutes' WHEN verify_count=2 THEN interval '10 minutes' ELSE interval '1 hour' END
 WHERE request_id=$1 AND owner_user_id=$2 AND released_at IS NULL AND state='pending_verify' AND site_errors='{}' AND retry_version=$4`, a.id, owner, reason, a.retryVersion)
	return result, err
}

// Only read the original seller and SKUs. Search is evidence for display,
// never authority to bind an existing listing or to release a reservation.
func (s *Service) searchPendingPublication(ctx context.Context, token string, a publicationAttempt, owner string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := s.db.Query(ctx, `SELECT i.seller_sku FROM app.cbt_publication_identities i JOIN app.cbt_publication_attempts a USING(request_id,store_id)
 WHERE a.owner_user_id=$1 AND a.request_id=$2 AND a.released_at IS NULL AND i.verified_listing IS NULL ORDER BY i.variant_key`, owner, a.id)
	if err != nil {
		return "", err
	}
	skus, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return "", err
	}
	seller := a.scope.SiteSellerID
	if !sellerID.MatchString(seller) || len(skus) == 0 {
		return "identity", nil
	}
	for _, sku := range skus {
		if strings.TrimSpace(sku) == "" {
			return "identity", nil
		}
		var page listingScanPage
		status, e := s.listingGET(ctx, token, "/marketplace/users/"+seller+"/items/search?seller_sku="+url.QueryEscape(sku), &page, nil)
		if status == 408 || status == 504 || errors.Is(e, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "timeout", nil
		}
		if status == 429 {
			return "limited", nil
		}
		if status == 401 || status == 403 {
			return "authorization", nil
		}
		if e != nil || status != 200 {
			return "unavailable", nil
		}
		if page.Seller.String() != seller || page.IDs == nil || page.Paging.Total == nil || *page.Paging.Total != len(page.IDs) {
			return "incomplete", nil
		}
		if len(page.IDs) > 0 {
			return "candidate", nil
		}
	}
	for _, h := range a.hints.Candidates {
		if h.ItemID != "" {
			return "identity", nil
		}
	}
	return "empty", nil
}

func (s *Service) readProductPublication(ctx context.Context, owner, store string, a publicationAttempt, auth AuthorizedStore) (PublicationResult, error) {
	ctx = withStoreOperationScope(ctx, owner, store, false)
	if len(a.hints.Candidates) == 0 {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return s.publicationResult(finish, owner, a)
	}
	read, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	bindings, err := requestedChartBindings(a.prepared.Body)
	if err != nil {
		return PublicationResult{}, err
	}
	details := make(map[string]listingDetail)
	var verified []publication.VerifiedListing
	var issue string
	for _, hint := range a.hints.Candidates {
		if read.Err() != nil {
			break
		}
		listing, reason := s.verifyProductCandidate(read, auth.AccessToken, a.scope, hint, bindings, details)
		if reason == "" {
			verified = append(verified, listing)
			continue
		}
		issue = reason
		if reason != "identity" {
			break
		}
	}
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFinish()
	if len(verified) > 0 {
		if err := s.savePublicationReadback(finish, owner, store, a, auth, verified, details); err != nil {
			return PublicationResult{}, ErrPublicationReadback
		}
	}
	if read.Err() == context.DeadlineExceeded {
		issue = "timeout"
	}
	if issue == "limited" || issue == "timeout" || issue == "unavailable" {
		if _, e := s.db.Exec(finish, `UPDATE app.cbt_publication_attempts SET verification=$3,checked_at=now()
 WHERE request_id=$1 AND owner_user_id=$2 AND state='pending_verify' AND released_at IS NULL AND retry_version=$4 AND site_errors='{}'`, a.id, owner, issue, a.retryVersion); e != nil {
			return PublicationResult{}, e
		}
	}
	result, err := s.publicationResult(finish, owner, a)
	result.verification = issue
	return result, err
}

type publicationFamily struct {
	ID      json.Number `json:"family_id"`
	Seller  json.Number `json:"user_id"`
	Members []string    `json:"user_products_ids"`
}

type publicationUP struct {
	ID         string                  `json:"id"`
	Seller     json.Number             `json:"user_id"`
	Family     json.Number             `json:"family_id"`
	FamilyName string                  `json:"family_name"`
	Attributes []publication.Attribute `json:"attributes"`
}

func (up publicationUP) sellerSKU() string {
	sku := ""
	for _, attr := range up.Attributes {
		if attr.ID != "SELLER_SKU" {
			continue
		}
		if sku != "" || len(attr.Values) > 1 {
			return ""
		}
		sku = attr.ValueName
		if len(attr.Values) == 1 {
			if sku != "" && sku != attr.Values[0].Name {
				return ""
			}
			sku = attr.Values[0].Name
		}
		if sku == "" {
			return ""
		}
	}
	return sku
}

func (s *Service) verifyProductCandidate(ctx context.Context, token string, scope publication.ReadbackScope, h publication.CreateCandidate, bindings map[string]chartBinding, details map[string]listingDetail) (publication.VerifiedListing, string) {
	issue := "identity"
	var zero publication.VerifiedListing
	get := func(path string, result any) bool {
		status, err := s.listingGET(ctx, token, path, result, nil)
		switch {
		case status == 408 || status == 504 || errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			issue = "timeout"
		case status == 429:
			issue = "limited"
		case status == 401 || status == 403:
			issue = "authorization"
		case status == 404:
			issue = "not_found"
		case err != nil || status != 200:
			issue = "unavailable"
		}
		return err == nil && status == http.StatusOK
	}
	var up publicationUP
	if !get("/user-products/"+url.PathEscape(h.SitelessUPID), &up) || up.ID != h.SitelessUPID ||
		up.Seller.String() != scope.ParentSellerID || !publicationNumericID.MatchString(up.Family.String()) ||
		(h.SitelessFamilyID != "" && up.Family.String() != h.SitelessFamilyID) {
		return zero, issue
	}
	sku := up.sellerSKU()
	if sku == "" {
		return zero, issue
	}

	var mapping []struct {
		Owner      json.Number `json:"owner_id"`
		Site       string      `json:"site_id"`
		SitelessUP string      `json:"siteless_user_product_id"`
		SiteItems  []struct {
			Item     string `json:"item_id"`
			Site     string `json:"site_id"`
			Logistic string `json:"logistic_type"`
		} `json:"site_items"`
	}
	if !get("/marketplace/user-products/"+url.PathEscape(up.ID)+"/mapping", &mapping) {
		return zero, issue
	}
	itemID := ""
	for _, link := range mapping {
		if link.Owner.String() != scope.ParentSellerID || link.Site != "CBT" || link.SitelessUP != up.ID {
			return zero, issue
		}
		for _, item := range link.SiteItems {
			if item.Site == scope.Site && item.Logistic == scope.Logistic {
				if itemID != "" || !strings.HasPrefix(item.Item, scope.Site) ||
					!publicationNumericID.MatchString(strings.TrimPrefix(item.Item, scope.Site)) {
					return zero, issue
				}
				itemID = item.Item
			}
		}
	}
	if itemID == "" || (h.ItemID != "" && itemID != h.ItemID) {
		return zero, issue
	}
	var item listingDetail
	var raw json.RawMessage
	if !get("/marketplace/items/"+itemID+"?include_attributes=all", &raw) || json.Unmarshal(raw, &item) != nil || !validDetailFieldShapes(item) || item.ID != itemID ||
		item.Seller.String() != scope.SiteSellerID || item.Site != scope.Site || item.Logistic != scope.Logistic ||
		item.UserProduct == nil || (item.SitelessID != nil && *item.SitelessID != up.ID) ||
		(item.SitelessFamily != nil && item.SitelessFamily.String() != up.Family.String()) {
		return zero, issue
	}
	sitePrefix := scope.Site + "U"
	siteUPID := *item.UserProduct
	if !strings.HasPrefix(siteUPID, sitePrefix) || !publicationNumericID.MatchString(strings.TrimPrefix(siteUPID, sitePrefix)) ||
		(h.SiteUPID != "" && siteUPID != h.SiteUPID) {
		return zero, issue
	}
	if bindings != nil {
		source, valid := readChartBinding(up.Attributes)
		if !valid || source != bindings[sku] {
			return zero, issue
		}
	}
	var siteUP publicationUP
	if !get("/user-products/"+siteUPID, &siteUP) || siteUP.ID != siteUPID || siteUP.Seller.String() != scope.SiteSellerID ||
		!publicationNumericID.MatchString(siteUP.Family.String()) || (item.Family != nil && item.Family.String() != siteUP.Family.String()) {
		return zero, issue
	}
	if bindings != nil {
		if _, valid := readChartBinding(siteUP.Attributes); !valid {
			return zero, issue
		}
	}
	for _, member := range []struct{ site, id, seller, up string }{
		{"CBT", up.Family.String(), scope.ParentSellerID, up.ID},
		{scope.Site, siteUP.Family.String(), scope.SiteSellerID, siteUP.ID},
	} {
		var family publicationFamily
		if !get("/sites/"+member.site+"/user-products-families/"+member.id, &family) || family.ID.String() != member.id ||
			family.Seller.String() != member.seller || !slices.Contains(family.Members, member.up) {
			return zero, issue
		}
	}
	if details != nil {
		item.NetProceeds = confirmedHistoryProceeds(item, http.StatusOK)
		item.CatalogEvidence = cachedCatalogEvidence(http.StatusOK, ListingScope{Site: scope.Site, Logistic: scope.Logistic}, itemID, scope.SiteSellerID, raw)
		if item.CatalogEvidence != "unknown" {
			item.CatalogObservedAt = catalogObservedAt(time.Now().UTC().Format(time.RFC3339))
		}
		details[itemID] = item
	}
	return publication.VerifiedListing{Scope: scope, SKU: sku, SitelessUPID: up.ID, SitelessFamilyID: up.Family.String(), SiteUPID: siteUPID,
		SiteFamilyID: siteUP.Family.String(), ItemID: itemID, SiteFamilyName: siteUP.FamilyName}, ""
}

func (s *Service) savePublicationReadback(ctx context.Context, owner, store string, a publicationAttempt, auth AuthorizedStore,
	verified []publication.VerifiedListing, details map[string]listingDetail) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var locked string
	err = tx.QueryRow(ctx, `SELECT a.request_id::text FROM app.cbt_publication_attempts a
 JOIN app.meli_store_connections c ON c.id=a.store_id AND c.owner_user_id=a.owner_user_id AND c.unbound_at IS NULL
 WHERE a.request_id=$1::uuid AND a.owner_user_id=$2::uuid AND a.store_id=$3::uuid AND a.state IN ('pending_verify','success')
 AND a.released_at IS NULL AND a.candidates IS NOT NULL AND c.seller_id=a.parent_seller_id AND c.status='connected'
 AND c.marketplaces_status='verified' AND c.marketplaces=$4::jsonb AND c.access_token_ciphertext=$5 FOR UPDATE OF a,c`,
		a.id, owner, store, string(auth.marketsJSON), auth.accessCipher).Scan(&locked)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT variant_key,seller_sku,verified_listing FROM app.cbt_publication_identities
 WHERE request_id=$1::uuid ORDER BY variant_key`, a.id)
	if err != nil {
		return err
	}
	a.prepared.Variants = nil
	var prior []publication.VerifiedListing
	for rows.Next() {
		var v publication.ExpectedVariant
		var raw []byte
		if err = rows.Scan(&v.Key, &v.SKU, &raw); err != nil {
			rows.Close()
			return err
		}
		a.prepared.Variants = append(a.prepared.Variants, v)
		if raw != nil {
			var saved publication.VerifiedListing
			if err = json.Unmarshal(raw, &saved); err != nil {
				rows.Close()
				return err
			}
			prior = append(prior, saved)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for _, saved := range prior {
		found := false
		for _, fresh := range verified {
			if fresh.SKU != saved.SKU {
				continue
			}
			fresh.SiteFamilyName = saved.SiteFamilyName
			if fresh != saved {
				return nil
			}
			found = true
		}
		if !found {
			verified = append(verified, saved)
		}
	}
	result, err := publication.MatchReadback(a.prepared, a.scope, verified)
	if err != nil {
		return nil
	} // Contradictory evidence leaves durable associations unchanged.
	for _, v := range result.Matched {
		raw, err := json.Marshal(v.Listing)
		if err != nil {
			return err
		}
		// The store row is locked. A siteless UP may only be shared within this batch.
		var conflict bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_identities i JOIN app.cbt_publication_attempts b USING(request_id,store_id)
 JOIN app.cbt_publication_attempts current ON current.request_id=$1
 WHERE i.store_id=$2 AND i.verified_listing->>'SitelessUPID'=$3 AND
 (COALESCE(b.primary_request,b.request_id)<>COALESCE(current.primary_request,current.request_id) OR i.variant_key<>$4 OR i.seller_sku<>$5))`, a.id, store, v.Listing.SitelessUPID, v.Key, v.Listing.SKU).Scan(&conflict); err != nil {
			return err
		}
		if conflict {
			return ErrPublicationConflict
		}
		if item, ok := details[v.Listing.ItemID]; ok {
			if err = saveListingDetail(ctx, tx, store, ListingScope{Site: a.scope.Site, Logistic: a.scope.Logistic}, &item); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE app.cbt_publication_attempts SET site_errors=site_errors-$2::text WHERE request_id=$1 AND site_errors ? $2`, a.id, v.Listing.SitelessUPID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE app.cbt_publication_identities
 SET verified_listing=CASE WHEN title_verified AND NOT $4 THEN verified_listing ELSE $3::jsonb END,
 title_verified=title_verified OR $4,last_verified_at=now()
 WHERE request_id=$1::uuid AND variant_key=$2`, a.id, v.Key, string(raw), v.TitleVerified); err != nil {
			return err
		}
	}
	if len(result.Pending) == 0 {
		if _, err = tx.Exec(ctx, `UPDATE app.cbt_publication_attempts SET state='success'
 WHERE request_id=$1::uuid AND owner_user_id=$2::uuid`, a.id, owner); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// With no verified sibling, require a bijection between the original
// global UPs and the frozen SKUs. Never infer identity from response order.
func (s *Service) rejectedSiteSKUs(ctx context.Context, token string, a publicationAttempt, listingType string, bindings map[string]chartBinding) (map[string]string, error) {
	var count int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_identities WHERE request_id=$1`, a.id).Scan(&count); err != nil {
		return nil, err
	}
	if count == 0 || len(a.hints.Candidates) != count {
		return nil, ErrPublicationConflict
	}
	byID := map[string]string{}
	seen := map[string]bool{}
	family := a.hints.Candidates[0].SitelessFamilyID
	if !publicationNumericID.MatchString(family) {
		return nil, ErrPublicationConflict
	}
	var group publicationFamily
	status, err := s.listingGET(ctx, token, "/sites/CBT/user-products-families/"+family, &group, nil)
	if err != nil || status != 200 || group.ID.String() != family || group.Seller.String() != a.scope.ParentSellerID {
		return nil, ErrPublicationReadback
	}
	for _, h := range a.hints.Candidates {
		if !strings.HasPrefix(h.SitelessUPID, "U") || !publicationNumericID.MatchString(h.SitelessUPID[1:]) || !slices.Contains(group.Members, h.SitelessUPID) || h.SitelessFamilyID != family || byID[h.SitelessUPID] != "" {
			return nil, ErrPublicationConflict
		}
		var up publicationUP
		status, err := s.listingGET(ctx, token, "/user-products/"+h.SitelessUPID, &up, nil)
		if err != nil || status != 200 || up.ID != h.SitelessUPID || up.Seller.String() != a.scope.ParentSellerID || up.Family.String() != family {
			return nil, ErrPublicationReadback
		}
		sku := up.sellerSKU()
		if bindings != nil {
			chart, valid := readChartBinding(up.Attributes)
			if !valid || chart != bindings[sku] {
				return nil, ErrPublicationConflict
			}
		}
		if sku == "" || seen[sku] {
			return nil, ErrPublicationConflict
		}
		if _, err = publication.AdditionalSite(a.prepared.Body, sku, a.scope.Site, listingType); err != nil {
			return nil, ErrPublicationConflict
		}
		byID[up.ID] = sku
		seen[sku] = true
	}
	return byID, nil
}

// RetryPublicationSite never creates a UP.
func (s *Service) RetryPublicationSite(ctx context.Context, owner string, p collections.OwnProduct, store, site, request string, version int) (PublicationResult, error) {
	var empty PublicationResult
	if !validUUID(store) || !validUUID(request) || version < 0 {
		return empty, ErrPublicationConflict
	}
	if err := s.requireStoreAction(ctx, owner, store, storePublish, false); err != nil {
		return empty, err
	}
	ctx = withStoreActionScope(ctx, owner, store, storePublish, false)
	a, err := s.publicationAttempt(ctx, owner, p.ID, store, site)
	if err != nil || a.id != request || a.scope.Site != site || a.state != "pending_verify" || a.retryVersion != version || a.revision != p.Revision || len(a.failures) == 0 {
		return empty, ErrPublicationConflict
	}
	auth, child, err := s.RequireSiteConnection(ctx, owner, store, site, "remote")
	if err != nil {
		return empty, err
	}
	if auth.SellerID != a.scope.ParentSellerID || child != a.scope.SiteSellerID {
		return empty, ErrPublicationConflict
	}
	evidence, err := s.collectPublicationEvidence(ctx, auth)
	if err != nil || evidence.Mode != "standard_up" || evidence.SellAllowed != "enabled" || !slices.ContainsFunc(evidence.Sites, func(e PublicationSiteEvidence) bool {
		return e.SiteID == site && e.LogisticType == "remote" && e.PricingModel == "net_proceeds" && e.UserProduct == "enabled"
	}) {
		return empty, ErrPublicationNotReady
	}
	if err := s.checkPublicationCategory(ctx, owner, store, auth, a.scope, evidence, p.ListingFields.CategoryID); err != nil {
		return empty, err
	}
	if !s.publicationCapacity(ctx, auth.AccessToken, a.scope, len(a.failures)) {
		return empty, ErrPublicationNotReady
	}
	bindings, err := requestedChartBindings(a.prepared.Body)
	if err != nil {
		return empty, ErrPublicationConflict
	}
	var rejected map[string]string
	for id := range a.failures {
		current, err := s.publicationAttempt(ctx, owner, p.ID, store, site)
		if err != nil {
			return empty, err
		}
		if current.id != request || current.retryVersion != version {
			return empty, ErrPublicationConflict
		}
		if _, failed := current.failures[id]; !failed {
			continue
		}
		if !slices.ContainsFunc(a.hints.Candidates, func(h publication.CreateCandidate) bool {
			return h.SitelessUPID == id && h.ItemID == "" && h.SiteUPID == ""
		}) {
			return empty, ErrPublicationConflict
		}
		var sku, listingType string
		var source publication.VerifiedListing
		err = s.db.QueryRow(ctx, `SELECT i.seller_sku,i.verified_listing,t.listing_type_id
 FROM app.cbt_publication_attempts a JOIN app.cbt_publication_attempts b ON
 COALESCE(a.primary_request,a.request_id)=COALESCE(b.primary_request,b.request_id) AND b.site_id<>a.site_id
 AND b.owner_user_id=a.owner_user_id AND b.store_id=a.store_id AND b.own_product_id=a.own_product_id AND b.released_at IS NULL
 JOIN app.cbt_publication_identities i ON i.request_id=b.request_id
 JOIN app.cbt_reviewed_publication_inputs t ON t.store_id=a.store_id AND t.owner_user_id=a.owner_user_id AND t.product_revision=a.product_revision
 AND t.site_id=a.site_id AND t.own_product_id=a.own_product_id AND t.approved_until>now()
 WHERE a.request_id=$1 AND a.owner_user_id=$2 AND a.retry_version=$3 AND i.verified_listing->>'SitelessUPID'=$4
 AND a.product_revision=$5 LIMIT 1`, request, owner, version, id, p.Revision).Scan(&sku, &source, &listingType)
		if errors.Is(err, pgx.ErrNoRows) && a.failures[id] != "local.not_submitted" {
			err = s.db.QueryRow(ctx, `SELECT t.listing_type_id FROM app.cbt_publication_attempts a
 JOIN app.cbt_reviewed_publication_inputs t USING(owner_user_id,own_product_id,store_id,product_revision,site_id,parent_seller_id,site_seller_id)
 WHERE a.request_id=$1 AND a.owner_user_id=$2 AND a.retry_version=$3 AND a.product_revision=$4 AND t.approved_until>now()`, request, owner, version, p.Revision).Scan(&listingType)
			if err != nil {
				return empty, ErrPublicationConflict
			}
			if rejected == nil {
				rejected, err = s.rejectedSiteSKUs(ctx, auth.AccessToken, a, listingType, bindings)
				if err != nil {
					return empty, err
				}
			}
			sku = rejected[id]
			if sku == "" {
				return empty, ErrPublicationConflict
			}
		} else {
			if err != nil {
				return empty, PublicationInputError{errors.New("请先核实成功站点的商品身份，并检查原商品版本、授权及最新刊登记录")}
			}
			hint := publication.CreateCandidate{SitelessUPID: id, SitelessFamilyID: source.SitelessFamilyID, ItemID: source.ItemID, SiteUPID: source.SiteUPID}
			live, issue := s.verifyProductCandidate(ctx, auth.AccessToken, source.Scope, hint, bindings, nil)
			if issue != "" || live.SKU != sku || live.SiteFamilyID != source.SiteFamilyID {
				return empty, ErrPublicationReadback
			}
		}
		var mapping []struct {
			Owner json.Number `json:"owner_id"`
			Site  string      `json:"site_id"`
			ID    string      `json:"siteless_user_product_id"`
			Items []struct {
				Item     string `json:"item_id"`
				Site     string `json:"site_id"`
				Logistic string `json:"logistic_type"`
			} `json:"site_items"`
		}
		status, err := s.listingGET(ctx, auth.AccessToken, "/marketplace/user-products/"+id+"/mapping", &mapping, nil)
		if err != nil || status != 200 || len(mapping) != 1 || mapping[0].Owner.String() != auth.SellerID || mapping[0].Site != "CBT" || mapping[0].ID != id {
			return empty, ErrPublicationReadback
		}
		if mapping[0].Items == nil {
			return empty, ErrPublicationReadback
		}
		found := source.ItemID == ""
		for _, item := range mapping[0].Items {
			if item.Site == site || item.Site == "" || !strings.HasPrefix(item.Item, item.Site) || !publicationNumericID.MatchString(strings.TrimPrefix(item.Item, item.Site)) || item.Logistic == "" {
				return empty, PublicationInputError{errors.New("目标站点已存在或映射不完整，请先核实结果")}
			}
			if item.Site == source.Scope.Site && item.Item == source.ItemID && item.Logistic == "remote" {
				found = true
			}
		}
		if !found {
			return empty, ErrPublicationReadback
		}
		body, err := publication.AdditionalSite(a.prepared.Body, sku, site, listingType)
		if err != nil {
			return empty, ErrPublicationConflict
		}
		// Consume just this failed variant before sending. Unknown outcomes stay consumed.
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return empty, err
		}
		var sendID string
		err = func() error {
			defer tx.Rollback(ctx)
			if err := checkLockedStoreAction(ctx, tx, owner, store, storePublish, false); err != nil {
				return err
			}
			returnErr := tx.QueryRow(ctx, `WITH eligible AS (
 SELECT a.request_id,gen_random_uuid() AS send_id FROM app.cbt_publication_attempts a
 JOIN app.meli_store_connections c ON c.id=a.store_id AND c.owner_user_id=a.owner_user_id
 JOIN app.own_products p ON p.id=a.own_product_id AND p.owner_user_id=a.owner_user_id
 JOIN app.cbt_reviewed_publication_inputs t ON t.store_id=a.store_id AND t.owner_user_id=a.owner_user_id AND t.own_product_id=p.id
 AND t.site_id=a.site_id AND t.parent_seller_id=a.parent_seller_id AND t.site_seller_id=a.site_seller_id AND t.product_revision=p.revision
 WHERE a.request_id=$1 AND a.owner_user_id=$2 AND a.store_id=$3 AND a.product_revision=p.revision AND p.revision=$4
 AND p.archived_at IS NULL AND c.seller_id=a.parent_seller_id AND c.status='connected' AND c.marketplaces_status='verified'
 AND c.marketplaces=$5::jsonb AND c.access_token_ciphertext=$6 AND c.access_token_expires_at>clock_timestamp()
 AND t.listing_type_id=$7 AND t.approved_until>clock_timestamp() AND (`+retrySiteEligible+`)
 AND EXISTS(SELECT FROM app.cbt_publication_identities i WHERE i.request_id=a.request_id AND i.seller_sku=$10 AND i.verified_listing IS NULL)
 AND NOT EXISTS (SELECT FROM app.cbt_publication_identities i JOIN app.cbt_publication_attempts b USING(request_id,store_id)
 WHERE i.store_id=a.store_id AND i.verified_listing->>'SitelessUPID'=$8 AND (i.seller_sku<>$10 OR COALESCE(b.primary_request,b.request_id)<>COALESCE(a.primary_request,a.request_id)))
 FOR UPDATE OF a,t,p)
 UPDATE app.cbt_publication_attempts a SET retry_version=retry_version+1,verification='',verify_count=0,verify_after=now()+interval '1 minute',checked_at=NULL,site_errors=site_errors-$8::text,
 recovery_audit=recovery_audit||jsonb_build_array(jsonb_build_object('action','add_site','at',clock_timestamp(),'up',$8::text,'send_id',e.send_id,'reason',site_errors->>$8::text))
 FROM eligible e WHERE e.request_id=a.request_id AND a.retry_version=$9 AND a.site_errors ? $8
 AND a.released_at IS NULL AND a.state='pending_verify' RETURNING e.send_id::text`, request, owner, store, p.Revision, string(auth.marketsJSON), auth.accessCipher, listingType, id, version, sku).Scan(&sendID)
			if errors.Is(returnErr, pgx.ErrNoRows) {
				return ErrPublicationConflict
			}
			if returnErr != nil {
				return returnErr
			}
			return tx.Commit(ctx)
		}()
		if err != nil {
			return empty, err
		}
		version++
		send := publicationAttempt{id: sendID, prepared: publication.Prepared{Path: "/global/user-products/" + id, Body: body}}
		status, _, response, proof := s.createProductPublication(ctx, auth.AccessToken, send)
		code := ""
		if proof != nil {
			code = proof.code
		} else if status == 200 || status == 201 {
			prepared := publication.Prepared{Path: publication.SinglePath, Variants: []publication.ExpectedVariant{{SKU: sku}}}
			code = publication.SiteFailures(prepared, a.scope, response)[id]
			if code == "" {
				if len(a.failures) > 1 {
					checked, err := s.VerifyPublication(ctx, owner, p.ID, store, site)
					if err != nil || !slices.ContainsFunc(checked.Variants, func(v publication.MatchedVariant) bool { return v.Listing.SitelessUPID == id }) {
						return checked, err
					}
				}
				continue
			}
		} else {
			break
		}
		if _, err = s.db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET site_errors=site_errors||jsonb_build_object($2::text,$3::text)
 WHERE request_id=$1 AND retry_version=$4 AND state='pending_verify' AND released_at IS NULL`, request, id, code, version); err != nil {
			return empty, ErrPublicationReadback
		}
	}
	return s.VerifyPublication(ctx, owner, p.ID, store, site)
}

// Only the trusted image workflow may supply these verified upload results.
// No request DTO, client-supplied Picture ID or platform call belongs here.
type reviewedUploads struct {
	owner, product, store, site, parent, child, listingType string
	revision                                                int64
	until                                                   time.Time
	bySource                                                map[string]string // exact saved URL or owner-scoped managed asset UUID -> target Picture ID
}

func (s *Service) acceptReviewedUploads(ctx context.Context, r reviewedUploads) error {
	return s.reviewPictureSet(ctx, r, nil)
}

func (s *Service) reviewPictureSet(ctx context.Context, r reviewedUploads, g *pictureGrant) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_store_connections c WHERE id=$1 AND owner_user_id=$2
 AND seller_id=$3 AND status='connected' AND unbound_at IS NULL AND marketplaces_status='verified'
 AND access_token_expires_at>clock_timestamp()
 AND (SELECT count(*)=1 AND bool_and(m->>'user_id'=$5) FROM jsonb_array_elements(c.marketplaces) m
 WHERE m->>'site_id'=$4 AND m->>'logistic_type'='remote') FOR UPDATE`, r.store, r.owner, r.parent, r.site, r.child).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPublicationNotReady
	}
	if err != nil {
		return err
	}
	if err = checkLockedStoreAction(ctx, tx, r.owner, r.store, storePublish, false); err != nil {
		return err
	}
	var raw, original []byte
	var managed bool
	err = tx.QueryRow(ctx, `SELECT listing_fields,images,collected_images_managed OR EXISTS(SELECT FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND product_id=$2)
 FROM app.own_products WHERE owner_user_id=$1 AND id=$2 AND revision=$3 AND archived_at IS NULL FOR UPDATE`, r.owner, r.product, r.revision).Scan(&raw, &original, &managed)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPublicationConflict
	}
	if err != nil {
		return err
	}
	var f collections.ListingFields
	if err = json.Unmarshal(raw, &f); err != nil {
		return err
	}
	groups := map[string][]string{}
	if managed {
		state, e := collections.LockedCopyImageState(ctx, tx, r.owner, r.product)
		if e != nil {
			return e
		}
		if state.Revision == r.revision && slices.Contains(state.Reasons, "image_too_large") {
			return publication.ErrPictureTooLarge
		}
		if !state.LocalReady || state.Revision != r.revision {
			return ErrPublicationNotReady
		}
		for _, slot := range state.Slots {
			groups[slot.VariantKey] = append(groups[slot.VariantKey], *slot.AssetID)
		}
	} else {
		if f.Images == nil {
			if err = json.Unmarshal(original, &f.Images); err != nil {
				return err
			}
		}
		if f.Images != nil {
			for _, img := range *f.Images {
				groups[""] = append(groups[""], img.URL)
			}
		}
		if f.Variants != nil {
			for _, v := range *f.Variants {
				groups[v.VariantID] = v.ImageURLs
			}
		}
	}
	if len(groups[""]) == 0 {
		return ErrPublicationNotReady
	}
	if f.Variants != nil && len(*f.Variants) > 0 {
		if f.VariantIdentityVersion != 1 || len(groups) != len(*f.Variants)+1 {
			return ErrPublicationNotReady
		}
		for _, v := range *f.Variants {
			if _, exists := groups[v.VariantID]; v.VariantID == "" || !exists {
				return ErrPublicationNotReady
			}
		}
	}
	if g != nil {
		if err = g.lock(ctx, tx, r, groups, managed); err != nil {
			return err
		}
		if g.id == "" || g.next != "" {
			return tx.Commit(ctx)
		}
	}
	pictures := publicationPictures{}
	used := map[string]bool{}
	for key, sources := range groups {
		seen := map[string]bool{}
		for _, source := range sources {
			pic := r.bySource[source]
			if source == "" || pic == source || collections.ValidUserID(pic) || !actionIdentifier.MatchString(pic) || seen[pic] {
				return ErrPublicationNotReady
			}
			seen[pic] = true
			used[source] = true
			pictures[key] = append(pictures[key], pic)
		}
	}
	if len(used) != len(r.bySource) {
		return ErrPublicationNotReady
	}
	if f.Variants == nil || len(*f.Variants) == 0 {
		pictures[publication.SingleKey] = pictures[""]
	} else {
		for _, v := range *f.Variants {
			if len(pictures[v.VariantID]) == 0 {
				pictures[v.VariantID] = pictures[""]
			}
		}
	}
	delete(pictures, "")
	data, err := json.Marshal(pictures)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO app.cbt_publication_inputs(owner_user_id,own_product_id,store_id,product_revision,
 site_id,parent_seller_id,site_seller_id,listing_type_id,pictures_by_variant,approved_until,image_review)
 SELECT $1::uuid,$2::uuid,$3::uuid,$4::bigint,$5::text,$6::text,$7::text,$8::text,$9::jsonb,$10::timestamptz,
 jsonb_build_array($1::uuid,$2::uuid,$3::uuid,$4::bigint,$5::text,$6::text,$7::text,$8::text,$9::jsonb,extract(epoch FROM $10::timestamptz))
 WHERE $10::timestamptz>clock_timestamp()
 ON CONFLICT (owner_user_id,own_product_id,store_id,product_revision,site_id)
 DO UPDATE SET approved_until=excluded.approved_until,image_review=excluded.image_review
 WHERE app.cbt_publication_inputs.approved_until<=clock_timestamp()
 AND app.cbt_publication_inputs.parent_seller_id=excluded.parent_seller_id
 AND app.cbt_publication_inputs.site_seller_id=excluded.site_seller_id
 AND app.cbt_publication_inputs.listing_type_id=excluded.listing_type_id
 AND app.cbt_publication_inputs.pictures_by_variant=excluded.pictures_by_variant`, r.owner, r.product, r.store, r.revision, r.site, r.parent, r.child, r.listingType, string(data), r.until)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrPublicationConflict
	}
	return tx.Commit(ctx)
}
