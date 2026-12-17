package notifications

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errA2PoolGate = errors.New("A2 synthetic pre-pool bucket gate exhausted")

// Fixed two-bucket prototype only. No extra DB connections, no waiting
// queue, and no authorization or capacity decision is made by this gate.
type a2PoolGate struct {
	hot, cold chan struct{}
}

func newA2PoolGate() *a2PoolGate {
	return &a2PoolGate{hot: make(chan struct{}, 3), cold: make(chan struct{}, 3)}
}

func (g *a2PoolGate) try(bucket int) (func(), error) {
	if g == nil {
		return func() {}, nil
	}
	slots := g.hot
	if bucket == 2 {
		slots = g.cold
	} else if bucket != 1 {
		return nil, errors.New("A2 unknown synthetic bucket")
	}
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	default:
		return nil, errA2PoolGate
	}
}

// Budget begins before gate admission. Gate exhaustion is an explicit
// pre-acquire rejection, not a committed receipt or an unknown commit.
// The permit is returned after connection release on every exit path.
func a2PoolStart(ctx context.Context, db *pgxpool.Pool, gate *a2PoolGate, e a2Event, wg *sync.WaitGroup) (<-chan struct{}, <-chan int32, <-chan a2Result) {
	ready := make(chan struct{})
	pids := make(chan int32, 1)
	done := make(chan a2Result, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, ackBudget)
		defer cancel()
		release, err := gate.try(e.bucket)
		if err != nil {
			close(ready)
			pids <- 0
			done <- a2Result{err, time.Since(start)}
			return
		}
		defer release()
		close(ready)
		conn, err := db.Acquire(ctx)
		if err != nil {
			pids <- 0
			done <- a2Result{err, time.Since(start)}
			return
		}
		defer conn.Release()
		pids <- int32(conn.Conn().PgConn().PID())
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			return a2Prepare(ctx, tx, false, e)
		})
		done <- a2Result{err, time.Since(start)}
	}()
	return ready, pids, done
}

func a2PoolReady(t *testing.T, ctx context.Context, ready <-chan struct{}) {
	t.Helper()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("A2 pool start not observed")
	}
}

func TestPERFB1A292A2PoolExhaustion(t *testing.T) {
	if os.Getenv("WH_PERF_292_A2") != "1" {
		t.Skip("explicit isolated #292-A2 experiment required")
	}
	perfRequireIsolation(t)
	for _, tc := range []struct {
		name  string
		gated bool
	}{
		{"shared_pool_control", false},
		{"bounded_hot_pre_pool", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			cfg := p.DB.Config()
			cfg.MaxConns = 4
			db, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			p.DB.Close()
			p.DB = db
			var version int
			var fsync, commit, pages string
			if err := db.QueryRow(ctx, "SELECT current_setting('server_version_num')::int,current_setting('fsync'),current_setting('synchronous_commit'),current_setting('full_page_writes')").Scan(&version, &fsync, &commit, &pages); err != nil {
				t.Fatal(err)
			}
			if version/10000 != 17 || fsync != "on" || commit != "on" || pages != "on" || ackBudget != 400*time.Millisecond || queueCapacity != 20000 || db.Config().MaxConns != 4 {
				t.Fatal("A2 pool frozen configuration mismatch")
			}
			t.Cleanup(func() {
				mustExec(t, ctx, p, "DROP TABLE IF EXISTS public.perf_a2_proof,public.perf_a2_receipt,public.perf_a2_job,public.perf_a2_budget,public.perf_a2_app")
			})
			a2Setup(t, ctx, p)
			a2Check(t, ctx, p, 4)
			observer, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close(context.Background())
			var gate *a2PoolGate
			if tc.gated {
				gate = newA2PoolGate()
			}
			leader, cold := a2Event{1, 1, 1, 2}, a2Event{1, 2, 4, 2}
			hot := []a2Event{{1, 1, 2, 2}, {1, 1, 3, 2}, {1, 1, 1, 3}}
			holdCtx, cancel := context.WithTimeout(ctx, ackBudget)
			defer cancel()
			release, err := gate.try(leader.bucket)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.Acquire(holdCtx)
			if err != nil {
				release()
				t.Fatal(err)
			}
			// A single cleanup closure owns the leader resources even
			// when the experiment fails before the explicit COMMIT.
			var tx pgx.Tx
			var wg sync.WaitGroup
			defer func() {
				if conn != nil {
					if tx != nil {
						_ = tx.Rollback(context.Background())
					}
					conn.Release()
					release()
				}
				wg.Wait()
			}()
			tx, err = conn.Begin(holdCtx)
			if err != nil {
				t.Fatal(err)
			}
			if err := a2Prepare(holdCtx, tx, false, leader); err != nil {
				t.Fatal(err)
			}
			prepared := time.Now()
			holder := int32(conn.Conn().PgConn().PID())
			a2Visible(t, holdCtx, observer, leader, false)
			hotDone := make([]<-chan a2Result, 0, 3)
			rejected := 0
			for i, e := range hot {
				ready, pids, done := a2PoolStart(ctx, db, gate, e, &wg)
				a2PoolReady(t, holdCtx, ready)
				if tc.gated && i == 2 {
					select {
					case pid := <-pids:
						if pid != 0 {
							t.Fatal("A2 rejected hot request acquired a connection")
						}
					case <-holdCtx.Done():
						t.Fatal("A2 hot gate outcome missing")
					}
					select {
					case r := <-done:
						if !errors.Is(r.err, errA2PoolGate) {
							t.Fatalf("A2 wrong gate result: %v", r.err)
						}
					case <-holdCtx.Done():
						t.Fatal("A2 hot gate result missing")
					}
					rejected++
					a2Visible(t, holdCtx, observer, e, false)
					continue
				}
				id := a2PID(t, holdCtx, pids)
				a2WaitChain(t, holdCtx, observer, id, holder)
				hotDone = append(hotDone, done)
			}
			wantAcquired := int32(4 - rejected)
			if db.Stat().AcquiredConns() != wantAcquired {
				t.Fatal("A2 workload pool occupancy mismatch")
			}
			ready, pids, coldDone := a2PoolStart(ctx, db, gate, cold, &wg)
			a2PoolReady(t, holdCtx, ready)
			var coldResult a2Result
			if tc.gated {
				_ = a2PID(t, holdCtx, pids)
				coldResult = a2ResultOK(t, holdCtx, coldDone)
				a2Visible(t, holdCtx, observer, cold, true)
				a2Visible(t, holdCtx, observer, leader, false)
			} else {
				// With all four connections held by hot transactions,
				// the unrelated cold request cannot reach PostgreSQL.
				// This is a fixed observation window, not a latency SLO.
				select {
				case pid := <-pids:
					t.Fatalf("A2 cold unexpectedly acquired or failed early: pid=%d", pid)
				case <-time.After(20 * time.Millisecond):
				case <-holdCtx.Done():
					t.Fatal("A2 pool observation deadline")
				}
				if db.Stat().AcquiredConns() != 4 {
					t.Fatal("A2 shared pool did not remain saturated")
				}
				a2Visible(t, holdCtx, observer, cold, false)
			}
			if wait := time.Until(prepared.Add(a2Hold)); wait > 0 {
				time.Sleep(wait)
			}
			held := time.Since(prepared)
			if err := tx.Commit(holdCtx); err != nil {
				t.Fatal(err)
			}
			conn.Release()
			conn = nil
			release()
			if !tc.gated {
				_ = a2PID(t, ctx, pids)
				coldResult = a2ResultOK(t, ctx, coldDone)
			}
			for _, done := range hotDone {
				_ = a2ResultOK(t, ctx, done)
			}
			wg.Wait()
			a2Visible(t, ctx, observer, leader, true)
			a2Visible(t, ctx, observer, cold, true)
			for i, e := range hot {
				a2Visible(t, ctx, observer, e, !tc.gated || i != 2)
			}
			a2Check(t, ctx, p, 9-rejected)
			if gate != nil && (len(gate.hot) != 0 || len(gate.cold) != 0) {
				t.Fatal("A2 leaked pre-pool permits")
			}
			if db.Stat().AcquiredConns() != 0 {
				t.Fatal("A2 leaked workload connections")
			}
			t.Logf("A2 pool_case=%s pg=%d pool=4 budget=%s hold=%s hot_offered=4 cold_offered=1 confirmed=%d pre_pool_reject=%d unknown=0 hot_pool_before_cold=%d cold_committed_before_release=%t cold_elapsed=%s exact_ledger=PASS permits_released=PASS", tc.name, version, ackBudget, held, 5-rejected, rejected, wantAcquired, tc.gated, coldResult.elapsed)
		})
	}
}
