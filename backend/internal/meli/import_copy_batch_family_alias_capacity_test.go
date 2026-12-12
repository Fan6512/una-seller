package meli

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestWB06D35CFamilyProofAggregateAliasLimitMatchesCompleteReader(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	rows := func(member, site string, start, count int) []importUPMapping {
		out := make([]importUPMapping, count)
		for i := range out {
			id := start + i
			out[i] = copyBatchProofTestMapping(member, fmt.Sprintf("CBT%d", id), fmt.Sprintf("%s%d", site, id))
		}
		return out
	}
	members := []string{"U1", "U2"}
	exactLimit := map[string][]importUPMapping{
		"U1": rows("U1", "MLM", 1000, 250),
		"U2": rows("U2", "MLB", 2000, 250),
	}
	proof, err := copyBatchFamilyProofFromMappings(owner, "100", "500", members, exactLimit, time.Now())
	if err != nil || validateCopyBatchFamilyProof(proof) != nil {
		t.Fatalf("exact aggregate alias limit was rejected: err=%v", err)
	}
	overLimit := map[string][]importUPMapping{
		"U1": rows("U1", "MLM", 1000, 251),
		"U2": rows("U2", "MLB", 2000, 250),
	}
	if _, err := copyBatchFamilyProofFromMappings(owner, "100", "500", members, overLimit, time.Now()); !errors.Is(err, errCopyBatchFamilyAliasLimit) ||
		!errors.Is(err, ErrCopyBatchCapacityExceeded) {
		t.Fatalf("Family proof exceeding the complete reader's aggregate alias limit was accepted: %v", err)
	}
}
