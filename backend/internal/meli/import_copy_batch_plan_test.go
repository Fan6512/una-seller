package meli

import (
	"reflect"
	"testing"
)

func TestCopyBatchPlanVerifiedGroupingAndBarriers(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const batch = "22222222-2222-4222-8222-222222222222"
	const store = "33333333-3333-4333-8333-333333333333"
	mx := copyBatchSelection{store, "MLM", "remote", "MLM11"}
	br := copyBatchSelection{store, "MLB", "remote", "MLB12"}
	old := copyBatchSelection{store, "MLM", "remote", "MLM90"}
	distinct := copyBatchSelection{store, "MLM", "remote", "MLM91"}
	other := copyBatchSelection{store, "MLM", "remote", "MLM92"}
	unknown := copyBatchSelection{store, "MLM", "remote", "MLM93"}
	up := func(merchant, family, root, member string, members ...string) *importIdentityCandidate {
		return &importIdentityCandidate{Key: ImportSourceKey{owner, merchant, "up", family}, Parent: root, Siteless: member, Members: members}
	}
	a := up("100", "500", "CBT1", "U1", "U1", "U2")
	b := up("100", "500", "CBT2", "U2", "U1", "U2")
	migrated := &importIdentityCandidate{
		Key: a.Key, Parent: "CBT90", MigratedFrom: "CBT90", Members: []string{"U1", "U2"},
		Migration: []importMigrationAnchor{{"10", "CBT1", "U1"}, {"20", "CBT2", "U2"}},
	}
	c := up("100", "600", "CBT3", "U3", "U3")
	d := up("101", "500", "CBT1", "U1", "U1")
	rows := []copyBatchSelection{mx, br, old, distinct, other, unknown}
	base := []copyBatchResolution{
		{Selection: mx, Merchant: "100", Identity: a},
		{Selection: br, Merchant: "100", Identity: b},
		{Selection: old, Merchant: "100", Identity: migrated},
		{Selection: distinct, Merchant: "100", Identity: c},
		{Selection: other, Merchant: "101", Identity: d},
	}
	check := func(t *testing.T, extra copyBatchResolution, want [3]bool) []copyBatchPlannedGroup {
		t.Helper()
		resolved := append(append([]copyBatchResolution(nil), base...), extra)
		groups, err := planCopyBatch(owner, batch, rows, resolved)
		if err != nil || len(groups) != 3 {
			t.Fatalf("groups=%+v err=%v", groups, err)
		}
		if groups[0].Representative != br || len(groups[0].Selections) != 3 || groups[0].Key.Source != a.Key ||
			groups[0].Key.Batch != batch || groups[1].Key.Source != c.Key || groups[2].Key.Source != d.Key {
			t.Fatalf("unstable plan: %+v", groups)
		}
		for i, group := range groups {
			if group.Blocked != want[i] || group.Blocked != (len(group.BlockReasons) > 0) {
				t.Fatalf("group %d: %+v want blocked=%v", i, group, want[i])
			}
		}
		return groups
	}
	t.Run("merchant wildcard", func(t *testing.T) {
		check(t, copyBatchResolution{Selection: unknown, Merchant: "100"}, [3]bool{true, true, false})
	})
	t.Run("unknown partition", func(t *testing.T) {
		check(t, copyBatchResolution{Selection: unknown}, [3]bool{true, true, true})
	})
	t.Run("complete finite overlap", func(t *testing.T) {
		check(t, copyBatchResolution{Selection: unknown, Merchant: "100", Overlap: &copyBatchFiniteOverlap{keys: []ImportSourceKey{a.Key}}}, [3]bool{true, false, false})
	})
	t.Run("malformed proof is wildcard", func(t *testing.T) {
		check(t, copyBatchResolution{Selection: unknown, Merchant: "100", Overlap: &copyBatchFiniteOverlap{keys: []ImportSourceKey{d.Key}}}, [3]bool{true, true, false})
	})
	t.Run("canonical representative and replay order", func(t *testing.T) {
		first := check(t, copyBatchResolution{Selection: unknown, Merchant: "999"}, [3]bool{})
		reordered := []copyBatchSelection{unknown, other, old, distinct, br, mx, mx}
		resolutions := []copyBatchResolution{{Selection: unknown, Merchant: "999"}, base[4], base[3], base[2], base[1], base[0]}
		second, err := planCopyBatch(owner, batch, reordered, resolutions)
		if err != nil || !reflect.DeepEqual(first, second) {
			t.Fatalf("reordered plan: %+v err=%v", second, err)
		}
	})
	t.Run("missing resolution blocks all", func(t *testing.T) {
		groups, err := planCopyBatch(owner, batch, rows, base)
		if err != nil || len(groups) != 3 || !groups[0].Blocked || !groups[1].Blocked || !groups[2].Blocked {
			t.Fatalf("missing source treated as disjoint: %+v %v", groups, err)
		}
	})
	t.Run("member and cross-model conflicts", func(t *testing.T) {
		changed := up("100", "500", "CBT2", "U2", "U2")
		legacy := &importIdentityCandidate{Key: ImportSourceKey{owner, "100", "legacy", "CBT90"}, Parent: "CBT90", Variations: []string{"10"}}
		for _, tc := range []struct {
			name     string
			identity *importIdentityCandidate
			want     int
		}{
			{"different membership", changed, 1},
			{"overlapping family", up("100", "501", "CBT2", "U2", "U2"), 2},
			{"mixed legacy/up", legacy, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				groups, err := planCopyBatch(owner, batch, []copyBatchSelection{mx, br}, []copyBatchResolution{
					{Selection: mx, Merchant: "100", Identity: a},
					{Selection: br, Merchant: "100", Identity: tc.identity},
				})
				if err != nil || len(groups) != tc.want {
					t.Fatalf("groups=%+v err=%v", groups, err)
				}
				for _, group := range groups {
					if !group.Blocked {
						t.Fatalf("conflicting group released: %+v", group)
					}
				}
			})
		}
	})
	t.Run("legacy parent cross site", func(t *testing.T) {
		legacy := &importIdentityCandidate{Key: ImportSourceKey{owner, "100", "legacy", "CBT10"}, Parent: "CBT10", Variations: []string{}}
		groups, err := planCopyBatch(owner, batch, []copyBatchSelection{mx, br}, []copyBatchResolution{
			{Selection: mx, Merchant: "100", Identity: legacy}, {Selection: br, Merchant: "100", Identity: legacy},
		})
		if err != nil || len(groups) != 1 || groups[0].Blocked || groups[0].Representative != br {
			t.Fatalf("legacy grouping: %+v %v", groups, err)
		}
	})
	t.Run("foreign owner and merchant rejected", func(t *testing.T) {
		foreign := *a
		foreign.Key.Owner = batch
		for _, resolution := range []copyBatchResolution{
			{Selection: mx, Merchant: "100", Identity: &foreign},
			{Selection: mx, Merchant: "101", Identity: a},
		} {
			if _, err := planCopyBatch(owner, batch, []copyBatchSelection{mx}, []copyBatchResolution{resolution}); err == nil {
				t.Fatal("foreign identity accepted")
			}
		}
	})
}
