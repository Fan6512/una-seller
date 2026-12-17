package notifications

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// D1 is an isolated same-app, same-bucket fixture. Selection only sees
// already admitted, ready members, never future arrivals. Production
// identity, full lock rank, R02/R06 and all external writers are NOT proven.
type a25DMember struct {
	ctx   context.Context
	event a2Event
}

type a25DOutcome struct {
	kinds           []string
	commitAttempted bool
	confirmed       bool
}

type a25DBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

func a25DSelect(ready []a25DMember, limit int) int {
	if (limit != 1 && limit != 2 && limit != 4) || len(ready) == 0 {
		return 0
	}
	first := ready[0].event
	n := 0
	for _, m := range ready {
		if n == limit || m.ctx.Err() != nil || m.event.app != first.app || m.event.bucket != first.bucket {
			break
		}
		n++
	}
	return n
}

// Prelock every synthetic resource in deterministic order before the
// first application/bucket update. Reentering a2Prepare's advisory locks
// is safe for these fixture keys; this is not a general writer protocol.
func a25DLockKeys(ctx context.Context, tx pgx.Tx, members []a25DMember) error {
	keys := make([]int, 0, len(members))
	for _, m := range members {
		keys = append(keys, m.event.resource)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	for _, key := range keys {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+members[0].event.app, key); err != nil {
			return err
		}
	}
	return nil
}

func a25DMemberError(ctx context.Context, members []a25DMember) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, m := range members {
		if err := m.ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

func a25DRollback(tx pgx.Tx) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return tx.Rollback(ctx)
}

// The hook is test-only: arm the actual COMMIT socket cut or cancel a
// member after prepare. No unknown result can be upgraded to an ACK.
func a25DBatch(parent context.Context, db a25DBeginner, members []a25DMember, beforeCommit func(context.Context)) (out a25DOutcome) {
	out.kinds = make([]string, len(members))
	fill := func(kind string) {
		for i := range out.kinds {
			if out.kinds[i] != "capacity" {
				out.kinds[i] = kind
			}
		}
	}
	fill("error")
	if len(members) < 1 || len(members) > 4 {
		return
	}
	first := members[0].event
	earliest, ok := members[0].ctx.Deadline()
	if !ok {
		return
	}
	for _, m := range members {
		e := m.event
		deadline, ok := m.ctx.Deadline()
		if !ok || e.app != first.app || e.bucket != first.bucket || e.app < 1 || e.app > 2 || e.bucket < 1 || e.bucket > 2 || e.resource <= 0 || e.event <= 0 {
			return
		}
		if deadline.Before(earliest) {
			earliest = deadline
		}
	}
	if maxDeadline := time.Now().Add(ackBudget); maxDeadline.Before(earliest) {
		earliest = maxDeadline
	}
	ctx, cancel := context.WithDeadline(parent, earliest)
	defer cancel()
	for _, m := range members {
		stop := context.AfterFunc(m.ctx, cancel)
		defer stop()
	}
	if a25DMemberError(ctx, members) != nil {
		fill("deadline")
		return
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		if a25DMemberError(ctx, members) != nil {
			fill("deadline")
		}
		return
	}
	closed := false
	defer func() {
		if !closed {
			_ = a25DRollback(tx)
		}
	}()
	abort := func(kind string) {
		err := a25DRollback(tx)
		closed = true
		if err != nil {
			for i := range out.kinds {
				out.kinds[i] = "unknown"
			}
			return
		}
		fill(kind)
	}
	fail := func() {
		if a25DMemberError(ctx, members) != nil {
			abort("deadline")
		} else {
			abort("error")
		}
	}
	if err := a25DLockKeys(ctx, tx, members); err != nil {
		fail()
		return
	}
	staged := 0
	for i, m := range members {
		if a25DMemberError(ctx, members) != nil {
			abort("deadline")
			return
		}
		sp, err := tx.Begin(ctx)
		if err != nil {
			fail()
			return
		}
		err = a2Prepare(ctx, sp, false, m.event)
		if errors.Is(err, ErrCapacity) {
			if a25DRollback(sp) != nil {
				fail()
				return
			}
			out.kinds[i] = "capacity"
			continue
		}
		if err != nil {
			_ = a25DRollback(sp)
			fail()
			return
		}
		// A nested Commit only releases a SAVEPOINT. It is never an ACK.
		if err := sp.Commit(ctx); err != nil {
			fail()
			return
		}
		staged++
	}
	if staged == 0 {
		abort("capacity")
		return
	}
	if beforeCommit != nil {
		beforeCommit(ctx)
	}
	if a25DMemberError(ctx, members) != nil {
		abort("deadline")
		return
	}
	out.commitAttempted = true
	err = tx.Commit(ctx)
	closed = true
	if err != nil {
		fill("unknown")
		return
	}
	out.confirmed = true
	if a25DMemberError(ctx, members) != nil {
		// Confirmed durability is not a timely ACK.
		fill("confirmed_no_ack")
		return
	}
	fill("ack")
	return
}

// Readback uses a separate pool transaction and the same fixture fence.
// It is evidence about persistence, not a conversion of UNKNOWN to ACK.
func a25DReadback(ctx context.Context, db *pgxpool.Pool, members []a25DMember) ([]bool, error) {
	found := make([]bool, len(members))
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if err := a25DLockKeys(ctx, tx, members); err != nil {
			return err
		}
		for i, m := range members {
			e := m.event
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.perf_a2_receipt WHERE app=$1 AND bucket=$2 AND resource=$3 AND event=$4)", e.app, e.bucket, e.resource, e.event).Scan(&found[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return found, err
}

func a25DWant(t *testing.T, out a25DOutcome, attempt, confirmed bool, kinds ...string) {
	t.Helper()
	if !slices.Equal(out.kinds, kinds) || out.commitAttempted != attempt || out.confirmed != confirmed {
		t.Fatalf("A2.5-D outcome=%+v want kinds=%v attempt=%t confirmed=%t", out, kinds, attempt, confirmed)
	}
}

func TestPERFB1A292A25DSelection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), ackBudget)
	defer cancel()
	a := a25DMember{ctx, a2Event{1, 1, 101, 1}}
	b := a25DMember{ctx, a2Event{1, 1, 102, 1}}
	c := a25DMember{ctx, a2Event{1, 2, 103, 1}}
	d := a25DMember{ctx, a2Event{2, 1, 104, 1}}
	for _, tc := range []struct {
		ready []a25DMember
		limit int
		want  int
	}{
		{nil, 4, 0},
		{[]a25DMember{a}, 4, 1},
		{[]a25DMember{a, b, a, b, a}, 1, 1},
		{[]a25DMember{a, b, a, b, a}, 2, 2},
		{[]a25DMember{a, b, a, b, a}, 4, 4},
		{[]a25DMember{a, b, a}, 4, 3},
		{[]a25DMember{a, b, c, a}, 4, 2},
		{[]a25DMember{a, d, b}, 4, 1},
		{[]a25DMember{a}, 8, 0},
	} {
		if got := a25DSelect(tc.ready, tc.limit); got != tc.want {
			t.Fatalf("A2.5-D selection=%d want=%d limit=%d", got, tc.want, tc.limit)
		}
	}
	dead, stop := context.WithCancel(ctx)
	stop()
	b.ctx = dead
	if a25DSelect([]a25DMember{b, a}, 4) != 0 || a25DSelect([]a25DMember{a, b, a}, 4) != 1 {
		t.Fatal("A2.5-D canceled member selected or skipped")
	}
	t.Log("A25D selection ready_only=PASS prefix=PASS limits=PASS incompatible=PASS cancelled=PASS")
}

func TestPERFB1A292A25DBatchContracts(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25D") != "1" {
		t.Skip("explicit isolated #292-A2.5-D contracts required")
	}
	perfRequireIsolation(t)
	for _, name := range []string{"sizes", "partial_capacity", "invalid_scope", "member_error", "earliest_deadline", "member_cancel", "commit_before", "commit_after"} {
		t.Run(name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			var version int
			var fsync, commit, pages string
			if err := p.DB.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes')").Scan(&version, &fsync, &commit, &pages); err != nil {
				t.Fatal(err)
			}
			if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || ackBudget != 400*time.Millisecond {
				t.Fatal("A2.5-D durable fixture mismatch")
			}
			cfg := p.DB.Config()
			cfg.MaxConns = a2HotPool
			db, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			p.DB.Close()
			p.DB = db
			t.Cleanup(func() {
				mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
			})
			if name == "sizes" {
				a2HotSetup(t, ctx, p)
			} else {
				a2Setup(t, ctx, p)
			}
			fresh := func(events ...a2Event) ([]a25DMember, context.CancelFunc) {
				request, cancel := context.WithTimeout(ctx, ackBudget)
				members := make([]a25DMember, len(events))
				for i, e := range events {
					members[i] = a25DMember{request, e}
				}
				return members, cancel
			}
			visible := func(members []a25DMember, want ...bool) {
				t.Helper()
				got, err := a25DReadback(ctx, db, members)
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("A2.5-D fenced readback=%v want=%v err=%v", got, want, err)
				}
			}
			a, b := a2Event{1, 1, 101, 1}, a2Event{1, 1, 102, 1}
			switch name {
			case "sizes":
				seeds := []a2Event{{1, 1, 1, 1}, {1, 1, 2, 1}, {1, 1, 3, 1}, {1, 2, 4, 1}}
				for _, n := range []int{1, 2, 4} {
					var events []a2Event
					var want []string
					for i := 0; i < n; i++ {
						events = append(events, a2Event{1, 1, n*100 + i, 1})
						want = append(want, "ack")
					}
					members, cancel := fresh(events...)
					a25DWant(t, a25DBatch(ctx, db, members, nil), true, true, want...)
					cancel()
					seeds = append(seeds, events...)
				}
				a2HotReconcile(t, ctx, p, nil, nil, seeds)
			case "partial_capacity":
				for i := 0; i < 4; i++ {
					if err := a2Admit(ctx, db, a2Event{1, 1, 200 + i, 1}); err != nil {
						t.Fatal(err)
					}
				}
				c := a2Event{1, 1, 103, 1}
				members, cancel := fresh(a, b, a, c)
				defer cancel()
				a25DWant(t, a25DBatch(ctx, db, members, nil), true, true, "ack", "capacity", "ack", "capacity")
				visible(members, true, false, true, false)
				a2Check(t, ctx, p, 9)
				assertCount(t, ctx, p, 1, "SELECT generation FROM public.perf_a2_job WHERE app=1 AND resource=101")
				assertCount(t, ctx, p, 0, "SELECT count(*) FROM public.perf_a2_job WHERE app=1 AND resource IN (102,103)")
				only, stop := fresh(b, c)
				defer stop()
				a25DWant(t, a25DBatch(ctx, db, only, nil), false, false, "capacity", "capacity")
				visible(only, false, false)
				a2Check(t, ctx, p, 9)
			case "invalid_scope":
				members, cancel := fresh(a, a2Event{2, 1, 102, 1})
				defer cancel()
				a25DWant(t, a25DBatch(ctx, db, members, nil), false, false, "error", "error")
				members, stop := fresh(a, a2Event{1, 2, 102, 1})
				defer stop()
				a25DWant(t, a25DBatch(ctx, db, members, nil), false, false, "error", "error")
				members, stop2 := fresh(a, a, a, a, a)
				defer stop2()
				a25DWant(t, a25DBatch(ctx, db, members, nil), false, false, "error", "error", "error", "error", "error")
				a2Check(t, ctx, p, 4)
			case "member_error":
				// The second resource is historically in bucket 2. A non-capacity
				// failure must roll back the preceding successful SAVEPOINT too.
				members, cancel := fresh(a, a2Event{1, 1, 4, 2})
				defer cancel()
				a25DWant(t, a25DBatch(ctx, db, members, nil), false, false, "error", "error")
				visible(members, false, false)
				a2Check(t, ctx, p, 4)
				assertCount(t, ctx, p, 1, "SELECT generation FROM public.perf_a2_job WHERE app=1 AND resource=4")
			case "earliest_deadline":
				members, cancel := fresh(a, b)
				defer cancel()
				early, stop := context.WithTimeout(ctx, 150*time.Millisecond)
				defer stop()
				members[1].ctx = early
				reached := false
				a25DWant(t, a25DBatch(ctx, db, members, func(batch context.Context) {
					reached = true
					want, _ := early.Deadline()
					got, _ := batch.Deadline()
					if !got.Equal(want) {
						t.Fatal("A2.5-D did not inherit earliest deadline")
					}
					<-batch.Done()
				}), false, false, "deadline", "deadline")
				if !reached {
					t.Fatal("A2.5-D deadline expired before prepare completed")
				}
				visible(members, false, false)
				a2Check(t, ctx, p, 4)
			case "member_cancel":
				members, cancel := fresh(a, b)
				defer cancel()
				member, stop := context.WithCancel(members[1].ctx)
				defer stop()
				members[1].ctx = member
				reached := false
				a25DWant(t, a25DBatch(ctx, db, members, func(context.Context) {
					reached = true
					stop()
				}), false, false, "deadline", "deadline")
				if !reached {
					t.Fatal("A2.5-D cancel hook not reached")
				}
				visible(members, false, false)
				a2Check(t, ctx, p, 4)
			case "commit_before", "commit_after":
				mode := "before"
				committed := name == "commit_after"
				if committed {
					mode = "after"
				}
				conn, fault := b1aFaultConnection(t, b1aProofFixture{t: t, ctx: ctx, p: p}, mode)
				members, cancel := fresh(a, b)
				defer cancel()
				out := a25DBatch(ctx, conn, members, func(context.Context) { fault.armed.Store(true) })
				a25DWant(t, out, true, false, "unknown", "unknown")
				if !fault.cut.Load() || !fault.sentCommit.Load() || fault.committed.Load() != committed {
					t.Fatal("A2.5-D actual COMMIT fault not observed")
				}
				visible(members, committed, committed)
				want := 4
				if committed {
					want = 6
				}
				a2Check(t, ctx, p, want)
				a25DWant(t, out, true, false, "unknown", "unknown")
			}
			if db.Stat().AcquiredConns() != 0 {
				t.Fatal("A2.5-D connection leak")
			}
			t.Logf("A25D pg_case=%s transaction_contract=PASS exact_ledger=PASS", name)
		})
	}
}
