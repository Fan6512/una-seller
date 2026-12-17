package notifications

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Only the stable resource fence is required for historical proof readback or
// prune. Live generation advancement and retirement cannot strand proof rows.
func (f b1aProofFixture) advance(k b1aProofKey) error {
	return f.tx(func(tx pgx.Tx) error {
		j, err := f.lockJob(tx, k)
		if err != nil {
			return err
		}
		if j.state != "ready" && j.state != "leased" {
			return errB1AProofFence
		}
		return f.execOne(tx, `UPDATE public.perf_r02_job SET gen=gen+1 WHERE scope=$1 AND job=$2 AND inc=$3 AND state IN ('ready','leased')`,
			k.scope, k.job, k.inc)
	})
}

func (f b1aProofFixture) retire(k b1aProofKey) error {
	return f.tx(func(tx pgx.Tx) error {
		j, err := f.lockJob(tx, k)
		if err != nil {
			return err
		}
		if j.state != "done" && j.state != "dead" {
			return errB1AProofFence
		}
		return f.execOne(tx, `DELETE FROM public.perf_r02_job WHERE scope=$1 AND job=$2 AND inc=$3
			AND state IN ('done','dead') AND NOT recovery`, k.scope, k.job, k.inc)
	})
}

func TestPERFB1AR02IdentityLifecycle(t *testing.T) {
	f := newB1AProofFixture(t, 6)
	a := f.mustAdmit(b1aR02Key("identity", 1))
	f.want(f.claim(a, 10, false), nil)
	wrongGen := a
	wrongGen.gen++
	f.want(f.advance(wrongGen), errB1AProofFence)
	f.want(f.retire(a), errB1AProofFence)
	f.want(f.finish(a, "retry", 11, false), nil)
	f.want(f.advance(a), nil)
	next := a
	next.gen++
	next = b1aNextProofKey(next, 2)
	f.wantProof(a, 12, "retry", nil)
	f.want(f.finish(a, "success", 12, false), errB1AProofFence)
	f.want(f.claim(next, 12, false), nil)
	f.want(f.finish(next, "success", 13, false), nil)
	f.want(f.retire(next), nil)
	assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r02_child WHERE scope=$1 AND job=$2 AND inc=$3`, a.scope, a.job, a.inc)
	f.wantProof(a, 14, "retry", nil)
	f.wantProof(next, 14, "success", nil)
	f.wantBudget(6, 2, 0, 0)
	f.want(f.prune(a, 110, false), errB1AProofFence)
	f.want(f.prune(a, 111, false), nil)
	f.wantProof(a, 111, "", errB1AProofUnknown)
	f.wantBudget(6, 1, 0, 0)

	fresh := f.mustAdmit(b1aR02Key("identity", 1))
	other := f.mustAdmit(b1aR02Key("other", 1))
	if fresh.inc <= a.inc || other.inc <= fresh.inc {
		t.Fatal("R02 incarnation allocator reused or regressed")
	}
	// Test reuse after actual deletion, not only a unique-key collision.
	for _, k := range []b1aProofKey{fresh, other, b1aNextProofKey(fresh, 2)} {
		bad := k
		bad.op, bad.result, bad.token = a.op, a.result, a.token
		f.want(f.claim(bad, 112, false), errB1AProofFence)
		bad = k
		bad.result = a.result
		f.want(f.claim(bad, 112, false), errB1AProofFence)
	}
	f.want(f.claim(a, 112, false), errB1AProofFence)
	f.wantProof(next, 112, "success", nil)
	f.want(f.prune(next, 112, false), errB1AProofFence)
	f.want(f.claim(fresh, 112, false), nil)
	f.want(f.prune(next, 113, false), nil)
	f.wantProof(next, 113, "", errB1AProofUnknown)
	f.wantProof(fresh, 113, "claimed", nil)
	f.want(f.finish(fresh, "success", 113, false), nil)
	f.wantBudget(6, 1, 0, 1)
	f.want(f.claim(other, 114, false), nil)
	f.want(f.finish(other, "success", 115, false), nil)
	f.wantBudget(6, 2, 0, 0)

	// Same live incarnation, next valid sequence: old operation/result IDs
	// must not be reusable even after the prior proof row was removed.
	round := f.mustAdmit(b1aR02Key("same-incarnation", 1))
	f.want(f.claim(round, 116, false), nil)
	f.want(f.finish(round, "retry", 117, false), nil)
	f.want(f.prune(round, 217, false), nil)
	f.wantProof(round, 217, "", errB1AProofUnknown)
	validNext := b1aNextProofKey(round, 2)
	bad := validNext
	bad.op, bad.result = round.op, round.result
	f.want(f.claim(bad, 217, false), errB1AProofFence)
	f.wantJob(round, "ready", 1)
	f.want(f.claim(validNext, 217, false), nil)
	f.want(f.finish(validNext, "success", 218, false), nil)
	f.wantBudget(6, 3, 0, 0)
	t.Log("PERF-B1A R02 A/B canonical nonreuse, generation advance, actual cascade and retained proof cleanup PASS")
}

func TestPERFB1AR02ActiveTerminal(t *testing.T) {
	f := newB1AProofFixture(t, 3)
	k := f.mustAdmit(b1aR02Key("active-terminal", 1))
	f.want(f.claim(k, 10, false), nil)
	f.wantBudget(3, 0, 2, 1)
	bad := k
	bad.token = "stale"
	f.want(f.finish(bad, "terminal", 11, false), errB1AProofFence)
	f.want(f.finish(k, "terminal", 11, true), errB1AProofAbort)
	f.wantBudget(3, 0, 2, 1)
	f.wantProof(k, 11, "claimed", nil)
	terminal := b1aTerminalProofKey(k)
	f.wantProof(terminal, 11, "", errB1AProofUnknown)
	f.want(f.finish(k, "terminal", 12, false), nil)
	f.wantProof(k, 12, "terminal", nil)
	f.wantProof(terminal, 12, "terminal", nil)
	f.want(f.finish(k, "terminal", 12, false), nil)
	f.want(f.finish(k, "retry", 12, false), errB1AProofFence)
	f.wantJob(k, "dead", 1)
	f.wantBudget(3, 2, 0, 0)
	f.want(f.prune(terminal, 111, false), errB1AProofFence)
	f.want(f.prune(terminal, 112, false), nil)
	f.wantProof(k, 112, "", errB1AProofUnknown)
	f.want(f.finish(k, "terminal", 112, false), errB1AProofUnknown)
	f.wantBudget(3, 1, 0, 0)
	f.want(f.prune(k, 112, false), nil)
	f.wantProof(k, 112, "", errB1AProofUnknown)
	f.wantBudget(3, 0, 0, 0)
	t.Log("PERF-B1A R02 D valid lease terminal consumes two normal proof units, releases protected reserve PASS")
}

// Fault injection uses the actual isolated PG socket, not a mock pgx result.
// The before mode drops the next frontend write (COMMIT not sent). The after
// mode consumes the actual server CommandComplete(COMMIT) and ReadyForQuery
// (idle), then closes without delivering any of those bytes to pgx.
type b1aCommitFaultConn struct {
	net.Conn
	mode       string
	armed      atomic.Bool
	cut        atomic.Bool
	committed  atomic.Bool
	sentCommit atomic.Bool
}

func (c *b1aCommitFaultConn) Write(p []byte) (int, error) {
	if c.armed.Load() && !c.cut.Load() {
		if len(p) < 6 || p[0] != 'Q' || string(p[5:]) != "commit\x00" && string(p[5:]) != "COMMIT\x00" {
			_ = c.Conn.Close()
			return 0, errors.New("R02 expected COMMIT simple query frame")
		}
		c.sentCommit.Store(true)
		if c.mode == "before" && c.cut.CompareAndSwap(false, true) {
			_ = c.Conn.Close()
			return 0, io.ErrClosedPipe
		}
	}
	return c.Conn.Write(p)
}

func (c *b1aCommitFaultConn) Read(p []byte) (int, error) {
	if c.mode != "after" || !c.armed.Load() || c.cut.Load() {
		return c.Conn.Read(p)
	}
	// PostgreSQL frontend/backend protocol on a non-TLS local test socket.
	// Frame sizes and read time are bounded. Never return the COMMIT reply.
	if err := c.Conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return 0, err
	}
	sawCommit := false
	for i := 0; i < 16; i++ {
		var header [5]byte
		if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint32(header[1:])
		if n < 4 || n > 1<<20 {
			return 0, errors.New("R02 invalid fault frame size")
		}
		body := make([]byte, int(n)-4)
		if _, err := io.ReadFull(c.Conn, body); err != nil {
			return 0, err
		}
		if header[0] == 'C' && string(body) == "COMMIT\x00" {
			sawCommit = true
		}
		if header[0] == 'Z' {
			if !sawCommit || string(body) != "I" {
				return 0, errors.New("R02 missing committed idle server response")
			}
			c.committed.Store(true)
			c.cut.Store(true)
			_ = c.Conn.Close()
			return 0, io.EOF
		}
	}
	return 0, errors.New("R02 missing bounded COMMIT response")
}

func b1aFaultConnection(t *testing.T, f b1aProofFixture, mode string) (*pgx.Conn, *b1aCommitFaultConn) {
	t.Helper()
	cfg := f.p.DB.Config().ConnConfig.Copy()
	if !localDatabaseHost(cfg.Host) || cfg.TLSConfig != nil || len(cfg.Fallbacks) != 0 {
		t.Fatal("R02 fault injection requires the isolated non-TLS loopback fixture")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	dial := cfg.DialFunc
	var fault *b1aCommitFaultConn
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		fault = &b1aCommitFaultConn{Conn: conn, mode: mode}
		return fault, nil
	}
	conn, err := pgx.ConnectConfig(f.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if fault == nil {
		t.Fatal("R02 missing injected socket")
	}
	return conn, fault
}

func TestPERFB1AR02CommitFault(t *testing.T) {
	f := newB1AProofFixture(t, 4)
	var synchronousCommit, fsync string
	if err := f.p.DB.QueryRow(f.ctx, `SELECT current_setting('synchronous_commit'),current_setting('fsync')`).Scan(&synchronousCommit, &fsync); err != nil || synchronousCommit != "on" || fsync != "on" {
		t.Fatalf("R02 durable COMMIT fixture requires synchronous_commit=on and fsync=on: %s/%s err=%v", synchronousCommit, fsync, err)
	}
	k := f.mustAdmit(b1aR02Key("commit-fault", 1))
	for _, mode := range []string{"before", "after"} {
		conn, fault := b1aFaultConnection(t, f, mode)
		err := f.claimOn(conn, k, 10, false, func() { fault.armed.Store(true) })
		if err == nil || !fault.cut.Load() || !fault.sentCommit.Load() || fault.committed.Load() != (mode == "after") {
			t.Fatalf("R02 %s COMMIT cut err=%v cut=%v serverCommit=%v", mode, err, fault.cut.Load(), fault.committed.Load())
		}
		if mode == "before" {
			f.wantProof(k, 11, "", errB1AProofUnknown)
			f.wantJob(k, "ready", 0)
			f.wantBudget(4, 0, 0, 1)
		} else {
			f.wantProof(k, 11, "claimed", nil)
			f.wantJob(k, "leased", 1)
			f.wantBudget(4, 0, 2, 1)
			f.want(f.claim(k, 11, false), nil)
			f.wantBudget(4, 0, 2, 1)
		}
		t.Logf("PERF-B1A R02 C actual socket cut mode=%s server_commit=%v readback PASS", mode, fault.committed.Load())
	}
	for _, mode := range []string{"before", "after"} {
		conn, fault := b1aFaultConnection(t, f, mode)
		err := f.finishOn(conn, k, "success", 12, false, func() { fault.armed.Store(true) })
		if err == nil || !fault.cut.Load() || !fault.sentCommit.Load() || fault.committed.Load() != (mode == "after") {
			t.Fatalf("R02 finish %s COMMIT fault: err=%v cut=%v", mode, err, fault.cut.Load())
		}
		if mode == "before" {
			f.wantProof(k, 12, "claimed", nil)
			f.wantBudget(4, 0, 2, 1)
		} else {
			f.wantProof(k, 12, "success", nil)
			f.want(f.finish(k, "success", 12, false), nil)
			f.wantBudget(4, 1, 0, 0)
		}
		t.Logf("PERF-B1A R02 C finish socket cut mode=%s server_commit=%v readback PASS", mode, fault.committed.Load())
	}

	// Hold the actual uncommitted writer; a fresh readback must demonstrably
	// wait on the same fence instead of returning premature absence.
	other := f.mustAdmit(b1aR02Key("fenced-reader", 1))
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
		writeDone <- f.claimOn(writer, other, 20, false, func() {
			close(staged)
			<-release
		})
	}()
	select {
	case <-staged:
	case err := <-writeDone:
		t.Fatalf("R02 writer did not stage: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		outcome, err := f.lookupOn(reader, other, 21)
		readDone <- readResult{outcome: outcome, err: err}
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := f.p.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE pid=$1 AND wait_event_type='Lock' AND $2=ANY(pg_blocking_pids(pid)))`, readerPID, writerPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case got := <-readDone:
			t.Fatalf("R02 readback escaped writer fence: %+v", got)
		case <-timer.C:
			t.Fatal("R02 missing observed readback/writer lock conflict")
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-ticker.C:
		}
	}
	unblock()
	f.want(<-writeDone, nil)
	got := <-readDone
	if got.err != nil || got.outcome != "claimed" {
		t.Fatalf("R02 fenced readback after commit: %+v", got)
	}
	f.want(f.finish(other, "success", 22, false), nil)
	f.wantBudget(4, 2, 0, 0)
	t.Log("PERF-B1A R02 C actual writer/readback fence contention PASS")
}

// Separate OS process, using only the already-owned derived test DB. Do not
// call testDatabase in the child: it would try to recreate the parent's DB.
// The parent kills the process at the observed boundary and fences readback.
func TestPERFB1AR02ProcessCrash(t *testing.T) {
	const childMode = "PERF_B1A_R02_CRASH_CHILD"
	const childInc = "PERF_B1A_R02_CRASH_INC"
	const marker = "R02_CRASH_CHILD_BOUNDARY"
	if mode := os.Getenv(childMode); mode != "" {
		if mode != "before" && mode != "after" {
			t.Fatal("invalid R02 child mode")
		}
		inc, err := strconv.Atoi(os.Getenv(childInc))
		if err != nil || inc <= 0 {
			t.Fatal("invalid R02 child incarnation")
		}
		cfg, err := pgx.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
		if err != nil {
			t.Fatal("invalid isolated R02 child database config")
		}
		plan, err := planIsolatedDatabase(cfg, "after")
		if err != nil {
			t.Fatal(err)
		}
		cfg.Database = plan.name
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		var owned bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+isolatedDatabaseOwner+" WHERE owner=$1)", plan.base).Scan(&owned); err != nil || !owned {
			t.Fatal("R02 child target is not the owned test database")
		}
		k := b1aR02Key("process-crash", 1)
		k.inc = inc
		k = b1aCanonicalProofKey(k)
		f := b1aProofFixture{t: t, ctx: ctx}
		waitForKill := func() {
			fmt.Println(marker, mode)
			<-ctx.Done()
		}
		var hook func()
		if mode == "before" {
			hook = waitForKill
		}
		if err := f.claimOn(conn, k, 10, false, hook); err != nil {
			t.Fatal(err)
		}
		if mode == "after" {
			waitForKill()
		}
		t.Fatal("R02 child must be killed by the parent at the boundary")
	}

	f := newB1AProofFixture(t, 3)
	k := f.mustAdmit(b1aR02Key("process-crash", 1))
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"before", "after"} {
		func() {
			ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestPERFB1AR02ProcessCrash$", "-test.count=1")
			cmd.Env = append(os.Environ(), childMode+"="+mode, childInc+"="+strconv.Itoa(k.inc))
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}()
			scanner := bufio.NewScanner(stdout)
			seen := false
			for scanner.Scan() {
				if scanner.Text() == marker+" "+mode {
					seen = true
					break
				}
			}
			if !seen {
				t.Fatalf("R02 child did not reach %s boundary: %v", mode, scanner.Err())
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			var exitErr *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != -1 {
				t.Fatalf("R02 child must be forcibly killed, got %v", err)
			}
		}()
		if mode == "before" {
			f.wantProof(k, 11, "", errB1AProofUnknown)
			f.wantJob(k, "ready", 0)
			f.wantBudget(3, 0, 0, 1)
		} else {
			f.wantProof(k, 11, "claimed", nil)
			f.want(f.claim(k, 11, false), nil)
			f.wantBudget(3, 0, 2, 1)
		}
		t.Logf("PERF-B1A R02 C forced child process kill mode=%s readback PASS", mode)
	}
	f.want(f.finish(k, "success", 12, false), nil)
	f.wantBudget(3, 1, 0, 0)
}

// Executed by the existing real PostgreSQL service stop/start gate in distinct
// Go test processes. No restart claims are inferred from ordinary suite runs.
func TestPERFB1AR02Restart(t *testing.T) {
	phase := os.Getenv("TEST_RESTART_PHASE")
	if phase == "" {
		t.Skip("requires explicit before/down/after PG restart")
	}
	switch phase {
	case "before":
		f := newB1AProofFixture(t, 4)
		k := f.mustAdmit(b1aR02Key("restart-r02", 1))
		if k.inc != 1 {
			t.Fatal("R02 restart fixture must start with incarnation 1")
		}
		f.want(f.claim(k, 10, false), nil)
		f.wantBudget(4, 0, 2, 1)
		f.wantProof(k, 11, "claimed", nil)
	case "down":
		ctx, p := testDatabase(t)
		if err := p.DB.Ping(ctx); err == nil {
			t.Fatal("R02 requires stopped PostgreSQL")
		}
	case "after":
		ctx, p := testDatabase(t)
		f := b1aProofFixture{t: t, ctx: ctx, p: p}
		t.Cleanup(func() {
			mustExec(t, ctx, p, `DROP TABLE public.perf_r02_child,public.perf_r02_op,public.perf_r02_job,public.perf_r02_budget; DROP SEQUENCE public.perf_r02_inc`)
		})
		k := b1aR02Key("restart-r02", 1)
		k.inc = 1
		k = b1aCanonicalProofKey(k)
		f.wantBudget(4, 0, 2, 1)
		f.wantProof(k, 11, "claimed", nil)
		f.want(f.finish(k, "success", 20, false), errB1AProofFence)
		recovery := k
		recovery.op, recovery.result = "recovery-"+k.op, "recovery-"+k.result
		f.want(f.recover(k, recovery, true, 20, false), nil)
		f.wantProof(recovery, 20, "terminal", nil)
		f.wantBudget(4, 2, 0, 0)
		f.want(f.retire(k), nil)
		next := f.mustAdmit(b1aR02Key("restart-r02", 1))
		if next.inc <= k.inc {
			t.Fatal("R02 incarnation reused after restart")
		}
		f.wantProof(recovery, 21, "terminal", nil)
		f.wantBudget(4, 2, 0, 1)
	default:
		t.Fatalf("unknown R02 restart phase %q", phase)
	}
	t.Logf("PERF-B1A R02 restart phase=%s PASS", phase)
}
