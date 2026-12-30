package meli

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrListingInitializationNotFound = errors.New("all-site listing initialization not found")

type listingInitializationQueryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// A parent run is reusable only while its exact verified site/logistic/child
// seller mapping still matches the store's current OAuth mapping.
func listingInitializationScopesMatch(ctx context.Context, q listingInitializationQueryer, runID string, markets []Marketplace) (bool, error) {
	rows, err := q.Query(ctx, `SELECT rt.site_id,rt.logistic_type,t.seller_id
		FROM app.meli_listing_sync_run_tasks rt
		JOIN app.meli_listing_tasks t ON t.id=rt.task_id
		WHERE rt.run_id=$1::uuid
		ORDER BY rt.site_id,rt.logistic_type`, runID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	index := 0
	for rows.Next() {
		var site, logistic, seller string
		if err := rows.Scan(&site, &logistic, &seller); err != nil {
			return false, err
		}
		if index >= len(markets) || site != markets[index].SiteID ||
			logistic != markets[index].LogisticType || seller != markets[index].UserID.String() {
			return false, nil
		}
		index++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return index == len(markets), nil
}

type ListingInitializationStatus struct {
	ID                string              `json:"id"`
	State             string              `json:"state"`
	TotalScopes       int                 `json:"total_scopes"`
	CompletedScopes   int                 `json:"completed_scopes"`
	ActiveScopes      int                 `json:"active_scopes"`
	NeedsReviewScopes int                 `json:"needs_review_scopes"`
	FailedScopes      int                 `json:"failed_scopes"`
	ScopesChanged     bool                `json:"scopes_changed"`
	Total             *int                `json:"total"`
	Discovered        int                 `json:"discovered"`
	Processed         int                 `json:"processed"`
	Saved             int                 `json:"saved"`
	Partial           int                 `json:"partial"`
	Skipped           int                 `json:"skipped"`
	SnapshotRejected  int                 `json:"snapshot_rejected"`
	CreatedAt         time.Time           `json:"created_at"`
	Items             []ListingTaskStatus `json:"items"`
}

// StartListingInitialization creates one parent run and one durable child task
// for every verified site/logistic mapping. It never scans or guesses sites.
// A repeated click returns the existing run while any child is non-terminal.
func (s *Service) StartListingInitialization(ctx context.Context, owner, store string) (string, error) {
	return s.startListingInitialization(ctx, owner, store, false)
}

// ResumeListingInitialization preserves completed scopes even if the scheduler
// already reconciled the new marketplace mapping before this request arrived.
func (s *Service) ResumeListingInitialization(ctx context.Context, owner, store string) (string, error) {
	return s.startListingInitialization(ctx, owner, store, true)
}

func (s *Service) startListingInitialization(ctx context.Context, owner, store string, automatic bool) (string, error) {
	if !s.ListingTasksEnabled() {
		return "", errors.New("background listing sync is disabled")
	}
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		return "", err
	}
	if err := tokenStatusError(row.status); err != nil {
		return "", err
	}
	if row.marketsStatus != "verified" {
		return "", ErrSiteNotAuthorized
	}
	var markets []Marketplace
	if err := json.Unmarshal(row.marketsJSON, &markets); err != nil {
		return "", err
	}
	if len(markets) == 0 || len(markets) > 32 {
		return "", ErrSiteNotAuthorized
	}
	seen := make(map[[2]string]bool, len(markets))
	for _, market := range markets {
		key := [2]string{market.SiteID, market.LogisticType}
		if len(market.SiteID) < 3 || len(market.SiteID) > 8 ||
			market.SiteID != strings.ToUpper(market.SiteID) ||
			market.SiteID != strings.TrimSpace(market.SiteID) ||
			market.LogisticType == "" || market.LogisticType != strings.TrimSpace(market.LogisticType) ||
			len(market.LogisticType) > 40 || market.UserID.String() == "0" ||
			!sellerID.MatchString(market.UserID.String()) || seen[key] {
			return "", ErrSiteNotAuthorized
		}
		seen[key] = true
	}
	sort.Slice(markets, func(i, j int) bool {
		if markets[i].SiteID == markets[j].SiteID {
			return markets[i].LogisticType < markets[j].LogisticType
		}
		return markets[i].SiteID < markets[j].SiteID
	})

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err := lockListingTaskScope(ctx, tx, owner, store, row); err != nil {
		return "", err
	}
	if err := checkLockedStoreOperations(ctx, tx, owner, store); err != nil {
		return "", err
	}

	var latest string
	err = tx.QueryRow(ctx, `SELECT id::text FROM app.meli_listing_sync_runs
		WHERE store_id=$1::uuid AND owner_user_id=$2::uuid AND parent_seller_id=$3
		ORDER BY created_at DESC,id DESC LIMIT 1`, store, owner, row.sellerID).Scan(&latest)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	reuse := automatic
	if latest != "" {
		matches, err := listingInitializationScopesMatch(ctx, tx, latest, markets)
		if err != nil {
			return "", err
		}
		if matches && automatic {
			return latest, tx.Commit(ctx)
		}
		reuse = reuse || !matches
		if !reuse {
			var active bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (
				SELECT FROM app.meli_listing_sync_run_tasks rt JOIN app.meli_listing_tasks t ON t.id=rt.task_id
				WHERE rt.run_id=$1::uuid AND t.state NOT IN ('completed','failed'))`, latest).Scan(&active); err != nil {
				return "", err
			}
			if active {
				return latest, tx.Commit(ctx)
			}
		}
	}

	var runID string
	if reuse && latest != "" {
		runID = latest
		if _, err = tx.Exec(ctx, `UPDATE app.meli_listing_sync_runs SET total_scopes=$2 WHERE id=$1::uuid`, latest, len(markets)); err != nil {
			return "", err
		}
		// Detach superseded links, keeping the original task and staged IDs.
		if _, err := tx.Exec(ctx, `DELETE FROM app.meli_listing_sync_run_tasks rt USING app.meli_listing_tasks t
			WHERE rt.run_id=$1::uuid AND rt.task_id=t.id
			AND NOT EXISTS(SELECT FROM jsonb_array_elements($2::jsonb) m
				WHERE m->>'site_id'=t.site_id AND m->>'logistic_type'=t.logistic_type AND m->>'user_id'=t.seller_id)`,
			latest, row.marketsJSON); err != nil {
			return "", err
		}
	} else if err := tx.QueryRow(ctx, `INSERT INTO app.meli_listing_sync_runs
		(store_id,owner_user_id,parent_seller_id,total_scopes)
		VALUES ($1::uuid,$2::uuid,$3,$4) RETURNING id::text`,
		store, owner, row.sellerID, len(markets)).Scan(&runID); err != nil {
		return "", err
	}

	for _, market := range markets {
		scope := ListingScope{Site: market.SiteID, Logistic: market.LogisticType}
		childSeller := market.UserID.String()
		var taskID, state, taskOwner, parentSeller, seller string
		err := tx.QueryRow(ctx, `SELECT id::text,state,owner_user_id::text,parent_seller_id,seller_id
			FROM app.meli_listing_tasks
			WHERE (store_id,site_id,logistic_type,seller_id)=($1::uuid,$2,$3,$4) FOR UPDATE`,
			store, scope.Site, scope.Logistic, childSeller).Scan(&taskID, &state, &taskOwner, &parentSeller, &seller)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		if err == nil {
			if taskOwner != owner || parentSeller != row.sellerID || seller != childSeller {
				return "", ErrListingAuthorizationChanged
			}
			if !reuse && (state == "completed" || state == "failed") {
				if _, err := tx.Exec(ctx, `DELETE FROM app.meli_listing_tasks WHERE id=$1::uuid`, taskID); err != nil {
					return "", err
				}
				taskID = ""
			}
		}
		if taskID == "" {
			if err := tx.QueryRow(ctx, `INSERT INTO app.meli_listing_tasks
				(store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id)
				VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6) RETURNING id::text`,
				store, owner, row.sellerID, scope.Site, scope.Logistic, childSeller).Scan(&taskID); err != nil {
				return "", err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_listing_sync_run_tasks
			(run_id,task_id,site_id,logistic_type) VALUES ($1::uuid,$2::uuid,$3,$4)
			ON CONFLICT (task_id) DO NOTHING`,
			runID, taskID, scope.Site, scope.Logistic); err != nil {
			return "", err
		}
	}
	if reuse {
		matches, e := listingInitializationScopesMatch(ctx, tx, runID, markets)
		if e != nil {
			return "", e
		}
		if !matches {
			return "", ErrListingAuthorizationChanged
		}
	}
	return runID, tx.Commit(ctx)
}

// GetListingInitializationStatus returns the latest parent run and its
// independently persisted site/logistic child task statuses.
func (s *Service) GetListingInitializationStatus(ctx context.Context, owner, store string) (ListingInitializationStatus, error) {
	row, err := s.snapshot(ctx, owner, store)
	if err != nil {
		return ListingInitializationStatus{}, err
	}
	if err := tokenStatusError(row.status); err != nil {
		return ListingInitializationStatus{}, err
	}
	if row.marketsStatus != "verified" {
		return ListingInitializationStatus{}, ErrSiteNotAuthorized
	}
	var markets []Marketplace
	if err := json.Unmarshal(row.marketsJSON, &markets); err != nil {
		return ListingInitializationStatus{}, err
	}
	sort.Slice(markets, func(i, j int) bool {
		if markets[i].SiteID == markets[j].SiteID {
			return markets[i].LogisticType < markets[j].LogisticType
		}
		return markets[i].SiteID < markets[j].SiteID
	})
	var result ListingInitializationStatus
	var runParentSeller string
	err = s.db.QueryRow(ctx, `SELECT id::text,parent_seller_id,total_scopes,created_at
		FROM app.meli_listing_sync_runs
		WHERE store_id=$1::uuid AND owner_user_id=$2::uuid
		ORDER BY created_at DESC,id DESC LIMIT 1`, store, owner).
		Scan(&result.ID, &runParentSeller, &result.TotalScopes, &result.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ListingInitializationStatus{}, ErrListingInitializationNotFound
	}
	if err != nil {
		return ListingInitializationStatus{}, err
	}
	if runParentSeller != row.sellerID {
		result.ScopesChanged = true
	} else {
		matches, err := listingInitializationScopesMatch(ctx, s.db, result.ID, markets)
		if err != nil {
			return ListingInitializationStatus{}, err
		}
		result.ScopesChanged = !matches
	}
	rows, err := s.db.Query(ctx, `SELECT rt.run_id::text,t.id::text,t.state,
		CASE WHEN t.scan_complete THEN counts.discovered ELSE t.reported_total END,
		counts.discovered,t.scan_complete,counts.processed,counts.saved,counts.partial,counts.skipped,counts.snapshot_rejected,
		CASE WHEN t.state='needs_review' THEN 1 ELSE 0 END,
		t.scan_restarts,t.cursor_expiry_restarts,t.error_code,t.updated_at,t.finished_at,t.review,t.store_id::text,COALESCE(NULLIF(c.display_name,''),NULLIF(c.nickname,''),c.seller_id),t.site_id,t.logistic_type
		FROM app.meli_listing_sync_run_tasks rt
		JOIN app.meli_listing_tasks t ON t.id=rt.task_id
		JOIN app.meli_store_connections c ON c.id=t.store_id AND c.owner_user_id=t.owner_user_id
		CROSS JOIN LATERAL (
			SELECT count(*) AS discovered,count(*) FILTER (WHERE state<>'pending') AS processed,
				count(*) FILTER (WHERE state='saved') AS saved,
				count(*) FILTER (WHERE state='partial') AS partial,count(*) FILTER (WHERE state='skipped') AS skipped,
    count(*) FILTER (WHERE state='skipped' AND error_code='snapshot_rejected') AS snapshot_rejected
			FROM app.meli_listing_task_items WHERE task_id=t.id
		) counts
		WHERE rt.run_id=$1::uuid AND t.owner_user_id=$2::uuid AND c.status='connected'
		ORDER BY rt.site_id,rt.logistic_type`, result.ID, owner)
	if err != nil {
		return ListingInitializationStatus{}, err
	}
	defer rows.Close()
	items := make([]ListingTaskStatus, 0, result.TotalScopes)
	totalKnown := true
	total := 0
	for rows.Next() {
		var item ListingTaskStatus
		if err := rows.Scan(&item.RunID, &item.ID, &item.State, &item.Total, &item.Discovered, &item.ScanComplete,
			&item.Processed, &item.Saved, &item.Partial, &item.Skipped, &item.SnapshotRejected, &item.NeedsReview, &item.ScanRestarts, &item.CursorExpiryRestarts, &item.ErrorCode,
			&item.UpdatedAt, &item.FinishedAt, &item.Review, &item.StoreID, &item.StoreNickname,
			&item.Site, &item.Logistic); err != nil {
			return ListingInitializationStatus{}, err
		}
		switch item.State {
		case "completed":
			result.CompletedScopes++
		case "failed":
			result.FailedScopes++
		case "needs_review":
			result.NeedsReviewScopes++
		case "queued", "running", "retry_wait":
			result.ActiveScopes++
		}
		if item.Total == nil {
			totalKnown = false
		} else {
			total += *item.Total
		}
		result.Discovered += item.Discovered
		result.Processed += item.Processed
		result.Saved += item.Saved
		result.Partial += item.Partial
		result.Skipped += item.Skipped
		result.SnapshotRejected += item.SnapshotRejected
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return ListingInitializationStatus{}, err
	}
	if len(items) != result.TotalScopes {
		return ListingInitializationStatus{}, ErrListingInitializationNotFound
	}
	if totalKnown {
		result.Total = &total
	}
	result.Items = items
	switch {
	case result.ActiveScopes > 0:
		result.State = "queued"
		for _, item := range items {
			if item.State == "running" {
				result.State = "running"
				break
			}
			if item.State == "retry_wait" {
				result.State = "retry_wait"
			}
		}
	case result.NeedsReviewScopes > 0:
		result.State = "needs_review"
	case result.FailedScopes > 0:
		result.State = "failed"
	case result.CompletedScopes == result.TotalScopes:
		result.State = "completed"
	default:
		result.State = "failed"
	}
	return result, nil
}
