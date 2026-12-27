package meli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

func TestWB06E1B1SingleCopyReceiptScopeAndHealth(t *testing.T) {
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	ctx := t.Context()
	first := f.input.Selections[0]
	in := CopyTaskInput{RequestID: "ab000000-0000-4000-8000-000000000857", StoreID: first.StoreID, Site: first.Site, Logistic: first.Logistic, ItemID: first.ItemID}
	p, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, in.StoreID}})
	if err != nil {
		t.Fatal(err)
	}
	f.s.copyWorkerAccess = p
	policy := copycontrol.ExecutionPolicy{Version: p.version, Digest: p.digest, Mode: "on"}
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET contract_version=1,maintenance=false,policy_version=$1,policy_digest=$2 WHERE singleton`, p.version, p.digest); err != nil {
		t.Fatal(err)
	}
	session, err := copycontrol.AcquireWorkerSession(ctx, f.s.db, copycontrol.SessionDirect)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	check := func(want string) {
		t.Helper()
		state, e := f.s.CopyWorkerReadiness(ctx, f.owner, in.StoreID)
		if e != nil || state != want {
			t.Fatalf("state %q err %v want %q", state, e, want)
		}
	}
	absent := func(owner string, q CopyTaskInput) {
		t.Helper()
		if _, e := f.s.GetCopyTaskReceipt(ctx, owner, q); !errors.Is(e, ErrCopyTaskNotFound) {
			t.Fatalf("scoped lookup: %v", e)
		}
	}
	check("unready")
	absent(f.owner, in)
	var n int
	if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND request_id=$2", f.owner, in.RequestID).Scan(&n); err != nil || n != 0 {
		t.Fatal("lookup created task", n, err)
	}
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	check("ready")
	task, err := f.s.StartCopyTask(ctx, f.owner, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*CopyTaskInput){func(q *CopyTaskInput) { q.Site = "MLM"; q.ItemID = "MLM1" }, func(q *CopyTaskInput) { q.ItemID += "1" }, func(q *CopyTaskInput) { q.Logistic += "x" }, func(q *CopyTaskInput) { q.StoreID = "ab000000-0000-4000-8000-000000000858" }} {
		q := in
		change(&q)
		absent(f.owner, q)
	}
	absent("ab000000-0000-4000-8000-000000000859", in)
	replay, err := f.s.StartCopyTask(ctx, f.owner, in)
	if err != nil || replay.ID != task.ID {
		t.Fatal("same request duplicated", err)
	}
	// Release the physical holder while its durable heartbeat is still in the future.
	session.Close()
	var liveTTL bool
	if err := f.s.db.QueryRow(ctx, "SELECT healthy_until>clock_timestamp() FROM app.meli_copy_worker_epoch WHERE singleton").Scan(&liveTTL); err != nil || !liveTTL {
		t.Fatal("expected previously published TTL", err)
	}
	check("unready")
	read, err := f.s.GetCopyTaskReceipt(ctx, f.owner, in)
	if err != nil || read.ID != task.ID {
		t.Fatal("history unnecessarily depended on dispatch", err)
	}
	if _, err := f.s.StartCopyTask(ctx, f.owner, in); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatal("replay bypassed health", err)
	}
	if _, err := f.s.db.Exec(ctx, "UPDATE app.meli_copy_worker_epoch SET maintenance=true,mode='off',healthy_until=NULL WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GetCopyTaskReceipt(ctx, f.owner, in); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatal("maintenance read escaped", err)
	}
}
func TestCopyWorkerStopReasonIsFinite(t *testing.T) {
	for cause, want := range map[error]string{copycontrol.ErrWorkerLockLost: "session_lost", copycontrol.ErrWorkerLockBusy: "session_busy", copycontrol.ErrSendUnknown: "dispatch_unresolved", context.DeadlineExceeded: "deadline_exceeded", errors.New("private database string"): "unconfirmed"} {
		if got := copyWorkerStopReason(errors.Join(errors.New("secret"), cause)); got != want {
			t.Fatalf("%s, want %s", got, want)
		}
	}
}
