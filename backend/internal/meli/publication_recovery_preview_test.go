package meli

import (
	"testing"
	"time"
)

func TestSpecialRecovery(t *testing.T) {
	now := time.Now()
	done := now.Add(-time.Hour)
	a := recoveryPreviewInput{owner: "o", product: "p", revision: 1, absenceRequest: "r", idleStart: done, idleEnd: now.Add(time.Hour), record: PublicationRecord{RequestID: "r", StoreID: "s", ParentSeller: "1", SiteSeller: "2", Site: "MLM", Logistic: "remote", ScopeCurrent: true, Revision: 1, State: "confirmed_not_created", PlatformHTTPStatus: 429, SubmittedAt: done.Add(-time.Minute), CompletedAt: &done}}
	exhausted := a
	exhausted.retries = 3
	if previewRecovery(now, []recoveryPreviewInput{exhausted})[0] != "retry_exhausted" {
		t.Fatal("exhausted")
	}
	b := a
	b.record.StoreID = "other"
	b.record.RequestID = "b"
	b.record.State = "success"
	c := a
	c.record.Site = "MLB"
	c.record.RequestID = "c"
	c.record.State = "pending_verify"
	c.record.PlatformHTTPStatus = 500
	got := previewRecovery(now, []recoveryPreviewInput{a, b, c})
	if got[0] != "preflight_requires_new_approval" || got[1] != "do_not_resend" || got[2] != "verify_only" {
		t.Fatal(got)
	}
	if previewRecovery(now, []recoveryPreviewInput{a, a})[0] != "hold" {
		t.Fatal("duplicate")
	}
	for i, change := range []func(*recoveryPreviewInput){
		func(x *recoveryPreviewInput) { x.absenceRequest = "other" },
		func(x *recoveryPreviewInput) { x.record.Site = "MPE" },
		func(x *recoveryPreviewInput) { x.retries = 3 },
		func(x *recoveryPreviewInput) { x.revision++ },
		func(x *recoveryPreviewInput) { x.idleEnd = now },
		func(x *recoveryPreviewInput) { x.sharedCooldown = now.Add(time.Second) },
		func(x *recoveryPreviewInput) { x.retryAfter = now.Add(time.Second) },
		func(x *recoveryPreviewInput) { x.record.ScopeCurrent = false },
		func(x *recoveryPreviewInput) { x.record.State = "unknown" },
	} {
		x := a
		change(&x)
		if previewRecovery(now, []recoveryPreviewInput{x})[0] == got[0] {
			t.Fatal(i)
		}
	}
}
func TestSpecialPriceBlocker(t *testing.T) {
	now := time.Now()
	r := ListingPriceAutomationResult{ItemID: "MLM1", State: "inactive", CheckedAt: now}
	if priceEditBlocker("MLM1", r, now, now) != "update_contract_unverified" {
		t.Fatal("contract")
	}
	for _, state := range []string{"protected", "not_applicable", ""} {
		r.State = state
		if priceEditBlocker("MLM1", r, now, now) == "update_contract_unverified" {
			t.Fatal(state)
		}
	}
	r.State = "inactive"
	if priceEditBlocker("MLM1", r, now, now.Add(time.Minute)) != "automation_unknown" {
		t.Fatal("stale")
	}
}
