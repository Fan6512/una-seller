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
	ErrPublicationConflict = errors.New("saved product or publication target changed")
	ErrPublicationNotReady = errors.New("publication target, capacity or verified pictures are unavailable")
	ErrPublicationReadback = errors.New("publication outcome is unknown; check the existing attempt")
)

type PublicationInputError struct{ error }

type PublicationConfirmation struct {
	Chart         *ChartSelection       `json:"chart"`
	RulesRevision int64                 `json:"rules_revision"`
	Stock         *int                  `json:"stock_override"`
	Brand         *string               `json:"brand_override"`
	StoreID       string                `json:"store_id"`
	Site          string                `json:"site_id"`
	Revision      int64                 `json:"expected_revision"`
	TitleMode     publication.TitleMode `json:"title_mode"`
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
 SELECT i.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),i.site_id,i.listing_type_id,'',0,'' FROM app.cbt_publication_inputs i
 JOIN app.meli_store_connections c ON c.id=i.store_id AND c.owner_user_id=i.owner_user_id AND c.unbound_at IS NULL
 WHERE i.owner_user_id=$1::uuid AND i.own_product_id=$2::uuid AND i.product_revision=$3
 AND i.approved_until>now() AND c.seller_id=i.parent_seller_id AND c.status='connected' AND c.marketplaces_status='verified' AND c.operations_enabled AND NOT c.read_only_protection AND c.publication_enabled
 AND NOT EXISTS (SELECT 1 FROM app.cbt_publication_attempts a
 WHERE a.owner_user_id=i.owner_user_id AND a.own_product_id=i.own_product_id AND a.store_id=i.store_id AND a.released_at IS NULL)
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
 AND NOT EXISTS (SELECT 1 FROM app.cbt_publication_inputs i WHERE i.owner_user_id=h.owner_user_id
 AND i.own_product_id=h.own_product_id AND i.store_id=h.store_id AND i.site_id=h.site_id
 AND i.product_revision=$3 AND i.approved_until>now() AND c.seller_id=i.parent_seller_id
 AND c.status='connected' AND c.marketplaces_status='verified' AND c.operations_enabled AND NOT c.read_only_protection AND c.publication_enabled)
 ORDER BY 2,3,1`, owner, p.ID, p.Revision)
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
	id, state          string
	scope              publication.ReadbackScope
	prepared           publication.Prepared
	hints              publication.CreateHints
	platformHTTPStatus int
	platformErrorCode  string
}

func (s *Service) publicationAttempt(ctx context.Context, owner, product, store string) (publicationAttempt, error) {
	var a publicationAttempt
	var hints []byte
	err := s.db.QueryRow(ctx, `SELECT request_id::text,
 CASE WHEN state='submitting' AND active_request_deadline<=now() THEN 'pending_verify' ELSE state END,
 parent_seller_id,site_seller_id,site_id,logistic_type,title_mode,site_family_name,candidates,
 COALESCE(platform_http_status,0),COALESCE(platform_error_code,''),payload
 FROM app.cbt_publication_attempts WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND store_id=$3::uuid AND released_at IS NULL`,
		owner, product, store).Scan(&a.id, &a.state, &a.scope.ParentSellerID, &a.scope.SiteSellerID, &a.scope.Site,
		&a.scope.Logistic, &a.prepared.Copy.Mode, &a.prepared.Copy.SiteFamilyName, &hints, &a.platformHTTPStatus, &a.platformErrorCode, &a.prepared.Body)
	if err != nil {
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

func (s *Service) SubmitPublication(ctx context.Context, owner string, p collections.OwnProduct, in PublicationConfirmation) (PublicationResult, error) {
	if !validUUID(in.StoreID) || in.Revision < 1 || (in.TitleMode != publication.PlatformAuto && in.TitleMode != publication.Localized) {
		return PublicationResult{}, PublicationInputError{errors.New("invalid publication confirmation")}
	}
	a, err := s.publicationAttempt(ctx, owner, p.ID, in.StoreID)
	if err == nil {
		if a.scope.Site != in.Site {
			return PublicationResult{}, ErrPublicationConflict
		}
		return s.publicationResult(ctx, owner, a)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return PublicationResult{}, err
	}
	if p.Revision != in.Revision || (p.ListingFields.Variants == nil && len(p.Variants) != 0) {
		return PublicationResult{}, ErrPublicationConflict
	}

	if err := s.requireStoreAction(ctx, owner, in.StoreID, storePublish, false); err != nil {
		return PublicationResult{}, err
	}
	preflight, cancel := context.WithTimeout(withStoreActionScope(ctx, owner, in.StoreID, storePublish, false), 20*time.Second)
	defer cancel()
	var approval publicationApproval
	var pictures []byte
	err = s.db.QueryRow(preflight, `SELECT parent_seller_id,site_seller_id,listing_type_id,pictures_by_variant
 FROM app.cbt_publication_inputs WHERE owner_user_id=$1::uuid AND own_product_id=$2::uuid AND store_id=$3::uuid
 AND product_revision=$4 AND site_id=$5 AND approved_until>now()`, owner, p.ID, in.StoreID, in.Revision, in.Site).
		Scan(&approval.parent, &approval.child, &approval.listingType, &pictures)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublicationResult{}, ErrPublicationNotReady
	}
	if err != nil {
		return PublicationResult{}, err
	}
	if err = json.Unmarshal(pictures, &approval.pictures); err != nil {
		return PublicationResult{}, err
	}

	const remote = "remote"
	auth, child, err := s.RequireSiteConnection(preflight, owner, in.StoreID, in.Site, remote)
	if err != nil {
		return PublicationResult{}, err
	}
	if auth.SellerID != approval.parent || child != approval.child {
		return PublicationResult{}, ErrPublicationNotReady
	}
	settings, err := s.PublicationRules(preflight, owner, in.StoreID, nil)
	if err != nil {
		return PublicationResult{}, err
	}
	if settings.Revision != in.RulesRevision || !settings.Valid() {
		return PublicationResult{}, PublicationInputError{errors.New("店铺文案规则已变化，请重新读取规则并核对后再提交")}
	}
	p.ListingFields, err = settings.Rules.apply(p.ListingFields, in)
	if err != nil {
		return PublicationResult{}, err
	}
	if err := validatePublicationDraft(p.ListingFields, in); err != nil {
		return PublicationResult{}, err
	}
	scope := publication.ReadbackScope{ParentSellerID: auth.SellerID, SiteSellerID: child, Site: in.Site, Logistic: remote}
	evidence, err := s.collectPublicationEvidence(preflight, auth)
	if err != nil {
		return PublicationResult{}, ErrPublicationNotReady
	}
	if evidence.Mode != "standard_up" || evidence.SellAllowed != "enabled" ||
		!slices.ContainsFunc(evidence.Sites, func(site PublicationSiteEvidence) bool {
			return site.SiteID == in.Site && site.LogisticType == remote && site.PricingModel == "net_proceeds" && site.UserProduct == "enabled"
		}) {
		return PublicationResult{}, ErrPublicationNotReady
	}

	if err := s.checkPublicationCategory(preflight, owner, in.StoreID, auth, scope, evidence, p.ListingFields.CategoryID); err != nil {
		return PublicationResult{}, err
	}
	prepared, err := s.prepareProductPublication(preflight, auth, p.ListingFields, in, approval)
	if err != nil {
		return PublicationResult{}, err
	}
	if !s.publicationCapacity(preflight, auth.AccessToken, scope, len(prepared.Variants)) {
		return PublicationResult{}, ErrPublicationNotReady
	}

	a, err = s.reservePublication(ctx, owner, p.ID, in, auth, scope, approval, pictures, prepared)
	if errors.Is(err, ErrPublicationConflict) {
		existing, readErr := s.publicationAttempt(ctx, owner, p.ID, in.StoreID)
		if readErr == nil && existing.scope.Site == in.Site {
			return s.publicationResult(ctx, owner, existing)
		}
	}
	if err != nil {
		return PublicationResult{}, err
	}

	// The only creation call. The durable reservation survives cancellation,
	// process exit and any response that could have created remote identities.
	status, platformCode, hints, proof := s.createProductPublication(ctx, auth.AccessToken, a)
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFinish()
	if proof != nil && len(hints.Candidates) == 0 {
		return s.releaseGlobalPublicationRejection(finish, owner, p.ID, in.StoreID, a, *proof, hints)
	}
	encoded, err := json.Marshal(hints)
	if err != nil {
		return PublicationResult{}, ErrPublicationReadback
	}
	tag, err := s.db.Exec(finish, `UPDATE app.cbt_publication_attempts
 SET candidates=$3::jsonb, platform_http_status=NULLIF($4,0),platform_error_code=NULLIF($5,''),state='pending_verify',completed_at=now()
 WHERE request_id=$1::uuid AND owner_user_id=$2::uuid AND state IN ('submitting','pending_verify') AND candidates IS NULL AND released_at IS NULL`, a.id, owner, string(encoded), status, platformCode)
	if err != nil || tag.RowsAffected() != 1 {
		return PublicationResult{}, ErrPublicationReadback
	}
	a.state, a.hints = "pending_verify", hints
	a.platformHTTPStatus, a.platformErrorCode = status, platformCode
	return s.readProductPublication(ctx, owner, in.StoreID, a, auth)
}

func (s *Service) reservePublication(ctx context.Context, owner, product string, in PublicationConfirmation, auth AuthorizedStore,
	scope publication.ReadbackScope, approval publicationApproval, pictures []byte, p publication.Prepared) (publicationAttempt, error) {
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
 AND access_token_expires_at>clock_timestamp() AND publication_rules_revision=$6
 FOR UPDATE`, in.StoreID, owner, scope.ParentSellerID, auth.accessCipher, string(auth.marketsJSON), in.RulesRevision).Scan(&lockedStore)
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

	if err := checkPublicationRetry(ctx, tx, owner, product, in.StoreID, revision, scope); err != nil {
		return publicationAttempt{}, err
	}

	// Imported drafts are intentionally blocked until the asset/review
	// handoff has been verified. This guard cannot be bypassed by edits or
	// manually supplying a target Picture ID.
	var blocked bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND product_id=$2::uuid AND publication_blocked)`, owner, product).Scan(&blocked); err != nil {
		return publicationAttempt{}, err
	}
	if blocked {
		return publicationAttempt{}, ErrPublicationNotReady
	}

	digest := p.PayloadSHA256()
	a := publicationAttempt{state: "submitting", scope: scope, prepared: p}
	err = tx.QueryRow(ctx, `WITH approved AS (
 SELECT c.id FROM app.meli_store_connections c JOIN app.cbt_publication_inputs i ON i.store_id=c.id AND i.owner_user_id=c.owner_user_id
 WHERE c.id=$3::uuid AND c.owner_user_id=$1::uuid AND c.seller_id=$7 AND c.status='connected'
 AND c.access_token_ciphertext=$13 AND c.marketplaces_status='verified' AND c.marketplaces=$14::jsonb
 AND i.own_product_id=$2::uuid AND i.product_revision=$4 AND i.site_id=$5 AND i.parent_seller_id=$7 AND i.site_seller_id=$8
 AND i.listing_type_id=$15 AND i.pictures_by_variant=$16::jsonb AND i.approved_until>clock_timestamp()
 FOR UPDATE OF i
 )
 INSERT INTO app.cbt_publication_attempts (owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,
 parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256)
 SELECT $1,$2,id,$4,$5,$6,$7,$8,$9,$10,$11,decode($12,'hex') FROM approved
 ON CONFLICT (owner_user_id,own_product_id,store_id) WHERE released_at IS NULL DO NOTHING RETURNING request_id::text`,
		owner, product, in.StoreID, in.Revision, in.Site, scope.Logistic, scope.ParentSellerID, scope.SiteSellerID,
		in.TitleMode, p.Copy.SiteFamilyName, p.Body, digest, auth.accessCipher, string(auth.marketsJSON), approval.listingType, string(pictures)).Scan(&a.id)
	if errors.Is(err, pgx.ErrNoRows) {
		return publicationAttempt{}, ErrPublicationConflict
	}
	if err != nil {
		return publicationAttempt{}, err
	}
	batch := &pgx.Batch{}
	for _, v := range p.Variants {
		batch.Queue(`INSERT INTO app.cbt_publication_identities(request_id,store_id,variant_key,seller_sku)
 VALUES($1::uuid,$2::uuid,$3,$4)`, a.id, in.StoreID, v.Key, v.SKU)
	}
	if err = tx.SendBatch(ctx, batch).Close(); err != nil {
		return publicationAttempt{}, err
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

func (s *Service) createProductPublication(ctx context.Context, token string, a publicationAttempt) (int, string, publication.CreateHints, *globalPublicationRejection) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	incomplete := publication.CreateHints{Incomplete: true}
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
	proof := classifyGlobalPublicationRejection(a.prepared.Path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
	var rejected struct {
		Code string `json:"error"`
	}
	if resp.StatusCode >= 400 && json.Unmarshal(body, &rejected) == nil {
		switch rejected.Code {
		case "validation_error", "bad_request", "invalid_token", "forbidden", "user.quota_exceeded", "item.max_limit_publish", "body.required_fields", "body.invalid_fields":
		default:
			rejected.Code = ""
		}
	}
	hints, err := publication.ExtractCreateHints(a.prepared, a.scope, body)
	if err != nil {
		return resp.StatusCode, rejected.Code, incomplete, proof
	}
	return resp.StatusCode, rejected.Code, hints, proof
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
	if len(missing) > 0 {
		return PublicationInputError{errors.New(strings.Join(missing, "；"))}
	}
	return nil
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
	var metadata []publicationAttributeRule
	status, err := s.listingGET(ctx, token, "/categories/"+f.CategoryID+"/attributes", &metadata, nil)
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
	input := publication.Input{Copy: copy, Target: mode, CategoryID: f.CategoryID}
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
	makeVariant := func(key, sku string, quantity *int, net *string, child *[]collections.ListingCategoryAttribute) (publication.Variant, error) {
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
		v, err := makeVariant(publication.SingleKey, f.SellerSKU, f.AvailableQuantity, f.TargetNetProceedsUSD, nil)
		if err != nil {
			return publication.Prepared{}, err
		}
		input.Variants = append(input.Variants, v)
	} else {
		if f.VariantIdentityVersion != 1 {
			return publication.Prepared{}, ErrPublicationConflict
		}
		for _, entry := range *f.Variants {
			v, err := makeVariant(entry.VariantID, entry.SellerSKU, entry.AvailableQuantity, entry.TargetNetProceedsUSD, entry.CategoryAttributes)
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
	a, err := s.publicationAttempt(ctx, owner, product, store)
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
	if a.state == "submitting" || len(a.hints.Candidates) == 0 {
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
	return s.readProductPublication(ctx, owner, store, a, auth)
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
	var verified []publication.VerifiedListing
	for _, hint := range a.hints.Candidates {
		if read.Err() != nil {
			break
		}
		if listing, ok := s.verifyProductCandidate(read, auth.AccessToken, a.scope, hint, bindings); ok {
			verified = append(verified, listing)
		}
	}
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFinish()
	if len(verified) > 0 {
		if err := s.savePublicationReadback(finish, owner, store, a, auth, verified); err != nil {
			return PublicationResult{}, ErrPublicationReadback
		}
	}
	return s.publicationResult(finish, owner, a)
}

type publicationUP struct {
	ID         string                  `json:"id"`
	Seller     json.Number             `json:"user_id"`
	Family     json.Number             `json:"family_id"`
	FamilyName string                  `json:"family_name"`
	Attributes []publication.Attribute `json:"attributes"`
}

func (s *Service) verifyProductCandidate(ctx context.Context, token string, scope publication.ReadbackScope, h publication.CreateCandidate, bindings map[string]chartBinding) (publication.VerifiedListing, bool) {
	var zero publication.VerifiedListing
	get := func(path string, result any) bool {
		status, err := s.listingGET(ctx, token, path, result, nil)
		return err == nil && status == http.StatusOK
	}
	var up publicationUP
	if !get("/user-products/"+url.PathEscape(h.SitelessUPID), &up) || up.ID != h.SitelessUPID ||
		up.Seller.String() != scope.ParentSellerID || !publicationNumericID.MatchString(up.Family.String()) ||
		(h.SitelessFamilyID != "" && up.Family.String() != h.SitelessFamilyID) {
		return zero, false
	}
	sku := ""
	for _, attr := range up.Attributes {
		if attr.ID != "SELLER_SKU" {
			continue
		}
		if sku != "" || len(attr.Values) > 1 {
			return zero, false
		}
		sku = attr.ValueName
		if len(attr.Values) == 1 {
			if sku != "" && sku != attr.Values[0].Name {
				return zero, false
			}
			sku = attr.Values[0].Name
		}
		if sku == "" {
			return zero, false
		}
	}
	if sku == "" {
		return zero, false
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
		return zero, false
	}
	itemID := ""
	for _, link := range mapping {
		if link.Owner.String() != scope.ParentSellerID || link.Site != "CBT" || link.SitelessUP != up.ID {
			return zero, false
		}
		for _, item := range link.SiteItems {
			if item.Site == scope.Site && item.Logistic == scope.Logistic {
				if itemID != "" || !strings.HasPrefix(item.Item, scope.Site) ||
					!publicationNumericID.MatchString(strings.TrimPrefix(item.Item, scope.Site)) {
					return zero, false
				}
				itemID = item.Item
			}
		}
	}
	if itemID == "" || (h.ItemID != "" && itemID != h.ItemID) {
		return zero, false
	}
	var item listingDetail
	if !get("/marketplace/items/"+itemID+"?include_attributes=all", &item) || item.ID != itemID ||
		item.Seller.String() != scope.SiteSellerID || item.Site != scope.Site || item.Logistic != scope.Logistic ||
		item.UserProduct == nil || (item.SitelessID != nil && *item.SitelessID != up.ID) ||
		(item.SitelessFamily != nil && item.SitelessFamily.String() != up.Family.String()) {
		return zero, false
	}
	sitePrefix := scope.Site + "U"
	siteUPID := *item.UserProduct
	if !strings.HasPrefix(siteUPID, sitePrefix) || !publicationNumericID.MatchString(strings.TrimPrefix(siteUPID, sitePrefix)) ||
		(h.SiteUPID != "" && siteUPID != h.SiteUPID) {
		return zero, false
	}
	if bindings != nil {
		source, valid := readChartBinding(up.Attributes)
		if !valid || source != bindings[sku] {
			return zero, false
		}
	}
	var siteUP publicationUP
	if !get("/user-products/"+siteUPID, &siteUP) || siteUP.ID != siteUPID || siteUP.Seller.String() != scope.SiteSellerID ||
		!publicationNumericID.MatchString(siteUP.Family.String()) || (item.Family != nil && item.Family.String() != siteUP.Family.String()) {
		return zero, false
	}
	if bindings != nil {
		if _, valid := readChartBinding(siteUP.Attributes); !valid {
			return zero, false
		}
	}
	for _, member := range []struct{ site, id, seller, up string }{
		{"CBT", up.Family.String(), scope.ParentSellerID, up.ID},
		{scope.Site, siteUP.Family.String(), scope.SiteSellerID, siteUP.ID},
	} {
		var family struct {
			ID      json.Number `json:"family_id"`
			Seller  json.Number `json:"user_id"`
			Members []string    `json:"user_products_ids"`
		}
		if !get("/sites/"+member.site+"/user-products-families/"+member.id, &family) || family.ID.String() != member.id ||
			family.Seller.String() != member.seller || !slices.Contains(family.Members, member.up) {
			return zero, false
		}
	}
	return publication.VerifiedListing{Scope: scope, SKU: sku, SitelessUPID: up.ID, SitelessFamilyID: up.Family.String(), SiteUPID: siteUPID,
		SiteFamilyID: siteUP.Family.String(), ItemID: itemID, SiteFamilyName: siteUP.FamilyName}, true
}

func (s *Service) savePublicationReadback(ctx context.Context, owner, store string, a publicationAttempt, auth AuthorizedStore,
	verified []publication.VerifiedListing) error {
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
