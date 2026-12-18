package notifications

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestPERFB1AR02ReadyLiveness(t *testing.T) {
	f := newB1AProofFixture(t, 1)
	for _, cap := range []int{1, 2, 3, 4} {
		// Cases leave no live jobs or proofs after normal retirement and
		// retention-safe cleanup; keep the noncycling incarnation sequence.
		mustExec(t, f.ctx, f.p, `UPDATE public.perf_r02_budget SET cap=$1 WHERE id=1`, cap)
		func() {
			type admission struct {
				k   b1aProofKey
				err error
			}
			const calls = 6
			start := make(chan struct{})
			ready := make(chan struct{}, calls)
			results := make(chan admission, calls)
			var wg sync.WaitGroup
			// For executable caps, hold the budget row to prove actual
			// concurrent contention instead of relying on scheduler luck.
			// Non-executable caps need not acquire this row at all.
			releaseLock := func() {}
			if cap >= b1aClaimUnits+1 {
				observer, err := f.p.DB.Acquire(f.ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer observer.Release()
				blocker, err := f.p.DB.Begin(f.ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer blocker.Rollback(f.ctx)
				var blockerPID int
				if err := blocker.QueryRow(f.ctx, `SELECT pg_backend_pid() FROM public.perf_r02_budget WHERE id=1 FOR NO KEY UPDATE`).Scan(&blockerPID); err != nil {
					t.Fatal(err)
				}
				defer func() {
					_ = blocker.Rollback(f.ctx)
					wg.Wait()
				}()
				releaseLock = func() {
					deadline := time.NewTimer(10 * time.Second)
					defer deadline.Stop()
					ticker := time.NewTicker(10 * time.Millisecond)
					defer ticker.Stop()
					for {
						var waiters, direct int
						err := observer.QueryRow(f.ctx, `SELECT count(*),count(*) FILTER (WHERE $1=ANY(pg_blocking_pids(pid))) FROM pg_stat_activity
							WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock'
							AND strpos(query,'SET recovery=recovery+1')>0`, blockerPID).Scan(&waiters, &direct)
						if err != nil {
							t.Fatal(err)
						}
						if waiters >= 2 && direct > 0 {
							t.Logf("PERF-B1A R02 F1 cap=%d actual admission lock waiters=%d", cap, waiters)
							break
						}
						select {
						case <-deadline.C:
							t.Fatal("missing actual concurrent admission contention")
						case <-f.ctx.Done():
							t.Fatal(f.ctx.Err())
						case <-ticker.C:
						}
					}
					f.want(blocker.Rollback(f.ctx), nil)
					observer.Release()
				}
			}
			for i := 0; i < calls; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					ready <- struct{}{}
					<-start
					k, err := f.admit(b1aR02Key(fmt.Sprintf("cold-%d", i), 1))
					results <- admission{k: k, err: err}
				}(i)
			}
			for i := 0; i < calls; i++ {
				<-ready
			}
			close(start)
			releaseLock()
			wg.Wait()
			close(results)
			var admitted []b1aProofKey
			rejected := 0
			for r := range results {
				switch {
				case r.err == nil:
					admitted = append(admitted, r.k)
				case errors.Is(r.err, ErrCapacity):
					rejected++
				default:
					t.Fatal(r.err)
				}
			}
			want := max(0, cap-b1aClaimUnits)
			if len(admitted) != want || rejected != calls-want {
				t.Fatalf("cap=%d admitted=%d rejected=%d want=%d/%d", cap, len(admitted), rejected, want, calls-want)
			}
			f.wantBudget(cap, 0, 0, want)
			assertCount(t, f.ctx, f.p, want, `SELECT count(*) FROM public.perf_r02_job`)
			assertCount(t, f.ctx, f.p, want, `SELECT count(*) FROM public.perf_r02_child`)
			if want == 0 {
				t.Logf("PERF-B1A R02 F1 cap=%d below minimum; all admission rejected without rows PASS", cap)
				return
			}

			// All recovery slots are occupied, but the first claim still fits.
			// A Retry retains its proof until the exclusive window ends.
			first := admitted[0]
			f.want(f.claim(first, 10, false), nil)
			f.wantBudget(cap, 0, 2, want)
			f.want(f.finish(first, "retry", 11, false), nil)
			f.wantBudget(cap, 1, 0, want)
			next := b1aNextProofKey(first, 2)
			f.want(f.claim(next, 12, false), ErrCapacity)
			f.wantJob(next, "ready", 1)
			f.want(f.prune(first, 11+b1aReplayTicks-1, false), errB1AProofFence)
			f.wantBudget(cap, 1, 0, want)
			f.want(f.prune(first, 11+b1aRetentionTicks, false), nil)
			f.wantProof(first, 11+b1aRetentionTicks, "", errB1AProofUnknown)
			f.wantBudget(cap, 0, 0, want)

			// Every admitted job completes, without touching another job's
			// recovery reserve. Keep terminal results until normal expiry.
			admitted[0] = next
			for i, k := range admitted {
				now := 12 + b1aRetentionTicks + 2*i
				f.want(f.claim(k, now, false), nil)
				f.want(f.finish(k, "success", now+1, false), nil)
				f.wantJob(k, "done", k.seq)
				f.wantBudget(cap, i+1, 0, want-i-1)
			}
			assertCount(t, f.ctx, f.p, want, `SELECT count(*) FROM public.perf_r02_job WHERE state='done'`)
			for i, k := range admitted {
				f.want(f.retire(k), nil)
				f.want(f.prune(k, 13+2*b1aRetentionTicks+2*i, false), nil)
			}
			f.wantBudget(cap, 0, 0, 0)
			assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r02_job`)
			assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r02_child`)
			t.Logf("PERF-B1A R02 F1 cold concurrent admission cap=%d accepted=%d rejected=%d all admitted completed PASS", cap, want, rejected)
		}()
	}
}

func (f b1aProofFixture) wantLatest(k b1aProofKey, state string, seq int, leased *b1aProofKey) {
	f.t.Helper()
	var gen, actualSeq int
	var actualState, op, token string
	var recovery bool
	err := f.p.DB.QueryRow(f.ctx, `SELECT gen,seq,state,op,token,recovery FROM public.perf_r02_job
		WHERE scope=$1 AND job=$2 AND inc=$3`, k.scope, k.job, k.inc).Scan(&gen, &actualSeq, &actualState, &op, &token, &recovery)
	wantOp, wantToken := "", ""
	if leased != nil {
		wantOp, wantToken = leased.op, leased.token
	}
	if err != nil || gen != k.gen || actualSeq != seq || actualState != state || op != wantOp ||
		token != wantToken || recovery != (state == "ready" || state == "leased") {
		f.t.Fatalf("R02 latest generation=%d seq=%d state=%s op=%s recovery=%v; want generation=%d seq=%d state=%s op=%s err=%v",
			gen, actualSeq, actualState, op, recovery, k.gen, seq, state, wantOp, err)
	}
}

func TestPERFB1AR02SupersededLease(t *testing.T) {
	f := newB1AProofFixture(t, 4)
	for i, mode := range []string{"success", "retry", "terminal", "requeue", "expired-terminal"} {
		now := 1000 * (i + 1)
		old := f.mustAdmit(b1aR02Key("superseded-"+mode, 1))
		f.want(f.claim(old, now, false), nil)
		f.want(f.advance(old), nil)
		latest := old
		latest.gen++
		latest = b1aNextProofKey(latest, 2)
		f.wantLatest(latest, "leased", 1, &old)
		f.wantBudget(4, 0, 2, 1)
		f.wantProof(old, now+1, "", errB1AProofUnknown)
		f.want(f.claim(latest, now+1, false), errB1AProofFence)
		f.want(f.retire(latest), errB1AProofFence)
		recovery := old
		recovery.op, recovery.result = "recovery-"+old.op, "recovery-"+old.result
		terminal := mode == "expired-terminal"
		expired := mode == "requeue" || terminal
		resolved, proof := now+2, "superseded_"+mode
		if expired {
			resolved, proof = now+b1aLeaseTicks, "superseded_expired"
			f.want(f.recover(old, recovery, terminal, resolved, true), errB1AProofAbort)
		} else {
			f.want(f.finish(old, mode, resolved, true), errB1AProofAbort)
		}
		f.wantLatest(latest, "leased", 1, &old)
		f.wantBudget(4, 0, 2, 1)
		if expired {
			f.want(f.recover(old, recovery, terminal, resolved, false), nil)
			f.wantProof(recovery, resolved, "", errB1AProofUnknown)
		} else {
			f.want(f.finish(old, mode, resolved, false), nil)
			f.wantProof(b1aTerminalProofKey(old), resolved, "", errB1AProofUnknown)
		}
		f.wantProof(old, resolved, proof, nil)
		f.wantLatest(latest, "ready", 1, nil)
		f.wantBudget(4, 1, 0, 1)

		// A new valid round is already leased when an old result is replayed.
		// Replays prove only the historical result, never touch the new lease.
		f.want(f.claim(latest, resolved+1, false), nil)
		if expired {
			f.want(f.recover(old, recovery, terminal, resolved+2, false), nil)
			f.want(f.recover(old, recovery, !terminal, resolved+2, false), errB1AProofFence)
		} else {
			f.want(f.finish(old, mode, resolved+2, false), nil)
			wrong := "terminal"
			if mode == wrong {
				wrong = "success"
			}
			f.want(f.finish(old, wrong, resolved+2, false), errB1AProofFence)
		}
		f.wantLatest(latest, "leased", 2, &latest)
		f.wantBudget(4, 1, 2, 1)
		f.want(f.finish(latest, "success", resolved+3, false), nil)
		f.wantLatest(latest, "done", 2, nil)
		f.want(f.retire(latest), nil)
		f.wantProof(old, resolved+4, proof, nil)
		if expired {
			f.want(f.recover(old, recovery, terminal, resolved+4, false), nil)
		} else {
			f.want(f.finish(old, mode, resolved+4, false), nil)
		}
		f.wantBudget(4, 2, 0, 0)
		f.want(f.prune(old, resolved+b1aRetentionTicks, false), nil)
		f.want(f.prune(latest, resolved+3+b1aRetentionTicks, false), nil)
		f.wantProof(old, resolved+3+b1aRetentionTicks, "", errB1AProofUnknown)
		f.wantBudget(4, 0, 0, 0)
		t.Logf("PERF-B1A R02 F2 superseded lease mode=%s latest generation preserved PASS", mode)
	}
}

func TestPERFB1AR02RollbackFenceAndRetention(t *testing.T) {
	f := newB1AProofFixture(t, 3)
	k := f.mustAdmit(b1aR02Key("rollback-fence", 1))
	writer, err := f.p.DB.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Release()
	reader, err := f.p.DB.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	observer, err := f.p.DB.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Release()
	writerPID, readerPID := writer.Conn().PgConn().PID(), reader.Conn().PgConn().PID()
	staged, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	writeDone := make(chan error, 1)
	type readResult struct {
		outcome string
		err     error
	}
	readDone := make(chan readResult, 1)
	var wg sync.WaitGroup
	defer func() {
		unblock()
		wg.Wait()
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		writeDone <- f.claimOn(writer, k, 10, true, func() {
			close(staged)
			<-release
		})
	}()
	select {
	case <-staged:
	case err := <-writeDone:
		t.Fatalf("rollback writer did not stage: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		outcome, err := f.lookupOn(reader, k, 11)
		readDone <- readResult{outcome: outcome, err: err}
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := observer.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE pid=$1 AND wait_event_type='Lock' AND $2=ANY(pg_blocking_pids(pid)))`, readerPID, writerPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case got := <-readDone:
			t.Fatalf("readback escaped rollback writer fence: %+v", got)
		case <-timer.C:
			t.Fatal("missing observed rollback writer/readback conflict")
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-ticker.C:
		}
	}
	unblock()
	f.want(<-writeDone, errB1AProofAbort)
	got := <-readDone
	if got.outcome != "" || !errors.Is(got.err, errB1AProofUnknown) {
		t.Fatalf("readback after rollback: %+v", got)
	}
	wg.Wait()
	observer.Release()
	reader.Release()
	writer.Release()
	f.wantJob(k, "ready", 0)
	f.wantBudget(3, 0, 0, 1)
	t.Log("PERF-B1A R02 F3 real rollback writer/readback fence UNKNOWN PASS")

	// The replay contract is a bounded logical window following resolution.
	// An unresolved claim cannot be pruned even far after lease expiry.
	f.want(f.claim(k, 12, false), nil)
	f.want(f.prune(k, 12+b1aLeaseTicks+b1aRetentionTicks, false), errB1AProofFence)
	recovery := k
	recovery.op, recovery.result = "recovery-"+k.op, "recovery-"+k.result
	resolved := 12 + b1aLeaseTicks + b1aRetentionTicks
	f.want(f.recover(k, recovery, true, resolved, false), nil)
	last := resolved + b1aReplayTicks - 1
	end := resolved + b1aRetentionTicks
	f.want(f.recover(k, recovery, true, last, false), nil)
	f.wantProof(k, last, "expired", nil)
	f.wantProof(recovery, last, "terminal", nil)
	f.want(f.prune(k, last, false), errB1AProofFence)
	f.want(f.prune(recovery, last, false), errB1AProofFence)
	f.wantBudget(3, 2, 0, 0)
	f.wantProof(k, end, "", errB1AProofUnknown)
	f.wantProof(recovery, end, "", errB1AProofUnknown)
	f.want(f.recover(k, recovery, true, end, false), errB1AProofUnknown)
	f.want(f.finish(k, "success", end, false), errB1AProofUnknown)
	f.wantBudget(3, 2, 0, 0)
	f.want(f.prune(k, end, false), nil)
	f.want(f.prune(recovery, end, false), nil)
	f.want(f.recover(k, recovery, true, end, false), errB1AProofUnknown)
	f.wantBudget(3, 0, 0, 0)
	t.Log("PERF-B1A R02 F3 unresolved retention, exclusive replay boundary and actual prune PASS")
}
