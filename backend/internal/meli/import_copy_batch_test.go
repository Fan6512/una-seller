package meli

import (
	"errors"
	"testing"
)

func TestNormalizeCopyBatchSelections(t *testing.T) {
	mx := copyBatchSelection{"11111111-1111-4111-8111-111111111111", "MLM", "remote", "MLM123"}
	br := copyBatchSelection{mx.StoreID, "MLB", "remote", "MLB123"}
	normalized, digest, err := normalizeCopyBatchSelections([]copyBatchSelection{mx, br, mx})
	if err != nil || len(normalized) != 2 || normalized[0] != br || normalized[1] != mx || len(digest) != 64 {
		t.Fatalf("normalization: %v %q %v", normalized, digest, err)
	}
	_, replay, err := normalizeCopyBatchSelections([]copyBatchSelection{br, mx})
	if err != nil || digest != replay {
		t.Fatal("reordered exact set must replay")
	}
	changed := mx
	changed.Logistic = "fulfillment"
	_, different, err := normalizeCopyBatchSelections([]copyBatchSelection{br, changed})
	if err != nil || different == digest {
		t.Fatal("different scope must not replay")
	}
	invalid := []copyBatchSelection{
		{"bad", "MLM", "remote", "MLM123"},
		{mx.StoreID, "MLM", "remote", "MLB123"},
		{mx.StoreID, "CBT", "remote", "CBT123"},
		{mx.StoreID, "MLM", "", "MLM123"},
		{mx.StoreID, "MLM", " remote", "MLM123"},
	}
	for _, row := range invalid {
		if _, _, err := normalizeCopyBatchSelections([]copyBatchSelection{row}); !errors.Is(err, errCopyBatchSelection) {
			t.Fatalf("accepted invalid row: %v", row)
		}
	}
	if _, _, err := normalizeCopyBatchSelections(nil); !errors.Is(err, errCopyBatchSelection) {
		t.Fatal("accepted empty batch")
	}
	tooMany := make([]copyBatchSelection, maxCopyBatchSelections+1)
	for i := range tooMany {
		tooMany[i] = mx
	}
	if _, _, err := normalizeCopyBatchSelections(tooMany); !errors.Is(err, errCopyBatchSelection) {
		t.Fatal("accepted oversized raw batch")
	}
}

func TestCopyBatchVerifiedKey(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const other = "22222222-2222-4222-8222-222222222222"
	keyFor := func(owner, merchant, model, id string) (ImportSourceKey, error) {
		candidate := importProductCandidate{Source: ImportSource{Key: ImportSourceKey{Owner: owner, Merchant: merchant, Model: model, ID: id}}}
		return copyBatchVerifiedKey(candidate, owner, merchant)
	}
	family, err := keyFor(owner, "123", "up", "456")
	if err != nil {
		t.Fatal(err)
	}
	same, err := keyFor(owner, "123", "up", "456")
	if err != nil || family != same {
		t.Fatal("same verified Family must group")
	}
	for _, parts := range [][4]string{
		{other, "123", "up", "456"},
		{owner, "124", "up", "456"},
		{owner, "123", "up", "457"},
		{owner, "123", "legacy", "CBT456"},
	} {
		key, err := keyFor(parts[0], parts[1], parts[2], parts[3])
		if err != nil || key == family {
			t.Fatalf("wrong grouping: %v %v", key, err)
		}
	}
	for _, parts := range [][2]string{{"up", "CBT456"}, {"legacy", "MLM456"}, {"legacy", "456"}, {"unknown", "456"}} {
		if _, err := keyFor(owner, "123", parts[0], parts[1]); !errors.Is(err, ErrImportConversionReview) {
			t.Fatalf("accepted invalid source key: %v", parts)
		}
	}
	candidate := importProductCandidate{Source: ImportSource{Key: family}}
	if _, err := copyBatchVerifiedKey(candidate, other, "123"); !errors.Is(err, ErrListingIdentity) {
		t.Fatal("accepted wrong owner")
	}
	if _, err := copyBatchVerifiedKey(candidate, owner, "124"); !errors.Is(err, ErrListingIdentity) {
		t.Fatal("accepted wrong merchant")
	}
}
