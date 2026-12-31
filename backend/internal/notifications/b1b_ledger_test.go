package notifications

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func b1bSetup(t *testing.T) (context.Context, PostgresInbox) {
	t.Helper()
	return b1bSetupWithHistory(t, nil)
}

func b1bSetupWithHistory(t *testing.T, seed func(context.Context, PostgresInbox)) (context.Context, PostgresInbox) {
	t.Helper()
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	if seed != nil {
		seed(ctx, p)
	}
	if err := b1bApplyCandidate(ctx, p.DB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_b1b_proof, app.wh_b1b_bucket_version, app.wh_b1b_bucket, app.wh_b1b_global, app.wh_b1b_intent_waiter, app.wh_b1b_app_config, app.wh_b1b_intent CASCADE;
			DROP TRIGGER IF EXISTS wh_b1b_auth_revision_guard ON app.meli_store_connections;
			ALTER TABLE app.meli_notification_inbox DROP COLUMN IF EXISTS wh_b1b_bucket_id;
			ALTER TABLE app.meli_notification_jobs DROP COLUMN IF EXISTS wh_b1b_bucket_id;
			ALTER TABLE app.meli_notification_jobs DROP COLUMN IF EXISTS wh_b1b_auth_revision;
			ALTER TABLE app.meli_store_connections DROP COLUMN IF EXISTS wh_b1b_auth_revision;`)
		if err != nil {
			t.Logf("b1b cleanup schema: %v", err)
		}
		cleanStores(t, ctx, p)
	})
	return ctx, p
}

func b1bScope(store, owner, parent, child, app string) B1BScope {
	return B1BScope{StoreID: store, OwnerID: owner, ParentID: parent, ChildID: child, ApplicationID: app}
}

func b1bAllocate(t *testing.T, ctx context.Context, p PostgresInbox, s B1BScope, official, comp, active, envelope, proof int) (string, string) {
	t.Helper()
	res, err := (B1BAllocator{DB: p.DB}).Allocate(ctx, B1BAllocateRequest{
		Scope: s, OfficialLimit: official, CompensationLimit: comp,
		ActiveLimit: active, Envelope: envelope, ProofLimit: proof,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.BucketID, res.Epoch
}

func b1bBucketRow(t *testing.T, ctx context.Context, p PostgresInbox, id string) b1bBucket {
	t.Helper()
	var b b1bBucket
	err := p.DB.QueryRow(ctx, `SELECT `+b1bBucketColumns+` FROM app.wh_b1b_bucket WHERE id=$1`, id).Scan(
		&b.ID, &b.Epoch, &b.StoreID, &b.OwnerID, &b.AppID, &b.Status, &b.AllocationVersion,
		&b.OfficialLimit, &b.CompensationLimit, &b.ActiveLimit, &b.Envelope, &b.ProofLimit,
		&b.OfficialUsed, &b.CompensationUsed, &b.ActiveUsed, &b.DeadUsed, &b.ProofUsed,
		&b.ProofNormal, &b.ProofRecovery)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func b1bKey(c byte) string {
	return strings.Repeat(string(c), 64)
}

func b1bAdmission(s B1BScope, resource, key, source string) B1BAdmission {
	return B1BAdmission{Scope: s, Topic: testOrder, ResourceID: resource, EventKey: key,
		Source: source, ReceivedAt: time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)}
}

func TestWHPerfB1B01AllocationAndAdmission(t *testing.T) {
	ctx, p := b1bSetup(t)
	scopeA := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	scopeB := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
	bucketA, _ := b1bAllocate(t, ctx, p, scopeA, 2, 1, 1, 1, 20)
	bucketB, _ := b1bAllocate(t, ctx, p, scopeB, 2, 1, 2, 2, 20)

	// Global allocated + unallocated = global limit for every resource class.
	for _, kind := range []string{"official", "compensation", "job"} {
		var limit, allocated, unallocated int
		if err := p.DB.QueryRow(ctx, `SELECT global_limit,allocated,unallocated
			FROM app.wh_b1b_global WHERE resource_kind=$1`, kind).Scan(&limit, &allocated, &unallocated); err != nil {
			t.Fatal(err)
		}
		if limit != b1bGlobalLimit || allocated+unallocated != limit {
			t.Fatalf("%s limit=%d allocated=%d unallocated=%d", kind, limit, allocated, unallocated)
		}
	}
	var gotO, gotC, gotJ int
	if err := p.DB.QueryRow(ctx, `SELECT
		(SELECT sum(official_limit) FROM app.wh_b1b_bucket),
		(SELECT sum(compensation_limit) FROM app.wh_b1b_bucket),
		(SELECT sum(envelope) FROM app.wh_b1b_bucket)`).Scan(&gotO, &gotC, &gotJ); err != nil {
		t.Fatal(err)
	}
	if gotO != 4 || gotC != 2 || gotJ != 3 || gotO+gotC > b1bGlobalLimit {
		t.Fatalf("bucket allocation sum official=%d comp=%d job=%d", gotO, gotC, gotJ)
	}

	admit := func(a B1BAdmission) B1BAdmitResult {
		t.Helper()
		return p.B1BAdmit(ctx, a)
	}
	expectErr := func(res B1BAdmitResult, want error) {
		t.Helper()
		if res.State != B1BConfirmedRollback || !errors.Is(res.Err, want) {
			t.Fatalf("state=%s status=%s err=%v want rollback %v", res.State, res.Status, res.Err, want)
		}
	}

	// 1) new receipt + new active job on A
	r := admit(b1bAdmission(scopeA, "100", b1bKey('a'), "webhook"))
	if r.State != B1BCommitted || r.Status != "new" || !r.ReceiptNew || !r.JobNew || r.Generation != 1 {
		t.Fatalf("first admit=%+v", r)
	}
	// 2) new receipt merging the existing active job: +receipt only, A unchanged, generation+1
	r = admit(b1bAdmission(scopeA, "100", b1bKey('b'), "webhook"))
	if r.State != B1BCommitted || r.Status != "merged" || !r.ReceiptNew || r.JobNew || r.Generation != 2 {
		t.Fatalf("merge admit=%+v", r)
	}
	// 3) duplicate at full receipt limit: confirmed, no generation or capacity delta
	r = admit(b1bAdmission(scopeA, "100", b1bKey('b'), "webhook"))
	if r.State != B1BCommitted || r.Status != "duplicate" || r.ReceiptNew || r.JobNew {
		t.Fatalf("duplicate admit=%+v", r)
	}
	var generation int64
	if err := p.DB.QueryRow(ctx, `SELECT generation FROM app.meli_notification_jobs
		WHERE store_id=$1 AND application_id=$2 AND dead_at IS NULL`, testStoreA, testApp).Scan(&generation); err != nil || generation != 2 {
		t.Fatalf("duplicate advanced generation=%d err=%v", generation, err)
	}
	// 4) new receipt requires a new active job, but active/envelope is full -> whole tx rollback
	expectErr(admit(b1bAdmission(scopeA, "200", b1bKey('c'), "webhook")), ErrCapacity)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE event_key=$1`, b1bKey('c'))
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='200'`)
	// 5) receipt-only capacity overflow also rolls back
	expectErr(admit(b1bAdmission(scopeA, "100", b1bKey('c'), "webhook")), ErrCapacity)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE event_key=$1`, b1bKey('c'))
	// 6) compensation receipt merging existing active job consumes R_c only
	r = admit(b1bAdmission(scopeA, "100", b1bKey('d'), "compensation"))
	if r.State != B1BCommitted || r.Status != "merged" || !r.ReceiptNew || r.JobNew {
		t.Fatalf("comp merge=%+v", r)
	}
	// 7) both directions cross-retention collisions fail closed; same class official/missed_feed dedupes
	expectErr(admit(b1bAdmission(scopeA, "100", b1bKey('a'), "compensation")), ErrB1BRetentionConflict)
	expectErr(admit(b1bAdmission(scopeA, "100", b1bKey('d'), "webhook")), ErrB1BRetentionConflict)
	expectErr(admit(b1bAdmission(scopeA, "100", b1bKey('d'), "missed_feed")), ErrB1BRetentionConflict)
	r = admit(b1bAdmission(scopeA, "100", b1bKey('a'), "missed_feed"))
	if r.State != B1BCommitted || r.Status != "duplicate" {
		t.Fatalf("official/missed_feed duplicate=%+v", r)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id='100' AND event_key=$2`, testStoreA, b1bKey('a'))
	// 8) invalid source rejected, DB also rejects direct invalid source
	expectErr(admit(b1bAdmission(scopeA, "100", b1bKey('e'), "discovery")), ErrB1BInvalidSource)
	_, err := p.DB.Exec(ctx, `INSERT INTO app.meli_notification_inbox
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,event_key,source_received_at,source,wh_b1b_bucket_id)
		VALUES($1,$2,$3,$4,$5,$6,'100',$7,now(),'discovery',$8)`,
		testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder, b1bKey('e'), bucketA)
	if err == nil {
		t.Fatal("expected source constraint rejection")
	}
	// 9) no implicit cross-bucket borrowing: B fills and rejects independently
	for _, res := range []struct{ id, key string }{{"100", b1bKey('f')}, {"200", b1bKey('1')}} {
		r = admit(b1bAdmission(scopeB, res.id, res.key, "webhook"))
		if r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("B admit=%+v", r)
		}
	}
	expectErr(admit(b1bAdmission(scopeB, "300", b1bKey('2'), "webhook")), ErrCapacity)
	// duplicate at full bucket B still confirms
	r = admit(b1bAdmission(scopeB, "100", b1bKey('f'), "webhook"))
	if r.State != B1BCommitted || r.Status != "duplicate" {
		t.Fatalf("B full duplicate=%+v", r)
	}
	// 10) missing bucket negative control leaves no receipt/job
	missingScope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, "2069392825222222")
	expectErr(admit(b1bAdmission(missingScope, "100", b1bKey('3'), "webhook")), ErrB1BNoBucket)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_inbox WHERE application_id=$1`, missingScope.ApplicationID)

	a := b1bBucketRow(t, ctx, p, bucketA)
	if a.OfficialUsed != 2 || a.CompensationUsed != 1 || a.ActiveUsed != 1 || a.DeadUsed != 0 {
		t.Fatalf("bucket A ledger=%+v", a)
	}
	if a.ProofUsed != 0 || a.ProofNormal != 0 || a.ProofRecovery != 1 {
		t.Fatalf("bucket A proof=%+v", a)
	}
	b := b1bBucketRow(t, ctx, p, bucketB)
	if b.OfficialUsed != 2 || b.CompensationUsed != 0 || b.ActiveUsed != 2 || b.DeadUsed != 0 {
		t.Fatalf("bucket B ledger=%+v", b)
	}
	if b.ProofRecovery != 2 || b.ProofUsed != 0 || b.ProofNormal != 0 {
		t.Fatalf("bucket B proof=%+v", b)
	}
	// Reconcile both buckets in fresh transactions: actual rows equal ledger.
	for _, id := range []string{bucketA, bucketB} {
		report, err := p.B1BReconcile(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !report.Consistent() {
			t.Fatalf("bucket %s inconsistent: %v", id, report.Issues)
		}
	}
}

func TestWHPerfB1B01AllocationCASHistoryAndGlobalLimit(t *testing.T) {
	ctx, p := b1bSetup(t)
	scopeA := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	scopeB := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
	alloc := B1BAllocator{DB: p.DB}
	// Nearly exhaust global official allocation; leave one unit.
	a, _ := b1bAllocate(t, ctx, p, scopeA, 19999, 0, 0, 0, 10)
	// Deferred trigger rejects a well-formed allocation balance that no longer
	// equals the sum of bucket limits (table CHECKs pass, commit must fail).
	{
		tx, err := p.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE app.wh_b1b_global
			SET allocated=allocated+1,unallocated=unallocated-1
			WHERE resource_kind='official'`); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("expected deferred balance check, got immediate error: %v", err)
		}
		if err := tx.Commit(ctx); err == nil {
			t.Fatal("global allocation mismatch must fail at commit")
		}
	}
	const appC = "2069392825333333"
	scopeC := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, appC)
	b, _ := b1bAllocate(t, ctx, p, scopeB, 0, 0, 0, 0, 10)
	c, _ := b1bAllocate(t, ctx, p, scopeC, 0, 0, 0, 0, 10)
	// Compensation cannot be allocated past the shared 20000 receipt envelope.
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: a, ExpectedVersion: 1,
		OfficialLimit: 19999, CompensationLimit: 2, ProofLimit: 10}); err == nil {
		t.Fatal("combined receipt global limit must reject")
	} else if !errors.Is(err, ErrCapacity) {
		t.Fatalf("combined receipt error=%v", err)
	}
	// Concurrent adjustment against the last unallocated official unit from two
	// distinct buckets: global row locking/CAS allows exactly one.
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, bucket := range []string{b, c} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			<-start
			_, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: id, ExpectedVersion: 1,
				OfficialLimit: 1, CompensationLimit: 0, ActiveLimit: 0, Envelope: 0, ProofLimit: 10})
			results <- err
		}(bucket)
	}
	close(start)
	wg.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if !errors.Is(err, ErrCapacity) && !errors.Is(err, ErrB1BVersionConflict) {
			t.Fatalf("concurrent adjust err=%v", err)
		}
	}
	if success != 1 {
		t.Fatalf("concurrent adjust success=%d want 1", success)
	}
	winner, winnerScope := b, scopeB
	retiredVersion := int64(2)
	if b1bBucketRow(t, ctx, p, b).OfficialLimit != 1 {
		winner, winnerScope = c, scopeC
	} else if b1bBucketRow(t, ctx, p, c).OfficialLimit != 0 {
		t.Fatal("both buckets exceeded remaining global allocation")
	}
	bb := b1bBucketRow(t, ctx, p, winner)
	if bb.OfficialLimit != 1 || bb.AllocationVersion != retiredVersion {
		t.Fatalf("adjusted bucket=%+v", bb)
	}
	// Stale CAS fails and history is immutable.
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: a, ExpectedVersion: 999,
		OfficialLimit: 19999, ProofLimit: 10}); !errors.Is(err, ErrB1BVersionConflict) {
		t.Fatalf("stale version err=%v", err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket_version SET official_limit=1 WHERE bucket_id=$1`, a); err == nil {
		t.Fatal("version history update must be rejected")
	}
	// Return the allocated unit by retiring the winner, then prove the retired
	// identity/epoch cannot be reused.
	retired, err := alloc.Retire(ctx, B1BRetireRequest{BucketID: winner, ExpectedVersion: retiredVersion})
	if err != nil {
		t.Fatal(err)
	}
	if retired.Status != "retired" || retired.Epoch == "" {
		t.Fatalf("retired=%+v", retired)
	}
	// Retired identity cannot be deleted, reused, or adjusted.
	if _, err := p.DB.Exec(ctx, `DELETE FROM app.wh_b1b_bucket WHERE id=$1`, winner); err == nil {
		t.Fatal("bucket delete must be rejected")
	}
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: winner, ExpectedVersion: 3,
		OfficialLimit: 0, ProofLimit: 10}); !errors.Is(err, ErrB1BBucketState) {
		t.Fatalf("adjust retired err=%v", err)
	}
	// A new bucket for the same scope gets a fresh non-reusable identity/epoch.
	newB, newEpoch := b1bAllocate(t, ctx, p, winnerScope, 1, 0, 0, 0, 10)
	if newB == winner || newEpoch == retired.Epoch {
		t.Fatalf("bucket identity/epoch reused: old=%s/%s new=%s/%s", winner, retired.Epoch, newB, newEpoch)
	}
	// Global equations still hold after retire/new allocation.
	for _, kind := range []string{"official", "compensation", "job"} {
		var limit, allocated, unallocated int
		if err := p.DB.QueryRow(ctx, `SELECT global_limit,allocated,unallocated FROM app.wh_b1b_global WHERE resource_kind=$1`, kind).Scan(&limit, &allocated, &unallocated); err != nil {
			t.Fatal(err)
		}
		if allocated+unallocated != limit {
			t.Fatalf("global %s drift allocated=%d unallocated=%d limit=%d", kind, allocated, unallocated, limit)
		}
	}
	t.Log("B1B-01 allocation, concurrent CAS, global envelope, retired identity and history PASS")
}

func TestWHPerfB1B01AdjustmentOwnershipAndHistory(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	alloc := B1BAllocator{DB: p.DB}
	// Ownership binding: a bucket cannot claim a store/owner pair that does not match.
	wrong := b1bScope(testStoreA, testOwnerB, testParentA, testChildA, testApp)
	if _, err := alloc.Allocate(ctx, B1BAllocateRequest{Scope: wrong, OfficialLimit: 1, ProofLimit: 10}); !errors.Is(err, ErrScope) {
		t.Fatalf("wrong owner allocate err=%v", err)
	}
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 1, 1, 1, 1, 10)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted || r.Status != "new" {
		t.Fatalf("admit=%+v", r)
	}
	// Adjustment cannot go below existing legal occupancy.
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: bucketID, ExpectedVersion: 1,
		OfficialLimit: 0, CompensationLimit: 1, ActiveLimit: 1, Envelope: 1, ProofLimit: 10}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("official below used err=%v", err)
	}
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: bucketID, ExpectedVersion: 1,
		OfficialLimit: 1, CompensationLimit: 1, ActiveLimit: 0, Envelope: 1, ProofLimit: 10}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("active below used err=%v", err)
	}
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: bucketID, ExpectedVersion: 1,
		OfficialLimit: 1, CompensationLimit: 1, ActiveLimit: 1, Envelope: 1, ProofLimit: 1}); !errors.Is(err, ErrB1BProofCapacity) {
		t.Fatalf("proof below reserve+Cmin err=%v", err)
	}
	// Valid CAS adjustment keeps old version immutable and old rows on this bucket.
	updated, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: bucketID, ExpectedVersion: 1,
		OfficialLimit: 2, CompensationLimit: 1, ActiveLimit: 2, Envelope: 2, ProofLimit: 12})
	if err != nil {
		t.Fatal(err)
	}
	if updated.AllocationVersion != 2 || updated.OfficialLimit != 2 {
		t.Fatalf("adjusted=%+v", updated)
	}
	var oldVersion, newVersion int
	var oldOfficial, newOfficial int
	if err := p.DB.QueryRow(ctx, `SELECT (SELECT official_limit FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=1),
		(SELECT official_limit FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=2)`, bucketID).Scan(&oldOfficial, &newOfficial); err != nil {
		t.Fatal(err)
	}
	if oldOfficial != 1 || newOfficial != 2 {
		t.Fatalf("history official=%d/%d", oldOfficial, newOfficial)
	}
	_ = oldVersion
	_ = newVersion
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND wh_b1b_bucket_id=$2 AND event_key=$3`, testStoreA, bucketID, b1bKey('a'))
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND wh_b1b_bucket_id=$2 AND dead_at IS NULL`, testStoreA, bucketID)
	// History rows and bucket identity are tamper-resistant.
	if _, err := p.DB.Exec(ctx, `DELETE FROM app.wh_b1b_bucket_version WHERE bucket_id=$1 AND version=1`, bucketID); err == nil {
		t.Fatal("version delete must be rejected")
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET epoch=gen_random_uuid() WHERE id=$1`, bucketID); err == nil {
		t.Fatal("epoch change must be rejected")
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET official_limit=3 WHERE id=$1`, bucketID); err == nil {
		t.Fatal("limit change without CAS version must be rejected")
	}
	// Retire is blocked while usage is active, and duplicate active scope is unique.
	if _, err := alloc.Retire(ctx, B1BRetireRequest{BucketID: bucketID, ExpectedVersion: 2}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("retire occupied err=%v", err)
	}
	if _, err := alloc.Allocate(ctx, B1BAllocateRequest{Scope: scope, OfficialLimit: 1, ProofLimit: 10}); err == nil {
		t.Fatal("duplicate active scope allocation must be rejected")
	}
	// Old job can finish using original bucket identity/epoch after adjustment.
	job := b1bJobID(t, ctx, p, "100")
	c := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(700), AppID: testApp, Topics: []string{testOrder},
		JobID: job, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if c.State != B1BCommitted || c.Status != "claimed" {
		t.Fatalf("claim after adjust=%+v", c)
	}
	f := p.B1BFinish(ctx, B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(701),
		JobID: job, LeaseToken: c.LeaseToken, BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: 1, ExpectedAuthRevision: 1}})
	if f.State != B1BCommitted || f.Status != "finished" {
		t.Fatalf("finish after adjust=%+v", f)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile err=%v issues=%v", err, report.Issues)
	}
	_ = epoch
	t.Log("B1B-01 adjustment CAS, below-occupancy denial, immutable history, ownership and retirement guards PASS")
}

var _ = fmt.Sprintf

func b1bTestUUID(n int) string {
	return fmt.Sprintf("10000000-0000-4000-8000-%012d", n)
}

func b1bJobID(t *testing.T, ctx context.Context, p PostgresInbox, resource string) string {
	t.Helper()
	var id string
	err := p.DB.QueryRow(ctx, `SELECT id::text FROM app.meli_notification_jobs
		WHERE store_id=$1 AND application_id=$2 AND resource_id=$3 AND dead_at IS NULL`,
		testStoreA, testApp, resource).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestWHPerfB1B02LifecycleAndFinalChecks(t *testing.T) {
	ctx, p := b1bSetup(t)
	if _, err := p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_b1b_business;
		CREATE TABLE app.wh_b1b_business (id text PRIMARY KEY, note text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_b1b_business`) })
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 10, 2, 4, 4, 40)
	// Admit four working jobs plus one for terminal/prune scenarios.
	for i, res := range []string{"100", "200", "300", "400"} {
		r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook"))
		if r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	job1 := b1bJobID(t, ctx, p, "100")
	job2 := b1bJobID(t, ctx, p, "200")
	job3 := b1bJobID(t, ctx, p, "300")
	job4 := b1bJobID(t, ctx, p, "400")
	claimReq := func(n int, job string, auth int64) B1BClaimRequest {
		return B1BClaimRequest{OpID: b1bTestUUID(n), AppID: testApp, Topics: []string{testOrder},
			JobID: job, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: auth}
	}
	// Wrong bucket/epoch/auth/scope are rejected without changing ledger or proof.
	for i, bad := range []B1BClaimRequest{
		func() B1BClaimRequest { r := claimReq(900, job1, 1); r.BucketID = testStoreB; return r }(),
		func() B1BClaimRequest { r := claimReq(901, job1, 1); r.BucketEpoch = testStoreB; return r }(),
		claimReq(902, job1, 2),
		func() B1BClaimRequest { r := claimReq(903, job1, 1); r.Scope.ChildID = testChildB; return r }(),
	} {
		res := p.B1BClaim(ctx, bad)
		if res.State != B1BConfirmedRollback || res.Err == nil {
			t.Fatalf("bad claim %d accepted: %+v", i, res)
		}
	}
	before := b1bBucketRow(t, ctx, p, bucketID)
	if before.ProofUsed != 0 || before.ProofNormal != 0 || before.ProofRecovery != 4 {
		t.Fatalf("rejected claims changed proof ledger=%+v", before)
	}

	// Claim job1 and prove business write + ledger/proof are one transaction.
	claim1 := p.B1BClaim(ctx, claimReq(1, job1, 1))
	if claim1.State != B1BCommitted || claim1.Status != "claimed" || claim1.LeaseToken == "" {
		t.Fatalf("claim1=%+v", claim1)
	}
	if claim1.Generation != 1 || claim1.Attempts != 1 || claim1.AuthRevision != 1 {
		t.Fatalf("claim1 identity=%+v", claim1)
	}
	if again := p.B1BClaim(ctx, claimReq(1, job1, 1)); again.State != B1BCommitted || again.Status != "idempotent" || again.LeaseToken != claim1.LeaseToken {
		t.Fatalf("claim idempotent=%+v", again)
	}
	injected := errors.New("injected business failure before commit")
	finishReq := func(n int, job, token string, gen, auth int64, apply func(context.Context, pgx.Tx) error) B1BFinishRequest {
		return B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(n), JobID: job,
			LeaseToken: token, BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
			ClaimedGeneration: gen, ExpectedAuthRevision: auth}, Apply: apply}
	}
	badFinish := p.B1BFinish(ctx, finishReq(2, job1, claim1.LeaseToken, 1, 1, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_business VALUES('rollback','x')`); err != nil {
			return err
		}
		return injected
	}))
	if badFinish.State != B1BConfirmedRollback || !errors.Is(badFinish.Err, injected) {
		t.Fatalf("finish injected failure=%+v", badFinish)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_business WHERE id='rollback'`)
	still := b1bBucketRow(t, ctx, p, bucketID)
	if still.ActiveUsed != 4 || still.ProofUsed != 1 || still.ProofNormal != 1 || still.ProofRecovery != 4 {
		t.Fatalf("rollback drift=%+v", still)
	}
	// Same operation identity can be retried after confirmed rollback.
	finish1 := p.B1BFinish(ctx, finishReq(2, job1, claim1.LeaseToken, 1, 1, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_business VALUES('finished','ok')`)
		return err
	}))
	if finish1.State != B1BCommitted || finish1.Status != "finished" {
		t.Fatalf("finish1=%+v", finish1)
	}
	if dup := p.B1BFinish(ctx, finishReq(2, job1, claim1.LeaseToken, 1, 1, nil)); dup.State != B1BCommitted || dup.Status != "idempotent" {
		t.Fatalf("finish idempotent=%+v", dup)
	}
	if dup2 := p.B1BFinish(ctx, finishReq(30, job1, claim1.LeaseToken, 1, 1, nil)); dup2.State != B1BConfirmedRollback || !errors.Is(dup2.Err, ErrB1BLeaseLost) {
		t.Fatalf("duplicate finish new op=%+v", dup2)
	}
	afterFinish := b1bBucketRow(t, ctx, p, bucketID)
	if afterFinish.ActiveUsed != 3 || afterFinish.ProofUsed != 2 || afterFinish.ProofNormal != 0 || afterFinish.ProofRecovery != 3 {
		t.Fatalf("finish ledger=%+v", afterFinish)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.wh_b1b_business WHERE id='finished'`)

	// Generation superseded finish/retry cannot delete or terminate newer work.
	c2 := p.B1BClaim(ctx, claimReq(3, job2, 1))
	if c2.State != B1BCommitted || c2.Status != "claimed" {
		t.Fatalf("claim2=%+v", c2)
	}
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "200", b1bKey('z'), "webhook")); r.Status != "merged" || r.Generation != 2 {
		t.Fatalf("merge2=%+v", r)
	}
	sup := p.B1BFinish(ctx, finishReq(4, job2, c2.LeaseToken, 1, 1, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_business VALUES('stale','must-not-run')`)
		return err
	}))
	if sup.State != B1BCommitted || sup.Status != "superseded" {
		t.Fatalf("superseded finish=%+v", sup)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_business WHERE id='stale'`)
	row := b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 3 || row.DeadUsed != 0 || row.ProofNormal != 0 || row.ProofRecovery != 3 {
		t.Fatalf("superseded ledger=%+v", row)
	}
	c3 := p.B1BClaim(ctx, claimReq(5, job2, 1))
	if c3.Status != "claimed" || c3.Generation != 2 {
		t.Fatalf("claim gen2=%+v", c3)
	}
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "200", b1bKey('y'), "webhook")); r.Status != "merged" || r.Generation != 3 {
		t.Fatalf("merge3=%+v", r)
	}
	oldTerminal := p.B1BRetry(ctx, B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(6), JobID: job2, LeaseToken: c3.LeaseToken,
			BucketID: bucketID, BucketEpoch: epoch, Scope: scope, ClaimedGeneration: 2, ExpectedAuthRevision: 1},
		Reason: "stale_failure", Terminal: true,
	})
	if oldTerminal.State != B1BCommitted || oldTerminal.Status != "superseded_retry" {
		t.Fatalf("stale terminal=%+v", oldTerminal)
	}
	var gen int64
	var dead *time.Time
	var leaseToken *string
	if err := p.DB.QueryRow(ctx, `SELECT generation,dead_at,lease_token::text FROM app.meli_notification_jobs WHERE id=$1`, job2).Scan(&gen, &dead, &leaseToken); err != nil {
		t.Fatal(err)
	}
	if gen != 3 || dead != nil || leaseToken != nil {
		t.Fatalf("stale terminal damaged new gen gen=%d dead=%v token=%v", gen, dead, leaseToken)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 3 || row.DeadUsed != 0 || row.ProofNormal != 0 || row.ProofRecovery != 3 {
		t.Fatalf("stale terminal ledger=%+v", row)
	}
	c4 := p.B1BClaim(ctx, claimReq(7, job2, 1))
	if c4.Status != "claimed" || c4.Generation != 3 {
		t.Fatalf("claim gen3=%+v", c4)
	}
	// Expired lease cannot finish (DB clock condition).
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, job2); err != nil {
		t.Fatal(err)
	}
	expiredFinish := p.B1BFinish(ctx, finishReq(8, job2, c4.LeaseToken, 3, 1, nil))
	if expiredFinish.State != B1BConfirmedRollback || !errors.Is(expiredFinish.Err, ErrB1BLeaseLost) {
		t.Fatalf("expired finish=%+v", expiredFinish)
	}
	// Recovery requeues the expired lease (attempts < 8), then a fresh claim finishes latest gen.
	rec := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(9), OriginalOperationID: b1bTestUUID(7),
		BucketID: bucketID, BucketEpoch: epoch, JobID: job2, JobGeneration: 3, LeaseToken: c4.LeaseToken})
	if rec.State != B1BCommitted || rec.Status != "expired_requeued" {
		t.Fatalf("recovery requeue=%+v", rec)
	}
	c5 := p.B1BClaim(ctx, claimReq(10, job2, 1))
	if c5.Status != "claimed" || c5.Generation != 3 || c5.Attempts != 2 {
		t.Fatalf("claim after recovery=%+v", c5)
	}
	final2 := p.B1BFinish(ctx, finishReq(11, job2, c5.LeaseToken, 3, 1, nil))
	if final2.State != B1BCommitted || final2.Status != "finished" {
		t.Fatalf("finish latest=%+v", final2)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 2 || row.ProofNormal != 0 || row.ProofRecovery != 2 {
		t.Fatalf("after latest finish ledger=%+v", row)
	}

	// Authorization revision change rejects stale claim/finish.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_store_connections SET wh_b1b_auth_revision=2 WHERE id=$1`, testStoreA); err != nil {
		t.Fatal(err)
	}
	staleAuth := p.B1BClaim(ctx, claimReq(12, job3, 1))
	if staleAuth.State != B1BConfirmedRollback || !errors.Is(staleAuth.Err, ErrB1BAuthChanged) {
		t.Fatalf("stale auth claim=%+v", staleAuth)
	}
	claim3 := p.B1BClaim(ctx, claimReq(13, job3, 2))
	if claim3.Status != "claimed" || claim3.AuthRevision != 2 {
		t.Fatalf("claim auth2=%+v", claim3)
	}
	staleFinish := p.B1BFinish(ctx, finishReq(14, job3, claim3.LeaseToken, 1, 1, nil))
	if staleFinish.State != B1BConfirmedRollback || !errors.Is(staleFinish.Err, ErrB1BAuthChanged) {
		t.Fatalf("stale auth finish=%+v", staleFinish)
	}
	// Terminal retry consumes A->D atomically and releases the recovery reserve.
	claim4 := p.B1BClaim(ctx, claimReq(15, job4, 2))
	if claim4.Status != "claimed" || claim4.Attempts != 1 {
		t.Fatalf("claim4=%+v", claim4)
	}
	term := p.B1BRetry(ctx, B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(16), JobID: job4, LeaseToken: claim4.LeaseToken,
			BucketID: bucketID, BucketEpoch: epoch, Scope: scope, ClaimedGeneration: 1, ExpectedAuthRevision: 2},
		Reason: "handler_failed", Terminal: true,
	})
	if term.State != B1BCommitted || term.Status != "terminal" {
		t.Fatalf("terminal retry=%+v", term)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 1 || row.DeadUsed != 1 || row.ProofNormal != 1 || row.ProofRecovery != 1 {
		t.Fatalf("terminal ledger=%+v", row)
	}
	// Finish job3 after auth change and check final reconcile.
	if res := p.B1BFinish(ctx, finishReq(17, job3, claim3.LeaseToken, 1, 2, nil)); res.Status != "finished" {
		t.Fatalf("finish3=%+v", res)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Consistent() {
		t.Fatalf("reconcile issues: %v", report.Issues)
	}
	t.Log("B1B-02 lifecycle, auth/generation/lease final checks, atomic business/ledger and terminal PASS")
}

func TestWHPerfB1B02MultiRowExpirePruneRepairAndReconcile(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 10, 2, 4, 4, 60)
	for i, res := range []string{"100", "200", "300", "400"} {
		r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook"))
		if r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	// Compensation receipt merging existing active job (2h retention class).
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "300", b1bKey('m'), "compensation")); r.Status != "merged" {
		t.Fatalf("comp admit=%+v", r)
	}
	jobs := map[string]string{}
	for _, res := range []string{"100", "200", "300", "400"} {
		jobs[res] = b1bJobID(t, ctx, p, res)
	}
	claimReq := func(n int, job string) B1BClaimRequest {
		return B1BClaimRequest{OpID: b1bTestUUID(n), AppID: testApp, Topics: []string{testOrder},
			JobID: job, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1}
	}
	claims := map[string]B1BClaimResult{}
	for i, res := range []string{"100", "200", "300", "400"} {
		c := p.B1BClaim(ctx, claimReq(100+i, jobs[res]))
		if c.State != B1BCommitted || c.Status != "claimed" {
			t.Fatalf("claim %s=%+v", res, c)
		}
		claims[res] = c
	}
	row := b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 4 || row.ProofUsed != 4 || row.ProofNormal != 4 || row.ProofRecovery != 4 {
		t.Fatalf("all claimed ledger=%+v", row)
	}
	// Two exhausted leases expire together in one grouped maintenance transaction.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET attempts=8,lease_until=clock_timestamp()-interval '1 second'
		WHERE id IN ($1,$2)`, jobs["100"], jobs["200"]); err != nil {
		t.Fatal(err)
	}
	exp := p.B1BExpireExhaustedLeases(ctx, B1BExpireRequest{AppID: testApp, Topics: []string{testOrder}, Limit: 10})
	if exp.State != B1BCommitted || exp.Err != nil || exp.Expired != 2 {
		t.Fatalf("expire=%+v", exp)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 2 || row.DeadUsed != 2 || row.ProofUsed != 6 || row.ProofNormal != 2 || row.ProofRecovery != 2 {
		t.Fatalf("after multi-row expire=%+v", row)
	}
	// Terminal retry for job 300; finish 400.
	term := p.B1BRetry(ctx, B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(110), JobID: jobs["300"], LeaseToken: claims["300"].LeaseToken,
			BucketID: bucketID, BucketEpoch: epoch, Scope: scope, ClaimedGeneration: claims["300"].Generation, ExpectedAuthRevision: 1},
		Reason: "handler_failed", Terminal: true,
	})
	if term.State != B1BCommitted || term.Status != "terminal" {
		t.Fatalf("terminal300=%+v", term)
	}
	fin := p.B1BFinish(ctx, B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(111),
		JobID: jobs["400"], LeaseToken: claims["400"].LeaseToken, BucketID: bucketID, BucketEpoch: epoch,
		Scope: scope, ClaimedGeneration: claims["400"].Generation, ExpectedAuthRevision: 1}})
	if fin.State != B1BCommitted || fin.Status != "finished" {
		t.Fatalf("finish400=%+v", fin)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 0 || row.DeadUsed != 3 || row.ProofUsed != 8 || row.ProofNormal != 0 || row.ProofRecovery != 0 {
		t.Fatalf("before prune ledger=%+v", row)
	}

	// Retention setup: expired official receipts, compensation receipt and dead jobs;
	// one fresh official receipt and one recent dead job must survive.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_inbox SET enqueued_at=clock_timestamp()-interval '8 days'
		WHERE store_id=$1 AND application_id=$2 AND event_key IN ($3,$4,$5)`,
		testStoreA, testApp, b1bKey('a'), b1bKey('b'), b1bKey('c')); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_inbox SET enqueued_at=clock_timestamp()-interval '3 hours'
		WHERE store_id=$1 AND application_id=$2 AND event_key IN ($3,$4)`,
		testStoreA, testApp, b1bKey('d'), b1bKey('m')); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()-interval '31 days'
		WHERE id IN ($1,$2)`, jobs["100"], jobs["200"]); err != nil {
		t.Fatal(err)
	}
	// Insert one resolved expired proof and one unresolved expired proof.
	if _, err := p.DB.Exec(ctx, `INSERT INTO app.wh_b1b_proof
		(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,resolved,recorded_at,expires_at)
		VALUES($1,'recovery','old_resolved',$2,$3,$4,$5,true,clock_timestamp()-interval '31 days',clock_timestamp()-interval '30 days'),
		      ($6,'recovery','old_unresolved',$2,$3,$4,$5,false,clock_timestamp()-interval '31 days',clock_timestamp()-interval '30 days')`,
		b1bTestUUID(201), bucketID, testStoreA, testOwnerA, testApp, b1bTestUUID(202)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET proof_used=proof_used+2 WHERE id=$1`, bucketID); err != nil {
		t.Fatal(err)
	}
	// Unresolved proof cannot be deleted directly.
	if _, err := p.DB.Exec(ctx, `DELETE FROM app.wh_b1b_proof WHERE operation_id=$1`, b1bTestUUID(202)); err == nil {
		t.Fatal("unresolved proof deletion must be rejected")
	}
	intent, err := p.D1IntentRegister(ctx, d1IntentRequest{AppID: testApp, Owner: "replay",
		Operation: "prune-fence", PageKey: "prune-fence", Window: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	blocked := p.B1BPrune(ctx, B1BPruneRequest{Batch: 10})
	if blocked.State != B1BConfirmedRollback || !errors.Is(blocked.Err, ErrD1IntentYield) {
		t.Fatalf("prune bypassed intent: %+v", blocked)
	}
	assertCount(t, ctx, p, 3, `SELECT count(*) FROM app.meli_notification_jobs WHERE wh_b1b_bucket_id=$1 AND dead_at IS NOT NULL`, bucketID)
	if err := p.D1IntentAbort(ctx, testApp, intent.Token, intent.Epoch); err != nil {
		t.Fatal(err)
	}
	pr := p.B1BPrune(ctx, B1BPruneRequest{Batch: 10})
	if pr.State != B1BCommitted || pr.Err != nil {
		t.Fatalf("prune=%+v", pr)
	}
	if pr.ReceiptsDeleted != 4 || pr.DeadDeleted != 2 || pr.ProofsDeleted != 1 {
		t.Fatalf("prune counts=%+v", pr)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.OfficialUsed != 1 || row.CompensationUsed != 0 || row.DeadUsed != 1 || row.ProofUsed != 9 {
		t.Fatalf("after prune ledger=%+v", row)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND application_id=$2 AND source<>'compensation'`, testStoreA, testApp)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND application_id=$2 AND dead_at IS NOT NULL`, testStoreA, testApp)
	// Resolve the old proof explicitly, then prune removes it and releases proof_used.
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_proof SET resolved=true WHERE operation_id=$1`, b1bTestUUID(202)); err != nil {
		t.Fatal(err)
	}
	pr = p.B1BPrune(ctx, B1BPruneRequest{Batch: 10})
	if pr.State != B1BCommitted || pr.ProofsDeleted != 1 {
		t.Fatalf("second prune=%+v", pr)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ProofUsed != 8 {
		t.Fatalf("after second prune proof_used=%d", row.ProofUsed)
	}

	// Repair deletes one explicitly expired dead record and writes a proof.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()-interval '31 days' WHERE id=$1`, jobs["300"]); err != nil {
		t.Fatal(err)
	}
	repairReq := B1BRepairRequest{OpID: b1bTestUUID(210), Kind: "dead_job", TargetID: jobs["300"],
		BucketID: bucketID, BucketEpoch: epoch, Reason: "operator_delete"}
	intent, err = p.D1IntentRegister(ctx, d1IntentRequest{AppID: testApp, Owner: "replay",
		Operation: "repair-fence", PageKey: "repair-fence", Window: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	blockedRepair := p.B1BRepair(ctx, repairReq)
	if blockedRepair.State != B1BConfirmedRollback || !errors.Is(blockedRepair.Err, ErrD1IntentYield) {
		t.Fatalf("repair bypassed intent: %+v", blockedRepair)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1`, jobs["300"])
	if err := p.D1IntentAbort(ctx, testApp, intent.Token, intent.Epoch); err != nil {
		t.Fatal(err)
	}
	rep := p.B1BRepair(ctx, repairReq)
	if rep.State != B1BCommitted || rep.Err != nil || rep.Status != "deleted" {
		t.Fatalf("repair=%+v", rep)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.DeadUsed != 0 || row.ProofUsed != 9 {
		t.Fatalf("after repair ledger=%+v", row)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("post-repair reconcile err=%v issues=%v", err, report.Issues)
	}

	// Tamper detection: over/under, illegal release, orphan and wrong bucket block unsafe operations.
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET official_used=0 WHERE id=$1`, bucketID); err != nil {
		t.Fatal(err)
	}
	report, err = p.B1BReconcile(ctx, bucketID)
	if err != nil || report.Consistent() || !strings.Contains(strings.Join(report.Issues, ","), "official_under_count_or_illegal_release") {
		t.Fatalf("under-count reconcile err=%v report=%+v", err, report)
	}
	blockedAdmit := p.B1BAdmit(ctx, b1bAdmission(scope, "500", b1bKey('q'), "webhook"))
	if blockedAdmit.State != B1BConfirmedRollback || !errors.Is(blockedAdmit.Err, ErrB1BReconcileRequired) {
		t.Fatalf("mismatch admission not blocked=%+v", blockedAdmit)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET official_used=2 WHERE id=$1`, bucketID); err != nil {
		t.Fatal(err)
	}
	report, _ = p.B1BReconcile(ctx, bucketID)
	if report.Consistent() || !strings.Contains(strings.Join(report.Issues, ","), "official_over_count") {
		t.Fatalf("over-count reconcile=%+v", report)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET official_used=1 WHERE id=$1`, bucketID); err != nil {
		t.Fatal(err)
	}
	// Orphan record in the bucket scope (missing bucket attribution).
	if _, err := p.DB.Exec(ctx, `INSERT INTO app.meli_notification_inbox
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,
		 event_key,source_received_at,source,wh_b1b_bucket_id)
		VALUES($1,$2,$3,$4,$5,$6,'900',$7,now(),'webhook',NULL)`,
		testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder, b1bKey('o')); err != nil {
		t.Fatal(err)
	}
	report, _ = p.B1BReconcile(ctx, bucketID)
	if report.Consistent() || !strings.Contains(strings.Join(report.Issues, ","), "orphan_scope_rows") {
		t.Fatalf("orphan reconcile=%+v", report)
	}
	if _, err := p.DB.Exec(ctx, `DELETE FROM app.meli_notification_inbox WHERE event_key=$1 AND wh_b1b_bucket_id IS NULL`, b1bKey('o')); err != nil {
		t.Fatal(err)
	}
	// Wrong bucket attribution across scopes.
	scopeB := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
	bucketB, _ := b1bAllocate(t, ctx, p, scopeB, 1, 0, 0, 0, 10)
	if _, err := p.DB.Exec(ctx, `INSERT INTO app.meli_notification_inbox
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,
		 event_key,source_received_at,source,wh_b1b_bucket_id)
		VALUES($1,$2,$3,$4,$5,$6,'901',$7,now(),'webhook',$8)`,
		testStoreA, testOwnerA, testParentA, testApp, testChildA, testOrder, b1bKey('w'), bucketB); err != nil {
		t.Fatal(err)
	}
	report, _ = p.B1BReconcile(ctx, bucketB)
	joined := strings.Join(report.Issues, ",")
	if report.Consistent() || !strings.Contains(joined, "wrong_bucket_attribution") || !strings.Contains(joined, "official_under_count_or_illegal_release") {
		t.Fatalf("wrong-bucket reconcile=%+v", report)
	}
	if _, err := p.DB.Exec(ctx, `DELETE FROM app.meli_notification_inbox WHERE event_key=$1`, b1bKey('w')); err != nil {
		t.Fatal(err)
	}
	// Restore and prove final reconciliation is clean.
	report, err = p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("final reconcile err=%v issues=%v", err, report.Issues)
	}
	_ = scopeB
	t.Log("B1B-02 multi-row expiry/prune/repair and reconciliation negative controls PASS")
}

func b1bCheckBudget(t *testing.T, ctx context.Context, p PostgresInbox, bucketID string) b1bBucket {
	t.Helper()
	b := b1bBucketRow(t, ctx, p, bucketID)
	if b.ProofUsed < 0 || b.ProofNormal < 0 || b.ProofRecovery < 0 ||
		b.ProofUsed+b.ProofNormal+b.ProofRecovery > b.ProofLimit {
		t.Fatalf("proof budget invariant violated used=%d normal=%d recovery=%d limit=%d",
			b.ProofUsed, b.ProofNormal, b.ProofRecovery, b.ProofLimit)
	}
	return b
}

func TestWHPerfB1B03ProofBudgetAndF05(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	// L=5 is the exact minimum for two admitted jobs and one normal claim:
	// admit #2 needs R=2 + C_min(1); claim needs used1+normal1+R2+C_min1=5.
	const limit = 5
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 3, 3, limit)
	for i, res := range []string{"100", "200"} {
		r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook"))
		if r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	b := b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofRecovery != 2 || b.ProofUsed != 0 || b.ProofNormal != 0 {
		t.Fatalf("after admits proof=%+v", b)
	}
	job1 := b1bJobID(t, ctx, p, "100")
	claim1Req := B1BClaimRequest{OpID: b1bTestUUID(301), AppID: testApp, Topics: []string{testOrder},
		JobID: job1, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1}
	claim1 := p.B1BClaim(ctx, claim1Req)
	if claim1.State != B1BCommitted || claim1.Status != "claimed" {
		t.Fatalf("claim1=%+v", claim1)
	}
	b = b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofUsed != 1 || b.ProofNormal != 1 || b.ProofRecovery != 2 ||
		b.ProofLimit-b.ProofUsed-b.ProofNormal-b.ProofRecovery < b1bCMinUnits {
		t.Fatalf("after claim budget=%+v", b)
	}
	// Admission of a third job cannot use the protected C_min headroom.
	third := p.B1BAdmit(ctx, b1bAdmission(scope, "300", b1bKey('c'), "webhook"))
	if third.State != B1BConfirmedRollback || !errors.Is(third.Err, ErrB1BProofCapacity) {
		t.Fatalf("third admit should fail proof budget=%+v", third)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='300'`)
	// Normal claim of the second job is paused; recovery reserve must stay intact.
	job2 := b1bJobID(t, ctx, p, "200")
	claim2 := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(302), AppID: testApp, Topics: []string{testOrder},
		JobID: job2, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if claim2.State != B1BConfirmedRollback || !errors.Is(claim2.Err, ErrB1BProofCapacity) {
		t.Fatalf("claim2 should be paused=%+v", claim2)
	}
	b = b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofUsed != 1 || b.ProofNormal != 1 || b.ProofRecovery != 2 || b.ProofLimit-b.ProofUsed-b.ProofNormal-b.ProofRecovery < b1bCMinUnits {
		t.Fatalf("normal claim intruded recovery reserve=%+v", b)
	}
	// Expire lease then recover: requeue consumes the claim's outcome reserve,
	// leaving the claim result proof resolved and the recovery guarantee intact.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, job1); err != nil {
		t.Fatal(err)
	}
	rec := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(303), OriginalOperationID: b1bTestUUID(301),
		BucketID: bucketID, BucketEpoch: epoch, JobID: job1, JobGeneration: 1, LeaseToken: claim1.LeaseToken})
	if rec.State != B1BCommitted || rec.Status != "expired_requeued" || rec.Proof == nil {
		t.Fatalf("recovery=%+v", rec)
	}
	b = b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofUsed != 2 || b.ProofNormal != 0 || b.ProofRecovery != 2 {
		t.Fatalf("after recovery budget=%+v", b)
	}
	// Re-claim is once more blocked by normal proof budget, not by capacity.
	reclaim := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(304), AppID: testApp, Topics: []string{testOrder},
		JobID: job1, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if reclaim.State != B1BConfirmedRollback || !errors.Is(reclaim.Err, ErrB1BProofCapacity) {
		t.Fatalf("reclaim should be paused=%+v", reclaim)
	}
	// F-05: one complete recovery operation for an uncommitted claim still fits
	// in the C_min headroom (1 row) while all normal capacity is exhausted.
	headroom := b.ProofLimit - b.ProofUsed - b.ProofNormal - b.ProofRecovery
	if headroom != b1bCMinUnits {
		t.Fatalf("expected exactly C_min headroom=%d got=%d", b1bCMinUnits, headroom)
	}
	// Outside the retention window, absence cannot authorize a new
	// not_committed result: reject without touching the budget.
	expiredRec := p.B1BRecoverOperation(ctx, B1BRecoverRequest{
		OpID: b1bTestUUID(307), OriginalOperationID: b1bTestUUID(398),
		OriginalStartedAt: time.Now().Add(-31 * 24 * time.Hour),
		BucketID:          bucketID, BucketEpoch: epoch})
	if expiredRec.State != B1BConfirmedRollback || !errors.Is(expiredRec.Err, ErrB1BProofExpired) {
		t.Fatalf("expired-window recovery=%+v", expiredRec)
	}
	if still := b1bBucketRow(t, ctx, p, bucketID); still != b {
		t.Fatalf("expired-window recovery changed budget %+v -> %+v", b, still)
	}
	unknown := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(305),
		OriginalOperationID: b1bTestUUID(399), BucketID: bucketID, BucketEpoch: epoch})
	if unknown.State != B1BCommitted || unknown.Status != "not_committed" || unknown.Proof == nil {
		t.Fatalf("F-05 recovery failed=%+v", unknown)
	}
	b = b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofUsed != 3 || b.ProofNormal != 0 || b.ProofRecovery != 2 || b.ProofUsed+b.ProofNormal+b.ProofRecovery != limit {
		t.Fatalf("after F-05 recovery budget=%+v", b)
	}
	// Idempotent repeat writes no extra proof and changes no budget.
	idem := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(305),
		OriginalOperationID: b1bTestUUID(399), BucketID: bucketID, BucketEpoch: epoch})
	if idem.State != B1BCommitted || idem.Status != "idempotent" || idem.Proof == nil || idem.Proof.Result != "not_committed" {
		t.Fatalf("idempotent recovery=%+v", idem)
	}
	b2 := b1bCheckBudget(t, ctx, p, bucketID)
	if b2 != b {
		t.Fatalf("idempotent recovery changed budget %+v -> %+v", b, b2)
	}
	// A second distinct recovery cannot exceed the exhausted budget.
	blocked := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(306),
		OriginalOperationID: b1bTestUUID(398), BucketID: bucketID, BucketEpoch: epoch})
	if blocked.State != B1BConfirmedRollback || !errors.Is(blocked.Err, ErrB1BProofCapacity) {
		t.Fatalf("over-budget recovery=%+v", blocked)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("budget reconcile err=%v issues=%v", err, report.Issues)
	}
	t.Logf("B1B-03 F-05 minimal proof budget PASS limit=%d used=%d normal=%d recovery=%d cmin=%d",
		b.ProofLimit, b.ProofUsed, b.ProofNormal, b.ProofRecovery, b1bCMinUnits)
}

func TestWHPerfB1B03ClaimedExitAtZeroHeadroom(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	const limit = 5
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 3, 3, limit)
	for i, res := range []string{"100", "200"} {
		if r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook")); r.State != B1BCommitted || r.Status != "new" {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	job1 := b1bJobID(t, ctx, p, "100")
	job2 := b1bJobID(t, ctx, p, "200")
	c1 := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(980), AppID: testApp, Topics: []string{testOrder},
		JobID: job1, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if c1.State != B1BCommitted || c1.Status != "claimed" {
		t.Fatalf("claim1=%+v", c1)
	}
	// Spend the last free proof unit (C_min) on an unknown-operation recovery:
	// used=2, normal=1, recovery=2 reaches the limit with headroom 0.
	unknown := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(),
		OpID: b1bTestUUID(981), OriginalOperationID: b1bTestUUID(982),
		BucketID: bucketID, BucketEpoch: epoch})
	if unknown.State != B1BCommitted || unknown.Status != "not_committed" {
		t.Fatalf("unknown recovery=%+v", unknown)
	}
	b := b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofUsed != 2 || b.ProofNormal != 1 || b.ProofRecovery != 2 ||
		b.ProofUsed+b.ProofNormal+b.ProofRecovery != limit {
		t.Fatalf("zero-headroom budget=%+v", b)
	}
	// New normal work is paused, but the already claimed job can still finish.
	paused := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(983), AppID: testApp, Topics: []string{testOrder},
		JobID: job2, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if paused.State != B1BConfirmedRollback || !errors.Is(paused.Err, ErrB1BProofCapacity) {
		t.Fatalf("new claim at zero headroom=%+v", paused)
	}
	fin := p.B1BFinish(ctx, B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{
		OpID: b1bTestUUID(984), JobID: job1, LeaseToken: c1.LeaseToken,
		BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: c1.Generation, ExpectedAuthRevision: 1}})
	if fin.State != B1BCommitted || fin.Status != "finished" {
		t.Fatalf("claimed finish at zero headroom=%+v", fin)
	}
	b = b1bCheckBudget(t, ctx, p, bucketID)
	if b.ActiveUsed != 1 || b.ProofUsed != 3 || b.ProofNormal != 0 || b.ProofRecovery != 1 {
		t.Fatalf("after claimed exit budget=%+v", b)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile err=%v issues=%v", err, report.Issues)
	}
	t.Log("B1B-03 paused new claim at exhausted budget while already-claimed job exits safely PASS")
}

func TestWHPerfB1B03ConcurrentBudgetAndRecoveryTerminal(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	const limit = 10
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 10, 1, 4, 4, limit)
	for i, res := range []string{"100", "200", "300", "400"} {
		if r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook")); r.State != B1BCommitted {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	// 4 concurrent claims with R=4, C_min=1: only 2 fit (2k+4+1<=10).
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan B1BClaimResult, 4)
	for i, res := range []string{"100", "200", "300", "400"} {
		job := b1bJobID(t, ctx, p, res)
		wg.Add(1)
		go func(n int, job string) {
			defer wg.Done()
			<-start
			results <- p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(400 + n), AppID: testApp,
				Topics: []string{testOrder}, JobID: job, Scope: scope, BucketID: bucketID,
				BucketEpoch: epoch, ExpectedAuthRevision: 1})
		}(i, job)
	}
	close(start)
	wg.Wait()
	close(results)
	ok, paused := 0, 0
	for r := range results {
		switch {
		case r.State == B1BCommitted && r.Status == "claimed":
			ok++
		case r.State == B1BConfirmedRollback && errors.Is(r.Err, ErrB1BProofCapacity):
			paused++
		default:
			t.Fatalf("unexpected concurrent claim=%+v", r)
		}
	}
	if ok != 2 || paused != 2 {
		t.Fatalf("concurrent claims ok=%d paused=%d want 2/2", ok, paused)
	}
	b := b1bCheckBudget(t, ctx, p, bucketID)
	if b.ProofUsed != 2 || b.ProofNormal != 2 || b.ProofRecovery != 4 ||
		b.ProofLimit-b.ProofUsed-b.ProofNormal-b.ProofRecovery < b1bCMinUnits {
		t.Fatalf("concurrent budget=%+v", b)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("concurrent reconcile err=%v issues=%v", err, report.Issues)
	}

	// Recovery failure rollback: inject proof insert failure, verify zero drift,
	// then retry the same recovery identity successfully.
	// Any two of the four concurrent contenders may win. Select one of
	// the actual committed claim proofs, rather than assuming resource 100 won.
	var claimJob, token, originalOp string
	if err := p.DB.QueryRow(ctx, `SELECT job_id::text,operation_id::text,lease_token::text FROM app.wh_b1b_proof
		WHERE bucket_id=$1 AND kind='claim' AND NOT resolved ORDER BY operation_id LIMIT 1`, bucketID).Scan(&claimJob, &originalOp, &token); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, claimJob); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `CREATE OR REPLACE FUNCTION app.wh_b1b_test_fail_proof() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.operation_id='`+b1bTestUUID(501)+`'::uuid THEN RAISE EXCEPTION 'injected recovery failure'; END IF;
			RETURN NEW;
		END $$;
		DROP TRIGGER IF EXISTS wh_b1b_test_fail_proof ON app.wh_b1b_proof;
		CREATE TRIGGER wh_b1b_test_fail_proof BEFORE INSERT ON app.wh_b1b_proof
			FOR EACH ROW EXECUTE FUNCTION app.wh_b1b_test_fail_proof();`); err != nil {
		t.Fatal(err)
	}
	beforeFail := b1bBucketRow(t, ctx, p, bucketID)
	fail := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(501), OriginalOperationID: originalOp,
		BucketID: bucketID, BucketEpoch: epoch, JobID: claimJob})
	if fail.State != B1BConfirmedRollback || fail.Err == nil {
		t.Fatalf("injected recovery failure=%+v", fail)
	}
	afterFail := b1bBucketRow(t, ctx, p, bucketID)
	if afterFail != beforeFail {
		t.Fatalf("recovery failure drifted budget %+v -> %+v", beforeFail, afterFail)
	}
	if _, err := p.DB.Exec(ctx, `DROP TRIGGER IF EXISTS wh_b1b_test_fail_proof ON app.wh_b1b_proof; DROP FUNCTION IF EXISTS app.wh_b1b_test_fail_proof()`); err != nil {
		t.Fatal(err)
	}
	recover := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(501), OriginalOperationID: originalOp,
		BucketID: bucketID, BucketEpoch: epoch, JobID: claimJob})
	if recover.State != B1BCommitted || recover.Status != "expired_requeued" {
		t.Fatalf("recovery retry=%+v", recover)
	}
	repeat := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(501), OriginalOperationID: originalOp,
		BucketID: bucketID, BucketEpoch: epoch, JobID: claimJob})
	if repeat.State != B1BCommitted || repeat.Status != "idempotent" {
		t.Fatalf("recovery repeat=%+v", repeat)
	}

	// Exhausted lease recovered to terminal consumes the claim outcome unit and
	// releases the job's recovery obligation atomically.
	var job, token2, op2 string
	if err := p.DB.QueryRow(ctx, `SELECT job_id::text,operation_id::text,lease_token::text FROM app.wh_b1b_proof
		WHERE bucket_id=$2 AND kind='claim' AND NOT resolved AND job_id<>$1 ORDER BY operation_id LIMIT 1`, claimJob, bucketID).Scan(&job, &op2, &token2); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET attempts=8,lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, job); err != nil {
		t.Fatal(err)
	}
	term := p.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(502), OriginalOperationID: op2,
		BucketID: bucketID, BucketEpoch: epoch, JobID: job, JobGeneration: 1, LeaseToken: token2})
	if term.State != B1BCommitted || term.Status != "expired_terminal" {
		t.Fatalf("recovery terminal=%+v", term)
	}
	row := b1bCheckBudget(t, ctx, p, bucketID)
	if row.ActiveUsed != 3 || row.DeadUsed != 1 || row.ProofUsed != 4 || row.ProofNormal != 0 || row.ProofRecovery != 3 {
		t.Fatalf("after recovery terminal=%+v", row)
	}
	report, err = p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("final reconcile err=%v issues=%v", err, report.Issues)
	}
	t.Log("B1B-03 concurrent reservations, recovery failure rollback/idempotence and terminal recovery PASS")
}

type b1bCutProxy struct {
	ln       net.Listener
	target   string
	mode     string
	once     sync.Once
	listener sync.Once
}

func b1bStartCutProxy(t *testing.T, ctx context.Context, p PostgresInbox, mode string) (*b1bCutProxy, PostgresInbox) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := p.DB.Config()
	pr := &b1bCutProxy{ln: ln, target: net.JoinHostPort(cfg.ConnConfig.Host, fmt.Sprintf("%d", cfg.ConnConfig.Port)), mode: mode}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			go pr.handle(client)
		}
	}()
	proxyCfg := p.DB.Config()
	proxyCfg.ConnConfig.Host = "127.0.0.1"
	proxyCfg.ConnConfig.Port = uint16(ln.Addr().(*net.TCPAddr).Port)
	proxyCfg.ConnConfig.Fallbacks = nil
	proxyCfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, proxyCfg)
	if err != nil {
		ln.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ln.Close()
	})
	return pr, PostgresInbox{DB: pool}
}

func (pr *b1bCutProxy) close(c, s net.Conn) {
	pr.once.Do(func() {
		_ = c.Close()
		_ = s.Close()
	})
}

func b1bTailHit(tail *[]byte, chunk, needle []byte, lower bool) bool {
	if lower {
		chunk = bytes.ToLower(chunk)
	}
	*tail = append(*tail, chunk...)
	hit := bytes.Contains(*tail, needle)
	keep := len(needle) - 1
	if keep > 0 && len(*tail) > keep {
		*tail = append([]byte(nil), (*tail)[len(*tail)-keep:]...)
	}
	return hit
}

func (pr *b1bCutProxy) handle(client net.Conn) {
	server, err := net.Dial("tcp", pr.target)
	if err != nil {
		client.Close()
		return
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		var tail []byte
		for {
			n, err := client.Read(buf)
			if n > 0 {
				if pr.mode == "before_commit" && b1bTailHit(&tail, buf[:n], []byte("commit"), true) {
					pr.close(client, server)
					return
				}
				if _, werr := server.Write(buf[:n]); werr != nil {
					pr.close(client, server)
					return
				}
			}
			if err != nil {
				pr.close(client, server)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		buf := make([]byte, 4096)
		var tail []byte
		for {
			n, err := server.Read(buf)
			if n > 0 {
				if pr.mode == "after_commit" && b1bTailHit(&tail, buf[:n], []byte("COMMIT"), false) {
					// The server has completed COMMIT; drop the response
					// before the client can observe acknowledgement.
					pr.close(client, server)
					return
				}
				if _, werr := client.Write(buf[:n]); werr != nil {
					pr.close(client, server)
					return
				}
			}
			if err != nil {
				pr.close(client, server)
				return
			}
		}
	}()
	wg.Wait()
}

func b1bWaitVerify(t *testing.T, ctx context.Context, p PostgresInbox, opID, want string) B1BVerifyResult {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		v := p.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: opID, OperationStartedAt: time.Now()})
		if v.State == B1BCommitted && v.Status == want {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("verify op=%s status=%s state=%s err=%v want=%s", opID, v.Status, v.State, v.Err, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWHPerfB1B02CrossConnectionUnknownAndRestart(t *testing.T) {
	ctx, p := b1bSetup(t)
	db2cfg := p.DB.Config()
	db2, err := pgxpool.NewWithConfig(ctx, db2cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	second := PostgresInbox{DB: db2}
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 10, 2, 4, 4, 40)
	for i, res := range []string{"100", "200", "300", "400"} {
		if r := p.B1BAdmit(ctx, b1bAdmission(scope, res, b1bKey(byte('a'+i)), "webhook")); r.State != B1BCommitted {
			t.Fatalf("admit %s=%+v", res, r)
		}
	}
	job1 := b1bJobID(t, ctx, p, "100")
	// Concurrent Claim from two independent pools/connections: exactly one wins.
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan B1BClaimResult, 2)
	for i, inbox := range []PostgresInbox{p, second} {
		wg.Add(1)
		go func(n int, inbox PostgresInbox) {
			defer wg.Done()
			<-start
			results <- inbox.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(600 + n), AppID: testApp,
				Topics: []string{testOrder}, JobID: job1, Scope: scope, BucketID: bucketID,
				BucketEpoch: epoch, ExpectedAuthRevision: 1})
		}(i, inbox)
	}
	close(start)
	wg.Wait()
	close(results)
	claimed, none := 0, 0
	var claim B1BClaimResult
	for r := range results {
		if r.State == B1BCommitted && r.Status == "claimed" {
			claimed++
			claim = r
		} else if r.State == B1BCommitted && r.Status == "none" {
			none++
		} else {
			t.Fatalf("concurrent claim unexpected=%+v", r)
		}
	}
	if claimed != 1 || none != 1 {
		t.Fatalf("concurrent claim claimed=%d none=%d", claimed, none)
	}
	// Committed visibility across independent connection: observer sees job lease/proof.
	var lease string
	if err := second.DB.QueryRow(ctx, `SELECT lease_token::text FROM app.meli_notification_jobs WHERE id=$1`, job1).Scan(&lease); err != nil || lease != claim.LeaseToken {
		t.Fatalf("cross-connection visibility lease=%q want=%q err=%v", lease, claim.LeaseToken, err)
	}
	assertCount(t, ctx, second, 1, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, claim.OpID)

	// Real socket interruption after PostgreSQL completed COMMIT: client sees
	// UNKNOWN, server has the commit; verification must not rewrite the result.
	_, proxyAfter := b1bStartCutProxy(t, ctx, p, "after_commit")
	finishOp := b1bTestUUID(610)
	finReq := B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{OpID: finishOp, JobID: job1,
		LeaseToken: claim.LeaseToken, BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: 1, ExpectedAuthRevision: 1}}
	unknown := proxyAfter.B1BFinish(ctx, finReq)
	if unknown.State != B1BCommitUnknown || unknown.Err == nil {
		t.Fatalf("post-commit socket cut state=%s err=%v", unknown.State, unknown.Err)
	}
	// Original request result remains UNKNOWN even though independent verification
	// can now prove the durable outcome.
	if unknown.State != B1BCommitUnknown {
		t.Fatal("original result was rewritten")
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1`, job1)
	v := b1bWaitVerify(t, ctx, p, finishOp, "committed")
	if v.Proof == nil || v.Proof.Result != "finished" || v.Proof.Kind != "finish" {
		t.Fatalf("verified committed proof=%+v", v.Proof)
	}
	b := b1bBucketRow(t, ctx, p, bucketID)
	if b.ActiveUsed != 3 || b.ProofUsed != 2 || b.ProofNormal != 0 || b.ProofRecovery != 3 {
		t.Fatalf("after unknown committed finish ledger=%+v", b)
	}

	// Real socket interruption before COMMIT reaches the server: server rolls
	// back, client is UNKNOWN; explicit verification proves not committed.
	job2 := b1bJobID(t, ctx, p, "200")
	claim2 := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(620), AppID: testApp,
		Topics: []string{testOrder}, JobID: job2, Scope: scope, BucketID: bucketID,
		BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if claim2.Status != "claimed" {
		t.Fatalf("claim2=%+v", claim2)
	}
	_, proxyBefore := b1bStartCutProxy(t, ctx, p, "before_commit")
	finish2Op := b1bTestUUID(621)
	fin2 := B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{OpID: finish2Op, JobID: job2,
		LeaseToken: claim2.LeaseToken, BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: 1, ExpectedAuthRevision: 1}}
	unknown2 := proxyBefore.B1BFinish(ctx, fin2)
	if unknown2.State != B1BCommitUnknown || unknown2.Err == nil {
		t.Fatalf("pre-commit socket cut state=%s err=%v", unknown2.State, unknown2.Err)
	}
	v2 := b1bWaitVerify(t, ctx, p, finish2Op, "not_committed")
	if v2.Proof != nil {
		t.Fatalf("unexpected proof for rolled back finish=%+v", v2.Proof)
	}
	// State is unchanged and only after explicit verification may it be retried.
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND lease_token=$2::uuid`, job2, claim2.LeaseToken)
	if retry := p.B1BFinish(ctx, fin2); retry.State != B1BCommitted || retry.Status != "finished" {
		t.Fatalf("verified retry=%+v", retry)
	}
	// Duplicate finish with the same identity is idempotent across connections.
	if dup := second.B1BFinish(ctx, fin2); dup.State != B1BCommitted || dup.Status != "idempotent" {
		t.Fatalf("cross-connection duplicate finish=%+v", dup)
	}

	// Pre-commit failure in one connection leaves no business, job or ledger
	// drift observed by the other connection.
	job3 := b1bJobID(t, ctx, p, "300")
	claim3 := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(622), AppID: testApp,
		Topics: []string{testOrder}, JobID: job3, Scope: scope, BucketID: bucketID,
		BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if claim3.Status != "claimed" {
		t.Fatalf("claim3=%+v", claim3)
	}
	if _, err := p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_b1b_business; CREATE TABLE app.wh_b1b_business(id text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = p.DB.Exec(ctx, `DROP TABLE IF EXISTS app.wh_b1b_business`) })
	failOp := b1bTestUUID(623)
	fail := p.B1BFinish(ctx, B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{OpID: failOp, JobID: job3,
		LeaseToken: claim3.LeaseToken, BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: 1, ExpectedAuthRevision: 1}, Apply: func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO app.wh_b1b_business VALUES('fail')`); err != nil {
			return err
		}
		return errors.New("injected before commit")
	}})
	if fail.State != B1BConfirmedRollback {
		t.Fatalf("pre-commit fail=%+v", fail)
	}
	assertCount(t, ctx, second, 0, `SELECT count(*) FROM app.wh_b1b_business`)
	assertCount(t, ctx, second, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, failOp)
	if v := second.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: failOp, OperationStartedAt: time.Now()}); v.Status != "not_committed" {
		t.Fatalf("verified rollback=%+v", v)
	}

	// New pool simulates a process restart: persisted proofs, budget and
	// ledger remain consistent; unresolved work and recovery results survive.
	restartCfg := p.DB.Config()
	restartedPool, err := pgxpool.NewWithConfig(ctx, restartCfg)
	if err != nil {
		t.Fatal(err)
	}
	restarted := PostgresInbox{DB: restartedPool}
	report, err := restarted.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		restartedPool.Close()
		t.Fatalf("restart reconcile err=%v issues=%v", err, report.Issues)
	}
	if v := restarted.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: finishOp, OperationStartedAt: time.Now()}); v.Status != "committed" || v.Proof == nil || v.Proof.Result != "finished" {
		restartedPool.Close()
		t.Fatalf("restart verification=%+v", v)
	}
	// A fresh connection can still recover/requeue the unresolved job3 claim.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1`, job3); err != nil {
		t.Fatal(err)
	}
	rec := restarted.B1BRecoverOperation(ctx, B1BRecoverRequest{OriginalStartedAt: time.Now(), OpID: b1bTestUUID(630), OriginalOperationID: b1bTestUUID(622),
		BucketID: bucketID, BucketEpoch: epoch, JobID: job3, JobGeneration: 1, LeaseToken: claim3.LeaseToken})
	restartedPool.Close()
	if rec.State != B1BCommitted || rec.Status != "expired_requeued" {
		t.Fatalf("restart recovery=%+v", rec)
	}
	t.Log("B1B-02 concurrent claim, cross-connection visibility, real socket cut before/after COMMIT, UNKNOWN verification and restart PASS")
}

func TestWHPerfB1B02ReconcileDetectsHistoryAttributionDrift(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, _ := b1bAllocate(t, ctx, p, scope, 5, 1, 1, 1, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "800", b1bKey('h'), "webhook")); r.State != B1BCommitted || r.Status != "new" {
		t.Fatalf("admit=%+v", r)
	}
	// Disable the immutability trigger only to simulate external corruption
	// that reconciliation must detect, then restore before leaving the test.
	restored := false
	defer func() {
		if restored {
			return
		}
		_, _ = p.DB.Exec(context.Background(), `ALTER TABLE app.wh_b1b_bucket_version DISABLE TRIGGER wh_b1b_protect_version`)
		_, _ = p.DB.Exec(context.Background(), `UPDATE app.wh_b1b_bucket_version SET official_limit=5 WHERE bucket_id=$1 AND version=1`, bucketID)
		_, _ = p.DB.Exec(context.Background(), `ALTER TABLE app.wh_b1b_bucket_version ENABLE TRIGGER wh_b1b_protect_version`)
	}()
	if _, err := p.DB.Exec(ctx, `ALTER TABLE app.wh_b1b_bucket_version DISABLE TRIGGER wh_b1b_protect_version`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket_version SET official_limit=4 WHERE bucket_id=$1 AND version=1`, bucketID); err != nil {
		t.Fatal(err)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || report.Consistent() || !strings.Contains(strings.Join(report.Issues, ","), "history_or_epoch_attribution_mismatch") {
		t.Fatalf("history drift reconcile err=%v report=%+v", err, report)
	}
	// A repaired history row restores a clean snapshot.
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket_version SET official_limit=5 WHERE bucket_id=$1 AND version=1`, bucketID); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DB.Exec(ctx, `ALTER TABLE app.wh_b1b_bucket_version ENABLE TRIGGER wh_b1b_protect_version`); err != nil {
		t.Fatal(err)
	}
	restored = true
	report, err = p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("restored reconcile err=%v issues=%v", err, report.Issues)
	}
	t.Log("B1B-02 reconciliation detects historical version attribution drift PASS")
}

func TestWHPerfB1B02NewEpisodeWithDeadHistory(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 3, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "700", b1bKey('a'), "webhook")); r.State != B1BCommitted || r.Status != "new" || !r.JobNew {
		t.Fatalf("first admit=%+v", r)
	}
	oldJob := b1bJobID(t, ctx, p, "700")
	c := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(801), AppID: testApp, Topics: []string{testOrder},
		JobID: oldJob, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if c.State != B1BCommitted || c.Status != "claimed" {
		t.Fatalf("claim old=%+v", c)
	}
	term := p.B1BRetry(ctx, B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(802), JobID: oldJob, LeaseToken: c.LeaseToken,
			BucketID: bucketID, BucketEpoch: epoch, Scope: scope, ClaimedGeneration: c.Generation, ExpectedAuthRevision: 1},
		Reason: "terminal", Terminal: true,
	})
	if term.State != B1BCommitted || term.Status != "terminal" {
		t.Fatalf("terminal old=%+v", term)
	}
	// New episode for the same resource while a dead job is retained.
	r := p.B1BAdmit(ctx, b1bAdmission(scope, "700", b1bKey('b'), "webhook"))
	if r.State != B1BCommitted || r.Status != "new" || !r.ReceiptNew || !r.JobNew || r.Generation != 1 {
		t.Fatalf("new episode admit=%+v", r)
	}
	newJob := b1bJobID(t, ctx, p, "700")
	if newJob == oldJob {
		t.Fatal("new episode reused historical job row")
	}
	var oldBucket, newBucket string
	var oldDead, newDead *time.Time
	if err := p.DB.QueryRow(ctx, `SELECT
		(SELECT wh_b1b_bucket_id::text FROM app.meli_notification_jobs WHERE id=$1),
		(SELECT wh_b1b_bucket_id::text FROM app.meli_notification_jobs WHERE id=$2),
		(SELECT dead_at FROM app.meli_notification_jobs WHERE id=$1),
		(SELECT dead_at FROM app.meli_notification_jobs WHERE id=$2)`, oldJob, newJob).Scan(&oldBucket, &newBucket, &oldDead, &newDead); err != nil {
		t.Fatal(err)
	}
	if oldBucket != bucketID || newBucket != bucketID || oldDead == nil || newDead != nil {
		t.Fatalf("episode attribution old=%s/%v new=%s/%v bucket=%s", oldBucket, oldDead, newBucket, newDead, bucketID)
	}
	b := b1bBucketRow(t, ctx, p, bucketID)
	if b.OfficialUsed != 2 || b.ActiveUsed != 1 || b.DeadUsed != 1 || b.ProofUsed != 2 || b.ProofNormal != 0 || b.ProofRecovery != 1 {
		t.Fatalf("new episode ledger=%+v", b)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("new episode reconcile err=%v issues=%v", err, report.Issues)
	}
	// Adjustment refuses to run on a drifted ledger instead of masking it.
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET official_used=0 WHERE id=$1`, bucketID); err != nil {
		t.Fatal(err)
	}
	alloc := B1BAllocator{DB: p.DB}
	if _, err := alloc.Adjust(ctx, B1BAdjustRequest{BucketID: bucketID, ExpectedVersion: b.AllocationVersion,
		OfficialLimit: 6, Envelope: 3, ProofLimit: 40}); !errors.Is(err, ErrB1BReconcileRequired) {
		t.Fatalf("adjust on drifted ledger err=%v", err)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.wh_b1b_bucket SET official_used=2 WHERE id=$1`, bucketID); err != nil {
		t.Fatal(err)
	}
	t.Log("B1B-02 new episode with retained dead history, old/new attribution and reconcile guard PASS")
}

func TestWHPerfB1B03VerifyWriterActiveUnknown(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, _ := b1bAllocate(t, ctx, p, scope, 5, 1, 1, 1, 40)
	opID := b1bTestUUID(850)
	// Writer fence SHARE held before any operation lock: absence is not proof
	// of rollback because a writer may be in its pre-operation-lock window.
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := b1bLockWriter(ctx, tx); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	v := p.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: opID, OperationStartedAt: time.Now()})
	if v.State != B1BCommitUnknown || v.Status != "writer_active" || !errors.Is(v.Err, ErrB1BRecoveryFenceBusy) {
		_ = tx.Rollback(ctx)
		t.Fatalf("verify during pre-op writer window=%+v", v)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	v = p.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: opID, OperationStartedAt: time.Now()})
	if v.State != B1BCommitted || v.Status != "not_committed" {
		t.Fatalf("verify after writer rollback=%+v", v)
	}
	// Absence outside the retention window cannot prove non-commitment.
	v = p.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: b1bTestUUID(851),
		OperationStartedAt: time.Now().Add(-31 * 24 * time.Hour)})
	if v.State != B1BCommitUnknown || v.Status != "expired" || !errors.Is(v.Err, ErrB1BProofExpired) {
		t.Fatalf("verify expired window=%+v", v)
	}
	// Expired persisted evidence is not reported as committed.
	expiredOp := b1bTestUUID(852)
	if _, err := p.DB.Exec(ctx, `INSERT INTO app.wh_b1b_proof
		(operation_id,kind,result,bucket_id,store_id,owner_user_id,application_id,resolved,recorded_at,expires_at)
		VALUES($1,'claim','claimed',$2,$3,$4,$5,false,clock_timestamp()-interval '31 days',clock_timestamp()-interval '1 second')`,
		expiredOp, bucketID, testStoreA, testOwnerA, testApp); err != nil {
		t.Fatal(err)
	}
	v = p.B1BVerifyOperation(ctx, B1BVerifyRequest{OpID: expiredOp, OperationStartedAt: time.Now()})
	if v.State != B1BCommitUnknown || v.Status != "expired" || !errors.Is(v.Err, ErrB1BProofExpired) || v.Proof != nil {
		t.Fatalf("verify expired proof=%+v", v)
	}
	t.Log("B1B-03 verification keeps UNKNOWN while any writer active, reports expired beyond retention and not_committed only under fence PASS")
}

func TestWHPerfB1B02RetryCooldownRefundAndReceiptRepair(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 2, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "900", b1bKey('a'), "webhook")); r.State != B1BCommitted || r.Status != "new" {
		t.Fatalf("admit=%+v", r)
	}
	jobID := b1bJobID(t, ctx, p, "900")
	claimReq := func(n int, job string) B1BClaimRequest {
		return B1BClaimRequest{OpID: b1bTestUUID(n), AppID: testApp, Topics: []string{testOrder},
			JobID: job, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1}
	}
	// Active cooldown blocks a targeted claim even when the job row is ready.
	if _, err := p.DB.Exec(ctx, `INSERT INTO app.meli_notification_cooldowns
		(store_id,owner_user_id,parent_seller_id,application_id,available_at)
		VALUES($1,$2,$3,$4,clock_timestamp()+interval '1 hour')`,
		testStoreA, testOwnerA, testParentA, testApp); err != nil {
		t.Fatal(err)
	}
	blocked := p.B1BClaim(ctx, claimReq(901, jobID))
	if blocked.State != B1BCommitted || blocked.Status != "none" {
		t.Fatalf("cooldown claim=%+v", blocked)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_cooldowns SET available_at=clock_timestamp()-interval '1 second'
		WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4`,
		testStoreA, testOwnerA, testParentA, testApp); err != nil {
		t.Fatal(err)
	}
	c1 := p.B1BClaim(ctx, claimReq(902, jobID))
	if c1.State != B1BCommitted || c1.Status != "claimed" || c1.Attempts != 1 {
		t.Fatalf("claim1=%+v", c1)
	}
	// Non-terminal refund retry releases attempt and writes cooldown, while
	// converting the reserved outcome unit to used.
	retry1 := p.B1BRetry(ctx, B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(903), JobID: jobID, LeaseToken: c1.LeaseToken,
			BucketID: bucketID, BucketEpoch: epoch, Scope: scope, ClaimedGeneration: c1.Generation, ExpectedAuthRevision: 1},
		Reason: "deferred_transient", RefundAttempt: true, Cooldown: time.Hour,
	})
	if retry1.State != B1BCommitted || retry1.Status != "retried" {
		t.Fatalf("retry1=%+v", retry1)
	}
	row := b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 1 || row.DeadUsed != 0 || row.ProofUsed != 2 || row.ProofNormal != 0 || row.ProofRecovery != 1 {
		t.Fatalf("after retry1 ledger=%+v", row)
	}
	var attempts int
	if err := p.DB.QueryRow(ctx, `SELECT attempts FROM app.meli_notification_jobs WHERE id=$1`, jobID).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("refunded attempts=%d err=%v", attempts, err)
	}
	if r := p.B1BClaim(ctx, claimReq(904, jobID)); r.Status != "none" {
		t.Fatalf("claim during cooldown=%+v", r)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_cooldowns SET available_at=clock_timestamp()-interval '1 hour'
		WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3 AND application_id=$4`,
		testStoreA, testOwnerA, testParentA, testApp); err != nil {
		t.Fatal(err)
	}
	c2 := p.B1BClaim(ctx, claimReq(905, jobID))
	if c2.State != B1BCommitted || c2.Status != "claimed" || c2.Attempts != 1 || c2.Generation != 1 {
		t.Fatalf("claim2=%+v", c2)
	}
	// The preserved 24h deferred window terminates even with RefundAttempt.
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_jobs SET pending_since=clock_timestamp()-interval '25 hours' WHERE id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	retry2 := p.B1BRetry(ctx, B1BRetryRequest{
		B1BLeaseRequest: B1BLeaseRequest{OpID: b1bTestUUID(906), JobID: jobID, LeaseToken: c2.LeaseToken,
			BucketID: bucketID, BucketEpoch: epoch, Scope: scope, ClaimedGeneration: c2.Generation, ExpectedAuthRevision: 1},
		Reason: "deferred_expired", RefundAttempt: true,
	})
	if retry2.State != B1BCommitted || retry2.Status != "terminal" {
		t.Fatalf("retry2 24h deferred=%+v", retry2)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 0 || row.DeadUsed != 1 || row.ProofUsed != 4 || row.ProofNormal != 0 || row.ProofRecovery != 0 {
		t.Fatalf("after deferred terminal ledger=%+v", row)
	}
	// Receipt repair requires actual retention expiry and records actual delta.
	r := p.B1BAdmit(ctx, b1bAdmission(scope, "901", b1bKey('b'), "webhook"))
	if r.State != B1BCommitted || r.Status != "new" {
		t.Fatalf("admit 901=%+v", r)
	}
	var receiptID string
	if err := p.DB.QueryRow(ctx, `SELECT id::text FROM app.meli_notification_inbox
		WHERE store_id=$1 AND application_id=$2 AND resource_id='901'`, testStoreA, testApp).Scan(&receiptID); err != nil {
		t.Fatal(err)
	}
	repairReq := func(op string) B1BRepairRequest {
		return B1BRepairRequest{OpID: op, Kind: "receipt", TargetID: receiptID, BucketID: bucketID,
			BucketEpoch: epoch, Reason: "expired_receipt"}
	}
	early := p.B1BRepair(ctx, repairReq(b1bTestUUID(910)))
	if early.State != B1BConfirmedRollback || !errors.Is(early.Err, ErrB1BBucketState) {
		t.Fatalf("early receipt repair=%+v", early)
	}
	if _, err := p.DB.Exec(ctx, `UPDATE app.meli_notification_inbox SET enqueued_at=clock_timestamp()-interval '8 days' WHERE id=$1`, receiptID); err != nil {
		t.Fatal(err)
	}
	repaired := p.B1BRepair(ctx, repairReq(b1bTestUUID(910)))
	if repaired.State != B1BCommitted || repaired.Status != "deleted" {
		t.Fatalf("receipt repair=%+v", repaired)
	}
	row = b1bBucketRow(t, ctx, p, bucketID)
	if row.OfficialUsed != 1 || row.ActiveUsed != 1 || row.ProofUsed != 5 || row.ProofRecovery != 1 {
		t.Fatalf("after receipt repair ledger=%+v", row)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("receipt repair reconcile err=%v issues=%v", err, report.Issues)
	}
	t.Log("B1B-02 claim cooldown, nonterminal refund/cooldown retry, 24h deferred terminal and receipt repair PASS")
}

func TestWHPerfB1B03RecoveryLiveLeaseAndSuperseded(t *testing.T) {
	ctx, p := b1bSetup(t)
	scope := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	bucketID, epoch := b1bAllocate(t, ctx, p, scope, 5, 1, 2, 2, 40)
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('a'), "webhook")); r.State != B1BCommitted || r.Status != "new" {
		t.Fatalf("admit=%+v", r)
	}
	jobID := b1bJobID(t, ctx, p, "100")
	claimOp := b1bTestUUID(950)
	c1 := p.B1BClaim(ctx, B1BClaimRequest{OpID: claimOp, AppID: testApp, Topics: []string{testOrder},
		JobID: jobID, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if c1.State != B1BCommitted || c1.Status != "claimed" {
		t.Fatalf("claim=%+v", c1)
	}
	before := b1bBucketRow(t, ctx, p, bucketID)
	// Valid live lease: recovery is read-only and returns the existing claim.
	liveOp := b1bTestUUID(951)
	live := p.B1BRecoverOperation(ctx, B1BRecoverRequest{
		OpID: liveOp, OriginalOperationID: claimOp, OriginalStartedAt: time.Now(),
		BucketID: bucketID, BucketEpoch: epoch, JobID: jobID,
		JobGeneration: c1.Generation, LeaseToken: c1.LeaseToken,
	})
	if live.State != B1BCommitted || live.Status != "claimed" || live.Proof == nil {
		t.Fatalf("live lease recovery=%+v", live)
	}
	if after := b1bBucketRow(t, ctx, p, bucketID); after != before {
		t.Fatalf("live lease recovery drifted %+v -> %+v", before, after)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1`, liveOp)
	// A newer generation supersedes the old claim even though the old lease
	// token remains stored until recovery releases it.
	if r := p.B1BAdmit(ctx, b1bAdmission(scope, "100", b1bKey('b'), "webhook")); r.State != B1BCommitted || r.Status != "merged" || r.Generation != 2 {
		t.Fatalf("merge=%+v", r)
	}
	supOp := b1bTestUUID(952)
	sup := p.B1BRecoverOperation(ctx, B1BRecoverRequest{
		OpID: supOp, OriginalOperationID: claimOp, OriginalStartedAt: time.Now(),
		BucketID: bucketID, BucketEpoch: epoch, JobID: jobID,
		JobGeneration: c1.Generation, LeaseToken: c1.LeaseToken,
	})
	if sup.State != B1BCommitted || sup.Status != "superseded_requeued" || sup.Proof == nil {
		t.Fatalf("superseded recovery=%+v", sup)
	}
	row := b1bBucketRow(t, ctx, p, bucketID)
	if row.ActiveUsed != 1 || row.DeadUsed != 0 || row.ProofUsed != 2 || row.ProofNormal != 0 || row.ProofRecovery != 1 {
		t.Fatalf("after superseded recovery ledger=%+v", row)
	}
	var gen int64
	var leaseToken *string
	if err := p.DB.QueryRow(ctx, `SELECT generation,lease_token::text FROM app.meli_notification_jobs WHERE id=$1`, jobID).Scan(&gen, &leaseToken); err != nil {
		t.Fatal(err)
	}
	if gen != 2 || leaseToken != nil {
		t.Fatalf("superseded job gen=%d lease=%v", gen, leaseToken)
	}
	c2 := p.B1BClaim(ctx, B1BClaimRequest{OpID: b1bTestUUID(953), AppID: testApp, Topics: []string{testOrder},
		JobID: jobID, Scope: scope, BucketID: bucketID, BucketEpoch: epoch, ExpectedAuthRevision: 1})
	if c2.State != B1BCommitted || c2.Status != "claimed" || c2.Generation != 2 || c2.Attempts != 1 {
		t.Fatalf("claim next gen=%+v", c2)
	}
	fin := p.B1BFinish(ctx, B1BFinishRequest{B1BLeaseRequest: B1BLeaseRequest{
		OpID: b1bTestUUID(954), JobID: jobID, LeaseToken: c2.LeaseToken,
		BucketID: bucketID, BucketEpoch: epoch, Scope: scope,
		ClaimedGeneration: c2.Generation, ExpectedAuthRevision: 1}})
	if fin.State != B1BCommitted || fin.Status != "finished" {
		t.Fatalf("finish=%+v", fin)
	}
	report, err := p.B1BReconcile(ctx, bucketID)
	if err != nil || !report.Consistent() {
		t.Fatalf("reconcile err=%v issues=%v", err, report.Issues)
	}
	t.Log("B1B-03 live-lease read-only recovery and superseded-generation requeue recovery PASS")
}

// Retained historical slice-1 candidate test (rollback-only prototype).
// Full stage-2 evidence is provided by the B1B-01..03 tests above.
// Stage 2 first slice: execute against the existing migrated receipt/job
// relations, using a candidate ledger in a rollback-only transaction.
// Do not register this DDL or wire it to the live receiver.
const b1bLedgerDDL = `
CREATE TABLE app.wh_b1b_bucket (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    epoch uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    application_id text NOT NULL,
    UNIQUE (store_id,owner_user_id,application_id),
    FOREIGN KEY (store_id,owner_user_id)
        REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE RESTRICT,
    official_limit integer NOT NULL CHECK (official_limit BETWEEN 0 AND 20000),
    compensation_limit integer NOT NULL CHECK (compensation_limit BETWEEN 0 AND 20000),
    active_limit integer NOT NULL CHECK (active_limit BETWEEN 0 AND envelope),
    envelope integer NOT NULL CHECK (envelope BETWEEN 0 AND 20000),
    official_used integer NOT NULL DEFAULT 0 CONSTRAINT b1b_official_bound CHECK (official_used BETWEEN 0 AND official_limit),
    compensation_used integer NOT NULL DEFAULT 0 CONSTRAINT b1b_compensation_bound CHECK (compensation_used BETWEEN 0 AND compensation_limit),
    active_used integer NOT NULL DEFAULT 0 CONSTRAINT b1b_active_bound CHECK (active_used BETWEEN 0 AND active_limit),
    dead_used integer NOT NULL DEFAULT 0 CHECK (dead_used >= 0),
    CONSTRAINT b1b_envelope_bound CHECK (active_used + dead_used <= envelope)
);
ALTER TABLE app.wh_b1b_bucket ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.wh_b1b_bucket FROM PUBLIC;
`

// A candidate admission transaction for the scoped stage-2 case only.
// The receipt identity is unchanged. Use two statements for job insert vs
// generation update: an actual INSERT row count, not xmax or accepted_new,
// distinguishes the extra active resource. The existing global transaction
// guard is retained for this slice; phase 3 replaces it only after joint tests.
func b1bAdmit(ctx context.Context, tx pgx.Tx, store, owner, parent, child, resource, key, source string) error {
	if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO app.meli_notification_inbox
		    (store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,
		     topic,resource_id,event_key,source_received_at,source)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,clock_timestamp(),$9)
		ON CONFLICT (store_id,owner_user_id,application_id,notification_user_id,topic,resource_id,event_key)
		DO NOTHING`, store, owner, parent, testApp, child, testOrder, resource, key, source)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// Official and missed-feed share retention; the short-retention
		// compensation namespace must not silently confirm a collision.
		var sameClass bool
		err = tx.QueryRow(ctx, `SELECT (source='compensation')=($8='compensation')
			FROM app.meli_notification_inbox WHERE store_id=$1 AND owner_user_id=$2
			  AND application_id=$3 AND notification_user_id=$4 AND topic=$5
			  AND resource_id=$6 AND event_key=$7`,
			store, owner, testApp, child, testOrder, resource, key, source).Scan(&sameClass)
		if err == nil && !sameClass {
			return errors.New("B1B candidate receipt retention conflict")
		}
		return err
	}
	tag, err = tx.Exec(ctx, `
		INSERT INTO app.meli_notification_jobs
		    (store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id)
		VALUES($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id)
		WHERE dead_at IS NULL DO NOTHING`, store, owner, parent, testApp, child, testOrder, resource)
	if err != nil {
		return err
	}
	active := tag.RowsAffected()
	if active == 0 {
		tag, err = tx.Exec(ctx, `
			UPDATE app.meli_notification_jobs
			SET generation=generation+1,notification_user_id=$5,attempts=0,
			    pending_since=clock_timestamp(),last_failure=NULL
			WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
			  AND application_id=$4 AND topic=$6 AND resource_id=$7 AND dead_at IS NULL`,
			store, owner, parent, testApp, child, testOrder, resource)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("B1B candidate active job changed")
		}
	}
	tag, err = tx.Exec(ctx, `
		UPDATE app.wh_b1b_bucket SET
		  official_used=official_used+CASE WHEN $4='compensation' THEN 0 ELSE 1 END,
		  compensation_used=compensation_used+CASE WHEN $4='compensation' THEN 1 ELSE 0 END,
		  active_used=active_used+$5::integer
		WHERE store_id=$1 AND owner_user_id=$2 AND application_id=$3`, store, owner, testApp, source, active)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("B1B candidate missing allocation")
	}
	return err
}

func TestWHPerfB1BReceiptJobConservation(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(b1bLedgerDDL, pgx.QueryExecModeSimpleProtocol)
	// Synthetic allocation only; no proposed production quantities.
	exec(`INSERT INTO app.wh_b1b_bucket
		(store_id,owner_user_id,application_id,official_limit,compensation_limit,active_limit,envelope)
		VALUES ($1,$2,$5,2,1,1,1),($3,$4,$5,2,1,2,2)`,
		testStoreA, testOwnerA, testStoreB, testOwnerB, testApp)
	var ro, rc, a, envelope int
	if err := tx.QueryRow(ctx, `SELECT sum(official_limit),sum(compensation_limit),sum(active_limit),sum(envelope)
		FROM app.wh_b1b_bucket`).Scan(&ro, &rc, &a, &envelope); err != nil ||
		ro != 4 || rc != 2 || a != 3 || envelope != 3 || ro+rc > queueCapacity || envelope > queueCapacity {
		t.Fatalf("allocation official=%d compensation=%d active=%d envelope=%d err=%v", ro, rc, a, envelope, err)
	}
	// Exact reconciliation on the same protected transaction snapshot.
	want := func(store string, official, compensation, active, dead int) {
		t.Helper()
		var actual, ledger [4]int
		err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM app.meli_notification_inbox i WHERE i.store_id=b.store_id AND i.owner_user_id=b.owner_user_id AND i.application_id=b.application_id AND source<>'compensation'),
			(SELECT count(*) FROM app.meli_notification_inbox i WHERE i.store_id=b.store_id AND i.owner_user_id=b.owner_user_id AND i.application_id=b.application_id AND source='compensation'),
			(SELECT count(*) FROM app.meli_notification_jobs j WHERE j.store_id=b.store_id AND j.owner_user_id=b.owner_user_id AND j.application_id=b.application_id AND dead_at IS NULL),
			(SELECT count(*) FROM app.meli_notification_jobs j WHERE j.store_id=b.store_id AND j.owner_user_id=b.owner_user_id AND j.application_id=b.application_id AND dead_at IS NOT NULL),
			official_used,compensation_used,active_used,dead_used
			FROM app.wh_b1b_bucket b WHERE store_id=$1 AND application_id=$2`, store, testApp).
			Scan(&actual[0], &actual[1], &actual[2], &actual[3], &ledger[0], &ledger[1], &ledger[2], &ledger[3])
		expected := [4]int{official, compensation, active, dead}
		if err != nil || actual != expected || ledger != expected {
			t.Fatalf("store=%s actual=%v ledger=%v expected=%v err=%v", store, actual, ledger, expected, err)
		}
	}
	admit := func(resource, key, source string, capacity bool) {
		t.Helper()
		exec("SAVEPOINT b1b_admit")
		err := b1bAdmit(ctx, tx, testStoreA, testOwnerA, testParentA, testChildA, resource, key, source)
		if capacity {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23514" ||
				(pgErr.ConstraintName != "b1b_official_bound" &&
					pgErr.ConstraintName != "b1b_compensation_bound" &&
					pgErr.ConstraintName != "b1b_active_bound" &&
					pgErr.ConstraintName != "b1b_envelope_bound") {
				t.Fatalf("expected ledger check violation, got %v", err)
			}
			exec("ROLLBACK TO SAVEPOINT b1b_admit")
		} else if err != nil {
			t.Fatal(err)
		}
		exec("RELEASE SAVEPOINT b1b_admit")
	}
	k1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	k2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	k3 := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	want(testStoreA, 0, 0, 0, 0)
	admit("100", k1, "webhook", false)
	want(testStoreA, 1, 0, 1, 0)
	admit("100", k2, "webhook", false)
	want(testStoreA, 2, 0, 1, 0)
	admit("100", k2, "webhook", false) // duplicate at full receipt limit
	want(testStoreA, 2, 0, 1, 0)
	var generation int
	if err := tx.QueryRow(ctx, `SELECT generation FROM app.meli_notification_jobs
		WHERE store_id=$1 AND application_id=$2`, testStoreA, testApp).Scan(&generation); err != nil || generation != 2 {
		t.Fatalf("duplicate must not advance generation: %d %v", generation, err)
	}
	admit("100", k3, "webhook", true)
	want(testStoreA, 2, 0, 1, 0)
	admit("200", k3, "compensation", true) // receipt space, no job space
	want(testStoreA, 2, 0, 1, 0)
	want(testStoreB, 0, 0, 0, 0) // no implicit borrowing
	admit("100", k3, "compensation", false)
	want(testStoreA, 2, 1, 1, 0)
	// A cross-retention collision must not confirm a short-lived receipt
	// as a durable official duplicate (or vice versa).
	exec("SAVEPOINT b1b_source")
	if err := b1bAdmit(ctx, tx, testStoreA, testOwnerA, testParentA, testChildA, "100", k1, "compensation"); err == nil {
		t.Fatal("expected retention class conflict")
	}
	exec("ROLLBACK TO SAVEPOINT b1b_source")
	exec("RELEASE SAVEPOINT b1b_source")
	want(testStoreA, 2, 1, 1, 0)

	// Two independent resources in bucket B expose UPDATE FROM's
	// multiple-source-row trap. Group actual affected rows before debiting.
	for _, resource := range []string{"100", "200"} {
		if err := b1bAdmit(ctx, tx, testStoreB, testOwnerB, testParentB, testChildB, resource, k1, "webhook"); err != nil {
			t.Fatal(err)
		}
	}
	want(testStoreB, 2, 0, 2, 0)
	terminal := func(store string) {
		t.Helper()
		var moved, recorded int
		err := tx.QueryRow(ctx, `WITH moved AS (
			UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp(),lease_token=NULL,lease_until=NULL
			WHERE store_id=$1 AND application_id=$2 AND dead_at IS NULL
			RETURNING store_id,owner_user_id,application_id
		), delta AS (
			SELECT store_id,owner_user_id,application_id,count(*)::integer AS n FROM moved
			GROUP BY store_id,owner_user_id,application_id
		), recorded AS (
			UPDATE app.wh_b1b_bucket b SET active_used=active_used-m.n,dead_used=dead_used+m.n
			FROM delta m WHERE (b.store_id,b.owner_user_id,b.application_id)=(m.store_id,m.owner_user_id,m.application_id)
			RETURNING m.n
		) SELECT (SELECT count(*) FROM moved),COALESCE((SELECT sum(n) FROM recorded),0)`,
			store, testApp).Scan(&moved, &recorded)
		if err != nil || moved != recorded {
			t.Fatalf("terminal moved=%d recorded=%d err=%v", moved, recorded, err)
		}
	}
	terminal(testStoreA)
	want(testStoreA, 2, 1, 0, 1)
	terminal(testStoreA)
	want(testStoreA, 2, 1, 0, 1)
	terminal(testStoreB)
	want(testStoreB, 2, 0, 0, 2)

	// Only actual expired dead rows release the original bucket envelope.
	exec(`UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()-interval '31 days'
		WHERE store_id=$1 AND resource_id='100'`, testStoreB)
	var removed, debited int
	err = tx.QueryRow(ctx, `WITH removed AS (
		DELETE FROM app.meli_notification_jobs
		WHERE store_id=$1 AND application_id=$2 AND dead_at<clock_timestamp()-interval '30 days'
		RETURNING store_id,owner_user_id,application_id
	), delta AS (
		SELECT store_id,owner_user_id,application_id,count(*)::integer AS n FROM removed
		GROUP BY store_id,owner_user_id,application_id
	), debited AS (
		UPDATE app.wh_b1b_bucket b SET dead_used=dead_used-m.n FROM delta m
		WHERE (b.store_id,b.owner_user_id,b.application_id)=(m.store_id,m.owner_user_id,m.application_id)
		RETURNING m.n
	) SELECT (SELECT count(*) FROM removed),COALESCE((SELECT sum(n) FROM debited),0)`,
		testStoreB, testApp).Scan(&removed, &debited)
	if err != nil || removed != 1 || debited != 1 {
		t.Fatalf("dead prune removed=%d debited=%d err=%v", removed, debited, err)
	}
	want(testStoreB, 2, 0, 0, 1)
	t.Log("B1B first slice: real migrated receipt/job rows; duplicate, merge, fixed bucket denial, rollback and A-to-D conservation")
}
