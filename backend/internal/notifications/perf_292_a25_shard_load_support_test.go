package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Scalar foreground is the original C path. The matched scalar replay
// control uses the same low-rank preparation as E1 but retains the
// single exact application row. Neither path changes the real writer.
func a25E2Prepare(ctx context.Context, tx pgx.Tx, mode, source string, events []a2Event) error {
	if mode == "shard" {
		return a25EPrepare(ctx, tx, source, events)
	}
	if mode != "scalar" || len(events) == 0 {
		return errors.New("A2.5-E2 invalid mode or empty events")
	}
	if source == "webhook" && len(events) == 1 {
		return a2Prepare(ctx, tx, false, events[0])
	}
	if source != "replay" || len(events) > 32 {
		return errors.New("A2.5-E2 scalar replay scope")
	}
	app := events[0].app
	keys := make([]int, 0, len(events))
	for _, e := range events {
		if e.app != app || e.app != 1 || e.bucket < 1 || e.bucket > 2 || e.resource <= 0 || e.event <= 0 {
			return errors.New("A2.5-E2 scalar identity")
		}
		keys = append(keys, e.resource)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	for _, key := range keys {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+app, key); err != nil {
			return err
		}
	}
	var delta [2]a25EDelta
	for _, e := range events {
		d, _, err := a25EStage(ctx, tx, source, e)
		if err != nil {
			return err
		}
		delta[e.bucket-1].active += d.active
		delta[e.bucket-1].receipts += d.receipts
	}
	// Lock first, then obtain the current exact counter with a distinct
	// READ COMMITTED statement, matching the E1 background contract.
	var locked, active int
	if err := tx.QueryRow(ctx, "SELECT active FROM public.perf_a2_app WHERE app=$1 FOR UPDATE", app).Scan(&locked); err != nil {
		return err
	}
	if err := tx.QueryRow(ctx, "SELECT active FROM public.perf_a2_app WHERE app=$1", app).Scan(&active); err != nil {
		return err
	}
	if active+len(events) > 32 {
		return errA25EWaterline
	}
	if err := a2One(ctx, tx, "UPDATE public.perf_a2_app SET active=active+$2 WHERE app=$1", app, delta[0].active+delta[1].active); err != nil {
		return err
	}
	for i, d := range delta {
		if d == (a25EDelta{}) {
			continue
		}
		if err := a2One(ctx, tx, `UPDATE public.perf_a2_budget SET receipts=receipts+$2,active=active+$3,proof_reserved=proof_reserved+$3
			WHERE bucket=$1 AND receipts+$2<=allocated AND active+dead+$3<=allocated AND proof_reserved+proof_used+$3<=allocated`, i+1, d.receipts, d.active); err != nil {
			return err
		}
	}
	return nil
}

func a25E2Execute(ctx context.Context, db *pgxpool.Pool, mode, source string, events []a2Event, inject bool) (r a25Result) {
	phase := time.Now()
	conn, err := db.Acquire(ctx)
	r.acquire = time.Since(phase)
	if err != nil {
		if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	defer conn.Release()
	phase = time.Now()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	r.begin = time.Since(phase)
	if err != nil {
		if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	rollback := func() bool {
		cleanup, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		return tx.Rollback(cleanup) == nil
	}
	phase = time.Now()
	err = a25E2Prepare(ctx, tx, mode, source, events)
	r.prepare = time.Since(phase)
	if err == nil && inject {
		r.injected = true
		phase = time.Now()
		timer := time.NewTimer(a2Hold)
		select {
		case <-timer.C:
		case <-ctx.Done():
			err = ctx.Err()
		}
		timer.Stop()
		r.hold = time.Since(phase)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if !rollback() {
			r.kind = "unknown"
		} else if errors.Is(err, errA25EWaterline) {
			r.kind = "waterline"
		} else if errors.Is(err, ErrCapacity) {
			r.kind = "capacity"
		} else if ctx.Err() != nil {
			r.kind = "deadline"
		} else {
			r.kind = "error"
		}
		return
	}
	// Commit failure is UNKNOWN, even if a later receipt read is present.
	phase = time.Now()
	err = tx.Commit(ctx)
	r.commit = time.Since(phase)
	if err != nil {
		r.kind = "unknown"
		return
	}
	r.kind = "ack"
	return
}

func a25E2Request(ctx context.Context, db *pgxpool.Pool, gate *a25CGate, mode string, e a2Event, inject bool) (r a25Result, admitted bool, entry time.Duration) {
	start := time.Now()
	mask := a25Mask("domain", "new", e)
	if mode == "shard" {
		mask = uint8(1 << (e.bucket - 1))
	}
	w, err := gate.join(ctx, e.bucket, mask)
	entry = time.Since(start)
	var release func()
	if err == nil {
		admitted = true
		release, err = gate.wait(ctx, w)
	}
	wait := time.Since(start) - entry
	if err != nil {
		r.queue = wait
		r.idleRejected = db.Stat().AcquiredConns() < a2HotPool
		switch {
		case errors.Is(err, errA24IngressFull):
			r.kind = "slot"
		case ctx.Err() != nil:
			r.kind = "deadline"
		default:
			r.kind = "error"
		}
		return
	}
	defer release()
	r = a25E2Execute(ctx, db, mode, "webhook", []a2Event{e}, inject)
	r.queue = wait
	return
}

type a25E2Background struct {
	event a2Event
	r     a25Result
	lag   time.Duration
}

func a25E2BackgroundRun(ctx context.Context, db *pgxpool.Pool, mode string, start time.Time, mixed bool, done chan<- []a25E2Background) {
	var out []a25E2Background
	if mixed {
		// One bounded background writer shares the existing pool. No
		// retry or extra pending work. Each event has its own deadline.
		for i := 0; i < 30; i++ {
			scheduled := start.Add(500*time.Millisecond + time.Duration(i)*time.Second)
			if wait := time.Until(scheduled); wait > 0 {
				time.Sleep(wait)
			}
			begin := time.Now()
			e := a2Event{1, 1 + i%2, 20000 + i, 1}
			request, cancel := context.WithTimeout(ctx, ackBudget)
			r := a25E2Execute(request, db, mode, "replay", []a2Event{e}, false)
			cancel()
			r.elapsed = time.Since(begin)
			r.overBudget = r.elapsed > ackBudget
			out = append(out, a25E2Background{event: e, r: r, lag: begin.Sub(scheduled)})
		}
	}
	done <- out
}

func a25E2SaveBackground(t *testing.T, name string, mixed bool, records []a25E2Background) []a2Event {
	t.Helper()
	var raw bytes.Buffer
	raw.WriteString("index,app,bucket,resource,event,result,elapsed_ns,acquire_ns,begin_ns,prepare_ns,commit_ns,launch_lag_ns,over_budget\n")
	counts := make(map[string]int)
	var confirmed []a2Event
	var latency []int64
	for i, b := range records {
		r := b.r
		counts[r.kind]++
		latency = append(latency, r.elapsed.Nanoseconds())
		if r.kind == "ack" {
			confirmed = append(confirmed, b.event)
		}
		if (r.kind != "ack" && r.kind != "waterline" && r.kind != "deadline") || (r.kind == "ack" && r.overBudget) {
			t.Errorf("A2.5-E2 unexpected background result %s elapsed=%s", r.kind, r.elapsed)
		}
		fmt.Fprintf(&raw, "%d,%d,%d,%d,%d,%s,%d,%d,%d,%d,%d,%d,%t\n", i, b.event.app, b.event.bucket, b.event.resource, b.event.event, r.kind, r.elapsed.Nanoseconds(), r.acquire.Nanoseconds(), r.begin.Nanoseconds(), r.prepare.Nanoseconds(), r.commit.Nanoseconds(), b.lag.Nanoseconds(), r.overBudget)
	}
	if (mixed && len(records) != 30) || (!mixed && len(records) != 0) {
		t.Error("A2.5-E2 background offer accounting")
	}
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("A2.5-E2 raw evidence destination missing")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, name+"-background.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A25E2 background_case=%s offered=%d ack=%d waterline=%d deadline=%d capacity=%d unknown=%d error=%d latency=(%s) sha256=%x", name, len(records), counts["ack"], counts["waterline"], counts["deadline"], counts["capacity"], counts["unknown"], counts["error"], a24Latency(t, latency), sha256.Sum256(data))
	return confirmed
}

func a25E2Reconcile(t *testing.T, ctx context.Context, p PostgresInbox, mode string, events []a2Event, results []a25Result, seeds []a2Event) {
	t.Helper()
	if mode == "scalar" {
		plain := make([]a2HotResult, len(results))
		for i := range results {
			plain[i] = results[i].a2HotResult
		}
		a2HotReconcile(t, ctx, p, events, plain, seeds)
		return
	}
	expected := make(map[a2Event]bool, len(events)+len(seeds))
	for _, e := range seeds {
		expected[e] = true
	}
	for i, r := range results {
		if r.kind == "ack" {
			expected[events[i]] = true
		}
	}
	a25ECheck(t, ctx, p, len(expected), len(expected), 20000)
	rows, err := p.DB.Query(ctx, "SELECT app,bucket,resource,event FROM public.perf_a2_receipt")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var e a2Event
		if err := rows.Scan(&e.app, &e.bucket, &e.resource, &e.event); err != nil {
			t.Fatal(err)
		}
		if !expected[e] {
			t.Errorf("A2.5-E2 unexpected/unconfirmed receipt: %+v", e)
		}
		delete(expected, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(expected) != 0 {
		t.Errorf("A2.5-E2 missing confirmed receipts: %d", len(expected))
	}
}

// Finite eligible-page repetitions. A hot transaction deliberately holds
// its guard while the background writer has a real PostgreSQL wait chain.
// After its release, the page must revalidate and commit at exactly 32.
// Terminal transactions restore 22 active before the next episode.
func TestPERFB1A292A25E2Eligible(t *testing.T) {
	if os.Getenv("WH_PERF_292_A25E2") != "1" {
		t.Skip("explicit isolated #292-A2.5-E2 required")
	}
	perfRequireIsolation(t)
	for _, mode := range []string{"scalar", "shard"} {
		t.Run(mode, func(t *testing.T) {
			ctx, p := testDatabase(t)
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
				mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a25e_shard,public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
			})
			if mode == "shard" {
				a25ESetup(t, ctx, p, false)
			} else {
				a2HotSetup(t, ctx, p)
			}
			for i := 0; i < 18; i++ {
				e := a2Event{1, 1 + i%2, 1000 + i, 1}
				r := a25E2Execute(ctx, db, mode, "webhook", []a2Event{e}, false)
				if r.kind != "ack" {
					t.Fatal("A2.5-E2 seed failed")
				}
			}
			observer, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			if _, err := observer.Exec(ctx, "SET default_transaction_read_only=on"); err != nil {
				t.Fatal(err)
			}
			check := func(receipts, active int) {
				t.Helper()
				if mode == "shard" {
					a25ECheck(t, ctx, p, receipts, active, 20000)
				} else {
					a2HotCheck(t, ctx, p, receipts)
					assertCount(t, ctx, p, active, "SELECT sum(active)::int FROM public.perf_a2_app")
				}
			}
			check(22, 22)
			for episode := 0; episode < 6; episode++ {
				leader := a2Event{1, 1, 3000 + episode*20, 1}
				page := a25EPage(2, 3001+episode*20, 9)
				func() {
					holdCtx, cancel := context.WithTimeout(ctx, ackBudget)
					defer cancel()
					conn, err := db.Acquire(holdCtx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Release()
					tx, err := conn.BeginTx(holdCtx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
					if err != nil {
						t.Fatal(err)
					}
					var wg sync.WaitGroup
					defer func() {
						_ = a25DRollback(tx)
						wg.Wait()
					}()
					if err := a25E2Prepare(holdCtx, tx, mode, "webhook", []a2Event{leader}); err != nil {
						t.Fatal(err)
					}
					prepared := time.Now()
					pids := make(chan int32, 1)
					done := make(chan a2Result, 1)
					wg.Add(1)
					go func() {
						defer wg.Done()
						start := time.Now()
						request, stop := context.WithTimeout(ctx, ackBudget)
						defer stop()
						c, err := db.Acquire(request)
						if err != nil {
							pids <- 0
							done <- a2Result{err, time.Since(start)}
							return
						}
						defer c.Release()
						pids <- int32(c.Conn().PgConn().PID())
						err = pgx.BeginTxFunc(request, c, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
							return a25E2Prepare(request, tx, mode, "replay", page)
						})
						done <- a2Result{err, time.Since(start)}
					}()
					pid := a2PID(t, holdCtx, pids)
					a2WaitChain(t, holdCtx, observer, pid, int32(conn.Conn().PgConn().PID()))
					for _, e := range page {
						a2Visible(t, holdCtx, observer, e, false)
					}
					if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
						time.Sleep(wait)
					}
					if err := tx.Commit(holdCtx); err != nil {
						t.Fatal(err)
					}
					result := a2ResultOK(t, holdCtx, done)
					if result.elapsed > ackBudget {
						t.Fatal("A2.5-E2 eligible page exceeded budget")
					}
					for _, e := range page {
						a2Visible(t, ctx, observer, e, true)
					}
					t.Logf("A25E2 eligible mode=%s episode=%d page_length=9 actual_pid_block=PASS confirmed=1 elapsed_ns=%d", mode, episode, result.elapsed.Nanoseconds())
				}()
				check(32+episode*10, 32)
				for _, e := range append([]a2Event{leader}, page...) {
					var err error
					if mode == "shard" {
						err = a25ETerminal(ctx, db, e)
					} else {
						err = a2Terminal(ctx, db, e)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				check(32+episode*10, 22)
			}
			t.Logf("A25E2 eligible_summary mode=%s episodes=6 confirmed_pages=6 final_active=22 exact_ledger=PASS", mode)
		})
	}
}
