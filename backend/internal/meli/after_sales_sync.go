package meli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/notifications"
	"github.com/jackc/pgx/v5"
)

var ErrAfterSalesSyncDisabled = errors.New("after-sales conversation sync disabled")
var ErrAfterSalesHistoryChanged = errors.New("after-sales conversation pagination changed")

const messageTopic = "marketplace_messages"
const packMessagePageSize = 30
const packMessagePageCap = 5

// Leave room for the outgoing receipt in the same page.
const packReplyLimit = packMessagePageSize - 1

var (
	ErrAfterSalesCursorExpired    = errors.New("after-sales history cursor needs a fresh read")
	ErrPackConversationBlocked    = errors.New("platform conversation is blocked")
	ErrPackConversationUnverified = errors.New("platform conversation metadata is missing or unverified")
	ErrPackReplyTooLong           = errors.New("pack cannot be verified in one page")
)

type AfterSalesRefreshResult struct {
	Status                 string `json:"status"`
	HistoryPartial         bool   `json:"history_partial,omitempty"`
	HistoryCursor          string `json:"history_cursor,omitempty"`
	ReplyPreflightEligible bool   `json:"reply_preflight_eligible,omitempty"`
	ReplyUnavailableReason string `json:"reply_unavailable_reason,omitempty"`
}

type packHistoryCursor struct {
	next, stop, total int
	started           int64
	anchor            string
}

func packHistoryAAD(owner, store string, p packScope) []byte {
	return []byte(strings.Join([]string{"after-sales-history-v1", owner, store, p.site, p.seller, p.pack}, "\n"))
}

func (s *Service) encodePackHistoryCursor(c packHistoryCursor, owner, store string, p packScope) (string, error) {
	raw := strings.Join([]string{strconv.Itoa(c.next), strconv.Itoa(c.stop), strconv.Itoa(c.total), strconv.FormatInt(c.started, 10), c.anchor}, "\n")
	sealed, err := s.cipher.Seal(raw, packHistoryAAD(owner, store, p))
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *Service) decodePackHistoryCursor(raw, owner, store string, p packScope) (packHistoryCursor, error) {
	if raw == "" {
		return packHistoryCursor{}, nil
	}
	if len(raw) > 256 {
		return packHistoryCursor{}, ErrInvalidAfterSalesFilter
	}
	d, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return packHistoryCursor{}, ErrInvalidAfterSalesFilter
	}
	value, err := s.cipher.Open(d, packHistoryAAD(owner, store, p))
	if err != nil {
		return packHistoryCursor{}, ErrInvalidAfterSalesFilter
	}
	fields := strings.Split(value, "\n")
	// Only an authenticated, scope-bound old cursor can reach this branch.
	if len(fields) == 3 {
		return packHistoryCursor{}, ErrAfterSalesCursorExpired
	}
	if len(fields) != 5 {
		return packHistoryCursor{}, ErrInvalidAfterSalesFilter
	}
	next, e1 := strconv.Atoi(fields[0])
	stop, e2 := strconv.Atoi(fields[1])
	total, e3 := strconv.Atoi(fields[2])
	started, e4 := strconv.ParseInt(fields[3], 10, 64)
	if e4 != nil || started <= 0 || fields[4] == "" || e1 != nil || e2 != nil || e3 != nil || next <= 0 || next >= stop || stop > total ||
		total-stop > packMessagePageSize {
		return packHistoryCursor{}, ErrInvalidAfterSalesFilter
	}
	return packHistoryCursor{next, stop, total, started, fields[4]}, nil
}

type packScope struct{ site, seller, pack string }

func (p packScope) valid() bool {
	return orderSitePattern.MatchString(p.site) && p.site != "CBT" &&
		p.seller != "0" && orderNumber(p.seller) && p.pack != "0" && orderNumber(p.pack)
}

func (s *Service) hasLocalPack(ctx context.Context, owner, store string, p packScope) (bool, error) {
	var found bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (
	SELECT 1 FROM app.meli_store_connections c WHERE c.id=$2::uuid
	AND c.owner_user_id=$1::uuid AND c.status='connected' AND c.marketplaces_status='verified'
	AND (EXISTS (SELECT 1 FROM app.meli_orders o WHERE o.store_id=c.id
		AND o.site_id=$3 AND o.seller_id=$4 AND o.pack_id=$5)
	  OR EXISTS (SELECT 1 FROM app.meli_customer_notifications n WHERE n.store_id=c.id
		AND n.owner_user_id=c.owner_user_id AND n.parent_seller_id=c.seller_id
		AND n.site_id=$3 AND n.seller_id=$4 AND n.related_id=$5 AND n.topic='marketplace_messages')))`,
		owner, store, p.site, p.seller, p.pack).Scan(&found)
	return found, err
}

// RefreshAfterSalesConversation writes only to UNA's customer message cache.
// The local list GET stays side-effect-free, including pagination and prefetch.
func (s *Service) RefreshAfterSalesConversation(ctx context.Context, owner, store, site, seller, pack, historyCursor string) (AfterSalesRefreshResult, error) {
	ctx = withStoreOperationScope(ctx, owner, store, true)
	p := packScope{site, seller, pack}
	if !validUUID(owner) || !validUUID(store) || !p.valid() {
		return AfterSalesRefreshResult{}, ErrInvalidAfterSalesFilter
	}
	cursor, err := s.decodePackHistoryCursor(historyCursor, owner, store, p)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	if !s.cfg.AfterSalesConversationSyncEnabled || s.cfg.AfterSalesExplicitOpenEnabled {
		return AfterSalesRefreshResult{}, ErrAfterSalesSyncDisabled
	}
	ctx, cancel := context.WithTimeout(ctx, 11*time.Second)
	defer cancel()
	known, err := s.hasLocalPack(ctx, owner, store, p)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	if !known {
		return AfterSalesRefreshResult{}, ErrSiteNotAuthorized
	}
	if err := s.requireStoreMessages(ctx, owner, store); err != nil {
		return AfterSalesRefreshResult{}, err
	}
	auth, err := s.RequireStoreConnection(ctx, owner, store)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	job := notifications.Job{OwnerID: owner, StoreID: store, ParentSellerID: auth.SellerID,
		NotificationUserID: seller, Topic: messageTopic}
	reader, err := s.newPackMessageReader(job, auth, p)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	notices, next, err := reader.history(ctx, cursor)
	if err != nil {
		return AfterSalesRefreshResult{}, err
	}
	result := AfterSalesRefreshResult{Status: "refreshed"}
	if s.cfg.AfterSalesPackRepliesEnabled {
		switch {
		case next.total > packReplyLimit || reader.pages > 1:
			result.ReplyUnavailableReason = "history_too_long"
		case errors.Is(reader.conversationErr, ErrPackConversationBlocked):
			result.ReplyUnavailableReason = "conversation_blocked"
		case reader.conversationErr != nil:
			result.ReplyUnavailableReason = "conversation_unverified"
		default:
			result.ReplyPreflightEligible = historyCursor == "" && next.next == next.stop && next.total > 0
		}
	}
	if next.next < next.stop {
		result.HistoryPartial = true
		result.HistoryCursor, err = s.encodePackHistoryCursor(next, owner, store, p)
		if err != nil {
			return AfterSalesRefreshResult{}, err
		}
	}
	if err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := applyPackMessages(ctx, tx, job, p, notices); err != nil {
			return err
		}
		if historyCursor != "" || result.HistoryPartial {
			// All segments share a single read fence. Duplicate IDs and intervening
			// newer cache writes cannot count toward this continuation.
			var count int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM app.meli_customer_notifications WHERE owner_user_id=$1 AND store_id=$2 AND site_id=$3 AND seller_id=$4 AND related_id=$5 AND topic='marketplace_messages' AND checked_at=$6`, owner, store, site, seller, pack, time.UnixMicro(next.started)).Scan(&count)
			if err != nil {
				return err
			}
			if count != next.next+(next.total-next.stop) {
				return ErrAfterSalesHistoryChanged
			}
		}
		return nil
	}); err != nil {
		return AfterSalesRefreshResult{}, err
	}
	return result, nil
}

type packMessagePage struct {
	Conversation json.RawMessage `json:"conversation_status"`
	Paging       *struct {
		Limit  *int `json:"limit"`
		Offset *int `json:"offset"`
		Total  *int `json:"total"`
	} `json:"paging"`
	Messages *[]json.RawMessage `json:"messages"`
}

// A reader validates each batch of offset reads against a common total and
// rejects duplicate IDs. This detects observable drift, not an upstream snapshot.
type packMessageReader struct {
	conversationErr error
	pages           int
	lastStatus      int
	service         *Service
	job             notifications.Job
	auth            AuthorizedStore
	scope           packScope
	started         time.Time
	total           int
	seen            map[string]bool
}

func (s *Service) newPackMessageReader(job notifications.Job, auth AuthorizedStore, p packScope) (*packMessageReader, error) {
	if child, err := customerSeller(auth, job.NotificationUserID, p.seller, p.site); err != nil || child != p.seller {
		return nil, notifications.ErrScope
	}
	return &packMessageReader{service: s, job: job, auth: auth, scope: p,
		started: time.Now().UTC().Truncate(time.Microsecond), total: -1, seen: make(map[string]bool)}, nil
}

func (r *packMessageReader) page(ctx context.Context, offset, requestLimit int) ([]customerNotice, error) {
	ctx = withStoreOperationScope(ctx, r.job.OwnerID, r.job.StoreID, true)
	query := url.Values{"tag": {"post_sale"}, "mark_as_read": {"false"},
		"limit": {strconv.Itoa(requestLimit)}, "offset": {strconv.Itoa(offset)}}
	var page packMessagePage
	status, err := r.service.orderGET(ctx, r.auth.AccessToken,
		"/messages/packs/"+r.scope.pack+"/sellers/"+r.scope.seller+"?"+query.Encode(), &page)
	r.lastStatus = status
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || page.Paging == nil || page.Paging.Offset == nil || page.Paging.Total == nil ||
		page.Paging.Limit == nil || page.Messages == nil {
		return nil, ErrOrderInvalidResponse
	}
	r.pages++
	if r.pages == 1 {
		var fields struct {
			Path   string `json:"path"`
			Status string `json:"status"`
		}
		if json.Unmarshal(page.Conversation, &fields) != nil {
			r.conversationErr = ErrPackConversationUnverified
		} else {
			r.conversationErr = packConversationError(r.scope, fields.Path, fields.Status)
		}
	}
	limit, gotTotal := *page.Paging.Limit, *page.Paging.Total
	if gotTotal >= 0 && r.total >= 0 && gotTotal != r.total {
		return nil, ErrAfterSalesHistoryChanged
	}
	if limit < 1 || limit > requestLimit || *page.Paging.Offset != offset || gotTotal < offset ||
		len(*page.Messages) != min(limit, gotTotal-offset) {
		return nil, ErrOrderInvalidResponse
	}
	r.total = gotTotal
	result := make([]customerNotice, 0, len(*page.Messages))
	for _, raw := range *page.Messages {
		var id struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &id) != nil || !notifications.ValidResourceID(messageTopic, id.ID) || r.seen[id.ID] {
			return nil, ErrOrderInvalidResponse
		}
		r.seen[id.ID] = true
		n, err := decodeCustomerMessage(raw, id.ID, r.job, r.auth, r.started, r.scope)
		if err != nil {
			return nil, err
		}
		if n.site != r.scope.site || n.seller != r.scope.seller || n.related != r.scope.pack {
			return nil, notifications.ErrScope
		}
		result = append(result, n)
	}
	return result, nil
}

// Official examples use both spellings. Match exact scoped paths only.
func packConversationError(scope packScope, path, status string) error {
	if path != "/packs/"+scope.pack+"/seller/"+scope.seller &&
		path != "/packs/"+scope.pack+"/sellers/"+scope.seller {
		return ErrPackConversationUnverified
	}
	switch status {
	case "active":
		return nil
	case "blocked":
		return ErrPackConversationBlocked
	default:
		return ErrPackConversationUnverified
	}
}

func (r *packMessageReader) replyPage(ctx context.Context, limit int) ([]customerNotice, error) {
	rows, err := r.page(ctx, 0, packMessagePageSize)
	if err != nil {
		return nil, err
	}
	if r.conversationErr != nil {
		return nil, r.conversationErr
	}
	if r.total > limit || len(rows) != r.total {
		return nil, ErrPackReplyTooLong
	}
	return rows, nil
}

// Manual history loads a bounded range and reports an explicit continuation.
// For a large initial view also sample the opposite edge; the API doesn't
// guarantee newest-first. This stores a verified subset, never deletes rows.
func (r *packMessageReader) history(ctx context.Context, c packHistoryCursor) ([]customerNotice, packHistoryCursor, error) {
	var result []customerNotice
	budget := packMessagePageCap
	if c.total == 0 {
		first, err := r.page(ctx, 0, packMessagePageSize)
		if err != nil {
			return nil, c, err
		}
		result, c = first, packHistoryCursor{next: len(first), stop: r.total, total: r.total, started: r.started.UnixMicro()}
		if len(first) > 0 {
			c.anchor = first[0].id
		}
		budget--
		if r.total > packMessagePageSize*packMessagePageCap {
			tailLimit := len(first)
			offset := r.total - tailLimit
			tail, err := r.page(ctx, offset, tailLimit)
			if err != nil {
				return nil, c, err
			}
			// If the provider returned a reduced limit, the last page did
			// not prove the entire edge. Do not skip a potentially missing range.
			if len(tail) != tailLimit {
				return nil, c, ErrOrderInvalidResponse
			}
			result = append(result, tail...)
			c.stop = offset
			budget--
		}
	} else {
		r.total = c.total
		r.started = time.UnixMicro(c.started)
		head, err := r.page(ctx, 0, 1)
		if err != nil {
			return nil, c, err
		}
		if len(head) != 1 || head[0].id != c.anchor {
			return nil, c, ErrAfterSalesHistoryChanged
		}
	}
	for i := 0; i < budget && c.next < c.stop; i++ {
		page, err := r.page(ctx, c.next, min(packMessagePageSize, c.stop-c.next))
		if err != nil {
			return nil, c, err
		}
		result = append(result, page...)
		c.next += len(page)
	}
	return result, c, nil
}

// A matching event authorizes applying only the already-validated pages
// of that exact pack. In particular an observed seller reply can close the
// local pending-reply card, without waiting for a separate history refresh.
type packEventMatch struct {
	event    customerNotice
	observed []customerNotice
}

func (r *packMessageReader) findEvent(ctx context.Context, eventID string, interiorAttempt int) (packEventMatch, error) {
	var match packEventMatch
	budget := packMessagePageCap
	read := func(offset, limit int) (int, error) {
		budget--
		page, err := r.page(ctx, offset, limit)
		if err != nil {
			return 0, err
		}
		match.observed = append(match.observed, page...)
		for _, item := range page {
			if item.id == eventID {
				match.event = item
			}
		}
		return len(page), nil
	}
	firstEnd, err := read(0, packMessagePageSize)
	if err != nil {
		return packEventMatch{}, err
	}
	if match.event.id != "" {
		return match, nil
	}
	if r.total <= firstEnd {
		return packEventMatch{}, nil
	}

	// Preserve coverage when the whole conversation fits the existing
	// five-request budget, including a smaller provider paging.limit.
	if r.total <= firstEnd*packMessagePageCap {
		for offset := firstEnd; budget > 0 && offset < r.total; {
			readCount, err := read(offset, packMessagePageSize)
			if err != nil {
				return packEventMatch{}, err
			}
			if match.event.id != "" {
				return match, nil
			}
			offset += readCount
		}
		return packEventMatch{}, nil
	}

	// For a longer conversation, prioritize the other edge without
	// assuming ordering. Spend the remainder on rotating interior windows.
	tailStart := r.total - firstEnd
	if _, err := read(tailStart, packMessagePageSize); err != nil {
		return packEventMatch{}, err
	}
	if match.event.id != "" {
		return match, nil
	}
	for _, start := range interiorSampleOffsets(firstEnd, tailStart, firstEnd, interiorAttempt, budget) {
		end := start + min(firstEnd, tailStart-start)
		for offset := start; budget > 0 && offset < end; {
			readCount, err := read(offset, end-offset)
			if err != nil {
				return packEventMatch{}, err
			}
			if match.event.id != "" {
				return match, nil
			}
			offset += readCount
		}
		if budget == 0 {
			break
		}
	}
	return packEventMatch{}, nil
}

func interiorSampleOffsets(start, stop, step, attempt, budget int) []int {
	if start >= stop || step <= 0 || budget <= 0 {
		return nil
	}
	windows := (stop-start-1)/step + 1
	budget = min(budget, windows)
	index := ((attempt - 1) * budget) % windows
	out := make([]int, 0, budget)
	for i := 0; i < budget; i++ {
		out = append(out, start+((index+i)%windows)*step)
	}
	return out
}

func applyPackMessages(ctx context.Context, tx notifications.LocalWriter, job notifications.Job, p packScope, notices []customerNotice) error {
	if err := recheckNotificationSiteSeller(ctx, tx, job, p.seller, p.seller, p.site); err != nil {
		return err
	}
	sort.Slice(notices, func(i, j int) bool { return notices[i].id < notices[j].id })
	for _, notice := range notices {
		if err := upsertCustomerNotice(ctx, tx, job, notice); err != nil {
			return err
		}
	}
	return nil
}

// A marketplace_messages notification carries a message ID, not a pack ID.
// Resolve an already-known message locally; otherwise consult the documented
// unread inventory for the notification user, using only locally proven packs.
// Never fall back to the legacy single-message GET: its read-state behavior
// has not been verified. Worker retries keep unmatched events out of "done".
func (s *Service) preparePackNotification(ctx context.Context, job notifications.Job, auth AuthorizedStore) (notifications.VerifiedResource, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	candidates, err := s.notificationPackCandidates(ctx, job, auth)
	if err != nil {
		return notifications.VerifiedResource{}, notificationAuthError(err)
	}
	if len(candidates) == 0 {
		return notifications.VerifiedResource{}, notifications.ErrMessageOrderUnresolved
	}
	var providerErr error
	for _, p := range candidates {
		reader, err := s.newPackMessageReader(job, auth, p)
		if err != nil {
			return notifications.VerifiedResource{}, err
		}
		match, err := reader.findEvent(ctx, job.ResourceID, job.Attempt())
		if errors.Is(err, ListingPlatformError(http.StatusNotFound)) || errors.Is(err, ListingPlatformError(http.StatusForbidden)) {
			providerErr = err
			continue // A different verified candidate could contain the event.
		}
		if err != nil {
			return notifications.VerifiedResource{}, notificationAuthError(messagePlatformFailure(err))
		}
		if match.event.id != "" {
			return notifications.VerifiedResource{Topic: job.Topic, ResourceID: match.event.id, SellerID: match.event.seller,
				Apply: func(ctx context.Context, tx notifications.LocalWriter) error {
					return applyPackMessages(ctx, tx, job, p, match.observed)
				}}, nil
		}
	}
	if providerErr != nil {
		return notifications.VerifiedResource{}, messagePlatformFailure(providerErr)
	}
	return notifications.VerifiedResource{}, notifications.ErrMessageEventNotFound
}

func messagePlatformFailure(err error) error {
	if errors.Is(err, notifications.ErrScope) || err == nil {
		return err
	}
	return errors.Join(notifications.ErrMessagePlatformRead, err)
}

func (s *Service) notificationPackCandidates(ctx context.Context, job notifications.Job, auth AuthorizedStore) ([]packScope, error) {
	ctx = withStoreOperationScope(ctx, job.OwnerID, job.StoreID, true)
	rows, err := s.db.Query(ctx, `SELECT DISTINCT site_id,seller_id,related_id
	FROM app.meli_customer_notifications WHERE owner_user_id=$1::uuid AND store_id=$2::uuid
	AND parent_seller_id=$3 AND topic='marketplace_messages' AND resource_id=$4
	AND related_id IS NOT NULL AND ($5=$3 OR seller_id=$5) LIMIT 2`,
		job.OwnerID, job.StoreID, job.ParentSellerID, job.ResourceID, job.NotificationUserID)
	if err != nil {
		return nil, err
	}
	var known []packScope
	for rows.Next() {
		var p packScope
		if err := rows.Scan(&p.site, &p.seller, &p.pack); err != nil {
			rows.Close()
			return nil, err
		}
		if p.valid() {
			known = append(known, p)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(known) > 1 {
		if err == nil {
			err = notifications.ErrScope
		}
		return nil, err
	}
	if len(known) == 1 {
		return known, nil
	}
	q := url.Values{"role": {"seller"}, "tag": {"post_sale"}, "user_id": {job.NotificationUserID}}
	var inventory struct {
		UserID  notificationID `json:"userId"`
		Results *[]struct {
			Resource string `json:"resource"`
		} `json:"results"`
	}
	status, err := s.orderGET(ctx, auth.AccessToken, "/marketplace/messages/unread?"+q.Encode(), &inventory)
	if err != nil {
		return nil, messagePlatformFailure(err)
	}
	if status != http.StatusOK || inventory.UserID.String() != job.NotificationUserID ||
		inventory.Results == nil || len(*inventory.Results) > 1000 {
		return nil, messagePlatformFailure(ErrOrderInvalidResponse)
	}
	packs := make([]string, 0, len(*inventory.Results))
	for _, item := range *inventory.Results {
		pack, ok := strings.CutPrefix(item.Resource, "/packs/")
		if !ok || pack == "0" || !orderNumber(pack) {
			return nil, messagePlatformFailure(ErrOrderInvalidResponse)
		}
		packs = append(packs, pack)
	}
	rows, err = s.db.Query(ctx, `SELECT o.site_id,o.seller_id,o.pack_id
	FROM app.meli_orders o JOIN app.meli_store_connections c ON c.id=o.store_id
	WHERE c.id=$2::uuid AND c.owner_user_id=$1::uuid AND c.seller_id=$3 AND c.status='connected'
	AND c.marketplaces_status='verified' AND ($4=$3 OR o.seller_id=$4) AND o.pack_id=ANY($5::text[])
	GROUP BY o.site_id,o.seller_id,o.pack_id
	ORDER BY max(o.date_created) DESC, o.pack_id DESC, o.site_id, o.seller_id LIMIT 24`,
		job.OwnerID, job.StoreID, job.ParentSellerID, job.NotificationUserID, packs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p packScope
		if err := rows.Scan(&p.site, &p.seller, &p.pack); err != nil {
			return nil, err
		}
		if child, err := customerSeller(auth, job.NotificationUserID, p.seller, p.site); p.valid() && err == nil && child == p.seller {
			known = append(known, p)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Three candidates per queue claim; eight existing attempts cover at
	// most 24 recent local candidates. Never mark an unresolved event done.
	if len(known) == 0 {
		return nil, nil
	}
	if len(known) <= 3 {
		return known, nil
	}
	start := ((job.Attempt() - 1) * 3) % len(known)
	return known[start:min(start+3, len(known))], nil
}
