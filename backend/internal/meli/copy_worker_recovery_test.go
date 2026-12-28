package meli

import (
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

func TestCopyRecoverySupervisor(t *testing.T) {
	var delays []time.Duration
	var calls int
	err := superviseCopyWorker(t.Context(), log.Default(), func(_ context.Context, _ *log.Logger, previous int64, ready func(int64)) error {
		calls++
		switch calls {
		case 1:
			if previous != 0 {
				t.Fatal(previous)
			}
			ready(4)
			return copycontrol.ErrWorkerLockLost
		case 2, 3, 4, 5:
			if previous != 4 {
				t.Fatal(previous)
			}
			return io.EOF
		case 6:
			ready(5)
			return errCopyWorkerLaneUnhealthy
		default:
			if previous != 5 || calls != 7 {
				t.Fatal(previous, calls)
			}
			return copycontrol.ErrWorkerPolicyStale
		}
	}, func(_ context.Context, d time.Duration) error {
		delays = append(delays, d/time.Second)
		return nil
	})
	if !errors.Is(err, copycontrol.ErrWorkerPolicyStale) || !slices.Equal(delays, []time.Duration{5, 15, 30, 60, 60, 60}) {
		t.Fatal(delays, err)
	}
	for _, err := range []error{copycontrol.ErrSendUnknown, copycontrol.ErrSendPending, copycontrol.ErrWorkerContractClosed, copycontrol.ErrWorkerLockBusy, copycontrol.ErrWorkerPolicyStale, copycontrol.ErrWorkerEpochStale, errCopyWorkerStepDeadline, errCopyWorkerEpochSchema} {
		if retryCopySession(errors.Join(err, io.EOF)) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(waitForCopyRetry(ctx, time.Hour), context.Canceled) {
		t.Fatal("shutdown ignored")
	}
}

func TestWB06E1B1CopyRecoverySession(t *testing.T) {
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
	if err := session.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	old := session.Epoch().Number
	recoverSession := func(epoch int64, p copycontrol.ExecutionPolicy) (*copycontrol.WorkerSession, error) {
		return copycontrol.RecoverWorkerSession(ctx, f.s.db, copycontrol.SessionDirect, epoch, p)
	}
	session.Close()
	changed := policy
	changed.Version++
	if _, err := recoverSession(old, changed); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatal("policy mismatch", err)
	}
	next, err := recoverSession(old, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if next.Epoch().Number != old+1 {
		t.Fatal("unexpected epoch")
	}
	if err := next.StartPolicyHealth(ctx, policy, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	next.Close()
	if _, err := recoverSession(old, policy); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatal("stale epoch", err)
	}
	if _, err := f.s.db.Exec(ctx, "UPDATE app.meli_copy_worker_epoch SET maintenance=true,mode='off',healthy_until=NULL WHERE singleton"); err != nil {
		t.Fatal(err)
	}
	if _, err := recoverSession(old+1, policy); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatal("maintenance", err)
	}
}
