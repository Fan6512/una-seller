package meli

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/Fan6512/una-seller/backend/migrations"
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
	f.s.copyWorkerAccess = p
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
	run.stop(context.Canceled)
	session.Close()
	if err := migrations.Apply(ctx, f.s.db); err != nil {
		t.Fatalf("full replay over single row continuation: %v", err)
	}
}
