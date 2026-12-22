package meli

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func TestCopyBatchPlanVerifiedGroupingAndBarriers(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const batch = "22222222-2222-4222-8222-222222222222"
	const store = "33333333-3333-4333-8333-333333333333"
	const otherStore = "44444444-4444-4444-8444-444444444444"
	mx := copyBatchSelection{store, "MLM", "remote", "MLM11"}
	br := copyBatchSelection{store, "MLB", "remote", "MLB12"}
	old := copyBatchSelection{store, "MLM", "remote", "MLM90"}
	distinct := copyBatchSelection{store, "MLM", "remote", "MLM91"}
	other := copyBatchSelection{otherStore, "MLM", "remote", "MLM92"}
	unknown := copyBatchSelection{store, "MLM", "remote", "MLM93"}
	up := func(merchant, family, root, member string, members ...string) *importIdentityCandidate {
		return &importIdentityCandidate{Key: ImportSourceKey{owner, merchant, "up", family}, Parent: root, Siteless: member, Members: members,
			Mappings: []importIdentityMapping{{UP: member, Roots: []string{root}, Complete: true}}}
	}
	resolved := func(selection copyBatchSelection, identity *importIdentityCandidate) copyBatchResolution {
		return copyBatchResolution{State: copyBatchResolved, Selection: selection, Merchant: identity.Key.Merchant, Identity: identity}
	}
	a := up("100", "500", "CBT1", "U1", "U1", "U2")
	b := up("100", "500", "CBT2", "U2", "U1", "U2")
	migrated := &importIdentityCandidate{
		Key: a.Key, Parent: "CBT90", MigratedFrom: "CBT90", Members: []string{"U1", "U2"},
		Migration: []importMigrationAnchor{{"10", "CBT1", "U1"}, {"20", "CBT2", "U2"}},
		Mappings:  []importIdentityMapping{a.Mappings[0], b.Mappings[0]},
	}
	c := up("100", "600", "CBT3", "U3", "U3")
	d := up("101", "500", "CBT1", "U1", "U1")
	rows := []copyBatchSelection{mx, br, old, distinct, other, unknown}
	base := []copyBatchResolution{resolved(mx, a), resolved(br, b), resolved(old, migrated), resolved(distinct, c), resolved(other, d)}
	check := func(t *testing.T, extra copyBatchResolution, want [3]bool) copyBatchPlan {
		t.Helper()
		resolutions := append(slices.Clone(base), extra)
		plan, err := planCopyBatch(owner, batch, rows, resolutions)
		groups := plan.Groups
		if err != nil || len(groups) != 3 {
			t.Fatalf("groups=%+v err=%v", groups, err)
		}
		if groups[0].Representative != br || len(groups[0].Selections) != 3 || groups[0].Key.Source != a.Key ||
			groups[0].Key.Batch != batch || groups[1].Key.Source != c.Key || groups[2].Key.Source != d.Key {
			t.Fatalf("unstable plan: %+v", groups)
		}
		total := len(plan.Unresolved) + len(plan.Rejected)
		for i, group := range groups {
			total += len(group.Selections)
			if group.Blocked != want[i] || group.Blocked != (len(group.BlockReasons) > 0) {
				t.Fatalf("group %d: %+v want blocked=%v", i, group, want[i])
			}
		}
		if total != len(rows) {
			t.Fatal("selection disappeared from plan")
		}
		return plan
	}
	t.Run("step yield returns no partial plan", func(t *testing.T) {
		for _, paused := range []copyBatchResolution{
			{State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "100", Cause: ErrCopyBatchCoordinatorStepYield},
			{State: copyBatchUnpartitioned, Selection: unknown, Cause: fmt.Errorf("lookup: %w", ErrCopyBatchCoordinatorStepYield)},
		} {
			plan, err := planCopyBatch(owner, batch, rows, append(slices.Clone(base), paused))
			if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || !reflect.DeepEqual(plan, copyBatchPlan{}) {
				t.Fatalf("state=%s plan=%+v err=%v", paused.State, plan, err)
			}
		}
	})
	t.Run("joined step yield remains an unresolved barrier", func(t *testing.T) {
		merchantLocal := check(t, copyBatchResolution{
			State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "100",
			Cause: errors.Join(ErrCopyBatchCoordinatorStepYield, ErrListingIdentity),
		}, [3]bool{true, true, false})
		if len(merchantLocal.Unresolved) != 1 || !errors.Is(merchantLocal.Unresolved[0].Cause, ErrCopyBatchCoordinatorStepYield) {
			t.Fatalf("joined merchant error was not retained: %+v", merchantLocal)
		}
		global := check(t, copyBatchResolution{
			State: copyBatchUnpartitioned, Selection: unknown,
			Cause: errors.Join(ErrCopyBatchCoordinatorStepYield, errors.New("ambiguous outcome")),
		}, [3]bool{true, true, true})
		if len(global.Unresolved) != 1 || !isJoinedCopyBatchError(global.Unresolved[0].Cause) {
			t.Fatalf("joined unpartitioned error was not retained: %+v", global)
		}
	})
	t.Run("capacity is not an identity conflict or a step yield", func(t *testing.T) {
		full := copyBatchResolution{State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "100",
			Cause: fmt.Errorf("mapping: %w", errCopyBatchProofCapacity)}
		paused := copyBatchResolution{State: copyBatchUnpartitioned, Selection: mx, Cause: ErrCopyBatchCoordinatorStepYield}
		getLimit := paused
		getLimit.Cause = errCopyBatchGETCapacity
		for _, rs := range [][]copyBatchResolution{{full}, {full, paused}, {paused, full}, {full, getLimit}} {
			plan, err := planCopyBatch(owner, batch, rows, rs)
			if !errors.Is(err, ErrCopyBatchCapacityExceeded) || !errors.Is(err, errCopyBatchProofCapacity) || !reflect.DeepEqual(plan, copyBatchPlan{}) {
				t.Fatalf("plan=%+v err=%v", plan, err)
			}
		}
	})
	t.Run("merchant wildcard", func(t *testing.T) {
		check(t, copyBatchResolution{State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "100", Cause: ErrListingTokenExpired}, [3]bool{true, true, false})
	})
	t.Run("unknown partition", func(t *testing.T) {
		check(t, copyBatchResolution{State: copyBatchUnpartitioned, Selection: unknown, Cause: ErrListingAuthorizationChanged}, [3]bool{true, true, true})
	})
	t.Run("explicit rejection and reorder", func(t *testing.T) {
		rejected := copyBatchResolution{State: copyBatchRejected, Selection: unknown, Cause: ErrSiteNotAuthorized}
		first := check(t, rejected, [3]bool{})
		reordered := []copyBatchSelection{unknown, other, old, distinct, br, mx, mx}
		resolutions := []copyBatchResolution{rejected, base[4], base[3], base[2], base[1], base[0]}
		second, err := planCopyBatch(owner, batch, reordered, resolutions)
		if err != nil || !reflect.DeepEqual(first, second) || len(first.Rejected) != 1 || len(first.Unresolved) != 0 {
			t.Fatalf("reordered plan: %+v err=%v", second, err)
		}
	})
	t.Run("missing resolution blocks all", func(t *testing.T) {
		plan, err := planCopyBatch(owner, batch, rows, base)
		if err != nil || len(plan.Groups) != 3 || len(plan.Unresolved) != 1 || plan.Unresolved[0].Selection != unknown {
			t.Fatalf("missing source lost: %+v %v", plan, err)
		}
		for _, group := range plan.Groups {
			if !group.Blocked {
				t.Fatal("missing source treated as disjoint")
			}
		}
	})
	t.Run("same store merchant changed", func(t *testing.T) {
		check(t, copyBatchResolution{State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "999", Cause: ErrListingAuthorizationChanged}, [3]bool{true, true, false})
	})
	t.Run("same store markets changed", func(t *testing.T) {
		check(t, copyBatchResolution{State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "100", MarketsHash: [32]byte{1}, Cause: ErrListingAuthorizationChanged}, [3]bool{true, true, false})
	})
	t.Run("token rotation alone", func(t *testing.T) {
		rs := slices.Clone(base[:2])
		rs[0].AccessHash = [32]byte{1}
		rs[1].AccessHash = [32]byte{2}
		plan, err := planCopyBatch(owner, batch, []copyBatchSelection{mx, br}, rs)
		if err != nil || len(plan.Groups) != 1 || plan.Groups[0].Blocked {
			t.Fatalf("normal token rotation blocked: %+v %v", plan, err)
		}
	})
	t.Run("member and cross-model conflicts", func(t *testing.T) {
		changed := up("100", "500", "CBT2", "U2", "U2")
		legacy := &importIdentityCandidate{Key: ImportSourceKey{owner, "100", "legacy", "CBT90"}, Parent: "CBT90", Variations: []string{"10"},
			Mappings: []importIdentityMapping{{Roots: []string{"CBT90"}, Complete: true}}}
		for _, tc := range []struct {
			name     string
			identity *importIdentityCandidate
			want     int
		}{
			{"different membership", changed, 1},
			{"overlapping family", up("100", "501", "CBT2", "U2", "U2"), 2},
			{"mixed legacy/up", legacy, 2},
			{"changed UP mapping", up("100", "500", "CBT9", "U1", "U1", "U2"), 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				plan, err := planCopyBatch(owner, batch, []copyBatchSelection{mx, br}, []copyBatchResolution{resolved(mx, a), resolved(br, tc.identity)})
				if err != nil || len(plan.Groups) != tc.want {
					t.Fatalf("groups=%+v err=%v", plan.Groups, err)
				}
				for _, group := range plan.Groups {
					if !group.Blocked {
						t.Fatalf("conflicting group released: %+v", group)
					}
				}
			})
		}
	})
	t.Run("legacy parent cross site and alias change", func(t *testing.T) {
		legacy := &importIdentityCandidate{Key: ImportSourceKey{owner, "100", "legacy", "CBT10"}, Parent: "CBT10", Variations: []string{},
			Mappings: []importIdentityMapping{{Roots: []string{"CBT10"}, Complete: true, Aliases: []importIdentityAlias{{"CBT10", "MLM11", "MLM", "remote"}}}}}
		plan, err := planCopyBatch(owner, batch, []copyBatchSelection{mx, br}, []copyBatchResolution{resolved(mx, legacy), resolved(br, legacy)})
		if err != nil || len(plan.Groups) != 1 || plan.Groups[0].Blocked || plan.Groups[0].Representative != br {
			t.Fatalf("legacy grouping: %+v %v", plan, err)
		}
		changed := *legacy
		changed.Mappings = slices.Clone(legacy.Mappings)
		changed.Mappings[0].Aliases = []importIdentityAlias{{"CBT10", "MLB12", "MLB", "remote"}}
		plan, err = planCopyBatch(owner, batch, []copyBatchSelection{mx, br}, []copyBatchResolution{resolved(mx, legacy), resolved(br, &changed)})
		if err != nil || len(plan.Groups) != 1 || !plan.Groups[0].Blocked {
			t.Fatalf("legacy alias conflict released: %+v %v", plan, err)
		}
	})
	t.Run("missing outcome cause rejected", func(t *testing.T) {
		for _, resolution := range []copyBatchResolution{
			{State: copyBatchMerchantUnresolved, Selection: unknown, Merchant: "100"},
			{State: copyBatchUnpartitioned, Selection: unknown},
			{State: copyBatchRejected, Selection: unknown},
		} {
			if _, err := planCopyBatch(owner, batch, []copyBatchSelection{unknown}, []copyBatchResolution{resolution}); err == nil {
				t.Fatal("outcome without cause accepted")
			}
		}
	})
	t.Run("foreign owner and merchant rejected", func(t *testing.T) {
		foreign := *a
		foreign.Key.Owner = batch
		for _, resolution := range []copyBatchResolution{
			resolved(mx, &foreign),
			{State: copyBatchResolved, Selection: mx, Merchant: "101", Identity: a},
		} {
			if _, err := planCopyBatch(owner, batch, []copyBatchSelection{mx}, []copyBatchResolution{resolution}); err == nil {
				t.Fatal("foreign identity accepted")
			}
		}
	})
}

func TestCopyBatchMappingCanonicalOrder(t *testing.T) {
	x := importIdentityMapping{UP: "U1", Roots: []string{"CBT2", "CBT1"}, Aliases: []importIdentityAlias{{"CBT2", "MLM2", "MLM", "remote"}, {"CBT1", "MLB1", "MLB", "remote"}}, Complete: true}
	y := importIdentityMapping{UP: "U1", Roots: []string{"CBT1", "CBT2"}, Aliases: []importIdentityAlias{{"CBT1", "MLB1", "MLB", "remote"}, {"CBT2", "MLM2", "MLM", "remote"}}, Complete: true}
	sortIdentityMapping(&x)
	sortIdentityMapping(&y)
	if !reflect.DeepEqual(x, y) || copyBatchMappingConflict(importIdentityCandidate{Mappings: []importIdentityMapping{x}}, importIdentityCandidate{Mappings: []importIdentityMapping{y}}) {
		t.Fatal("equivalent mapping order produced conflict")
	}
	y.Aliases[0].Root = "CBT2"
	if !copyBatchMappingConflict(importIdentityCandidate{Mappings: []importIdentityMapping{x}}, importIdentityCandidate{Mappings: []importIdentityMapping{y}}) {
		t.Fatal("changed alias root ignored")
	}
}

func TestCopyBatchMappingRejectsUnsortedAliases(t *testing.T) {
	const owner = "11111111-1111-4111-8111-111111111111"
	const batch = "22222222-2222-4222-8222-222222222222"
	row := copyBatchSelection{"33333333-3333-4333-8333-333333333333", "MLM", "remote", "MLM1"}
	candidate := importIdentityCandidate{
		Key: ImportSourceKey{owner, "100", "up", "500"}, Parent: "CBT1", Siteless: "U1", Members: []string{"U1"},
		Mappings: []importIdentityMapping{{UP: "U1", Roots: []string{"CBT1", "CBT2"}, Complete: true,
			Aliases: []importIdentityAlias{{"CBT2", "MLB2", "MLB", "remote"}, {"CBT1", "MLM1", "MLM", "remote"}}}},
	}
	resolution := copyBatchResolution{State: copyBatchResolved, Selection: row, Merchant: "100", Identity: &candidate}
	if validCopyBatchIdentity(owner, "100", candidate) {
		t.Fatal("unsorted aliases accepted")
	}
	if _, err := planCopyBatch(owner, batch, []copyBatchSelection{row}, []copyBatchResolution{resolution}); err == nil {
		t.Fatal("planner accepted unsorted alias evidence")
	}
	sortIdentityMapping(&candidate.Mappings[0])
	if !validCopyBatchIdentity(owner, "100", candidate) {
		t.Fatal("canonical alias evidence rejected")
	}
	if got, err := planCopyBatch(owner, batch, []copyBatchSelection{row}, []copyBatchResolution{resolution}); err != nil || len(got.Groups) != 1 || got.Groups[0].Blocked {
		t.Fatalf("canonical plan: %+v %v", got, err)
	}
	candidate.Mappings[0].Aliases = append(candidate.Mappings[0].Aliases, candidate.Mappings[0].Aliases[1])
	if validCopyBatchIdentity(owner, "100", candidate) {
		t.Fatal("duplicate aliases accepted")
	}
}
