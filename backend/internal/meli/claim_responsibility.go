package meli

import (
	"encoding/json"
	"net/http"
	"time"
)

// Only minimal, non-text metadata from the optional claim detail is retained.
type claimResponsibility struct {
	sellerRole, otherRole                                 string
	sellerRoleCount, otherRoleCount                       int
	actionsKnown, mandatory, mandatoryDateIncomplete      bool
	responsible, rawResponsible, detailDueState, evidence string
	detailDue                                             *time.Time
	httpStatus                                            int

	mandatoryDates []time.Time // transient; only the earliest resource deadline is persisted
}

func (c claimResponsibility) dueState() string {
	if c.detailDueState == "" {
		return "unavailable"
	}
	return c.detailDueState
}

func (c claimResponsibility) evidenceState() string {
	if c.evidence == "" {
		return "unknown"
	}
	return c.evidence
}

func applyClaimDetail(n *marketplaceStatusNotice, raw json.RawMessage, status int, err error) {
	c := &n.claim
	c.httpStatus = status
	c.evidence = "incomplete"
	if err != nil || (status != http.StatusOK && status != http.StatusPartialContent) {
		return
	}
	var detail struct {
		Responsible json.RawMessage `json:"action_responsible"`
		DueDate     json.RawMessage `json:"due_date"`
	}
	if json.Unmarshal(raw, &detail) != nil {
		return
	}
	var responsible string
	if json.Unmarshal(detail.Responsible, &responsible) == nil {
		switch responsible {
		case "seller", "buyer", "mediator":
			c.rawResponsible, c.responsible = responsible, responsible
		case "respondent", "complainant":
			c.rawResponsible = responsible
			if responsible == c.sellerRole && c.sellerRoleCount == 1 {
				c.responsible = "seller"
			} else if responsible == c.otherRole && c.otherRoleCount == 1 {
				c.responsible = "buyer"
			}
		}
	}
	switch {
	case len(detail.DueDate) == 0:
		c.detailDueState = "missing"
	case string(detail.DueDate) == "null":
		c.detailDueState = "null"
	default:
		var due string
		c.detailDueState = "invalid"
		if json.Unmarshal(detail.DueDate, &due) == nil {
			if due == "" {
				c.detailDueState = "null"
			} else if parsed, err := time.Parse(time.RFC3339, due); err == nil {
				c.detailDue, c.detailDueState = &parsed, "valid"
			}
		}
	}
	// A positive resource obligation always survives missing detail or a
	// conflicting counterparty. A detail-only deadline is used only for seller.
	if c.mandatory && (c.responsible == "buyer" || c.responsible == "mediator") {
		c.evidence = "conflict"
		return
	}
	// Detail describes one deadline, not necessarily the earliest action.
	// Compare it against all valid seller mandatory dates, never optional
	// actions. If some mandatory dates are unknown, a mismatch is inconclusive.
	if c.responsible == "seller" && c.detailDue != nil && len(c.mandatoryDates) > 0 {
		matches := false
		for _, due := range c.mandatoryDates {
			if due.Equal(*c.detailDue) {
				matches = true
				break
			}
		}
		if !matches {
			if c.actionsKnown && !c.mandatoryDateIncomplete {
				c.evidence = "conflict"
			}
			return
		}
	}
	// Both 200 and 206 can provide complete operational fields. The
	// HTTP status is retained separately; missing or invalid fields,
	// not a partial status by itself, prevent verification.
	if c.actionsKnown && !c.mandatoryDateIncomplete &&
		c.responsible != "" && c.detailDueState != "invalid" && c.detailDueState != "missing" &&
		(c.responsible != "seller" || c.detailDue != nil) {
		c.evidence = "verified"
	}
}

// The timestamp binds new evidence to the legacy projection observation:
// an old binary can still update the old fields after an additive migration,
// but that must not make stale responsibility metadata look current.
const claimEvidenceCurrentSQL = "(n.claim_evidence_checked_at IS NOT NULL AND n.claim_evidence_checked_at=n.checked_at)"
const claimPendingSQL = "(n.status='opened' AND (n.due_at IS NOT NULL OR (" + claimEvidenceCurrentSQL + " AND (n.seller_mandatory OR n.action_responsible='seller'))))"
const claimUncertainSQL = "(n.status<>'closed' AND (n.status<>'opened' OR NOT " + claimEvidenceCurrentSQL + " OR n.claim_evidence<>'verified'))"
const claimDueSQL = "(CASE WHEN " + claimPendingSQL + " THEN COALESCE(n.due_at,CASE WHEN " + claimEvidenceCurrentSQL + " AND n.action_responsible='seller' THEN n.detail_due_at END) END)"
