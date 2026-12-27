package httpapi

import (
	"encoding/json"
	"github.com/Fan6512/una-seller/backend/internal/collections"
	"slices"
)

type aiGroupCopyTarget struct {
	Step            string `json:"step"`
	SourceProductID string `json:"source_product_id,omitempty"`
}

// The UI may choose a set of already-persisted candidates, never send titles
// or descriptions to this operation. Reuse the existing group CAS to commit
// only after every target is checked against the current active-member facts.
func validGroupAdoptionBatch(targets []aiGroupCopyTarget) bool {
	if len(targets) < 2 || len(targets) > 7 {
		return false
	}
	seen := make(map[aiGroupCopyTarget]bool, len(targets))
	for _, t := range targets {
		if seen[t] || !(aiGroupCopyRequest{Operation: "adopt", Step: t.Step, Revision: 1, SourceProductID: t.SourceProductID}).valid() {
			return false
		}
		seen[t] = true
	}
	return true
}

func (c *aiGroupCopyCandidates) adoptBatch(targets []aiGroupCopyTarget, members []collections.ProductGroupSourceInput) bool {
	if !validGroupAdoptionBatch(targets) {
		return false
	}
	for _, t := range targets {
		switch t.Step {
		case "titles":
			if !slices.ContainsFunc(members, func(m collections.ProductGroupSourceInput) bool { return m.ID == t.SourceProductID }) {
				return false
			}
			v, ok := c.Titles[t.SourceProductID]
			if !ok || v.Adopted {
				return false
			}
		case "english":
			if c.English == nil || c.English.Adopted {
				return false
			}
		case "translate":
			if c.Translation == nil || c.Translation.Adopted || c.englishDigest() == "" || c.Translation.SourceDigest != c.englishDigest() {
				return false
			}
		}
	}
	// Prevalidation above makes apply infallible. One failed member never
	// leaves another marked adopted, even in the in-memory candidate.
	for _, t := range targets {
		c.apply(aiGroupCopyRequest{Operation: "adopt", Step: t.Step, SourceProductID: t.SourceProductID}, "")
	}
	return true
}

// encoding/json folds Unicode case aliases (including long s) into struct
// keys. A batch is a multi-item adoption, so accept only the exact documented
// envelope and target keys, beyond strictAICopyJSON's duplicate checks.
func exactGroupBatchKeys(raw []byte) bool {
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return false
	}
	for key := range body {
		switch key {
		case "operation", "step", "expected_revision", "targets":
		default:
			return false
		}
	}
	var targets []map[string]json.RawMessage
	if json.Unmarshal(body["targets"], &targets) != nil {
		return false
	}
	for _, target := range targets {
		for key := range target {
			switch key {
			case "step", "source_product_id":
			default:
				return false
			}
		}
	}
	return true
}
