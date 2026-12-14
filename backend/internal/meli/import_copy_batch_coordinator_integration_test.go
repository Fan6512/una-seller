package meli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestWB06D35CCoordinatorClaimIsKindScopedAndLeased(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}

	// A released child is due first, but the coordinator claim must not take it.
	f.releaseGroup(t, ctx)
	secondID, err := s.createCopyBatchRecord(ctx, f.owner, wb06D35BInput(
		"aa000000-0000-4000-8000-000000000290", f.store, "MLB900290", "MLB900291"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.BatchID != secondID || claimed.ID == "" || claimed.Owner != f.owner ||
		claimed.Lease == "" || claimed.State != "running" || claimed.Attempts != 1 {
		t.Fatalf("unexpected coordinator claim: %+v want batch=%s", claimed, secondID)
	}
	var childState string
	if err := f.db.QueryRow(ctx, `SELECT state FROM app.meli_copy_tasks
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND task_kind='batch_group_copy'`,
		f.owner, f.batch).Scan(&childState); err != nil {
		t.Fatal(err)
	}
	if childState != "queued" {
		t.Fatalf("coordinator claim changed child task state: %s", childState)
	}
	var recovery *string
	var taskGETs int
	if err := f.db.QueryRow(ctx, `SELECT identity_recovery_state,provider_get_attempts_reserved
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, claimed.ID).Scan(&recovery, &taskGETs); err != nil {
		t.Fatal(err)
	}
	if recovery != nil || taskGETs != 0 {
		t.Fatalf("batch_resolve must retain NULL recovery marker and zero task-local GET counter: recovery=%v taskGETs=%d", recovery, taskGETs)
	}
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("single-copy claim crossed into batch task: %v", err)
	}
}

func TestWB06D35CCoordinatorIdentityReadBuildsFamilyProofOncePerMember(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var merchant string
	if err := db.QueryRow(ctx, "SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid", store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	const child = "987654"
	markets := "[{\"user_id\":987654,\"site_id\":\"MLM\",\"logistic_type\":\"remote\"}]"
	accessCipher, err := s.cipher.Seal("synthetic_copy_access", tokenAAD(owner, merchant, "access"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_ciphertext=$3,access_token_expires_at=clock_timestamp()+interval '3 hours',marketplaces=$4::jsonb,marketplaces_status='verified' WHERE owner_user_id=$1::uuid AND id=$2::uuid", owner, store, accessCipher, markets); err != nil {
		t.Fatal(err)
	}

	linkU1 := fmt.Sprintf("{\"item_id\":\"MLM11\",\"site_id\":\"MLM\",\"logistic_type\":\"remote\",\"user_id\":%s,\"seller_id\":%s,\"user_product_id\":\"MLMU11\",\"parent_id\":\"CBT1\",\"parent_user_id\":%s,\"parent_user_product_id\":\"CBTU1\",\"siteless_user_product_id\":\"U1\"}", child, child, merchant)
	linkU2 := fmt.Sprintf("{\"item_id\":\"MLM21\",\"site_id\":\"MLM\",\"logistic_type\":\"remote\",\"user_id\":%s,\"seller_id\":%s,\"user_product_id\":\"MLMU21\",\"parent_id\":\"CBT2\",\"parent_user_id\":%s,\"parent_user_product_id\":\"CBTU2\",\"siteless_user_product_id\":\"U2\"}", child, child, merchant)
	fixtures := map[string]string{
		"/marketplace/items/MLM11?include_attributes=all": "{\"id\":\"MLM11\",\"site_id\":\"MLM\",\"seller_id\":987654,\"user_logistic_type\":\"remote\",\"cbt_item_id\":\"CBT1\",\"user_product_id\":\"MLMU11\",\"siteless_user_product_id\":\"U1\",\"family_id\":601}",
		"/marketplace/items/CBT1?include_attributes=all":  fmt.Sprintf("{\"id\":\"CBT1\",\"site_id\":\"CBT\",\"seller_id\":%s,\"user_product_id\":\"CBTU1\",\"siteless_user_product_id\":\"U1\",\"marketplace_items\":[%s]}", merchant, linkU1),
		"/user-products/U1":                     fmt.Sprintf("{\"id\":\"U1\",\"user_id\":%s,\"family_id\":500}", merchant),
		"/sites/CBT/user-products-families/500": fmt.Sprintf("{\"family_id\":500,\"user_id\":%s,\"user_products_ids\":[\"U1\",\"U2\"]}", merchant),
		"/marketplace/user-products/U1/mapping": fmt.Sprintf("[{\"item_id\":\"CBT1\",\"user_product_id\":\"CBTU1\",\"parent_user_product_id\":\"CBTU1\",\"owner_id\":%s,\"site_id\":\"CBT\",\"siteless_user_product_id\":\"U1\",\"site_items\":[%s]}]", merchant, linkU1),
		"/user-products/MLMU11":                 fmt.Sprintf("{\"id\":\"MLMU11\",\"user_id\":%s,\"family_id\":601}", child),
		"/marketplace/user-products/U2/mapping": fmt.Sprintf("[{\"item_id\":\"CBT2\",\"user_product_id\":\"CBTU2\",\"parent_user_product_id\":\"CBTU2\",\"owner_id\":%s,\"site_id\":\"CBT\",\"siteless_user_product_id\":\"U2\",\"site_items\":[%s]}]", merchant, linkU2),
	}
	calls := make(map[string]int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic_copy_access" {
			t.Errorf("provider request did not use the snapshotted access token: %q", r.Header.Get("Authorization"))
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		path := r.URL.RequestURI()
		calls[path]++
		body, ok := fixtures[path]
		if !ok {
			t.Errorf("unexpected provider GET %s", path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	s.apiURL = server.URL

	selection := copyBatchSelection{StoreID: store, Site: "MLM", Logistic: "remote", ItemID: "MLM11"}
	const batch = "22222222-2222-4222-8222-222222222222"
	budget := copyBatchCoordinatorGETBudget{
		started: time.Now(), attempts: copyBatchCoordinatorMaxStepGET,
		reserve: func(context.Context, copyBatchCoordinatorTask) error {
			t.Fatal("paused step reserved a GET")
			return nil
		},
	}
	paused, err := s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &copyBatchFamilyProgress{}, func(get importGetter) importGetter {
		return budget.wrap(ctx, get)
	})
	if err != nil || !errors.Is(paused.Cause, ErrCopyBatchCoordinatorStepYield) {
		t.Fatalf("expected step yield, cause=%v err=%v", paused.Cause, err)
	}
	plan, err := planCopyBatchWithFamilyProof(owner, batch, []copyBatchSelection{selection}, []copyBatchResolution{paused})
	if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || len(plan.Groups)+len(plan.Unresolved)+len(plan.Rejected) != 0 {
		t.Fatalf("paused selection entered plan: %+v err=%v", plan, err)
	}

	resolution, err := s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &copyBatchFamilyProgress{}, nil)
	if err != nil || resolution.State != copyBatchResolved || resolution.Cause != nil ||
		resolution.Identity == nil || resolution.Identity.FamilyProof == nil {
		t.Fatalf("Family identity read did not resolve with proof: state=%s cause=%v err=%v", resolution.State, resolution.Cause, err)
	}
	plan, err = planCopyBatchWithFamilyProof(owner, batch, []copyBatchSelection{selection}, []copyBatchResolution{resolution})
	if err != nil || len(plan.Groups) != 1 || plan.Groups[0].Blocked {
		t.Fatalf("retry failed to produce an unblocked group: %+v err=%v", plan, err)
	}
	if !slices.Equal(resolution.Identity.FamilyProof.MemberIDs, []string{"U1", "U2"}) {
		t.Fatalf("Family proof member coverage=%v", resolution.Identity.FamilyProof.MemberIDs)
	}
	for member, want := range map[string]int{"U1": 1, "U2": 1} {
		path := "/marketplace/user-products/" + member + "/mapping"
		if calls[path] != want {
			t.Fatalf("Family member %s mapping GET count=%d want=%d; all calls=%v", member, calls[path], want, calls)
		}
	}

	var progress copyBatchFamilyProgress
	paused, err = s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &progress, func(get importGetter) importGetter {
		return func(path string, target any) error {
			if path == "/marketplace/user-products/U2/mapping" {
				return ErrCopyBatchCoordinatorStepYield
			}
			return get(path, target)
		}
	})
	if err != nil || !errors.Is(paused.Cause, ErrCopyBatchCoordinatorStepYield) || progress.Prefix == nil {
		t.Fatalf("missing Family cursor: cause=%v err=%v", paused.Cause, err)
	}
	retained := progress
	stale := progress
	stale.AccessHash[0] ^= 1
	rejected, err := s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &stale, func(importGetter) importGetter {
		t.Fatal("authorization drift reached provider")
		return nil
	})
	if err != nil || !errors.Is(rejected.Cause, ErrListingAuthorizationChanged) || stale.Prefix != nil {
		t.Fatalf("stale cursor survived authorization drift: cause=%v err=%v", rejected.Cause, err)
	}
	resumed, err := s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &progress, nil)
	if err != nil || resumed.State != copyBatchResolved || progress.Prefix != nil ||
		!copyBatchFamilyProofSemanticEqual(*resolution.Identity.FamilyProof, *resumed.Identity.FamilyProof) {
		t.Fatalf("resumed identity differs: cause=%v err=%v", resumed.Cause, err)
	}
	timed, err := s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &copyBatchFamilyProgress{}, func(importGetter) importGetter {
		return func(string, any) error { return context.DeadlineExceeded }
	})
	if err != nil || !errors.Is(timed.Cause, context.DeadlineExceeded) {
		t.Fatalf("transport timeout misclassified: %v %v", err, timed.Cause)
	}
	expired, stop := context.WithDeadlineCause(ctx, time.Now().Add(-time.Second), ErrCopyBatchCoordinatorStepYield)
	defer stop()
	scopeTimeout, err := s.readCopyBatchIdentityWithFamilyProof(expired, owner, selection, &retained, nil)
	if err != nil || !errors.Is(scopeTimeout.Cause, ErrCopyBatchCoordinatorStepYield) || retained.Prefix == nil {
		t.Fatalf("scope lookup lost step yield: %v %v", err, scopeTimeout.Cause)
	}
}

func TestWB06D35CCoordinatorExhaustionAfterRelease(t *testing.T) {
	for _, want := range []string{"copying", "partial", "completed", "sealed rejection"} {
		t.Run(want, func(t *testing.T) {
			rejected := want == "sealed rejection"
			if rejected {
				want = "partial"
			}
			useWB06D35AIsolatedTestDatabase(t)
			count := 3
			if want == "completed" {
				count = 2
			}
			f, ctx := newWB06D34BFixtureCount(t, count)
			f.keepCoordinator = true
			if rejected {
				if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$2,state='rejected',reason_code='site_not_authorized' WHERE batch_id=$1::uuid AND ordinal=3`, f.batch, f.merchant); err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$2
 WHERE batch_id=$1::uuid AND ordinal=3`, f.batch, f.merchant+"9"); err != nil {
				t.Fatal(err)
			}
			group, child := f.releaseGroup(t, ctx)
			if want != "copying" {
				f.completeGroup(t, ctx, group, child)
			}
			if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='running',lease_token=gen_random_uuid(),
 lease_until=clock_timestamp()-interval '1 second',failures=$2,attempts=5 WHERE id=$1::uuid`, f.coordinator, maxCopyFailures-1); err != nil {
				t.Fatal(err)
			}
			s := &Service{db: f.db}
			for i := 0; i < 2; i++ {
				if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("claim %d: %v", i, err)
				}
			}
			var batch, coordinator, childState string
			var clean bool
			err := f.db.QueryRow(ctx, `SELECT b.state,t.state,c.state,
 (b.finished_at IS NULL)=(b.state='copying') AND t.lease_token IS NULL AND t.failures=$4 AND t.attempts=5 AND
 NOT EXISTS (SELECT 1 FROM app.meli_copy_batch_selections WHERE batch_id=b.id AND
 ((ordinal<=2 AND (state<>'grouped' OR group_id IS DISTINCT FROM $5::uuid)) OR
 (ordinal=3 AND (state<>CASE WHEN $6 THEN 'rejected' ELSE 'needs_review' END OR reason_code<>CASE WHEN $6 THEN 'site_not_authorized' ELSE 'retry_exhausted' END))))
 FROM app.meli_copy_batches b JOIN app.meli_copy_tasks t ON t.batch_id=b.id
 JOIN app.meli_copy_tasks c ON c.batch_id=b.id WHERE b.id=$1::uuid AND t.id=$2::uuid AND c.id=$3::uuid`,
				f.batch, f.coordinator, child, maxCopyFailures, group, rejected).Scan(&batch, &coordinator, &childState, &clean)
			wantChild, wantCoordinator := "completed", "needs_review"
			if want == "copying" {
				wantChild = "queued"
			}
			if want == "completed" {
				wantCoordinator = "resolved"
			}
			if err != nil || !clean || batch != want || coordinator != wantCoordinator || childState != wantChild {
				t.Fatalf("batch=%s task=%s child=%s clean=%t err=%v", batch, coordinator, childState, clean, err)
			}
		})
	}
}

func TestWB06D35CCoordinatorSealedRejectionsSurviveExhaustion(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET merchant_id=$2,state='rejected',
 reason_code='site_not_authorized' WHERE batch_id=$1::uuid`, f.batch, f.merchant); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_batches SET sealed_merchant_partitions=$2::jsonb
 WHERE id=$1::uuid`, f.batch, wb06PartitionJSON(t, f.merchant, "active", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='running',failures=$2,
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second'
 WHERE id=$1::uuid`, f.coordinator, maxCopyFailures-1); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Service{db: f.db}
	if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	var kept int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches b JOIN app.meli_copy_batch_selections s
 ON s.batch_id=b.id WHERE b.id=$1::uuid AND b.state='needs_review' AND s.state='rejected'
 AND s.reason_code='site_not_authorized'`, f.batch).Scan(&kept); err != nil || kept != 2 {
		t.Fatalf("kept=%d err=%v", kept, err)
	}
}

func TestWB06D35CCoordinatorTransientFailureBudget(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}
	for i := 0; i < maxCopyFailures; i++ {
		task, err := s.claimCopyBatchCoordinatorTask(ctx)
		if err != nil || task.Failures != i {
			t.Fatalf("claim %d failures=%d err=%v", i, task.Failures, err)
		}
		for _, cause := range []error{ErrCopyBatchCoordinatorStepYield, context.Canceled, ListingPlatformError(429), &importMigrationWaitError{}} {
			if err := s.retryCopyBatchCoordinatorFailure(ctx, task, cause, time.Second); !errors.Is(err, cause) {
				t.Fatalf("charged %v: %v", cause, err)
			}
		}
		cause := error(context.DeadlineExceeded)
		if i%2 == 1 {
			cause = ListingPlatformError(503)
		}
		if err := s.retryCopyBatchCoordinatorFailure(ctx, task, cause, time.Second); err != nil {
			t.Fatal(err)
		}
		if err := s.retryCopyBatchCoordinatorFailure(ctx, task, cause, time.Second); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
			t.Fatalf("duplicate: %v", err)
		}
		if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp() WHERE id=$1::uuid AND state='retry_wait'`, f.coordinator); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := f.db.QueryRow(ctx, `SELECT t.failures=$2 AND t.state='needs_review' AND t.error_code='retry_exhausted' AND b.state='needs_review'
 FROM app.meli_copy_tasks t JOIN app.meli_copy_batches b ON b.id=t.batch_id WHERE t.id=$1::uuid`, f.coordinator, maxCopyFailures).Scan(&ok); err != nil || !ok {
		t.Fatalf("failure budget not settled: %v", err)
	}
}

func wb06CheckpointRows(t *testing.T, ctx context.Context, f *wb06D34BFixture, task copyBatchCoordinatorTask, merchant string, first, last int) ([]copyBatchPending, copyBatchWork) {
	t.Helper()
	if _, err := f.db.Exec(ctx, "UPDATE app.meli_copy_batch_selections SET merchant_id=$2 WHERE batch_id=$1::uuid AND state='pending_identity'", f.batch, merchant); err != nil {
		t.Fatal(err)
	}
	var pending []copyBatchPending
	for n := first; n <= last; n++ {
		pending = append(pending, copyBatchPending{copyBatchSelection{f.store, "MLB", "remote", fmt.Sprintf("MLB%d", 900000+n)}, n, merchant})
	}
	return pending, copyBatchWork{Version: 2, Owner: task.Owner, Batch: task.BatchID, Payload: task.PayloadDigest, Revision: task.PlanRevision, Rows: map[int]copyBatchObservation{}, Proofs: map[string]*copyBatchFamilyProofV1{}, Waits: map[string]copyBatchWait{}}
}

func TestWB06D35CCoordinatorFamilyCheckpointAcrossSelections(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixtureCount(t, 100)
	s := &Service{db: f.db}
	claim := func() copyBatchCoordinatorTask {
		t.Helper()
		if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp() WHERE batch_id=$1::uuid`, f.batch); err != nil {
			t.Fatal(err)
		}
		task, err := (&Service{db: f.db}).claimCopyBatchCoordinatorTask(ctx)
		if err != nil || task.Failures != 0 {
			t.Fatalf("claim failures=%d err=%v", task.Failures, err)
		}
		return task
	}
	first := claim()
	pending, w := wb06CheckpointRows(t, ctx, f, first, "100", 1, 100)
	if err := s.saveCopyBatchWork(ctx, first, pending, w, "", 0); err != nil {
		t.Fatal(err)
	}
	task := claim()
	if task.Checkpoint == nil || task.EvidenceBytes != len(task.Checkpoint) || task.Lease == first.Lease {
		t.Fatal("empty V2 yield lost checkpoint or retained lease")
	}
	prefix := func(item string) copyBatchFamilyProgress {
		t.Helper()
		p := copyBatchFamilyProgress{Selection: copyBatchSelection{f.store, "MLB", "remote", item},
			SelectedUP: "U1", Parent: "CBT10", AccessHash: [32]byte{1}, MarketsHash: [32]byte{2}}
		_, err := p.readCopyBatchFamilyMappingProof(f.owner, "100", "500", []string{"U1", "U2"},
			func(string, any) error { return ErrCopyBatchCoordinatorStepYield },
			map[string][]importUPMapping{"U1": {copyBatchProofTestMapping("U1", "CBT10", item)}}, time.Now())
		if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || p.Prefix == nil {
			t.Fatalf("missing prefix: %v", err)
		}
		return p
	}

	w.Progress = prefix("MLB900100")
	if err := s.saveCopyBatchWork(ctx, task, pending, w, "", 0); !errors.Is(err, errCopyBatchCursor) {
		t.Fatalf("skipped pending rows: %v", err)
	}
	const anchor = `{"key":"500","model":"up"}`
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET state='resolved',merchant_id=$2,
 identity_model='up',identity_key='500',identity_evidence=$3::jsonb,evidence_version=1,evidence_digest=$4,
 family_proof_digest=repeat('a',64) WHERE batch_id=$1::uuid AND ordinal=1`, f.batch, "100", anchor, fmt.Sprintf("%x", sha256.Sum256([]byte(anchor)))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections SET state='rejected' WHERE batch_id=$1::uuid AND ordinal BETWEEN 2 AND 98`, f.batch); err != nil {
		t.Fatal(err)
	}
	pending = pending[98:]
	row := copyBatchObservation{Merchant: "100", Anchor: copyBatchAnchor{Selection: pending[0].selection}, Reason: "identity_unresolved"}
	w.Rows[99] = row
	if err := s.saveCopyBatchWork(ctx, task, pending, w, "", 0); !errors.Is(err, errCopyBatchEvidenceCount) {
		t.Fatalf("ignored anchor count drift: %v", err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=identity_evidence_bytes+$2 WHERE id=$1::uuid`, f.batch, len(anchor)); err != nil {
		t.Fatal(err)
	}
	// The checkpoint alone fits. The retained anchor puts the batch one byte over.
	raw, err := w.encode()
	if err != nil {
		t.Fatal(err)
	}
	padded := row
	padded.Reason += strings.Repeat("x", copyBatchMaxEvidenceBytes-len(raw)-len(anchor)+1)
	w.Rows[99] = padded
	if err := s.saveCopyBatchWork(ctx, task, pending, w, "", 0); !errors.Is(err, errCopyBatchCheckpointCapacity) || !errors.Is(err, ErrCopyBatchCapacityExceeded) {
		t.Fatalf("combined capacity: %v", err)
	}
	w.Rows[99] = row
	if err := s.saveCopyBatchWork(ctx, task, pending, w, "", 0); err != nil {
		t.Fatal(err)
	}
	task = claim()
	c, err := task.restoreCopyBatchWork(pending)
	if err != nil || c.Progress.Selection != pending[1].selection || task.EvidenceBytes != len(anchor)+len(task.Checkpoint) {
		t.Fatalf("last row restore: %v", err)
	}
	if err := s.cancelCopyBatchRecord(ctx, f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	var remaining int
	if err := f.db.QueryRow(ctx, `SELECT identity_evidence_bytes FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&remaining); err != nil || remaining != len(anchor) {
		t.Fatalf("after cancel bytes=%d err=%v", remaining, err)
	}
}

func TestWB06D35CCoordinatorMigrationRequiresVariants(t *testing.T) {
	for _, m := range []*ImportSourceMigration{nil, {}} {
		p := copyBatchProbe{migration: m}
		if _, err := p.migrated("", importSelectionAnchors{}, nil); !errors.Is(err, ErrImportSourceIncomplete) {
			t.Fatalf("empty migration: %v", err)
		}
	}
}
func TestWB06D35CCoordinatorFamilyCheckpointReclaim(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}
	task, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	progress := copyBatchFamilyProgress{
		Selection:  copyBatchSelection{f.store, "MLB", "remote", "MLB900001"},
		SelectedUP: "U1", Parent: "CBT10", AccessHash: [32]byte{1}, MarketsHash: [32]byte{2},
	}
	_, err = progress.readCopyBatchFamilyMappingProof(f.owner, "100", "500", []string{"U1", "U2", "U3"},
		func(string, any) error { return ErrCopyBatchCoordinatorStepYield },
		map[string][]importUPMapping{"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLB900001")}}, time.Now())
	if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || progress.Prefix == nil {
		t.Fatalf("missing prefix: %v", err)
	}
	pending, w := wb06CheckpointRows(t, ctx, f, task, "100", 1, 2)
	w.Progress = progress
	if err := s.saveCopyBatchWork(ctx, task, pending[1:], w, "", 0); !errors.Is(err, errCopyBatchCursor) {
		t.Fatalf("wrong ordinal accepted: %v", err)
	}
	notCommitted := errors.New("synthetic commit failure")
	err = s.saveCopyBatchWorkWithCommit(ctx, task, pending, w, "", 0, func(pgx.Tx, context.Context) error { return notCommitted })
	if !errors.Is(err, notCommitted) {
		t.Fatalf("uncommitted yield accepted: %v", err)
	}
	err = s.saveCopyBatchWorkWithCommit(ctx, task, pending, w, "segment_pending", 0, func(tx pgx.Tx, ctx context.Context) error {
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return errors.New("synthetic lost acknowledgement")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveCopyBatchWork(ctx, task, pending, w, "", 0); err == nil {
		t.Fatal("duplicate yield accepted")
	}
	if err := s.reserveCopyBatchCoordinatorGET(ctx, task); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		t.Fatalf("released lease allowed a GET: %v", err)
	}
	var delayed bool
	if err := f.db.QueryRow(ctx, `SELECT next_due_at-updated_at BETWEEN interval '0.9 second' AND interval '1.1 second' AND failures=0 AND lease_token IS NULL
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, task.ID).Scan(&delayed); err != nil || !delayed {
		t.Fatalf("yield did not release fairly: %v", err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp() WHERE id=$1::uuid`, task.ID); err != nil {
		t.Fatal(err)
	}
	restarted := &Service{db: f.db}
	next, err := restarted.claimCopyBatchCoordinatorTask(ctx)
	if err != nil || next.Lease == task.Lease || next.Attempts != 2 || next.Failures != 0 {
		t.Fatalf("reclaim failed: %v", err)
	}
	saved, err := next.restoreCopyBatchWork(pending)
	if err != nil || next.EvidenceBytes != len(next.Checkpoint) || saved.Progress.Selection != pending[0].selection || len(saved.Progress.Prefix.Mappings) != 1 {
		t.Fatalf("checkpoint roundtrip: %v", err)
	}

	for _, change := range []string{"batch", "digest", "revision", "trailing", "selection", "version", "short"} {
		bad := next
		switch change {
		case "selection":
			bad.Checkpoint = []byte(strings.Replace(string(next.Checkpoint), "MLB900001", "MLB900002", 1))
		case "version":
			bad.Checkpoint = []byte(strings.Replace(string(next.Checkpoint), `"Version":2`, `"Version":1`, 1))
		case "short":
			bad.EvidenceBytes--
		case "batch":
			bad.BatchID = f.owner
		case "digest":
			bad.PayloadDigest = strings.Repeat("b", 64)
		case "revision":
			bad.PlanRevision++

		case "trailing":
			bad.Checkpoint = append(slices.Clone(next.Checkpoint), ' ')
			bad.EvidenceBytes++
		}
		if _, err := bad.restoreCopyBatchWork(pending); err == nil {
			t.Fatalf("accepted changed %s", change)
		}
	}
	_, err = saved.Progress.readCopyBatchFamilyMappingProof(f.owner, "100", "500", []string{"U1", "U2", "U3"},
		func(path string, target any) error {
			if path == "/marketplace/user-products/U2/mapping" {
				*target.(*[]importUPMapping) = []importUPMapping{copyBatchProofTestMapping("U2", "CBT20", "MLB900002")}
				return nil
			}
			if path != "/marketplace/user-products/U3/mapping" {
				t.Fatalf("unexpected GET %s", path)
			}
			return ErrCopyBatchCoordinatorStepYield
		}, map[string][]importUPMapping{"U1": {copyBatchProofTestMapping("U1", "CBT10", "MLB900001")}}, time.Now())
	if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || len(saved.Progress.Prefix.Mappings) != 2 {
		t.Fatalf("wrong member after retry: %v", err)
	}
	regressed := saved
	regressed.Progress = copyBatchFamilyProgress{}
	if err := restarted.saveCopyBatchWork(ctx, next, pending, regressed, "", 0); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("dropped prefix: %v", err)
	}
	stale := next
	stale.Lease = task.Lease
	if err := restarted.saveCopyBatchWork(ctx, stale, pending, saved, "", 0); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		t.Fatalf("stale writer: %v", err)
	}
	if err := restarted.saveCopyBatchWork(ctx, next, pending, saved, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, "UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp() WHERE id=$1::uuid", task.ID); err != nil {
		t.Fatal(err)
	}
	next, err = restarted.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := restarted.saveCopyBatchWork(ctx, next, pending, w, "", 0); !errors.Is(err, ErrListingIdentity) {
		t.Fatalf("shortened prefix: %v", err)
	}
	if err := s.cancelCopyBatchRecord(ctx, f.owner, f.batch); err != nil {
		t.Fatal(err)
	}
	if err := s.saveCopyBatchWork(ctx, next, pending, saved, "", 0); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		t.Fatalf("cancelled batch saved a checkpoint: %v", err)
	}
	var cleared bool
	if err := f.db.QueryRow(ctx, `SELECT t.checkpoint IS NULL AND b.identity_evidence_bytes=0 AND t.state='cancelled'
 FROM app.meli_copy_tasks t JOIN app.meli_copy_batches b ON b.id=t.batch_id WHERE t.id=$1::uuid`, task.ID).Scan(&cleared); err != nil || !cleared {
		t.Fatalf("cancellation retained checkpoint bytes: %v", err)
	}
}

func TestWB06D35CCoordinatorClaimReclaimsExpiredLease(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}

	var oldLease string
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second',
     failures=2,attempts=7,next_due_at=clock_timestamp()-interval '1 minute'
 WHERE id=$1::uuid RETURNING lease_token::text`, f.coordinator).Scan(&oldLease); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatalf("expired coordinator lease was not reclaimed: %v", err)
	}
	if claimed.ID != f.coordinator || claimed.BatchID != f.batch || claimed.State != "running" ||
		claimed.Lease == "" || claimed.Lease == oldLease || claimed.Failures != 3 || claimed.Attempts != 8 {
		t.Fatalf("expired coordinator lease recovery mismatch: %+v oldLease=%s", claimed, oldLease)
	}
	var state, lease string
	var failures, attempts int
	var active bool
	if err := f.db.QueryRow(ctx, `SELECT state,lease_token::text,lease_until>clock_timestamp(),failures,attempts
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, f.coordinator).Scan(&state, &lease, &active, &failures, &attempts); err != nil {
		t.Fatal(err)
	}
	if state != "running" || lease != claimed.Lease || !active || failures != 3 || attempts != 8 {
		t.Fatalf("reclaimed lease was not persisted: state=%s lease=%s active=%t failures=%d attempts=%d",
			state, lease, active, failures, attempts)
	}
}

func TestWB06D35CCoordinatorSettlementLeaseRecovery(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='running',lease_token=gen_random_uuid(),
 lease_until=clock_timestamp()-interval '1 second',failures=$2,attempts=5,checkpoint='saved'
 WHERE id=$1::uuid`, f.coordinator, maxCopyFailures-1); err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, state := range []string{"retry_wait", "running", "running"} {
		task, err := s.claimCopyBatchCoordinatorLease(ctx)
		if err != nil || task.SettlementReason != "retry_exhausted" || task.Failures != maxCopyFailures ||
			task.Attempts != 5 || task.Lease == previous || string(task.Checkpoint) != "saved" {
			t.Fatalf("settlement claim changed work counters or checkpoint: failures=%d attempts=%d err=%v", task.Failures, task.Attempts, err)
		}
		previous = task.Lease
		if err := s.reserveCopyBatchCoordinatorGET(ctx, task); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
			t.Fatalf("GET on settlement lease: %v", err)
		}
		if err := s.retryCopyBatchCoordinatorFailure(ctx, task, ErrListingTransport, time.Second); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
			t.Fatalf("retry on settlement lease: %v", err)
		}
		if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state=$2,next_due_at=clock_timestamp(),
 lease_token=CASE WHEN $2='running' THEN lease_token END,
 lease_until=CASE WHEN $2='running' THEN clock_timestamp()-interval '1 second' END
 WHERE id=$1::uuid`, task.ID, state); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	var ok bool
	if err := f.db.QueryRow(ctx, `SELECT t.settlement_reason IS NULL AND t.checkpoint IS NULL AND t.state='needs_review'
 AND t.failures=$2 AND t.attempts=5 AND b.provider_get_attempts_reserved=0
 FROM app.meli_copy_tasks t JOIN app.meli_copy_batches b ON b.id=t.batch_id WHERE t.id=$1::uuid`, f.coordinator, maxCopyFailures).Scan(&ok); err != nil || !ok {
		t.Fatalf("recovery failed: %v", err)
	}
}

func TestWB06D35CCoordinatorClaimExhaustsRepeatedExpiredLeases(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	s := &Service{db: f.db}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=octet_length('stale checkpoint'::bytea) WHERE id=$1::uuid`, f.batch); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second',
     failures=$2,attempts=4,checkpoint='stale checkpoint',next_due_at=clock_timestamp()-interval '1 minute'
 WHERE id=$1::uuid`, f.coordinator, maxCopyFailures-1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("exhausted coordinator was returned for execution: %v", err)
	}
	var state, code string
	var failures, attempts int
	var lease *string
	var leaseUntil, finishedAt *time.Time
	var checkpoint []byte
	if err := f.db.QueryRow(ctx, `SELECT state,error_code,failures,attempts,lease_token::text,lease_until,finished_at,checkpoint
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, f.coordinator).Scan(
		&state, &code, &failures, &attempts, &lease, &leaseUntil, &finishedAt, &checkpoint); err != nil {
		t.Fatal(err)
	}
	if state != "needs_review" || code != "retry_exhausted" || failures != maxCopyFailures ||
		attempts != 4 || lease != nil || leaseUntil != nil || finishedAt == nil || checkpoint != nil {
		t.Fatalf("exhausted coordinator did not fail closed: state=%s code=%s failures=%d attempts=%d lease=%v leaseUntil=%v finished=%v checkpoint=%q",
			state, code, failures, attempts, lease, leaseUntil, finishedAt, checkpoint)
	}
	var batchState string
	var batchFinished *time.Time
	var reviewRows int
	if err := f.db.QueryRow(ctx, `SELECT state,finished_at FROM app.meli_copy_batches WHERE id=$1::uuid AND identity_evidence_bytes=0`, f.batch).Scan(&batchState, &batchFinished); err != nil {
		t.Fatal(err)
	}
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batch_selections
 WHERE batch_id=$1::uuid AND state='needs_review' AND reason_code='retry_exhausted'`, f.batch).Scan(&reviewRows); err != nil {
		t.Fatal(err)
	}
	if batchState != "needs_review" || batchFinished == nil || reviewRows != 2 {
		t.Fatalf("exhausted resolving Batch was not atomically terminalized: state=%s finished=%v reviewRows=%d",
			batchState, batchFinished, reviewRows)
	}
}

func TestWB06D35CCoordinatorGETReservationUnknownCommitReadback(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	var lease string
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds'
 WHERE id=$1::uuid RETURNING lease_token::text`, f.coordinator).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	s := &Service{db: f.db}
	task := copyBatchCoordinatorTask{ID: f.coordinator, Owner: f.owner, BatchID: f.batch, Lease: lease}
	lostAck := errors.New("synthetic COMMIT acknowledgement lost")
	err := s.reserveCopyBatchCoordinatorGETWithCommit(ctx, task, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return lostAck
	})
	if err != nil {
		t.Fatalf("authoritative exact +1 readback did not accept committed reservation: %v", err)
	}
	var reserved int
	if err := f.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&reserved); err != nil || reserved != 1 {
		t.Fatalf("ambiguous COMMIT reservation count=%d err=%v", reserved, err)
	}

	// A failure before COMMIT must not be mistaken for a successful reservation.
	notCommitted := errors.New("synthetic COMMIT failed before commit")
	err = s.reserveCopyBatchCoordinatorGETWithCommit(ctx, task, func(context.Context, pgx.Tx) error {
		return notCommitted
	})
	if !errors.Is(err, notCommitted) || !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		t.Fatalf("uncommitted reservation was not rejected by readback: %v", err)
	}
	if err := f.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&reserved); err != nil || reserved != 1 {
		t.Fatalf("failed COMMIT changed reservation count=%d err=%v", reserved, err)
	}
}

func TestWB06D35CCoordinatorGETReservationFencedAndMonotonic(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	var lease string
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds'
 WHERE id=$1::uuid RETURNING lease_token::text`, f.coordinator).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	s := &Service{db: f.db}
	task := copyBatchCoordinatorTask{ID: f.coordinator, Owner: f.owner, BatchID: f.batch, Lease: lease}
	for want := 1; want <= 2; want++ {
		if err := s.reserveCopyBatchCoordinatorGET(ctx, task); err != nil {
			t.Fatalf("reservation %d: %v", want, err)
		}
		var got int
		if err := f.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&got); err != nil || got != want {
			t.Fatalf("reservation count=%d want=%d err=%v", got, want, err)
		}
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches
 SET provider_get_attempts_reserved=provider_get_attempts_reserved+2 WHERE id=$1::uuid`, f.batch); err == nil {
		t.Fatal("multi-step GET reservation counter jump was accepted")
	}
	var afterJump int
	if err := f.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&afterJump); err != nil || afterJump != 2 {
		t.Fatalf("rejected counter jump changed persisted value: got=%d err=%v", afterJump, err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()-interval '1 second' WHERE id=$1::uuid`, f.coordinator); err != nil {
		t.Fatal(err)
	}
	if err := s.reserveCopyBatchCoordinatorGET(ctx, task); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		t.Fatalf("expired lease reserved another GET: %v", err)
	}
	var got int
	if err := f.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE id=$1::uuid`, f.batch).Scan(&got); err != nil || got != 2 {
		t.Fatalf("stale lease changed monotonic counter: got=%d err=%v", got, err)
	}
}

func TestWB06D35CCoordinatorGETReservationEnforcesBatchCapAndCancellation(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)

	// Seed a valid persisted boundary state on INSERT. The separate monotonic
	// test proves that every subsequent UPDATE is exactly +1.
	var batchID, requestID, coordinatorID string
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text,gen_random_uuid()::text`).Scan(&batchID, &requestID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batches
 (id,owner_user_id,request_id,payload_digest,provider_get_attempts_reserved)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,$5)`,
		batchID, f.owner, requestID, strings.Repeat("c", 64), copyBatchCoordinatorMaxGET); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	for ordinal := 1; ordinal <= 2; ordinal++ {
		if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batch_selections
 (owner_user_id,batch_id,ordinal,store_id,site_id,logistic_type,item_id,state,merchant_id)
 VALUES($1::uuid,$2::uuid,$3,$4::uuid,'MLB','remote',$5,'pending_identity',$6)`,
			f.owner, batchID, ordinal, f.store, fmt.Sprintf("MLB900%03d", 600+ordinal), f.merchant); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
	}
	if err := tx.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind,batch_id)
 VALUES($1::uuid,$2::uuid,$3::uuid,$4,'987654','MLB','remote','MLB900601','batch_resolve',$2::uuid)
 RETURNING id::text`, f.owner, batchID, f.store, f.merchant).Scan(&coordinatorID); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var lease string
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks
 SET state='running',lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds'
 WHERE id=$1::uuid RETURNING lease_token::text`, coordinatorID).Scan(&lease); err != nil {
		t.Fatal(err)
	}

	s := &Service{db: f.db}
	task := copyBatchCoordinatorTask{ID: coordinatorID, Owner: f.owner, BatchID: batchID, Lease: lease}
	if err := s.reserveCopyBatchCoordinatorGET(ctx, task); !errors.Is(err, ErrCopyBatchCapacityExceeded) || !errors.Is(err, errCopyBatchGETCapacity) {
		t.Fatalf("4097th batch GET reservation accepted: %v", err)
	}
	var got int
	if err := f.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_batches WHERE id=$1::uuid`, batchID).Scan(&got); err != nil || got != copyBatchCoordinatorMaxGET {
		t.Fatalf("capacity rejection changed counter: got=%d err=%v", got, err)
	}
	if err := s.cancelCopyBatchRecord(ctx, f.owner, batchID); err != nil {
		t.Fatal(err)
	}
	if err := s.reserveCopyBatchCoordinatorGET(ctx, task); !errors.Is(err, errCopyBatchCoordinatorLeaseLost) {
		t.Fatalf("cancelled batch reserved another GET: %v", err)
	}
}

func TestWB06D35CCoordinatorGETBudgetReservesBeforeNetworkAndCapsAt200(t *testing.T) {
	reserveCalls, networkCalls := 0, 0
	base := func(path string, target any) error {
		networkCalls++
		if path != "/probe" {
			t.Fatalf("unexpected path %s", path)
		}
		return json.Unmarshal([]byte(`{"ok":true}`), target)
	}
	budget := &copyBatchCoordinatorGETBudget{
		task:    copyBatchCoordinatorTask{ID: "11111111-1111-4111-8111-111111111111"},
		started: time.Now(),
		reserve: func(context.Context, copyBatchCoordinatorTask) error {
			reserveCalls++
			if networkCalls+1 != reserveCalls {
				t.Fatal("network was attempted before durable reservation")
			}
			return nil
		},
	}
	get := budget.wrap(context.Background(), base)
	for i := 0; i < copyBatchCoordinatorMaxStepGET; i++ {
		var out map[string]bool
		if err := get("/probe", &out); err != nil || !out["ok"] {
			t.Fatalf("GET %d failed: out=%v err=%v", i, out, err)
		}
	}
	var out map[string]bool
	if err := get("/probe", &out); !errors.Is(err, ErrCopyBatchCoordinatorStepYield) {
		t.Fatalf("201st GET did not yield: %v", err)
	}
	if reserveCalls != 200 || networkCalls != 200 {
		t.Fatalf("step budget counts differ: reserve=%d network=%d", reserveCalls, networkCalls)
	}
}

func TestWB06D35CCoordinatorGETBudgetYieldsBeforeReservationAtDeadline(t *testing.T) {
	reserveCalls, networkCalls := 0, 0
	budget := &copyBatchCoordinatorGETBudget{
		reserve: func(context.Context, copyBatchCoordinatorTask) error { reserveCalls++; return nil },
		started: time.Now().Add(-copyBatchCoordinatorStepTimeout - time.Second),
	}
	get := budget.wrap(context.Background(), func(string, any) error { networkCalls++; return nil })
	if err := get("/probe", &map[string]any{}); !errors.Is(err, ErrCopyBatchCoordinatorStepYield) {
		t.Fatalf("expired step did not yield: %v", err)
	}
	if reserveCalls != 0 || networkCalls != 0 {
		t.Fatalf("expired step attempted work: reserve=%d network=%d", reserveCalls, networkCalls)
	}
}

func TestWB06D35CCoordinatorGETBudgetRechecksAfterReservation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
		want   error
	}{
		{name: "step deadline", want: ErrCopyBatchCoordinatorStepYield},
		{name: "caller cancellation", cancel: true, want: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reserveCalls, networkCalls := 0, 0
			var budget *copyBatchCoordinatorGETBudget
			budget = &copyBatchCoordinatorGETBudget{
				task:    copyBatchCoordinatorTask{ID: "11111111-1111-4111-8111-111111111111"},
				started: time.Now(),
				reserve: func(context.Context, copyBatchCoordinatorTask) error {
					reserveCalls++
					if tc.cancel {
						cancel()
					} else {
						// Model the reservation finishing after the fixed step deadline
						// without waiting 90 seconds in the test.
						budget.started = time.Now().Add(-copyBatchCoordinatorStepTimeout - time.Second)
					}
					return nil
				},
			}
			get := budget.wrap(ctx, func(string, any) error {
				networkCalls++
				return nil
			})
			if err := get("/probe", &map[string]any{}); !errors.Is(err, tc.want) {
				t.Fatalf("post-reservation result=%v want=%v", err, tc.want)
			}
			if reserveCalls != 1 || budget.attempts != 1 || networkCalls != 0 {
				t.Fatalf("reservation/network accounting: reserve=%d attempts=%d network=%d",
					reserveCalls, budget.attempts, networkCalls)
			}
		})
	}
}

func TestWB06D35CCoordinatorGETBudgetPropagatesReservationFailure(t *testing.T) {
	want := errors.New("synthetic reservation unavailable")
	reserveCalls, networkCalls := 0, 0
	budget := &copyBatchCoordinatorGETBudget{
		reserve: func(context.Context, copyBatchCoordinatorTask) error { reserveCalls++; return want },
		started: time.Now(),
	}
	get := budget.wrap(context.Background(), func(string, any) error { networkCalls++; return nil })
	if err := get("/probe", &map[string]any{}); !errors.Is(err, want) {
		t.Fatalf("reservation error was not returned: %v", err)
	}
	if reserveCalls != 1 || networkCalls != 0 {
		t.Fatalf("network called without reservation: reserve=%d network=%d", reserveCalls, networkCalls)
	}
}

func TestWB06D35CCoordinatorTerminalSettlementIgnoresCorruptAnchorEvidence(t *testing.T) {
	for _, corruption := range []string{"digest", "version"} {
		for _, terminal := range []string{"cancel", "exhaust"} {
			t.Run(corruption+"/"+terminal, func(t *testing.T) {
				useWB06D35AIsolatedTestDatabase(t)
				f, ctx := newWB06D34BFixture(t)
				const anchor = `{"key":"500","model":"up"}`
				anchorDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(anchor)))
				if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET state='resolved',merchant_id=$3,identity_model='up',identity_key='500',
 evidence_version=1,identity_evidence=$4::jsonb,evidence_digest=$5,
 family_proof_digest=repeat('a',64),access_hash=repeat('b',64),markets_hash=repeat('c',64),
 observed_at=clock_timestamp()
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=1`,
					f.owner, f.batch, f.merchant, anchor, anchorDigest); err != nil {
					t.Fatal(err)
				}
				anchorBytes := len(anchor)
				if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batches SET identity_evidence_bytes=$2 WHERE id=$1::uuid`, f.batch, anchorBytes); err != nil {
					t.Fatal(err)
				}

				var selection copyBatchSelection
				if err := f.db.QueryRow(ctx, `SELECT store_id::text,site_id,logistic_type,item_id
 FROM app.meli_copy_batch_selections WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=2`,
					f.owner, f.batch).Scan(&selection.StoreID, &selection.Site, &selection.Logistic, &selection.ItemID); err != nil {
					t.Fatal(err)
				}
				s := &Service{db: f.db}
				task, err := s.claimCopyBatchCoordinatorTask(ctx)
				if err != nil {
					t.Fatal(err)
				}
				progress := copyBatchFamilyProgress{
					Selection: selection, SelectedUP: "U1", Parent: "CBT10",
					AccessHash: [32]byte{1}, MarketsHash: [32]byte{2},
				}
				selectedMapping := copyBatchProofTestMapping("U1", "CBT10", "MLB900001")
				selectedMapping.Owner = json.Number(f.merchant)
				selectedMapping.Links[0].Site = "MLB"
				selectedMapping.Links[0].UP = "MLBU1"
				selectedMapping.Links[0].ParentSeller = json.Number(f.merchant)
				_, err = progress.readCopyBatchFamilyMappingProof(f.owner, f.merchant, "500", []string{"U1", "U2"},
					func(string, any) error { return ErrCopyBatchCoordinatorStepYield },
					map[string][]importUPMapping{"U1": {selectedMapping}}, time.Now())
				if !errors.Is(err, ErrCopyBatchCoordinatorStepYield) || progress.Prefix == nil {
					t.Fatalf("checkpoint prefix setup: %v", err)
				}
				pending, w := wb06CheckpointRows(t, ctx, f, task, f.merchant, 2, 2)
				w.Progress = progress
				if err := s.saveCopyBatchWork(ctx, task, pending, w, "", 0); err != nil {
					t.Fatalf("persist checkpoint: %v", err)
				}

				// Simulate out-of-band evidence corruption after persistence. The
				// production immutability trigger is deliberately bypassed only in
				// this isolated test transaction.
				if _, err := f.db.Exec(ctx, `ALTER TABLE app.meli_copy_batch_selections DISABLE TRIGGER meli_copy_batch_selections_guard`); err != nil {
					t.Fatal(err)
				}
				triggerDisabled := true
				defer func() {
					if triggerDisabled {
						if _, err := f.db.Exec(ctx, `ALTER TABLE app.meli_copy_batch_selections ENABLE TRIGGER meli_copy_batch_selections_guard`); err != nil {
							t.Errorf("restore selection immutability trigger: %v", err)
						}
					}
				}()
				switch corruption {
				case "digest":
					if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET evidence_digest=repeat('f',64) WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=1`, f.owner, f.batch); err != nil {
						t.Fatal(err)
					}
				case "version":
					if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_batch_selections
 SET evidence_version=2 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND ordinal=1`, f.owner, f.batch); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.db.Exec(ctx, `ALTER TABLE app.meli_copy_batch_selections ENABLE TRIGGER meli_copy_batch_selections_guard`); err != nil {
					t.Fatal(err)
				}
				triggerDisabled = false

				tx, err := f.db.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				_, strictErr := copyBatchAnchorBytes(ctx, tx, f.owner, f.batch)
				_ = tx.Rollback(ctx)
				if strictErr == nil {
					t.Fatal("corrupt retained anchor unexpectedly passed strict resume validation")
				}

				if terminal == "cancel" {
					if err := s.cancelCopyBatchRecord(ctx, f.owner, f.batch); err != nil {
						t.Fatalf("corrupt anchor blocked cancellation: %v", err)
					}
				} else {
					if _, err := f.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second',
 failures=$2,attempts=4,settlement_reason=NULL,next_due_at=clock_timestamp()-interval '1 minute'
 WHERE id=$1::uuid`, f.coordinator, maxCopyFailures-1); err != nil {
						t.Fatal(err)
					}
					if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
						t.Fatalf("exhausted coordinator did not settle: %v", err)
					}
				}

				var batchState, taskState string
				var retainedBytes int
				var checkpointCleared bool
				if err := f.db.QueryRow(ctx, `SELECT b.state,b.identity_evidence_bytes,t.state,t.checkpoint IS NULL
 FROM app.meli_copy_batches b JOIN app.meli_copy_tasks t
 ON t.owner_user_id=b.owner_user_id AND t.batch_id=b.id
 WHERE b.owner_user_id=$1::uuid AND b.id=$2::uuid AND t.id=$3::uuid`,
					f.owner, f.batch, f.coordinator).Scan(&batchState, &retainedBytes, &taskState, &checkpointCleared); err != nil {
					t.Fatal(err)
				}
				wantBatch, wantTask := "cancelled", "cancelled"
				if terminal == "exhaust" {
					wantBatch, wantTask = "needs_review", "needs_review"
				}
				if batchState != wantBatch || taskState != wantTask || !checkpointCleared || retainedBytes != anchorBytes {
					t.Fatalf("terminal state batch=%s task=%s checkpointCleared=%v retainedBytes=%d want=%s/%s/%d",
						batchState, taskState, checkpointCleared, retainedBytes, wantBatch, wantTask, anchorBytes)
				}
			})
		}
	}
}

func TestWB06D35CCoordinatorReservationDeadlineClassification(t *testing.T) {
	unknown := errors.Join(context.DeadlineExceeded, errCopyBatchGETReservationUnknown)
	leaseLost := errors.Join(context.DeadlineExceeded, errCopyBatchCoordinatorLeaseLost)
	joined := errors.Join(context.DeadlineExceeded, errors.New("secondary failure"))
	cases := []struct {
		name      string
		err       error
		cause     error
		wantYield bool
	}{
		{name: "plain deadline", err: context.DeadlineExceeded, cause: ErrCopyBatchCoordinatorStepYield, wantYield: true},
		{name: "wrapped deadline", err: fmt.Errorf("reservation: %w", context.DeadlineExceeded), cause: ErrCopyBatchCoordinatorStepYield, wantYield: true},
		{name: "caller cancellation", err: fmt.Errorf("reservation: %w", context.DeadlineExceeded), cause: context.Canceled},
		{name: "unknown reservation", err: unknown, cause: ErrCopyBatchCoordinatorStepYield},
		{name: "lost lease", err: leaseLost, cause: ErrCopyBatchCoordinatorStepYield},
		{name: "joined secondary error", err: joined, cause: ErrCopyBatchCoordinatorStepYield},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := copyBatchCoordinatorReservationError(tc.err, tc.cause)
			if tc.wantYield {
				if !errors.Is(got, ErrCopyBatchCoordinatorStepYield) {
					t.Fatalf("wrapped reservation deadline was not yielded: %v", got)
				}
				return
			}
			if got != tc.err {
				t.Fatalf("ambiguous/caller error was rewritten: got=%v want=%v", got, tc.err)
			}
		})
	}
}

func TestWB06D35CCoordinatorGETBudgetConfiguration(t *testing.T) {
	var budget *copyBatchCoordinatorGETBudget
	for _, b := range []*copyBatchCoordinatorGETBudget{budget, {}} {
		if err := b.wrap(context.Background(), func(string, any) error { return nil })("", nil); !errors.Is(err, errCopyBatchGETConfiguration) {
			t.Fatalf("configuration: %v", err)
		}
	}
}

func TestWB06D35CCoordinatorStepDeadlineDoesNotMaskReservationAmbiguity(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(ErrCopyBatchCoordinatorStepYield)
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "plain deadline", err: context.DeadlineExceeded, want: true},
		{name: "wrapped deadline", err: fmt.Errorf("authorization read: %w", context.DeadlineExceeded), want: true},
		{name: "unknown reservation", err: errors.Join(context.DeadlineExceeded, errCopyBatchGETReservationUnknown)},
		{name: "lost lease", err: errors.Join(context.DeadlineExceeded, errCopyBatchCoordinatorLeaseLost)},
		{name: "joined secondary error", err: errors.Join(context.DeadlineExceeded, errors.New("secondary failure"))},
		{name: "yield joined with unknown reservation", err: errors.Join(ErrCopyBatchCoordinatorStepYield, errCopyBatchGETReservationUnknown)},
		{name: "yield joined with secondary error", err: errors.Join(ErrCopyBatchCoordinatorStepYield, errors.New("secondary failure"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCopyBatchCoordinatorStepYield(tc.err, ctx); got != tc.want {
				t.Fatalf("step-yield classification=%v want=%v err=%v", got, tc.want, tc.err)
			}
		})
	}
}

func TestWB06D35CReadErrorRechecksAuthorizationOnlyWhenContextLive(t *testing.T) {
	providerErr := errors.New("synthetic provider read failed")
	cases := []struct {
		name                           string
		readErr                        error
		cancelContext, unchangedScope  bool
		initialDBError, recheckDBError bool
		snapshotDecodeError            bool
		want                           error
	}{
		{name: "provider error with actual scope drift", readErr: providerErr, want: ErrListingAuthorizationChanged},
		{name: "provider error with unchanged scope", readErr: providerErr, unchangedScope: true, want: providerErr},
		{name: "initial database error before any provider read", initialDBError: true},
		{name: "database error during authorization recheck", readErr: providerErr, recheckDBError: true},
		{name: "connected snapshot cannot be decrypted", snapshotDecodeError: true},
		{name: "unknown reservation", readErr: errCopyBatchGETReservationUnknown, want: errCopyBatchGETReservationUnknown},
		{name: "lost lease", readErr: errCopyBatchCoordinatorLeaseLost, want: errCopyBatchCoordinatorLeaseLost},
		{name: "joined provider error", readErr: errors.Join(context.DeadlineExceeded, errors.New("secondary failure")), want: context.DeadlineExceeded},
		{name: "caller cancellation", readErr: context.Canceled, cancelContext: true, want: context.Canceled},
		{name: "context canceled after successful read", cancelContext: true, want: context.Canceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			useWB06D35AIsolatedTestDatabase(t)
			s, db, owner, store := setupRefreshTest(t)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			var merchant string
			if err := db.QueryRow(ctx, "SELECT seller_id FROM app.meli_store_connections WHERE id=$1::uuid", store).Scan(&merchant); err != nil {
				t.Fatal(err)
			}
			markets := `[{"user_id":987654,"site_id":"MLM","logistic_type":"remote"}]`
			accessCipher, err := s.cipher.Seal("synthetic_copy_access", tokenAAD(owner, merchant, "access"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_ciphertext=$3,access_token_expires_at=clock_timestamp()+interval '3 hours',marketplaces=$4::jsonb,marketplaces_status='verified' WHERE owner_user_id=$1::uuid AND id=$2::uuid", owner, store, accessCipher, markets); err != nil {
				t.Fatal(err)
			}

			selection := copyBatchSelection{StoreID: store, Site: "MLM", Logistic: "remote", ItemID: "MLM11"}
			changedMarkets := `[{"user_id":987654,"site_id":"MLM","logistic_type":"remote"},{"user_id":987655,"site_id":"MLB","logistic_type":"remote"}]`
			renamed := false
			breakScopeQuery := func() error {
				_, err := db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME TO meli_store_connections_test_unavailable")
				renamed = err == nil
				return err
			}
			defer func() {
				if renamed {
					cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
					defer stop()
					if _, err := db.Exec(cleanup, "ALTER TABLE app.meli_store_connections_test_unavailable RENAME TO meli_store_connections"); err != nil {
						t.Error(err)
					}
				}
			}()
			if tc.initialDBError {
				if err := breakScopeQuery(); err != nil {
					t.Fatal(err)
				}
			}
			if tc.snapshotDecodeError {
				if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET access_token_ciphertext=$2 WHERE id=$1::uuid", store, []byte("not ciphertext")); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			resolution, err := s.readCopyBatchIdentityWithFamilyProof(ctx, owner, selection, &copyBatchFamilyProgress{}, func(importGetter) importGetter {
				return func(string, any) error {
					calls++
					if tc.recheckDBError {
						if err := breakScopeQuery(); err != nil {
							t.Error(err)
							return err
						}
					} else if !tc.unchangedScope {
						if _, err := db.Exec(ctx, "UPDATE app.meli_store_connections SET marketplaces=$3::jsonb WHERE owner_user_id=$1::uuid AND id=$2::uuid", owner, store, changedMarkets); err != nil {
							return err
						}
					}
					if tc.cancelContext {
						cancel()
					}
					return tc.readErr
				}
			})
			if tc.initialDBError || tc.recheckDBError || tc.snapshotDecodeError {
				var dbErr *pgconn.PgError
				wantCalls := 0
				if tc.recheckDBError {
					wantCalls = 1
				}
				expectedError := errors.As(err, &dbErr) && dbErr.Code == "42P01"
				if tc.snapshotDecodeError {
					expectedError = errors.Is(err, ErrRefreshUnknown)
				}
				if !expectedError || resolution.Cause != nil || resolution.Merchant != "" || resolution.Identity != nil || calls != wantCalls {
					t.Fatalf("authorization infrastructure failure became an observation: result=%+v err=%v calls=%d", resolution, err, calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !errors.Is(resolution.Cause, tc.want) {
				t.Fatalf("read cause=%v want=%v", resolution.Cause, tc.want)
			}
			if tc.name == "joined provider error" {
				var joined interface{ Unwrap() []error }
				if !errors.As(resolution.Cause, &joined) {
					t.Fatalf("joined provider cause was flattened: %v", resolution.Cause)
				}
			}
			if calls != 1 {
				t.Fatalf("provider wrapper calls=%d want=1", calls)
			}
		})
	}
}

func TestWB06D35CCoordinatorV2ScheduleSeparatesYieldAndBackoff(t *testing.T) {
	for _, tc := range []struct {
		name, code     string
		delay, wantDue time.Duration
		failures       int
	}{
		{"ordinary segment", "segment_pending", 0, time.Second, 0},
		{"provider Retry-After", "rate_limited", 137 * time.Second, 137 * time.Second, 0},
		{"transient failure", "transient", time.Minute, time.Minute, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useWB06D35AIsolatedTestDatabase(t)
			f, ctx := newWB06D34BFixture(t)
			s := &Service{db: f.db}
			task, err := s.claimCopyBatchCoordinatorTask(ctx)
			if err != nil {
				t.Fatal(err)
			}
			pending, w := wb06CheckpointRows(t, ctx, f, task, "100", 1, 2)
			if err := s.saveCopyBatchWork(ctx, task, pending, w, tc.code, tc.delay); err != nil {
				t.Fatal(err)
			}
			var dueSeconds float64
			var failures int
			var retrying, released bool
			var code string
			if err := f.db.QueryRow(ctx, `SELECT extract(epoch FROM next_due_at-updated_at)::float8,failures,
 state='retry_wait' AND checkpoint IS NOT NULL,lease_token IS NULL AND lease_until IS NULL,error_code
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, task.ID).Scan(&dueSeconds, &failures, &retrying, &released, &code); err != nil {
				t.Fatal(err)
			}
			if want := tc.wantDue.Seconds(); dueSeconds < want-0.05 || dueSeconds > want+0.05 ||
				failures != tc.failures || !retrying || !released || code != tc.code {
				t.Fatalf("persisted schedule=%vs failures=%d retry=%t lease_released=%t code=%q; want %v", dueSeconds, failures, retrying, released, code, tc)
			}
			if _, err := s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("task was eligible before next_due_at: %v", err)
			}
		})
	}
}

func TestWB06D35CCoordinatorResumesAcrossRowsAndReleasesOnce(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sample := wb06D33BuildSample(t, 2, 2, 2, 500, 10)
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=clock_timestamp()+interval '3 hours',
 marketplaces=$2::jsonb WHERE id=$1::uuid RETURNING seller_id`, store, sample.Markets).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	retryPath := "/marketplace/items/MLB000011?include_attributes=all"
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		calls[path]++
		if path == retryPath && calls[path] == 1 {
			http.Error(w, "temporary", 503)
			return
		}
		fixture, ok := sample.Fixtures[path]
		if !ok {
			t.Errorf("unexpected GET %s", path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.ReplaceAll(string(fixture), wb06D33Merchant, merchant)))
	}))
	defer server.Close()
	s.apiURL = server.URL
	in := CopyBatchInput{RequestID: "aa000000-0000-4000-8000-000000000591"}
	for _, row := range sample.Rows {
		in.Selections = append(in.Selections, CopyBatchSelectionInput{StoreID: store, Site: row.Scope.Site, Logistic: row.Scope.Logistic, ItemID: row.Item})
	}
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	run := func() {
		t.Helper()
		task, err := s.claimCopyBatchCoordinatorTask(ctx)
		if err != nil || task.BatchID != id {
			t.Fatalf("unexpected claim %s: %v", task.BatchID, err)
		}
		if err = s.runCopyBatchCoordinator(ctx, task); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if calls[retryPath] != 1 {
		t.Fatalf("injected 503 did not hit the expected source GET: calls=%d", calls[retryPath])
	}
	var waiting bool
	if err = db.QueryRow(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=clock_timestamp() WHERE batch_id=$1::uuid AND task_kind='batch_resolve'
 RETURNING state='retry_wait' AND failures=1 AND checkpoint IS NOT NULL`, id).Scan(&waiting); err != nil || !waiting {
		t.Fatalf("missing retry checkpoint: %v, %v; calls=%v", waiting, err, calls)
	}
	run()
	if calls[retryPath] != 2 {
		t.Fatalf("failed source GET was not retried exactly once: calls=%d", calls[retryPath])
	}
	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil || status.State != "copying" || status.CoordinatorState != "resolved" || status.Stats.ActiveGroups != 1 || status.Stats.ActiveRows != 2 {
		t.Fatalf("release: %+v, %v", status, err)
	}
	for _, path := range []string{"/sites/CBT/user-products-families/500", "/marketplace/user-products/U000011/mapping", "/marketplace/user-products/U000012/mapping"} {
		if calls[path] != 1 {
			t.Fatalf("repeated Family read %s: %d", path, calls[path])
		}
	}
	if _, err = s.claimCopyBatchCoordinatorTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("resolved coordinator reclaimed: %v", err)
	}
}

func TestWB06D35CCoordinatorReusesFamilyProofForSameFamilySelections(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sample := wb06D33BuildSample(t, 100, 1, 100, 500, 10)
	var merchant string
	if err := db.QueryRow(ctx, `UPDATE app.meli_store_connections
 SET access_token_expires_at=clock_timestamp()+interval '3 hours',marketplaces=$2::jsonb
 WHERE id=$1::uuid RETURNING seller_id`, store, sample.Markets).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		calls.Add(1)
		fixture, ok := sample.Fixtures[path]
		if !ok {
			t.Errorf("unexpected GET %s", path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.ReplaceAll(string(fixture), wb06D33Merchant, merchant)))
	}))
	defer server.Close()
	s.apiURL = server.URL
	s.importSourceRequests.mu.Lock()
	s.importSourceRequests.interval = time.Nanosecond
	s.importSourceRequests.mu.Unlock()

	in := CopyBatchInput{RequestID: "aa000000-0000-4000-8000-000000000894"}
	for _, row := range sample.Rows {
		in.Selections = append(in.Selections, CopyBatchSelectionInput{
			StoreID: store, Site: row.Scope.Site, Logistic: row.Scope.Logistic, ItemID: row.Item,
		})
	}
	id, err := s.createCopyBatchRecord(ctx, owner, in)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil || task.BatchID != id {
		t.Fatalf("coordinator claim: batch=%s err=%v", task.BatchID, err)
	}
	if err = s.runCopyBatchCoordinator(ctx, task); err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got > 110 {
		t.Fatalf("same-Family proof was not reused: 100 selections required %d provider GETs, want <=110", got)
	}
	status, err := s.getCopyBatch(ctx, owner, id)
	if err != nil || status.State != "copying" || status.CoordinatorState != "resolved" ||
		status.Stats.ActiveGroups != 1 || status.Stats.ActiveRows != 100 {
		t.Fatalf("same-Family release: state=%s coordinator=%s stats=%+v err=%v",
			status.State, status.CoordinatorState, status.Stats, err)
	}
	t.Logf("100 same-Family selections resolved with %d provider GETs", calls.Load())
}

func TestWB06D35CCoordinatorSharedProofPlanning(t *testing.T) {
	sample := wb06D33BuildSample(t, 100, 1, 100, 500, 90)
	var metrics wb06D33Metrics
	get := wb06D33Getter(sample.Fixtures, &metrics)
	first := sample.Rows[0]
	candidate, err := readImportIdentityCandidateWithFamilyProof(sample.Owner, sample.Merchant, sample.Markets, first.Scope, first.Child, first.Item, get, &copyBatchFamilyProgress{})
	if err != nil {
		t.Fatal(err)
	}
	var selections []copyBatchSelection
	var resolutions []copyBatchResolution
	for _, row := range sample.Rows {
		sel := copyBatchSelection{StoreID: sample.Owner, Site: row.Scope.Site, Logistic: row.Scope.Logistic, ItemID: row.Item}
		value := candidate
		value.Siteless = row.UP
		value.Parent = row.Parent
		selections = append(selections, sel)
		resolutions = append(resolutions, copyBatchResolution{State: copyBatchResolved, Selection: sel, Merchant: sample.Merchant, Identity: &value})
	}
	start := time.Now()
	plan, err := planCopyBatchWithFamilyProof(sample.Owner, "22222222-2222-4222-8222-222222222222", selections, resolutions)
	if err != nil || len(plan.Groups) != 1 || plan.Groups[0].Blocked || len(plan.Groups[0].Selections) != 100 {
		t.Fatalf("shared proof planning failed: %v", err)
	}
	t.Logf("100 selections over 100 members: %v", time.Since(start))
}
