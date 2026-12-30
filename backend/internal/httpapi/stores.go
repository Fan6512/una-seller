package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/cbtcategory"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/internal/notifications"
)

type storeAPI struct {
	localizeCategoryAttributes func(context.Context, meli.CategoryRules) map[string]string
	categoryDictionary         *cbtcategory.Reader
	auth                       collectionAPI
	service                    *meli.Service
	translator                 *TranslationService
	accounts                   *AccountServices
}

func (a storeAPI) requireOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	owner, ok := a.auth.owner(w, r)
	if !ok {
		return "", false
	}
	if a.service == nil {
		writeError(w, http.StatusServiceUnavailable, "Mercado Libre OAuth is not configured")
		return "", false
	}
	return owner, true
}

func (a storeAPI) stores(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	authStart := time.Now()
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	readStart := time.Now()
	items, err := a.service.List(r.Context(), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "stores unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	setStoreReadTiming(w, authStart, readStart)
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (a storeAPI) displayName(w http.ResponseWriter, r *http.Request, storeID string) {
	if r.Method != http.MethodPatch {
		w.Header().Set("Allow", "PATCH")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		DisplayName *string `json:"display_name"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.DisplayName == nil {
		writeError(w, http.StatusBadRequest, "invalid store display name")
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid store display name")
		return
	}
	name, err := a.service.UpdateDisplayName(r.Context(), owner, storeID, *body.DisplayName)
	switch {
	case errors.Is(err, meli.ErrStoreNotFound):
		writeError(w, http.StatusNotFound, "store not found")
	case errors.Is(err, meli.ErrInvalidStoreDisplayName):
		writeError(w, http.StatusBadRequest, "store display name must be 32 characters or fewer")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not update store display name")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]string{"display_name": name})
	}
}

func setStoreReadTiming(w http.ResponseWriter, authStart, readStart time.Time) {
	w.Header().Set("Server-Timing", fmt.Sprintf("auth;dur=%.1f, read;dur=%.1f",
		float64(readStart.Sub(authStart))/float64(time.Millisecond),
		float64(time.Since(readStart))/float64(time.Millisecond)))
}

func (a storeAPI) start(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	link, err := a.service.Start(r.Context(), owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "could not create authorization")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"authorization_url": link})
}

func (a storeAPI) afterSales(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	limit := 0
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid after-sales limit")
			return
		}
		limit = parsed
	}
	var page meli.AfterSalesPage
	var err error
	if query.Has("pack_id") || query.Has("seller_id") {
		if query.Get("kind") != "message" || query.Has("status") || len(query["pack_id"]) != 1 || len(query["seller_id"]) != 1 {
			writeError(w, http.StatusBadRequest, "invalid after-sales conversation filter")
			return
		}
		page, err = a.service.ListAfterSalesConversation(r.Context(), owner, query.Get("store_id"),
			query.Get("site_id"), query.Get("seller_id"), query.Get("pack_id"), limit, query.Get("cursor"))
	} else {
		page, err = a.service.ListAfterSales(r.Context(), owner, query.Get("store_id"),
			query.Get("site_id"), query.Get("kind"), query.Get("status"), limit, query.Get("cursor"))
	}
	switch {
	case errors.Is(err, meli.ErrInvalidAfterSalesFilter):
		writeError(w, http.StatusBadRequest, "invalid after-sales filter")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not read after-sales records")
	default:
		writeJSON(w, http.StatusOK, page)
	}
}

// Platform reads stay separate from the local list.
func (a storeAPI) refreshAfterSales(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/discover-unread" || r.URL.Path == "/api/v1/stores/after-sales/resolve-order" {
		var input struct {
			Store string `json:"store_id"`
			Order string `json:"order_id,omitempty"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, http.StatusBadRequest, "after_sales_invalid")
			return
		}
		if r.URL.Path == "/api/v1/stores/after-sales/discover-unread" {
			if input.Order != "" {
				writeError(w, http.StatusBadRequest, "after_sales_invalid")
				return
			}
			status, err := a.service.DiscoverAfterSalesUnread(r.Context(), owner, input.Store)
			writeAfterSalesResult(w, map[string]string{"status": status}, err)
		} else {
			result, err := a.service.ResolveAfterSalesOrderConversation(r.Context(), owner, input.Store, input.Order)
			writeAfterSalesResult(w, result, err)
		}
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-evidence" {
		var target meli.AfterSalesTarget
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, http.StatusBadRequest, "after_sales_invalid")
			return
		}
		result, err := a.service.ReadAfterSalesClaimEvidence(r.Context(), owner, target)
		// Compute remaining validity on the server clock. A delayed or old
		// receipt must never receive a fresh five-minute client lease.
		writeAfterSalesResult(w, struct {
			meli.AfterSalesClaimEvidence
			ValidForMS int64 `json:"valid_for_ms"`
		}{result, claimEvidenceValidForMS(result.CheckedAt, time.Now())}, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/recheck" {
		var input struct {
			meli.AfterSalesTarget
			Kind  string                   `json:"kind"`
			Pack  string                   `json:"pack_id"`
			Draft *meli.ReplyDraftEvidence `json:"draft,omitempty"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		if input.Kind == "message" {
			if input.Pack == "" || input.Resource != "" {
				writeError(w, http.StatusBadRequest, "after_sales_invalid")
				return
			}
			input.Resource = input.Pack
		} else if input.Pack != "" {
			writeError(w, http.StatusBadRequest, "after_sales_invalid")
			return
		}
		var expected []meli.ReplyDraftEvidence
		if input.Draft != nil {
			expected = append(expected, *input.Draft)
		}
		err := a.service.RecheckAfterSalesReply(r.Context(), owner, input.Kind, input.AfterSalesTarget, expected...)
		writeAfterSalesResult(w, map[string]string{"status": "accepted"}, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/reply" {
		var reply meli.AfterSalesReply
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&reply) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		err := a.service.ReplyAfterSales(r.Context(), owner, reply)
		writeAfterSalesResult(w, map[string]string{"status": "accepted"}, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-messages" {
		var target struct {
			meli.AfterSalesTarget
			Draft *meli.ReplyDraftEvidence `json:"draft,omitempty"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		var expected []meli.ReplyDraftEvidence
		if target.Draft != nil {
			expected = append(expected, *target.Draft)
		}
		result, err := a.service.ClaimMessages(r.Context(), owner, target.AfterSalesTarget, expected...)
		writeAfterSalesResult(w, result, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-actions/options" {
		var target meli.AfterSalesTarget
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		result, err := a.service.ClaimActionOptions(r.Context(), owner, target)
		writeAfterSalesResult(w, result, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-actions" {
		var input meli.ClaimActionRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		result, err := a.service.ExecuteClaimAction(r.Context(), owner, input)
		writeAfterSalesResult(w, result, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-actions/recover" {
		var input struct {
			meli.AfterSalesTarget
			RequestID string `json:"request_id"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		result, err := a.service.RecoverClaimAction(r.Context(), owner, input.AfterSalesTarget, input.RequestID)
		writeAfterSalesResult(w, result, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-actions/recheck" {
		var target meli.AfterSalesTarget
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			writeError(w, 400, "after_sales_invalid")
			return
		}
		result, err := a.service.RecheckClaimAction(r.Context(), owner, target)
		writeAfterSalesResult(w, result, err)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/open" {
		var input struct {
			Store     string `json:"store_id"`
			Site      string `json:"site_id"`
			Seller    string `json:"seller_id"`
			Pack      string `json:"pack_id"`
			Confirmed bool   `json:"confirmed_platform_read"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF || !input.Confirmed {
			writeError(w, http.StatusBadRequest, "after_sales_open_not_dispatched")
			return
		}
		result, err := a.service.OpenAfterSalesConversation(r.Context(), owner, input.Store, input.Site, input.Seller, input.Pack)
		writeAfterSalesOpenResult(w, result, err)
		return
	}
	var input struct {
		Store         string `json:"store_id"`
		Site          string `json:"site_id"`
		Seller        string `json:"seller_id"`
		Pack          string `json:"pack_id"`
		HistoryCursor string `json:"history_cursor"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeError(w, http.StatusBadRequest, "after_sales_invalid")
		return
	}
	result, err := a.service.RefreshAfterSalesConversation(r.Context(), owner, input.Store, input.Site, input.Seller, input.Pack, input.HistoryCursor)
	writeAfterSalesResult(w, result, err)
}

// Open has possible official side effects, unlike the legacy refresh.
// Never infer dispatch certainty from an HTTP status (including 429/503).
func writeAfterSalesOpenResult(w http.ResponseWriter, result meli.AfterSalesRefreshResult, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, result)
		return
	}
	var limited *meli.OrderRateLimitError
	status := http.StatusServiceUnavailable
	code := "after_sales_open_unknown"
	if errors.Is(err, meli.ErrAfterSalesOpenNotDispatched) && !errors.Is(err, meli.ErrAfterSalesOpenUnknown) {
		code = "after_sales_open_not_dispatched"
		switch {
		case errors.Is(err, meli.ErrInvalidAfterSalesFilter):
			status = http.StatusBadRequest
		case errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrStoreNotFound), errors.Is(err, notifications.ErrScope):
			status = http.StatusNotFound
		case errors.Is(err, meli.ErrStoreReadOnly):
			status = http.StatusConflict
			code = "store_read_only"
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			status = http.StatusConflict
			code = "store_operations_paused"
		case errors.Is(err, meli.ErrStoreMessagesPaused):
			status = http.StatusConflict
			code = "store_messages_paused"
		case errors.Is(err, meli.ErrOrderBusy), errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrRefreshUnknown):
			status = http.StatusConflict
		}
	}
	if errors.As(err, &limited) {
		w.Header().Set("Retry-After", limited.RetryAfter())
		status = http.StatusTooManyRequests
	}
	writeError(w, status, code)
}

func claimEvidenceValidForMS(checked, now time.Time) int64 {
	if checked.IsZero() || checked.After(now) {
		return 0
	}
	remaining := 5*time.Minute - now.Sub(checked)
	if remaining <= 0 {
		return 0
	}
	return remaining.Milliseconds()
}

func writeAfterSalesResult(w http.ResponseWriter, result any, err error) {
	var limited *meli.OrderRateLimitError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, result)
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		writeError(w, http.StatusConflict, "store_operations_paused")
	case errors.Is(err, meli.ErrStoreMessagesPaused):
		writeError(w, http.StatusConflict, "store_messages_paused")
	case errors.Is(err, meli.ErrStoreReadOnly):
		writeError(w, http.StatusConflict, "store_read_only")
	case errors.Is(err, meli.ErrClaimReplyRejected):
		writeError(w, http.StatusConflict, "after_sales_claim_rejected")
	case errors.Is(err, meli.ErrClaimActionUnknown):
		writeError(w, http.StatusConflict, "after_sales_claim_action_unknown")
	case errors.Is(err, meli.ErrClaimActionRejected):
		writeError(w, http.StatusConflict, "after_sales_claim_action_rejected")
	case errors.Is(err, meli.ErrClaimActionConflict):
		writeError(w, http.StatusConflict, "after_sales_claim_action_conflict")
	case errors.Is(err, meli.ErrClaimActionUnavailable):
		writeError(w, http.StatusConflict, "after_sales_claim_action_unavailable")
	case errors.Is(err, meli.ErrClaimActionRestricted):
		writeError(w, http.StatusForbidden, "after_sales_claim_action_restricted")
	case errors.Is(err, meli.ErrClaimActionNotFound):
		writeError(w, http.StatusNotFound, "after_sales_claim_action_not_found")
	case errors.Is(err, meli.ErrClaimActionsDisabled):
		writeError(w, http.StatusServiceUnavailable, "after_sales_disabled")
	case errors.Is(err, meli.ErrReplyUnknown):
		writeError(w, 409, "after_sales_unknown")
	case errors.Is(err, meli.ErrAfterSalesSyncDisabled):
		writeError(w, http.StatusServiceUnavailable, "after_sales_disabled")
	case errors.Is(err, meli.ErrReplyTranslationPending):
		writeError(w, http.StatusConflict, "after_sales_translation_pending")
	case errors.Is(err, meli.ErrAfterSalesCursorExpired):
		writeError(w, http.StatusConflict, "after_sales_cursor_expired")
	case errors.Is(err, meli.ErrPackConversationBlocked):
		writeError(w, http.StatusConflict, "after_sales_conversation_blocked")
	case errors.Is(err, meli.ErrPackConversationUnverified):
		writeError(w, http.StatusConflict, "after_sales_conversation_unverified")
	case errors.Is(err, meli.ErrPackReplyTooLong):
		writeError(w, http.StatusConflict, "after_sales_reply_history_too_long")
	case errors.Is(err, meli.ErrAfterSalesHistoryChanged):
		writeError(w, http.StatusConflict, "after_sales_history_changed")
	case errors.Is(err, meli.ErrInvalidAfterSalesFilter):
		writeError(w, http.StatusBadRequest, "after_sales_invalid")
	case errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrStoreNotFound), errors.Is(err, notifications.ErrScope):
		writeError(w, http.StatusNotFound, "after_sales_scope")
	case errors.Is(err, meli.ErrReauthorizationRequired), errors.Is(err, meli.ErrRefreshUnknown), errors.Is(err, meli.ListingPlatformError(http.StatusForbidden)), errors.Is(err, meli.ListingPlatformError(http.StatusUnauthorized)):
		writeError(w, http.StatusConflict, "after_sales_platform_access")
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", limited.RetryAfter())
		writeError(w, http.StatusTooManyRequests, "after_sales_limited")
	default:
		writeError(w, http.StatusServiceUnavailable, "after_sales_incomplete")
	}
}

// storeAction is a reusable ownership/status gate for store-scoped operations.
// The platform Access Token never leaves Go, including on a successful check.
func (a storeAPI) storeAction(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v1/stores/information" {
		a.storeInformation(w, r)
		return
	}
	if store, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/information/refresh"); ok && store != "" && !strings.Contains(store, "/") {
		a.refreshStoreInformation(w, r, store)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales/claim-evidence" || r.URL.Path == "/api/v1/stores/after-sales/discover-unread" || r.URL.Path == "/api/v1/stores/after-sales/resolve-order" || r.URL.Path == "/api/v1/stores/after-sales/recheck" || r.URL.Path == "/api/v1/stores/after-sales/reply" || r.URL.Path == "/api/v1/stores/after-sales/refresh" || r.URL.Path == "/api/v1/stores/after-sales/open" || r.URL.Path == "/api/v1/stores/after-sales/claim-messages" ||
		r.URL.Path == "/api/v1/stores/after-sales/claim-actions/options" || r.URL.Path == "/api/v1/stores/after-sales/claim-actions" || r.URL.Path == "/api/v1/stores/after-sales/claim-actions/recheck" || r.URL.Path == "/api/v1/stores/after-sales/claim-actions/recover" {
		a.refreshAfterSales(w, r)
		return
	}
	if r.URL.Path == "/api/v1/stores/after-sales" {
		a.afterSales(w, r)
		return
	}
	if r.URL.Path == "/api/v1/stores/listing-sync-tasks" {
		owner, ok := a.requireOwner(w, r)
		if ok {
			a.listingSyncTasks(w, r, owner)
		}
		return
	}
	// Explicit read-only performance/capacity; no polling or listing mutation.
	performancePath := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/")
	if len(performancePath) == 2 && performancePath[0] != "" && performancePath[1] == "performance" {
		a.storePerformance(w, r, performancePath[0])
		return
	}
	// Orders stay isolated from listing sync and desktop diagnostics.
	orderPath := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/")
	if len(orderPath) == 3 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] == "billing-preview" {
		a.orderBillingPreview(w, r, orderPath[0])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && orderPath[3] == "expected-profit" {
		a.orderExpectedProfit(w, r, orderPath[0], orderPath[2])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && orderPath[3] == "order-profit" {
		a.orderProfit(w, r, orderPath[0], orderPath[2])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && orderPath[3] == "billing-cache" {
		a.orderBillingCache(w, r, orderPath[0], orderPath[2])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && (orderPath[3] == "sla" || orderPath[3] == "shipment") {
		a.orderLogistics(w, r, orderPath[0], orderPath[2], orderPath[3])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && orderPath[3] == "refresh" {
		a.orderRefresh(w, r, orderPath[0], orderPath[2])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && orderPath[3] == "image-refresh" {
		a.orderImageRefresh(w, r, orderPath[0], orderPath[2])
		return
	}
	if len(orderPath) == 4 && orderPath[0] != "" && orderPath[1] == "orders" && orderPath[2] != "" && orderPath[3] == "purchase" {
		a.orderPurchase(w, r, orderPath[0], orderPath[2])
		return
	}
	if len(orderPath) >= 2 && len(orderPath) <= 3 && orderPath[0] != "" && orderPath[1] == "orders" {
		tail := ""
		if len(orderPath) == 3 {
			tail = orderPath[2]
		}
		a.orders(w, r, orderPath[0], tail)
		return
	}
	listingSyncParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/")
	if len(listingSyncParts) == 3 && listingSyncParts[0] != "" &&
		listingSyncParts[1] == "published-listings" && listingSyncParts[2] == "sync" {
		owner, ok := a.requireOwner(w, r)
		if ok {
			a.publishedListingSync(w, r, owner, listingSyncParts[0])
		}
		return
	}
	if len(listingSyncParts) == 4 && listingSyncParts[1] == "published-listings" && (listingSyncParts[3] == "action" || listingSyncParts[3] == "picture") {
		owner, ok := a.requireOwner(w, r)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		var in meli.ListingAction
		limit := int64(256 << 10)
		upload := listingSyncParts[3] == "picture"
		if upload {
			limit = 8 << 20
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || upload != (in.Kind == "upload") {
			writeError(w, 400, "invalid listing action")
			return
		}
		writeJSON(w, 200, a.service.ApplyListingAction(r.Context(), owner, listingSyncParts[0], listingSyncParts[2], in))
		return
	}
	priceAutomationParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/")
	if len(priceAutomationParts) == 4 && priceAutomationParts[0] != "" &&
		priceAutomationParts[1] == "published-listings" && priceAutomationParts[2] != "" &&
		priceAutomationParts[3] == "price-automation" {
		owner, ok := a.requireOwner(w, r)
		if ok {
			a.publishedListingPriceAutomation(w, r, owner, priceAutomationParts[0], priceAutomationParts[2])
		}
		return
	}
	draftParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/")
	if len(draftParts) == 4 && draftParts[0] != "" && draftParts[1] == "published-listings" && draftParts[2] != "" && draftParts[3] == "import-draft" {
		if owner, ok := a.requireOwner(w, r); ok {
			a.importPublishedListingDraft(w, r, owner, draftParts[0], draftParts[2])
		}
		return
	}
	descriptionParts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/")
	if len(descriptionParts) == 4 && descriptionParts[0] != "" && descriptionParts[1] == "published-listings" &&
		descriptionParts[2] != "" && descriptionParts[3] == "description" {
		owner, ok := a.requireOwner(w, r)
		if ok {
			a.publishedDescription(w, r, owner, descriptionParts[0], descriptionParts[2])
		}
		return
	}
	if store, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/published-listings"); ok && !strings.Contains(store, "/") {
		authStart := time.Now()
		owner, ok := a.requireOwner(w, r)
		if ok {
			a.publishedListings(w, r, owner, store, authStart)
		}
		return
	}
	if store, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/category-attributes"); ok && store != "" && !strings.Contains(store, "/") {
		owner, allowed := a.requireOwner(w, r)
		if allowed {
			a.categoryRules(w, r, owner, store)
		}
		return
	}
	if storeID, matched := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/marketplaces/sync"); matched && storeID != "" && !strings.Contains(storeID, "/") {
		a.syncStoreMarketplaces(w, r, storeID)
		return
	}
	if storeID, matched := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/operating-mode/ensure"); matched && storeID != "" && !strings.Contains(storeID, "/") {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		owner, ok := a.requireOwner(w, r)
		if !ok {
			return
		}
		status, err := a.service.EnsureStoreMode(r.Context(), owner, storeID)
		switch {
		case errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "store not found")
		case errors.Is(err, meli.ErrReauthorizationRequired):
			writeError(w, http.StatusForbidden, "store needs reauthorization")
		case errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrCBTProbeStale):
			writeError(w, http.StatusConflict, "store mode scope changed")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "store mode verification unavailable")
		default:
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]string{"status": status})
		}
		return
	}
	if storeID, matched := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/publication-mode/probe"); matched && storeID != "" && !strings.Contains(storeID, "/") {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		owner, ok := a.requireOwner(w, r)
		if !ok {
			return
		}
		evidence, err := a.service.ProbePublicationMode(r.Context(), owner, storeID)
		switch {
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			writeError(w, http.StatusConflict, "store_operations_paused")
		case errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "store not found")
		case errors.Is(err, meli.ErrSiteNotAuthorized):
			writeError(w, http.StatusConflict, "CBT sites are not yet verified")
		case errors.Is(err, meli.ErrReauthorizationRequired):
			writeError(w, http.StatusForbidden, "store needs reauthorization")
		case errors.Is(err, meli.ErrRefreshUnknown):
			writeError(w, http.StatusConflict, "OAuth refresh outcome unknown")
		case errors.Is(err, meli.ErrRefreshBusy):
			writeError(w, http.StatusServiceUnavailable, "store token refresh in progress")
		case errors.Is(err, meli.ErrCBTProbeCooldown):
			w.Header().Set("Retry-After", "10")
			writeError(w, http.StatusTooManyRequests, "CBT account probe recently checked; retry later")
		case errors.Is(err, meli.ErrCBTMarketplaceAdditions):
			writeError(w, http.StatusConflict, "marketplace_additions_pending")
		case errors.Is(err, meli.ErrCBTProbeStale):
			writeError(w, http.StatusConflict, "CBT probe superseded by changed authorization or newer evidence; refresh the store list")
		case err != nil:
			// Errors contain only stage labels and HTTP status, never IDs,
			// auth headers, response bodies, or credential material.
			log.Printf("CBT C0 account probe failed: %v", err)
			writeError(w, http.StatusBadGateway, "CBT account probe unavailable; no mode was changed")
		default:
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, evidence)
		}
		return
	}
	if storeID, matched := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/stores/"), "/display-name"); matched && storeID != "" && !strings.Contains(storeID, "/") {
		a.displayName(w, r, storeID)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	part := strings.TrimPrefix(r.URL.Path, "/api/v1/stores/")
	pieces := strings.Split(part, "/")
	if len(pieces) != 2 || (pieces[1] != "disconnect" && pieces[1] != "unbind" && pieces[1] != "connection-check") {
		writeError(w, http.StatusNotFound, "store not found")
		return
	}
	id := pieces[0]
	if strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "store not found")
		return
	}
	if pieces[1] == "connection-check" {
		authorized, err := a.service.RequireStoreConnection(r.Context(), owner, id)
		switch {
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			writeError(w, http.StatusConflict, "store_operations_paused")
		case errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "store not found")
		case errors.Is(err, meli.ErrReauthorizationRequired):
			writeError(w, http.StatusForbidden, "store needs reauthorization")
		case errors.Is(err, meli.ErrRefreshUnknown):
			writeError(w, http.StatusConflict, "refresh outcome unknown; reauthorize or check on Mercado Libre")
		case errors.Is(err, meli.ErrRefreshBusy):
			writeError(w, http.StatusServiceUnavailable, "store token refresh in progress")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "store authorization unavailable")
		default:
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, map[string]any{
				"status": "connected", "seller_id": authorized.SellerID,
				"marketplaces_verified": authorized.Verified,
			})
		}
		return
	}
	if pieces[1] == "unbind" {
		var body struct {
			Confirm   bool      `json:"confirm"`
			UpdatedAt time.Time `json:"updated_at"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF || !body.Confirm || body.UpdatedAt.IsZero() {
			writeError(w, http.StatusBadRequest, "explicit confirmation and store version required")
			return
		}
		switch err := a.service.Unbind(r.Context(), owner, id, body.UpdatedAt); {
		case errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "store not found")
		case errors.Is(err, meli.ErrBindingChanged):
			writeError(w, http.StatusConflict, "store binding changed or busy")
		case err != nil:
			writeError(w, http.StatusServiceUnavailable, "could not unbind store")
		default:
			writeJSON(w, http.StatusOK, map[string]string{"status": "unbound"})
		}
		return
	}
	err := a.service.Disconnect(r.Context(), owner, id)
	if errors.Is(err, meli.ErrStoreNotFound) {
		writeError(w, http.StatusNotFound, "store not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not disconnect store")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"status": "disconnected"})
}

// The callback is intentionally public. Its high-entropy, single-use state
// binds it to the authenticated owner who initiated the flow.
func (a storeAPI) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if a.service == nil {
		http.Error(w, "OAuth not configured", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	if len(q["state"]) != 1 || len(q["code"]) > 1 || len(q["error"]) > 1 || len(q.Get("code")) > 4096 {
		http.Error(w, "invalid authorization callback", http.StatusBadRequest)
		return
	}
	_, err := a.service.Complete(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, meli.ErrSellerOwned) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte("<!doctype html><html lang='zh'><meta charset='utf-8'><title>授权未完成</title><h2>店铺已绑定其他 UNA 账号</h2><p>请先通过原账号解除绑定，再重新授权。断开连接不会解除绑定。如无解绑入口，请联系管理员。</p></html>"))
			return

		}
		// Never put the provider's error text, access token, code or state in HTML.
		w.WriteHeader(status)
		_, _ = w.Write([]byte("<!doctype html><html lang='zh'><meta charset='utf-8'><title>授权未完成</title><h2>授权未完成</h2><p>请关闭此页面，在 Una Seller 店铺管理中重新授权。</p></html>"))
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("<!doctype html><html lang='zh'><meta charset='utf-8'><title>授权成功</title><h2>美客多店铺授权成功</h2><p>系统已尝试自动识别刊登类型。可以关闭此页面，返回 Una Seller 刷新店铺；如尚未确认，可手动核实。</p></html>"))
}

func (a storeAPI) publishedListings(w http.ResponseWriter, r *http.Request, owner, store string, authStart time.Time) {
	readStart := time.Now()
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		writeJSON(w, http.StatusGone, map[string]string{
			"error": "the legacy listing sync endpoint has been retired; update the client and use the server-side listing task",
			"code":  "listing_sync_legacy_retired",
		})
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{
			"error": "method not allowed",
			"code":  "listing_method",
		})
		return
	}

	query, parseErr := url.ParseQuery(r.URL.RawQuery)
	if parseErr != nil || len(query["q"]) > 1 {
		writeListingError(w, http.StatusBadRequest, "listing_search_invalid", "invalid listing search")
		return
	}
	scope := meli.ListingScope{Site: query.Get("site"), Logistic: query.Get("logistic_type")}
	if scope.Site == "" {
		scope.Site = "CBT"
	}
	offset := 0
	if query.Has("offset") {
		value, err := strconv.Atoi(query.Get("offset"))
		if err != nil || value < 0 || value > 100000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "invalid listing page offset",
				"code":  "listing_offset",
			})
			return
		}
		offset = value
	}

	page, err := a.service.SearchPublished(r.Context(), owner, store, scope, offset, query.Get("q"), query.Get("include_total") == "1")
	if err == nil {
		a.attachPublishedCategoryBreadcrumbs(&page)
		setStoreReadTiming(w, authStart, readStart)
		writeJSON(w, http.StatusOK, page)
		return
	}
	if contextErr := r.Context().Err(); contextErr != nil {
		err = contextErr
	}
	status, code, message := http.StatusBadGateway, "listing_unavailable", "published listings unavailable"
	switch {
	case errors.Is(err, meli.ErrListingSearchInvalid):
		status, code, message = http.StatusBadRequest, "listing_search_invalid", "invalid listing search"
	case errors.Is(err, meli.ErrStoreOperationsPaused):
		status, code, message = http.StatusConflict, "store_operations_paused", "store operations paused"
	case errors.Is(err, context.Canceled):
		status, code, message = http.StatusRequestTimeout, "listing_canceled", "listing read canceled"
	case errors.Is(err, context.DeadlineExceeded):
		status, code, message = http.StatusGatewayTimeout, "listing_timeout", "listing read timed out"
	case errors.Is(err, meli.ErrStoreNotFound):
		status, code, message = http.StatusNotFound, "listing_store_missing", "store not found"
	case errors.Is(err, meli.ErrSiteNotAuthorized):
		status, code, message = http.StatusForbidden, "listing_site_unverified", "marketplace site is not verified"
	case errors.Is(err, meli.ErrReauthorizationRequired):
		status, code, message = http.StatusForbidden, "listing_reauthorization", "store needs reauthorization"
	case errors.Is(err, meli.ErrListingAuthorizationChanged):
		status, code, message = http.StatusConflict, "listing_auth_changed", "store authorization changed during listing read"
	}
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

func writeListingError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

func (a storeAPI) publishedListingSync(w http.ResponseWriter, r *http.Request, owner, store string) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.service.ListingTasksEnabled() {
		writeError(w, http.StatusServiceUnavailable, "background listing sync is not enabled")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	query := r.URL.Query()
	// No site scope means one explicit all-site initialization run. It fans
	// out only across the store's verified marketplace mappings.
	hasSite, hasLogistic := query.Has("site"), query.Has("logistic_type")
	if !hasSite && !hasLogistic {
		if query.Has("restart") || query.Has("retry_review") || query.Has("skip_invalid") {
			writeError(w, http.StatusBadRequest, "site scope is required for a child task action")
			return
		}
		if r.Method == http.MethodGet {
			status, err := a.service.GetListingInitializationStatus(r.Context(), owner, store)
			switch {
			case err == nil:
				writeJSON(w, http.StatusOK, status)
			case errors.Is(err, meli.ErrListingInitializationNotFound):
				writeError(w, http.StatusNotFound, "listing initialization not found")
			case errors.Is(err, meli.ErrStoreNotFound):
				writeError(w, http.StatusNotFound, "store not found")
			case errors.Is(err, meli.ErrSiteNotAuthorized):
				writeListingError(w, http.StatusForbidden, "listing_site_unverified", "store marketplaces are not verified")
			case errors.Is(err, meli.ErrListingAuthorizationChanged):
				writeListingError(w, http.StatusConflict, "listing_scope_changed", "店铺站点或卖家映射已变化，请刷新后按新站点继续同步")
			case errors.Is(err, meli.ErrReauthorizationRequired):
				writeListingError(w, http.StatusConflict, "listing_reauthorization", "store needs reauthorization")
			case errors.Is(err, meli.ErrRefreshUnknown):
				writeListingError(w, http.StatusConflict, "listing_refresh_unknown", "store token refresh outcome is unknown; reauthorize or check the store connection")
			default:
				writeError(w, http.StatusInternalServerError, "listing initialization status unavailable")
			}
			return
		}
		start := a.service.StartListingInitialization
		if query.Has("resume") {
			if query.Get("resume") != "1" {
				writeError(w, http.StatusBadRequest, "invalid resume flag")
				return
			}
			start = a.service.ResumeListingInitialization
		}
		runID, err := start(r.Context(), owner, store)
		switch {
		case err == nil:
			state := "queued"
			if current, statusErr := a.service.GetListingInitializationStatus(r.Context(), owner, store); statusErr == nil {
				state = current.State
			}
			writeJSON(w, http.StatusAccepted, map[string]string{"run_id": runID, "state": state})
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			writeListingError(w, http.StatusConflict, "store_operations_paused", "store operations paused")
		case errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "store not found")
		case errors.Is(err, meli.ErrSiteNotAuthorized):
			writeListingError(w, http.StatusForbidden, "listing_site_unverified", "store marketplaces are not verified")
		case errors.Is(err, meli.ErrListingAuthorizationChanged):
			writeListingError(w, http.StatusConflict, "listing_scope_changed", "店铺站点或卖家映射已变化，请刷新后按新站点继续同步")
		case errors.Is(err, meli.ErrReauthorizationRequired):
			writeListingError(w, http.StatusConflict, "listing_reauthorization", "store needs reauthorization")
		case errors.Is(err, meli.ErrRefreshUnknown):
			writeListingError(w, http.StatusConflict, "listing_refresh_unknown", "store token refresh outcome is unknown; reauthorize or check the store connection")
		default:
			writeError(w, http.StatusServiceUnavailable, "all-site listing initialization could not be started")
		}
		return
	}
	if !hasSite || query.Get("site") == "" ||
		(query.Get("site") == "CBT" && hasLogistic && query.Get("logistic_type") != "") ||
		(query.Get("site") != "CBT" && (!hasLogistic || query.Get("logistic_type") == "")) {
		writeError(w, http.StatusBadRequest, "a complete site/logistic scope is required")
		return
	}
	scope := meli.ListingScope{Site: query.Get("site"), Logistic: query.Get("logistic_type")}
	if r.Method == http.MethodGet {
		status, err := a.service.GetListingTaskStatus(r.Context(), owner, store, scope)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, status)
		case errors.Is(err, meli.ErrListingTaskNotFound):
			writeListingError(w, http.StatusNotFound, "listing_task_not_found", "listing sync task not found")
		case errors.Is(err, meli.ErrStoreNotFound):
			writeError(w, http.StatusNotFound, "store not found")
		case errors.Is(err, meli.ErrSiteNotAuthorized):
			writeListingError(w, http.StatusForbidden, "listing_site_unverified", "marketplace site is not verified")
		default:
			writeError(w, http.StatusInternalServerError, "listing sync status unavailable")
		}
		return
	}
	if query.Has("restart") {
		if query.Get("restart") != "1" || query.Has("skip_invalid") || query.Has("retry_review") || r.Method != http.MethodPost {
			writeError(w, http.StatusBadRequest, "invalid listing sync restart")
			return
		}
		id, err := a.service.RestartListingTask(r.Context(), owner, store, scope)
		if err != nil {
			if errors.Is(err, meli.ErrStoreOperationsPaused) {
				writeListingError(w, http.StatusConflict, "store_operations_paused", "store operations paused")
			} else if errors.Is(err, meli.ErrListingTaskNotFound) {
				writeListingError(w, http.StatusNotFound, "listing_task_not_found", "listing sync task not found")
			} else if errors.Is(err, meli.ErrListingReviewChanged) {
				writeError(w, http.StatusConflict, "listing task cannot be restarted before review")
			} else if errors.Is(err, meli.ErrListingAuthorizationChanged) {
				writeError(w, http.StatusConflict, "store authorization changed")
			} else {
				writeError(w, http.StatusServiceUnavailable, "listing sync task could not be restarted")
			}
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"task_id": id, "state": "queued"})
		return
	}
	if query.Has("retry_review") {
		if query.Get("retry_review") != "1" || query.Has("skip_invalid") || r.Method != http.MethodPost {
			writeError(w, http.StatusBadRequest, "invalid listing review retry")
			return
		}
		var body struct {
			ListingID string `json:"listing_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil || body.ListingID == "" {
			writeError(w, http.StatusBadRequest, "invalid listing review retry")
			return
		}
		if err := a.service.RetryListingTaskReview(r.Context(), owner, store, scope, body.ListingID); err != nil {
			switch {
			case errors.Is(err, meli.ErrStoreOperationsPaused):
				writeListingError(w, http.StatusConflict, "store_operations_paused", "store operations paused")
			case errors.Is(err, meli.ErrListingReviewChanged):
				writeError(w, http.StatusConflict, "listing review changed or is no longer pending")
			case errors.Is(err, meli.ErrListingTaskNotFound):
				writeListingError(w, http.StatusNotFound, "listing_task_not_found", "listing sync task not found")
			case errors.Is(err, meli.ErrStoreNotFound):
				writeError(w, http.StatusNotFound, "store not found")
			case errors.Is(err, meli.ErrSiteNotAuthorized):
				writeError(w, http.StatusForbidden, "marketplace site is not verified")
			case errors.Is(err, meli.ErrListingAuthorizationChanged):
				writeError(w, http.StatusConflict, "store authorization changed")
			default:
				writeError(w, http.StatusInternalServerError, "listing review could not be retried")
			}
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"state": "queued"})
		return
	}
	if query.Has("skip_invalid") {
		if query.Get("skip_invalid") != "1" || query.Has("retry_review") {
			writeError(w, http.StatusBadRequest, "invalid listing review confirmation")
			return
		}
		var body struct {
			ListingID string `json:"listing_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&body); err != nil || body.ListingID == "" {
			writeError(w, http.StatusBadRequest, "invalid listing review confirmation")
			return
		}
		if err := a.service.SkipListingTaskItem(r.Context(), owner, store, scope, body.ListingID); err != nil {
			if errors.Is(err, meli.ErrStoreOperationsPaused) {
				writeListingError(w, http.StatusConflict, "store_operations_paused", "store operations paused")
			} else if errors.Is(err, meli.ErrListingTaskNotFound) {
				writeListingError(w, http.StatusNotFound, "listing_task_not_found", "listing sync task not found")
			} else if errors.Is(err, meli.ErrListingReviewChanged) {
				writeError(w, http.StatusConflict, "listing review changed or cannot be skipped")
			} else if errors.Is(err, meli.ErrStoreNotFound) {
				writeError(w, http.StatusNotFound, "store not found")
			} else {
				writeError(w, http.StatusInternalServerError, "listing review could not be confirmed")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"state": "queued"})
		return
	}
	// New full scans are store-wide only. A site-scoped POST is reserved
	// for explicit restart/review actions on an existing child task.
	writeError(w, http.StatusBadRequest, "start full initialization without a site scope")

}

func (a storeAPI) listingSyncTasks(w http.ResponseWriter, r *http.Request, owner string) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !a.service.ListingTasksEnabled() {
		writeJSON(w, http.StatusOK, map[string]any{"items": []meli.ListingTaskStatus{}})
		return
	}
	items, err := a.service.ListListingTaskStatuses(r.Context(), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "listing sync tasks unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
