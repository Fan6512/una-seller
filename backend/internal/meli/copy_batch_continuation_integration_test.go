package meli

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/Fan6512/una-seller/backend/migrations"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestWB06E1COfficialTransport(t *testing.T) {
	s := &Service{copyControl: &copyControlRuntime{}, apiURL: apiEndpoint}
	client, err := s.copyWorkerHTTPClient()
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := client.Transport.(*copyWorkerOriginTransport)
	if !ok || tr.scheme != "https" || tr.origin != "api.mercadolibre.com" || !tr.transport.DisableKeepAlives {
		t.Fatal("official transport not restricted")
	}
	for _, url := range []string{"http://api.mercadolibre.com", "https://example.invalid", "https://api.mercadolibre.com:444"} {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		if _, err := tr.RoundTrip(req); !errors.Is(err, errCopyWorkerSendClosed) {
			t.Fatal("unexpected destination accepted", url, err)
		}
	}
	if err := client.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatal("redirect allowed")
	}
	s.apiURL = "http://127.0.0.1:1234"
	if _, err := s.copyWorkerHTTPClient(); !errors.Is(err, errCopyWorkerSendClosed) {
		t.Fatal("formal alternate endpoint accepted")
	}
}

func TestWB06E1CHistoryAndContinuation(t *testing.T) {
	requireWB06E1B1Database(t)
	f := wb06PrepareBatchShape(t, 2, 2, 4, 2, nil)
	ctx := t.Context()
	f.input.Selections = []CopyBatchSelectionInput{f.input.Selections[0], f.input.Selections[1], f.input.Selections[4]}
	p, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, f.input.Selections[0].StoreID}})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := f.s.CopyBatchCapabilities(ctx, f.owner)
	if err != nil || legacy.History || legacy.Control || legacy.Admit || legacy.Execute || len(legacy.StoreIDs) != 0 || legacy.Reason != "copy_batch_legacy_isolated" {
		t.Fatalf("legacy isolated capabilities %+v %v", legacy, err)
	}
	f.s.copyWorkerAccess = p
	// Before the installed policy/contract is ready this is temporary,
	// not a permanently disabled history capability.
	unready, err := f.s.CopyBatchCapabilities(ctx, f.owner)
	if err != nil || unready.History || unready.Admit || unready.Reason != "copy_batch_unavailable" {
		t.Fatalf("unready formal capabilities %+v %v", unready, err)
	}
	if _, err = f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET contract_version=1,maintenance=false,policy_version=$1,policy_digest=$2 WHERE singleton`, p.version, p.digest); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	policy := copycontrol.ExecutionPolicy{Version: p.version, Digest: p.digest, Mode: "on"}
	if err = session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	run, fenced := newCopyWorkerEpochPolicyRun(ctx, session, policy)
	run.access = p
	run.client, err = newCopyWorkerOneShotClient(f.s.apiURL)
	if err != nil {
		t.Fatal(err)
	}
	defer run.stop(context.Canceled)
	caps, err := f.s.CopyBatchCapabilities(ctx, f.owner)
	if err != nil || !caps.Admit || !caps.Execute || !caps.History || !caps.Control || len(caps.StoreIDs) != 1 {
		t.Fatalf("capabilities %+v %v", caps, err)
	}
	other, err := f.s.CopyBatchCapabilities(ctx, "aa000000-0000-4000-8000-000000000899")
	if err != nil || other.Admit || len(other.StoreIDs) != 0 {
		t.Fatalf("cross owner capability %+v %v", other, err)
	}
	root, err := f.s.StartCopyBatch(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		worked, e := f.s.runCopyBatchCoordinatorStep(fenced)
		if e != nil {
			t.Fatal(e)
		}
		if !worked {
			break
		}
	}
	// Force the family with two selected aliases to be claimed first, without
	// changing identity, lease, or the completed result.
	if _, err = f.s.db.Exec(ctx, `UPDATE app.meli_copy_tasks t SET next_due_at=clock_timestamp()-interval '1 second' FROM app.meli_copy_batch_groups g WHERE g.id=t.batch_group_id AND g.batch_id=$1::uuid AND g.representative_ordinal=1`, root.ID); err != nil {
		t.Fatal(err)
	}
	if worked, e := f.s.runCopyBatchChildStep(fenced); e != nil || !worked {
		t.Fatalf("child step: %t %v", worked, e)
	}
	root, err = f.s.CancelCopyBatch(ctx, f.owner, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if root.Stats.CompletedRows != 2 || root.Stats.CancelledRows != 1 || root.ContinuationCandidates != 1 {
		t.Fatalf("unexpected root state %+v", root)
	}
	req := "aa000000-0000-4000-8000-0000000008a1"
	child, err := f.s.ContinueCopyBatch(ctx, f.owner, root.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if child.ParentBatchID == nil || *child.ParentBatchID != root.ID || child.Stats.SelectionCount != 1 {
		t.Fatalf("wrong child %+v", child)
	}
	replay, err := f.s.ContinueCopyBatch(ctx, f.owner, root.ID, req)
	if err != nil || replay.ID != child.ID {
		t.Fatalf("replay %+v %v", replay, err)
	}
	if _, err := f.s.ContinueCopyBatch(ctx, f.owner, root.ID, "aa000000-0000-4000-8000-0000000008a2"); !errors.Is(err, ErrCopyBatchSuccessorExists) {
		t.Fatalf("unexpected second successor %v", err)
	}
	first, err := f.s.ListCopyBatches(ctx, f.owner, 1, "", "")
	if err != nil || len(first.Items) != 1 || first.NextCursor == "" {
		t.Fatalf("page: %+v %v", first, err)
	}
	second, err := f.s.ListCopyBatches(ctx, f.owner, 1, first.NextCursor, "")
	if err != nil || len(second.Items) != 1 || second.Items[0].ID == first.Items[0].ID {
		t.Fatalf("second page %+v %v", second, err)
	}
	if _, err := f.s.ListCopyBatches(ctx, "aa000000-0000-4000-8000-000000000899", 1, first.NextCursor, ""); !errors.Is(err, ErrCopyBatchInvalid) {
		t.Fatalf("cross-owner cursor accepted %v", err)
	}
	for i := 0; i < 10; i++ {
		worked, e := f.s.runCopyBatchCoordinatorStep(fenced)
		if e != nil {
			t.Fatal(e)
		}
		if !worked {
			break
		}
	}
	for i := 0; i < 10; i++ {
		worked, e := f.s.runCopyBatchChildStep(fenced)
		if e != nil {
			t.Fatal(e)
		}
		if !worked {
			break
		}
	}
	final, err := f.s.GetCopyBatch(ctx, f.owner, child.ID)
	if err != nil || final.State != "completed" || final.Stats.CompletedProducts != 1 {
		t.Fatalf("child final %+v %v", final, err)
	}
	var count int
	if e := f.s.db.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid`, f.owner).Scan(&count); e != nil || count != 2 {
		t.Fatalf("products %d %v", count, e)
	}
	// R1: two independently active roots must be discoverable across pages;
	// terminal history is omitted before the limit and cursors cannot cross scope.
	f.input.RequestID = "aa000000-0000-4000-8000-0000000008b1"
	subset, err := f.s.StartCopyBatch(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	f.input.RequestID = "aa000000-0000-4000-8000-0000000008b2"
	mixed, err := f.s.StartCopyBatch(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	active, err := f.s.ListActiveCopyBatches(ctx, f.owner, 1, "")
	if err != nil || len(active.Items) != 1 || active.NextCursor == "" {
		t.Fatalf("active first page %+v %v", active, err)
	}
	active2, err := f.s.ListActiveCopyBatches(ctx, f.owner, 1, active.NextCursor)
	if err != nil || len(active2.Items) != 1 || active2.NextCursor != "" || active.Items[0].ID == active2.Items[0].ID {
		t.Fatalf("active second page %+v %v", active2, err)
	}
	for _, id := range []string{subset.ID, mixed.ID} {
		if active.Items[0].ID != id && active2.Items[0].ID != id {
			t.Fatalf("active root missing %s", id)
		}
	}
	if _, err := f.s.ListCopyBatches(ctx, f.owner, 1, active.NextCursor, ""); !errors.Is(err, ErrCopyBatchInvalid) {
		t.Fatalf("active cursor accepted in history: %v", err)
	}
	for i := 0; i < 20; i++ {
		worked, e := f.s.runCopyBatchCoordinatorStep(fenced)
		if e != nil {
			t.Fatal(e)
		}
		if !worked {
			break
		}
	}
	if _, err := f.s.CancelCopyBatch(ctx, f.owner, subset.ID); err != nil {
		t.Fatal(err)
	}
	rejectDirectContinuation(t, f, subset.ID, "copy batch continuation must cover all cancelled parent rows")

	// R2: leave a genuine review group beside a provably cancelled group.
	// Settle one released group using the normal durable state matrix before
	// cancelling the remaining group. The parent is committed before the probe.
	tx, err := f.s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var reviewGroup string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM app.meli_copy_batch_groups
 WHERE owner_user_id=$1::uuid AND batch_id=$2::uuid AND state='released' ORDER BY representative_ordinal LIMIT 1`, f.owner, mixed.ID).Scan(&reviewGroup); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE app.meli_copy_batch_groups SET state='needs_review',finished_at=clock_timestamp(),reason_code='identity_conflict' WHERE id=$1::uuid`,
		`UPDATE app.meli_copy_tasks SET state='needs_review',finished_at=clock_timestamp(),error_code='identity_conflict' WHERE batch_group_id=$1::uuid AND state='queued'`,
		`UPDATE app.meli_copy_batch_selections SET state='needs_review',reason_code='identity_conflict' WHERE group_id=$1::uuid`,
	} {
		if tag, err := tx.Exec(ctx, q, reviewGroup); err != nil || tag.RowsAffected() == 0 {
			t.Fatalf("review fixture: %v %v", tag, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	mixed, err = f.s.CancelCopyBatch(ctx, f.owner, mixed.ID)
	if err != nil || mixed.Stats.NeedsReviewRows == 0 || mixed.Stats.CancelledRows == 0 {
		t.Fatalf("mixed parent %+v %v", mixed, err)
	}
	if _, err := f.s.ContinueCopyBatch(ctx, f.owner, mixed.ID, "aa000000-0000-4000-8000-0000000008b3"); !errors.Is(err, ErrCopyBatchContinuationBlocked) {
		t.Fatalf("mixed parent service accepted: %v", err)
	}
	rejectDirectContinuation(t, f, mixed.ID, "copy batch continuation has unproven ancestor rows")
	if e := f.s.db.QueryRow(ctx, `SELECT count(*) FROM app.own_products WHERE owner_user_id=$1::uuid`, f.owner).Scan(&count); e != nil || count != 2 {
		t.Fatalf("direct DML changed products %d %v", count, e)
	}
	run.stop(context.Canceled)
	session.Close()
	if err := migrations.Apply(ctx, f.s.db); err != nil {
		t.Fatalf("full replay over single row continuation: %v", err)
	}
}

// Build the exact shape a direct writer could otherwise insert: one valid
// cancelled coordinate plus the sole coordinator, bypassing ContinueCopyBatch.
func rejectDirectContinuation(t *testing.T, f *wb06BatchRun, parent, reason string) {
	t.Helper()
	ctx := t.Context()
	tx, err := f.s.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	anchors, err := readContinuationAnchors(ctx, tx, f.owner, parent)
	if err != nil {
		t.Fatal(err)
	}
	var chosen *continuationAnchor
	for i := range anchors {
		if !anchors[i].completed {
			chosen = &anchors[i]
			break
		}
	}
	if chosen == nil {
		t.Fatal("fixture has no safely cancelled coordinate")
	}
	rows, digest, err := normalizeCopyBatchSelections([]copyBatchSelection{chosen.anchor.Selection})
	if err != nil {
		t.Fatal(err)
	}
	id, err := randomCopyBatchID(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO app.meli_copy_batches(id,owner_user_id,request_id,payload_digest,parent_batch_id)
 VALUES($1::uuid,$2::uuid,$1::uuid,$3,$4::uuid)`, id, f.owner, digest, parent); err != nil {
		t.Fatal(err)
	}
	if err := insertCopyBatchSelectionsAndCoordinator(ctx, tx, f.owner, id, rows,
		[]copyBatchSelectionAdmission{{merchant: chosen.anchor.Identity.Key.Merchant, child: chosen.anchor.Child, valid: true}}, 0); err != nil {
		t.Fatal(err)
	}
	var dbErr *pgconn.PgError
	if err := tx.Commit(ctx); !errors.As(err, &dbErr) || dbErr.Code != "23514" || dbErr.Message != reason {
		t.Fatalf("direct continuation must fail at commit with %q: %v", reason, err)
	}
	var count int
	if err := f.s.db.QueryRow(ctx, `SELECT count(*) FROM app.meli_copy_batches WHERE owner_user_id=$1::uuid AND parent_batch_id=$2::uuid`, f.owner, parent).Scan(&count); err != nil || count != 0 {
		t.Fatalf("direct DML occupied successor: %d %v", count, err)
	}
}
