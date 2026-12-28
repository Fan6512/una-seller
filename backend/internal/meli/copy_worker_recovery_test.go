package meli

import (
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

func TestCopyRecoveryPreflight(t *testing.T) {
	for _, cause := range []error{io.EOF, context.DeadlineExceeded} {
		err := copyWorkerEpochPreflightResult(false, cause)
		if !errors.Is(err, cause) || errors.Is(err, errCopyWorkerEpochSchema) || !retryCopySession(err) {
			t.Fatalf("lost transient query error: %v", err)
		}
	}
	if err := copyWorkerEpochPreflightResult(false, nil); !errors.Is(err, errCopyWorkerEpochSchema) || retryCopySession(err) {
		t.Fatalf("missing schema must stop: %v", err)
	}
	if err := copyWorkerEpochPreflightResult(true, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCopyRecoveryUnarmed(t *testing.T) {
	err := superviseCopyWorker(t.Context(), log.Default(), func(context.Context, *log.Logger, int64, func(int64)) error {
		return io.EOF
	}, func(context.Context, time.Duration) error {
		t.Fatal("retried before first healthy generation")
		return nil
	})
	if !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestCopyRecoveryStableReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var delays []time.Duration
		err := superviseCopyWorker(t.Context(), log.New(io.Discard, "", 0), func(_ context.Context, _ *log.Logger, previous int64, ready func(int64)) error {
			switch len(delays) {
			case 0:
				ready(4)
			case 1:
				return copyWorkerEpochPreflightResult(false, io.EOF)
			case 2:
				ready(5)
				time.Sleep(time.Minute)
			default:
				return copycontrol.ErrWorkerPolicyStale
			}
			return copycontrol.ErrWorkerLockLost
		}, func(_ context.Context, delay time.Duration) error {
			delays = append(delays, delay/time.Second)
			return nil
		})
		if !errors.Is(err, copycontrol.ErrWorkerPolicyStale) || !slices.Equal(delays, []time.Duration{5, 15, 5}) {
			t.Fatal(delays, err)
		}
	})
}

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
	changed = policy
	changed.Mode = "drain"
	if _, err := recoverSession(old, changed); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatal("mode mismatch", err)
	}
	changed = policy
	changed.Digest = "a" + policy.Digest[1:]
	if changed.Digest == policy.Digest {
		changed.Digest = "b" + policy.Digest[1:]
	}
	if _, err := recoverSession(old, changed); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatal("digest mismatch", err)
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
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET maintenance=false,mode='on',
 pending_attempt_id=gen_random_uuid(),pending_epoch=epoch,pending_lane='single',
 pending_task_id=gen_random_uuid(),pending_started_at=clock_timestamp() WHERE singleton`); err != nil {
		t.Fatal(err)
	}
	if _, err := recoverSession(old+1, policy); !errors.Is(err, copycontrol.ErrWorkerContractClosed) {
		t.Fatal("pending send", err)
	}
}

func TestWB06CopyRecoveryDisconnect(t *testing.T) {
	for _, mode := range []copycontrol.SessionMode{copycontrol.SessionDirect, copycontrol.SessionVerified} {
		t.Run(string(mode), func(t *testing.T) {
			qaRecoveryDisconnect(t, mode)
		})
	}
}

func qaRecoveryDisconnect(t *testing.T, mode copycontrol.SessionMode) {
	f := wb06PrepareBatchShape(t, 2, 2, 4, 1, nil)
	ctx := t.Context()
	first := f.input.Selections[0]
	in := CopyTaskInput{RequestID: "ab000000-0000-4000-8000-000000000857", StoreID: first.StoreID, Site: first.Site, Logistic: first.Logistic, ItemID: first.ItemID}
	p, err := newCopyAccessPolicy(1, []copyAccessPair{{f.owner, in.StoreID}})
	if err != nil {
		t.Fatal(err)
	}
	f.s.copyWorkerAccess = p
	if _, err := f.s.db.Exec(ctx, `UPDATE app.meli_copy_worker_epoch SET contract_version=1,maintenance=false,policy_version=$1,policy_digest=$2 WHERE singleton`, p.version, p.digest); err != nil {
		t.Fatal(err)
	}
	f.s.apiURL = apiEndpoint
	f.s.copyControl = &copyControlRuntime{mode: "on", sessionMode: mode, access: p}
	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := superviseCopyWorker(worker, log.Default(), f.s.runCopyWorkerFormal, waitForCopyRetry)
		t.Logf("worker exit: %v", err)
	}()
	defer func() {
		stop()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("worker did not stop")
		}
	}()
	waitReady := func(after int64) (int64, int32) {
		t.Helper()
		until := time.Now().Add(30 * time.Second)
		for time.Now().Before(until) {
			var epoch int64
			var pid int32
			var healthy bool
			if err := f.s.db.QueryRow(ctx, "SELECT epoch,COALESCE(holder_pid,0),COALESCE(mode='on' AND healthy_until>now(),false) FROM app.meli_copy_worker_epoch WHERE singleton").Scan(&epoch, &pid, &healthy); err != nil {
				t.Fatal(err)
			}
			if epoch > after && healthy {
				return epoch, pid
			}
			select {
			case <-done:
				t.Fatal("worker exited")
			case <-time.After(100 * time.Millisecond):
			}
		}
		t.Fatal("worker readiness timed out")
		return 0, 0
	}
	old, pid := waitReady(0)
	var terminated bool
	if err := f.s.db.QueryRow(ctx, "SELECT pg_terminate_backend($1) FROM pg_stat_activity WHERE pid=$1 AND datname=current_database() AND datname LIKE 'wb06d35a%test'", pid).Scan(&terminated); err != nil || !terminated {
		t.Fatal("test session loss injection", err)
	}
	next, newPID := waitReady(old)
	if next != old+1 || newPID == pid {
		t.Fatal("expected exactly one fresh generation")
	}
	time.Sleep(6 * time.Second)
	var renewed bool
	if err := f.s.db.QueryRow(ctx, "SELECT epoch=$1 AND holder_pid=$2 AND healthy_until>now()+interval '10 seconds' FROM app.meli_copy_worker_epoch WHERE singleton", next, newPID).Scan(&renewed); err != nil || !renewed {
		t.Fatal("heartbeat not renewed", err)
	}
}
