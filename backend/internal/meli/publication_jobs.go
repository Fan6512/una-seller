package meli

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

// No new jobs were admitted by this invocation. A client with a durable
// batch UUID must still obtain the exact registered/sealed receipt before
// clearing its marker: a delayed duplicate might otherwise arrive later.
var ErrPublicationAllBusy = errors.New("no new jobs admitted: existing work is still active")

var ErrPublicationAlreadyListed = errors.New("all selected destinations already published")
var ErrPublicationWorkerDisabled = errors.New("publication worker disabled")
var ErrPublicationChartDraft = errors.New("unfinished size chart")

func (s *Service) PublicationWorkerEnabled() bool { return s.cfg.PublicationWorkerEnabled }

func (s *Service) CheckPublicationWorkerSchema(ctx context.Context) error {
	if err := s.checkPublicationBatchSealSchema(ctx); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `SELECT j.targets,j.generation,j.settings,j.lease_until,j.reasons,
	a.batch_id,a.site_errors,a.retry_version,a.verify_after,a.verify_count,a.category_retry_of,
	k.prohibited_category,k.batch_id,l.checked_at,c.publication_rules_revision,c.publication_rules
	FROM app.cbt_publication_jobs j,app.cbt_publication_attempts a,app.cbt_publication_skips k,
	app.meli_published_listings l,app.meli_store_connections c LIMIT 0`)
	return err
}

type PublicationBatch struct {
	Busy     int                     `json:"-"`
	ID       string                  `json:"batch_id"`
	Settings PublicationConfirmation `json:"settings"`
	Items    []struct {
		Product  string          `json:"product_id"`
		Revision int64           `json:"expected_revision"`
		Chart    *ChartSelection `json:"chart"`
		Draft    bool            `json:"draft"`
	} `json:"items"`
	Retry []struct {
		Product    string         `json:"product_id"`
		Generation int            `json:"generation"`
		Revision   int64          `json:"revision"`
		Sites      map[string]int `json:"sites"`
	} `json:"retry"`
}

// Only the server can populate this snapshot. It is never decoded from a batch request.
type publicationJobSettings struct {
	PublicationConfirmation
	Draft       bool                   `json:"draft"`
	FrozenRules *StorePublicationRules `json:"frozen_rules,omitempty"`
}

type PublicationJob struct {
	ID             string    `json:"batch_id"`
	Product        string    `json:"product_id"`
	Title          string    `json:"title"`
	Store          string    `json:"store_name"`
	Site           string    `json:"site_id"`
	State          string    `json:"state"`
	Reason         string    `json:"reason"`
	Generation     int       `json:"generation"`
	Revision       int64     `json:"revision"`
	Retry          *int      `json:"retry"`
	Created        time.Time `json:"created_at"`
	Done           bool      `json:"done"`
	StoreID        string    `json:"store_id"`
	RequestedSites []string  `json:"requested_site_ids"`
}

// Project from the same attempts used by manual verification and site retry.
// -1 allows a new approved target. -2 only rechecks an unresolved attempt.
const otherReservation = `EXISTS (SELECT FROM app.cbt_publication_attempts ok
 WHERE ok.owner_user_id=j.owner_user_id AND ok.own_product_id=j.own_product_id AND ok.store_id=j.store_id
 AND ok.site_id=d.site AND ok.logistic_type='remote' AND ok.released_at IS NULL AND ok.batch_id IS DISTINCT FROM j.batch_id)`

const activeJob = `EXISTS (SELECT FROM app.cbt_publication_jobs active
 WHERE active.owner_user_id=j.owner_user_id AND active.store_id=j.store_id AND active.own_product_id=j.own_product_id AND NOT active.done)`

const jobTargets = ` FROM app.cbt_publication_jobs j
 JOIN app.own_products p ON p.id=j.own_product_id AND p.owner_user_id=j.owner_user_id
 JOIN app.meli_store_connections c ON c.id=j.store_id AND c.owner_user_id=j.owner_user_id
 CROSS JOIN LATERAL jsonb_array_elements_text(j.settings->'site_ids') WITH ORDINALITY d(site,ord)
 LEFT JOIN LATERAL (SELECT * FROM app.cbt_publication_attempts x
 WHERE x.owner_user_id=j.owner_user_id AND x.batch_id=j.batch_id AND x.own_product_id=p.id AND x.store_id=j.store_id AND x.site_id=d.site
 ORDER BY x.submitted_at DESC LIMIT 1) a ON true
 CROSS JOIN LATERAL (SELECT CASE WHEN a.request_id IS NULL THEN 'not_submitted' ELSE ` + publicationState + ` END AS outcome,
 (` + retrySiteEligible + `) AS can_retry_site) info
 CROSS JOIN LATERAL (SELECT CASE
 WHEN (` + activeJob + `) OR (` + otherReservation + `) THEN NULL
 WHEN p.archived_at IS NOT NULL OR c.unbound_at IS NOT NULL OR j.settings->>'draft'='true' THEN NULL
 WHEN outcome='failed_locked' AND a.released_at IS NULL THEN -2
 WHEN outcome='site_failed' AND can_retry_site THEN a.retry_version
 WHEN outcome='not_submitted' OR (outcome='confirmed_not_created' AND p.revision>a.product_revision) THEN -1
 END AS eligible) action `

// Shared projection, but only the UI history is allowed to hide superseded
// rows or page by recent batches. Recovery needs every admitted destination.
const publicationJobProjection = ` SELECT j.batch_id::text,p.id::text,p.product_number::text||' · '||p.title,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),d.site,
 CASE WHEN outcome='success' THEN outcome WHEN NOT j.done AND j.targets ? d.site THEN CASE WHEN j.lease IS NULL THEN 'queued' WHEN j.lease_until<now() THEN 'resuming' ELSE 'running' END ELSE outcome END,
 COALESCE(j.reasons->>d.site,''),j.generation,p.revision,CASE WHEN j.done THEN eligible END,j.created_at,j.done,j.store_id::text,ARRAY(SELECT jsonb_array_elements_text(j.settings->'site_ids'))` + jobTargets

func (s *Service) PublicationJobs(ctx context.Context, owner string, offset int) ([]PublicationJob, error) {
	rows, e := s.db.Query(ctx, `WITH recent AS (SELECT batch_id,created_at FROM app.cbt_publication_jobs WHERE owner_user_id=$1 GROUP BY batch_id,created_at ORDER BY created_at DESC,batch_id LIMIT 10 OFFSET $2)`+publicationJobProjection+`
 WHERE j.owner_user_id=$1 AND j.batch_id IN (SELECT batch_id FROM recent)
 AND (outcome='success' OR NOT (`+otherReservation+`))
 ORDER BY j.created_at DESC,j.batch_id,j.position,d.ord`, owner, offset)
	if e != nil {
		return nil, e
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[PublicationJob])
}

func (s *Service) QueuePublication(ctx context.Context, owner string, b *PublicationBatch) error {
	b.Busy = 0
	if !s.PublicationWorkerEnabled() {
		return ErrPublicationWorkerDisabled
	}
	if !validUUID(b.ID) || len(b.Items)+len(b.Retry) > 100 || (len(b.Items) == 0) == (len(b.Retry) == 0) {
		return ErrPublicationConflict
	}
	store := b.Settings.StoreID
	if len(b.Retry) > 0 {
		err := s.db.QueryRow(ctx, `SELECT store_id::text FROM app.cbt_publication_jobs WHERE owner_user_id=$1 AND batch_id=$2 LIMIT 1`, owner, b.ID).Scan(&store)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPublicationConflict
		}
		if err != nil {
			return err
		}
	}
	if !validUUID(store) {
		return ErrPublicationConflict
	}
	tx, e := s.db.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	// An RLS-filtered absence cannot prove that this batch is safe to admit.
	if _, e = tx.Exec(ctx, "SET LOCAL row_security = off"); e != nil {
		return e
	}
	if err := checkLockedStoreAction(ctx, tx, owner, store, storePublish, false); err != nil {
		return err
	}
	// Serialize admission with SetProductArchive before checking eligibility.
	// Take shared locks in the archive path's UUID order, not client order.
	products := make([]string, 0, len(b.Items)+len(b.Retry))
	for _, item := range b.Items {
		products = append(products, item.Product)
	}
	for _, retry := range b.Retry {
		products = append(products, retry.Product)
	}
	for _, product := range products {
		if !validUUID(product) {
			return ErrPublicationConflict
		}
	}
	locked, e := tx.Exec(ctx, `SELECT id FROM app.own_products
 WHERE owner_user_id=$1 AND id=ANY($2::uuid[]) AND archived_at IS NULL ORDER BY id FOR SHARE`, owner, products)
	if e != nil {
		return e
	}
	if locked.RowsAffected() != int64(len(products)) {
		return ErrPublicationConflict
	}
	if len(b.Retry) > 0 {
		// Never accept a client-supplied retry target without checking current durable evidence.
		for _, r := range b.Retry {
			if len(r.Sites) == 0 || len(r.Sites) > 5 {
				return ErrPublicationConflict
			}
			tag, e := tx.Exec(ctx, `WITH allowed AS (SELECT jsonb_object_agg(d.site,eligible) AS sites`+jobTargets+`
 WHERE j.owner_user_id=$1 AND j.batch_id=$2 AND j.own_product_id=$3 AND p.revision=$5 AND eligible IS NOT NULL)
 UPDATE app.cbt_publication_jobs SET done=false,lease=NULL,lease_until=NULL,generation=generation+1,
 settings=jsonb_set(settings,'{expected_revision}',to_jsonb($5::bigint)),targets=$6::jsonb,reasons=reasons-ARRAY(SELECT jsonb_object_keys($6::jsonb))
 WHERE owner_user_id=$1 AND batch_id=$2 AND own_product_id=$3 AND generation=$4 AND done
 AND (SELECT sites FROM allowed) @> $6::jsonb`, owner, b.ID, r.Product, r.Generation, r.Revision, r.Sites)
			if e != nil {
				return e
			}
			if tag.RowsAffected() != 1 {
				return ErrPublicationConflict
			}
		}
		return tx.Commit(ctx)
	}
	var used bool
	if e = lockPublicationBatch(ctx, tx, b.ID); e != nil {
		return e
	}
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_jobs WHERE owner_user_id=$1 AND batch_id=$2)
 OR EXISTS(SELECT FROM app.cbt_publication_batch_seals WHERE owner_user_id=$1 AND batch_id=$2)`, owner, b.ID).Scan(&used); e != nil {
		return e
	}
	if used {
		return ErrPublicationConflict
	}
	in := b.Settings
	if len(in.Sites) < 1 || len(in.Sites) > 5 || in.Site != "" || in.Chart != nil || in.Revision != 0 || in.AllowPartial || !in.Warranty.Valid() || in.RulesRevision < 0 || (in.TitleMode != publication.PlatformAuto && in.TitleMode != publication.Localized) {
		return ErrPublicationConflict
	}
	var frozen StorePublicationRules
	targets := map[string]int{}
	for _, site := range in.Sites {
		if !slices.Contains([]string{"MLA", "MLB", "MLC", "MLM", "MCO"}, site) || targets[site] != 0 {
			return ErrPublicationConflict
		}
		targets[site] = -1
	}
	in.AllowPartial = true
	for i, item := range b.Items {
		if item.Revision < 1 {
			return ErrPublicationConflict
		}
		// own_product_id is the immutable FK of the server-assigned product number.
		// Filter before persisting either the job settings or the retry targets.
		var published []string
		var unresolved bool
		e = tx.QueryRow(ctx, `SELECT ARRAY(SELECT a.site_id FROM app.cbt_publication_attempts a
 WHERE a.owner_user_id=p.owner_user_id AND a.own_product_id=p.id AND a.store_id=$3 AND a.logistic_type='remote'
 AND a.state='success' AND a.released_at IS NULL),
 EXISTS(SELECT FROM app.cbt_publication_attempts a WHERE a.owner_user_id=p.owner_user_id
 AND a.own_product_id=p.id AND a.store_id=$3 AND a.state<>'success' AND a.released_at IS NULL)
 OR EXISTS(SELECT FROM app.cbt_publication_jobs j WHERE j.owner_user_id=p.owner_user_id
 AND j.own_product_id=p.id AND j.store_id=$3 AND NOT j.done)
 FROM app.own_products p WHERE p.owner_user_id=$1 AND p.id=$2`, owner, item.Product, in.StoreID).Scan(&published, &unresolved)
		if errors.Is(e, pgx.ErrNoRows) {
			return ErrPublicationConflict
		}
		if e != nil {
			return e
		}
		in.Sites = nil
		remaining := map[string]int{}
		for _, site := range b.Settings.Sites {
			if !slices.Contains(published, site) {
				in.Sites = append(in.Sites, site)
				remaining[site] = -1
			}
		}
		if len(in.Sites) == 0 {
			continue
		}
		if unresolved {
			b.Busy++
			continue
		}
		if item.Draft {
			return ErrPublicationChartDraft
		}
		if frozen.Rules == nil {
			e = tx.QueryRow(ctx, `SELECT publication_rules_revision,publication_rules FROM app.meli_store_connections
 WHERE id=$1 AND owner_user_id=$2 AND status='connected' AND marketplaces_status='verified' AND unbound_at IS NULL
 AND publication_rules_revision=$3 FOR SHARE`, store, owner, in.RulesRevision).Scan(&frozen.Revision, &frozen.Rules)
			if errors.Is(e, pgx.ErrNoRows) {
				return ErrPublicationConflict
			}
			if e != nil {
				return e
			}
			if !frozen.Valid() {
				return ErrPublicationConflict
			}
		}
		in.Site = in.Sites[0]
		in.Revision = item.Revision
		in.Chart = item.Chart
		settings := publicationJobSettings{in, item.Draft, &frozen}
		tag, e := tx.Exec(ctx, `INSERT INTO app.cbt_publication_jobs(owner_user_id,batch_id,own_product_id,store_id,position,settings,targets)
 SELECT $1,$2,id,$4,$5,$6,$7 FROM app.own_products WHERE owner_user_id=$1 AND id=$3
 ON CONFLICT DO NOTHING`, owner, b.ID, item.Product, in.StoreID, i, settings, remaining)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return ErrPublicationConflict
		}
	}
	if frozen.Rules == nil {
		if b.Busy > 0 {
			return ErrPublicationAllBusy
		}
		return ErrPublicationAlreadyListed
	}
	return tx.Commit(ctx)
}

func (s *Service) RunPublicationJobs(ctx context.Context) {
	for ctx.Err() == nil {
		worked, e := s.runPublicationJob(ctx)
		if !worked && e == nil {
			e = s.verifyDuePublication(ctx)
		}
		if ctx.Err() != nil {
			return
		}
		if e != nil {
			log.Print("publication worker: database or claim unavailable")
		}
		if worked && e == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *Service) runPublicationJob(parent context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	var owner, product, id, lease string
	var settings publicationJobSettings
	var targets map[string]int
	e := s.db.QueryRow(ctx, `WITH next AS (SELECT owner_user_id,batch_id,own_product_id FROM app.cbt_publication_jobs
 WHERE NOT done AND (lease IS NULL OR lease_until<now()) ORDER BY created_at,position LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE app.cbt_publication_jobs j SET lease=gen_random_uuid(),lease_until=now()+interval '4 minutes'
 FROM next n WHERE (j.owner_user_id,j.batch_id,j.own_product_id)=(n.owner_user_id,n.batch_id,n.own_product_id)
 RETURNING j.owner_user_id::text,j.own_product_id::text,j.batch_id::text,j.lease::text,j.settings,j.targets`).Scan(&owner, &product, &id, &lease, &settings, &targets)
	if errors.Is(e, pgx.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	in := settings.PublicationConfirmation
	in.batchID = id
	in.frozenRules = settings.FrozenRules
	in.lease = lease
	reasons := map[string]string{}
	p, err := (&collections.Store{DB: s.db}).GetOwnProduct(ctx, owner, product)
	if err != nil && !errors.Is(err, collections.ErrNotFound) {
		return true, err
	}
	explain := func(e error) string {
		var bad PublicationInputError
		if errors.As(e, &bad) {
			return bad.Error()
		}
		if errors.Is(e, ErrPublicationConflict) {
			return "商品版本或刊登记录已变化，请核实"
		}
		switch {
		case errors.Is(e, ErrStoreReadOnly):
			return "店铺已开启只读保护，无法刊登"
		case errors.Is(e, ErrStorePublicationDisabled):
			return "店铺已关闭允许刊登"
		case errors.Is(e, ErrStoreOperationsPaused):
			return "店铺已停用，请先恢复店铺"
		case errors.Is(e, ErrSiteNotAuthorized), errors.Is(e, ErrReauthorizationRequired), errors.Is(e, ErrStoreNotFound):
			return "站点授权不可用，请检查店铺连接"
		case errors.Is(e, context.DeadlineExceeded):
			return "后台处理超时，请先核实平台结果"
		case errors.Is(e, ErrPublicationReadback):
			return "未能保存或核实平台回执，请先核实结果"
		}
		return "后台处理未完成，未取得具体原因，请按批次核实刊登记录"
	}
	if err != nil || p.Archived || p.Revision != in.Revision || settings.Draft {
		for site := range targets {
			reasons[site] = "商品不可用或版本发生变化"
			if settings.Draft {
				reasons[site] = "尺码表尚未完成，请重新选择"
			}
		}
	} else {
		// Reclaimed jobs consult the reservation first, even if the process died before recording a result.
		var create []string
		var source string
		for _, site := range in.Sites {
			version, selected := targets[site]
			var request, state string
			var retry int
			err = s.db.QueryRow(ctx, `SELECT a.request_id::text,`+publicationState+`,a.retry_version FROM app.cbt_publication_attempts a
 WHERE owner_user_id=$1 AND batch_id=$2 AND own_product_id=$3 AND store_id=$4 AND site_id=$5
 AND (released_at IS NULL OR product_revision>=$6) ORDER BY submitted_at DESC LIMIT 1`, owner, id, product, in.StoreID, site, in.Revision).Scan(&request, &state, &retry)
			if errors.Is(err, pgx.ErrNoRows) {
				if selected && version == -1 {
					create = append(create, site)
				}
				continue
			}
			if err != nil {
				return true, err
			}
			if state == "success" {
				continue
			}
			if !selected {
				continue
			}
			if version == -2 {
				_, err = s.VerifyPublication(ctx, owner, product, in.StoreID, site)
			} else if state == "site_failed" && version == retry {
				_, err = s.RetryPublicationSite(ctx, owner, p, in.StoreID, site, request, version)
			} else if state == "pending_verify" || state == "submitting" {
				_, err = s.VerifyPublication(ctx, owner, product, in.StoreID, site)
			}
			if err != nil {
				reasons[site] = explain(err)
			}
		}
		if len(create) > 0 {
			// A previous batch may have published another destination for this UP.
			err = s.db.QueryRow(ctx, `SELECT request_id::text FROM app.cbt_publication_attempts
 WHERE owner_user_id=$1 AND own_product_id=$2 AND store_id=$3 AND state='success' AND released_at IS NULL
 AND logistic_type='remote' AND product_revision=$4 ORDER BY submitted_at LIMIT 1`, owner, product, in.StoreID, p.Revision).Scan(&source)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return true, err
			}
		}
		if len(create) > 0 && source != "" {
			for _, site := range create {
				if in.Warranty != nil {
					reasons[site] = "追加站点请将保修设为由平台决定，再重新提交"
					continue
				}
				in.Site = site
				in.Sites = []string{site}
				in.source = source
				result, err := s.SubmitPublication(ctx, owner, p, in)
				if err != nil {
					reasons[site] = explain(err)
				} else if result.SkipReason != "" {
					reasons[site] = result.SkipReason
				}
			}
		} else if len(create) > 0 {
			in.Sites = create
			in.Site = create[0]
			res, e := s.SubmitPublication(ctx, owner, p, in)
			if e != nil {
				for _, site := range create {
					reasons[site] = explain(e)
				}
			} else {
				if res.Results == nil {
					res.Results = []PublicationResult{res}
				}
				for _, r := range res.Results {
					if r.SkipReason != "" {
						reasons[r.Site] = r.SkipReason
					}
				}
			}
		}
	}
	_, e = s.db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=true,reasons=reasons||$5::jsonb
 WHERE owner_user_id=$1 AND batch_id=$2 AND own_product_id=$3 AND lease=$4`, owner, id, product, lease, reasons)
	return true, e
}

// Claim a read-only check with a lease. A crash cannot authorize another POST.
func (s *Service) verifyDuePublication(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	var owner, product, store, site, id string
	var count int
	err := s.db.QueryRow(ctx, `WITH due AS (SELECT a.request_id FROM app.cbt_publication_attempts a
 JOIN app.meli_store_connections c ON c.id=a.store_id AND c.owner_user_id=a.owner_user_id
 WHERE a.released_at IS NULL AND a.state IN ('pending_verify','submitting') AND a.site_errors='{}'
 AND a.active_request_deadline<=now() AND COALESCE(a.verify_after,a.active_request_deadline)<=now()
 AND a.verify_count<5 AND NOT (`+manualVerification+`) AND c.unbound_at IS NULL AND c.status='connected'
 AND c.operations_enabled AND c.seller_id=a.parent_seller_id
 ORDER BY COALESCE(a.verify_after,a.active_request_deadline) LIMIT 1 FOR UPDATE OF a SKIP LOCKED)
 UPDATE app.cbt_publication_attempts a SET verify_count=verify_count+1,verify_after=now()+interval '2 minutes'
 FROM due WHERE a.request_id=due.request_id RETURNING a.owner_user_id::text,a.own_product_id::text,a.store_id::text,a.site_id,a.request_id::text,a.verify_count`).Scan(&owner, &product, &store, &site, &id, &count)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.VerifyPublication(ctx, owner, product, store, site)
	if err != nil {
		reason := "unavailable"
		if errors.Is(err, context.DeadlineExceeded) {
			reason = "timeout"
		}
		if errors.Is(err, ErrSiteNotAuthorized) || errors.Is(err, ErrReauthorizationRequired) || errors.Is(err, ErrPublicationConflict) {
			reason = "authorization"
		}
		_, err = s.db.Exec(ctx, `UPDATE app.cbt_publication_attempts SET verification=$3 WHERE request_id=$1 AND owner_user_id=$2 AND verify_count=$4 AND released_at IS NULL AND state='pending_verify' AND site_errors='{}'`, id, owner, reason, count)
	}
	return err
}
