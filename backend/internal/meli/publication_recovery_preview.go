package meli

import (
	"strings"
	"time"
)

// Server-side inputs only. A history row never grants approval or releases
// the product/store reservation. Only the readback/preflight step is planned.
type recoveryPreviewInput struct {
	owner, product string
	revision       int64
	record         PublicationRecord
	// Exact request with independently reconciled official absence evidence.
	absenceRequest                                 string
	retries                                        int
	idleStart, idleEnd, retryAfter, sharedCooldown time.Time
}
type recoveryTarget struct{ owner, product, store, site, logistic string }

func previewRecovery(now time.Time, batch []recoveryPreviewInput) []string {
	if len(batch) > 500 {
		return nil
	}
	result := make([]string, len(batch))
	counts := map[recoveryTarget]int{}
	requests := map[string]int{}
	key := func(x recoveryPreviewInput) recoveryTarget {
		r := x.record
		return recoveryTarget{x.owner, x.product, r.StoreID, r.Site, r.Logistic}
	}
	for _, x := range batch {
		counts[key(x)]++
		requests[x.record.RequestID]++
	}
	for i, x := range batch {
		r := x.record
		result[i] = "hold"
		if r.State == "success" {
			result[i] = "do_not_resend"
			continue
		}
		if counts[key(x)] != 1 || requests[r.RequestID] != 1 || x.owner == "" || x.product == "" || r.RequestID == "" || r.StoreID == "" || r.ParentSeller == "" || r.SiteSeller == "" || !r.ScopeCurrent || r.Revision != x.revision || x.revision <= 0 || r.Logistic != "remote" {
			continue
		}
		switch r.Site {
		case "MLA", "MLB", "MLC", "MLM", "MCO":
		default:
			continue
		}
		switch r.State {
		case "submitting":
			result[i] = "wait"
		case "pending_verify", "unknown":
			result[i] = "verify_only"
		case "confirmed_not_created":
			if x.retries >= 3 {
				result[i] = "retry_exhausted"
				continue
			}
			if x.absenceRequest == "" {
				result[i] = "new_approval_required"
				continue
			}
			if x.absenceRequest != r.RequestID || r.PlatformHTTPStatus != 429 && r.PlatformHTTPStatus != 500 || x.retries < 0 || r.CompletedAt == nil || r.CompletedAt.IsZero() || r.SubmittedAt.IsZero() || r.CompletedAt.Before(r.SubmittedAt) {
				continue
			}
			if x.idleStart.IsZero() || now.Before(x.idleStart) || !now.Before(x.idleEnd) || now.Before(x.retryAfter) || now.Before(x.sharedCooldown) || now.Before(r.CompletedAt.Add(time.Minute<<x.retries)) {
				result[i] = "wait"
				continue
			}
			result[i] = "preflight_requires_new_approval"
		}
	}
	return result
}

// A fresh #270 read can remove one blocker only. Neither a legacy item
// update nor a UP/Family net-proceeds mutation is enabled by this check.
func priceEditBlocker(item string, check ListingPriceAutomationResult, started, now time.Time) string {
	if item == "" || strings.TrimSpace(item) != item || item != check.ItemID || started.IsZero() || check.CheckedAt.Before(started) || check.CheckedAt.After(now) || now.Sub(started) > 9*time.Second {
		return "automation_unknown"
	}
	if check.State == "protected" {
		return "automation_protected"
	}
	if check.State != "inactive" || check.Automation != nil {
		return "automation_unknown"
	}
	return "update_contract_unverified"
}
