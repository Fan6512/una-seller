package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Two independent pools see the same ordering and a waiting observation
// survives a busy response, retry, and expiration of the active owner.
func TestWHPerfD1Stage4DurableIntentOrder(t *testing.T) {
	ctx, p := b1bSetup(t)
	b1bAllocate(t, ctx, p, b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp), 10, 2, 4, 4, 100)
	pool, err := pgxpool.NewWithConfig(ctx, p.DB.Config().Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	other := PostgresInbox{DB: pool}
	request := func(owner string) d1IntentRequest {
		return d1IntentRequest{AppID: testApp, Owner: owner, Operation: owner + ":fixture", PageKey: "page-1"}
	}
	a, b, c := request("replay"), request("discovery"), request("compensation")
	register := func(inbox PostgresInbox, req d1IntentRequest) d1Intent {
		t.Helper()
		intent, err := inbox.D1IntentRegister(ctx, req)
		if err != nil {
			t.Fatalf("register %s: %v", req.Owner, err)
		}
		return intent
	}
	busy := func(inbox PostgresInbox, req d1IntentRequest) {
		t.Helper()
		if _, err := inbox.D1IntentRegister(ctx, req); !errors.Is(err, ErrD1IntentBusy) {
			t.Fatalf("expected busy %s: %v", req.Owner, err)
		}
	}
	first := register(p, a)
	busy(other, a)
	changed := a
	changed.PageKey = "different-page"
	busy(other, changed)
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.wh_b1b_intent_waiter")
	busy(other, b)
	var age time.Time
	if err := p.DB.QueryRow(ctx, "SELECT eligible_since FROM app.wh_b1b_intent_waiter WHERE owner='discovery'").Scan(&age); err != nil {
		t.Fatal(err)
	}
	busy(p, c)
	busy(p, b)
	var after time.Time
	if err := p.DB.QueryRow(ctx, "SELECT eligible_since FROM app.wh_b1b_intent_waiter WHERE owner='discovery'").Scan(&after); err != nil || !after.Equal(age) {
		t.Fatalf("retry reset eligible age: %v %v %v", age, after, err)
	}
	if err := p.D1IntentAbort(ctx, testApp, first.Token, first.Epoch); err != nil {
		t.Fatal(err)
	}
	a.PageKey = "page-2"
	busy(p, a) // first caller cannot jump ahead of the waiting sources
	second := register(other, b)
	if second.Epoch != first.Epoch+1 {
		t.Fatal("unexpected intent epoch")
	}
	// Inject DB-clock expiry instead of sleeping through an entire window.
	mustExec(t, ctx, p, `UPDATE app.wh_b1b_intent SET created_at=clock_timestamp()-interval '10 seconds', deadline=clock_timestamp()-interval '1 second' WHERE application_id=$1`, testApp)
	busy(other, a)
	third := register(p, c)
	if third.Epoch != second.Epoch+1 {
		t.Fatal("expired epoch not fenced")
	}
	if err := other.D1IntentAbort(ctx, testApp, third.Token, third.Epoch); err != nil {
		t.Fatal(err)
	}
	register(other, a)
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.wh_b1b_intent_waiter")
}

func TestWHPerfD1Stage4ExecutionGate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	g := newD1ExecutionGate(2)
	hot, err := g.acquire(ctx, "hot")
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, stop := context.WithCancel(ctx)
	defer stop()
	wait := make(chan error, 1)
	go func() {
		release, err := g.acquire(waitCtx, "hot")
		if err == nil {
			release()
		}
		wait <- err
	}()
	// Observe the actual wait queue before testing another domain; do not
	// rely on an arbitrary sleep to arrange ordering.
	for {
		g.mu.Lock()
		n := len(g.waiting)
		g.mu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("hot waiter never queued")
		case <-time.After(time.Millisecond):
		}
	}
	cold, err := g.acquire(ctx, "cold")
	if err != nil {
		t.Fatal("same-domain contender blocked cold domain:", err)
	}
	cold()
	stop()
	if err := <-wait; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled waiter: %v", err)
	}
	hot()
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.active) != 0 || len(g.waiting) != 0 {
		t.Fatalf("execution permit leaked")
	}
}

func TestWHPerfD1Stage4RealScheduledReceiver(t *testing.T) {
	ctx, p := b1bSetup(t)
	scopeA := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
	scopeB := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
	bucketA, _ := b1bAllocate(t, ctx, p, scopeA, 10, 0, 4, 4, 100)
	bucketB, _ := b1bAllocate(t, ctx, p, scopeB, 10, 0, 4, 4, 100)
	const token = "isolated-stage4-test-token-1234567890"
	h, err := newD1ScheduledReceiver(testApp, token, p, 2)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	if err := d1LockResource(ctx, holder, scopeA, testOrder, "100"); err != nil {
		t.Fatal(err)
	}
	send := func(user, event string, want int) string {
		t.Helper()
		body := fmt.Sprintf(`{"_id":%q,"application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/100","received":"2026-01-01T01:00:00Z"}`, event, testApp, user, testOrder)
		req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
		req.Header.Set(ingressHeader, token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("delivery %s HTTP %d want %d", event, w.Code, want)
		}
		return w.Header().Get(d1AttemptResponseHeader)
	}
	busy := send(testChildA, "hot", http.StatusServiceUnavailable)
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1", busy)
	send(testChildB, "cold", http.StatusOK)
	if err := holder.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	send(testChildA, "hot", http.StatusOK)
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM app.meli_notification_inbox WHERE resource_id='100'")
	for _, id := range []string{bucketA, bucketB} {
		report, err := p.B1BReconcile(ctx, id)
		if err != nil || !report.Consistent() {
			t.Fatalf("receiver accounting %s: %+v %v", id, report, err)
		}
	}
}

func TestWHPerfD1Stage4NoLateACK(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	(&d1DeadlineResponse{ResponseWriter: rec, ctx: ctx}).WriteHeader(http.StatusOK)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("late success was acknowledged: %d", rec.Code)
	}
}

// Deliberately small A/B diagnostic. This does not replace the original full
// scenario/seed/bucket gates or the required actual Worker/maintenance/GET mix.
func TestWHPerfD1Stage4PoolDiagnostic(t *testing.T) {
	for _, n := range []int32{3, 4} {
		for _, scheduled := range []bool{false, true} {
			t.Run(fmt.Sprintf("pool%d/scheduled_%t", n, scheduled), func(t *testing.T) {
				ctx, fixture := b1bSetup(t)
				a := b1bScope(testStoreA, testOwnerA, testParentA, testChildA, testApp)
				b := b1bScope(testStoreB, testOwnerB, testParentB, testChildB, testApp)
				ba, _ := b1bAllocate(t, ctx, fixture, a, 20, 0, 4, 4, 100)
				bb, _ := b1bAllocate(t, ctx, fixture, b, 20, 0, 4, 4, 100)
				cfg := fixture.DB.Config().Copy()
				cfg.MaxConns = n
				cfg.MinConns = 0
				pool, err := pgxpool.NewWithConfig(ctx, cfg)
				if err != nil {
					t.Fatal(err)
				}
				defer pool.Close()
				inbox := PostgresInbox{DB: pool}
				const token = "isolated-stage4-test-token-1234567890"
				var h http.Handler
				if scheduled {
					h, err = newD1ScheduledReceiver(testApp, token, inbox, int(n)-1)
				} else {
					h, err = newD1Receiver(testApp, token, &d1WebhookSink{inbox: inbox})
				}
				if err != nil {
					t.Fatal(err)
				}
				holder, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Rollback(ctx)
				if err = d1LockResource(ctx, holder, a, testOrder, "100"); err != nil {
					t.Fatal(err)
				}
				type result struct {
					hot     bool
					code    int
					elapsed time.Duration
					attempt string
				}
				results := make(chan result, 6)
				var wg sync.WaitGroup
				start := make(chan struct{})
				for i := 0; i < 6; i++ {
					wg.Add(1)
					go func(i int) {
						defer wg.Done()
						<-start
						hot := i < 4
						user := testChildB
						if hot {
							user = testChildA
						}
						body := fmt.Sprintf(`{"_id":"diagnostic-%d","application_id":%q,"user_id":%q,"topic":%q,"resource":"/marketplace/orders/100","received":"2026-01-01T01:00:00Z"}`, i, testApp, user, testOrder)
						req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(body))
						req.Header.Set(ingressHeader, token)
						w := httptest.NewRecorder()
						before := time.Now()
						h.ServeHTTP(w, req)
						results <- result{hot, w.Code, time.Since(before), w.Header().Get(d1AttemptResponseHeader)}
					}(i)
				}
				close(start)
				erp := make(chan error, 1)
				go func() {
					var count int
					started := time.Now()
					err := pool.QueryRow(ctx, "SELECT count(*) FROM app.meli_store_connections").Scan(&count)
					t.Logf("foreground_read=%v", time.Since(started))
					erp <- err
				}()
				time.Sleep(60 * time.Millisecond)
				if err = holder.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				wg.Wait()
				close(results)
				if err = <-erp; err != nil {
					t.Fatal(err)
				}
				type bin struct {
					ok, rejected int
					durations    []time.Duration
				}
				bins := map[bool]*bin{true: {}, false: {}}
				for r := range results {
					bucket := bins[r.hot]
					bucket.durations = append(bucket.durations, r.elapsed)
					switch r.code {
					case http.StatusOK:
						bucket.ok++
						assertCount(t, ctx, fixture, 1, "SELECT count(*) FROM app.wh_b1b_proof WHERE operation_id=$1", r.attempt)
					case http.StatusServiceUnavailable:
						bucket.rejected++
					default:
						t.Fatalf("unexpected HTTP %d", r.code)
					}
				}
				for _, hot := range []bool{true, false} {
					bin := bins[hot]
					sort.Slice(bin.durations, func(i, j int) bool { return bin.durations[i] < bin.durations[j] })
					t.Logf("diagnostic pool=%d scheduled=%t hot=%t ok=%d rejected=%d max=%v samples=%d", n, scheduled, hot, bin.ok, bin.rejected, bin.durations[len(bin.durations)-1], len(bin.durations))
				}
				if bins[true].ok != 4 || bins[false].ok != 2 {
					t.Errorf("transient 60ms resource holder caused premature rejection: hot %d/4, cold %d/2",
						bins[true].ok, bins[false].ok)
				}
				for _, id := range []string{ba, bb} {
					reconciliation, err := fixture.B1BReconcile(ctx, id)
					if err != nil || !reconciliation.Consistent() {
						t.Fatalf("ledger: %+v %v", reconciliation, err)
					}
				}
			})
		}
	}
}

// Both OS processes run the real replay entry against the same isolated
// database. Each source can keep supplying eligible pages without pushing
// the joint application above App32. This is not the §11 mixed-load run.
func TestWHPerfD1Stage4TwoProcessReplay(t *testing.T) {
	const replayApp = "2069392825113042"
	const rawTopic = "marketplace_items"
	const perSource = 12
	stores := []string{testStoreA, testStoreB}
	users := []string{testChildA, testChildB}
	if lane := os.Getenv("UNA_D1_TEST_REPLAY_LANE"); lane != "" {
		i := 0
		if lane == "b" {
			i = 1
		} else if lane != "a" {
			t.Fatal("invalid replay fixture lane")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
		if err != nil {
			t.Fatal(err)
		}
		plan, err := planIsolatedDatabase(cfg.ConnConfig, os.Getenv("TEST_RESTART_PHASE"))
		if err != nil || !plan.connect || plan.name != os.Getenv("UNA_D1_TEST_REPLAY_DATABASE") {
			t.Fatalf("expected derived isolated notifications database: %v", err)
		}
		owned, err := isolatedDatabaseOwned(ctx, cfg.ConnConfig, plan)
		if err != nil || !owned {
			t.Fatalf("notifications database ownership not confirmed: %v", err)
		}
		cfg.ConnConfig.Database = plan.name
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()
		inbox := PostgresInbox{DB: pool}
		for j := 0; j < perSource; {
			page := d1PageForApp(replayApp, users[i], 12000+i*100+j)
			progress, err := inbox.D1ReplayMissedFeedPage(ctx, replayApp, rawTopic, stores[i],
				func(context.Context, string, int) ([]byte, error) { return page, nil })
			if errors.Is(err, ErrD1IntentBusy) {
				select {
				case <-ctx.Done():
					t.Fatal("replay source starved")
				case <-time.After(5 * time.Millisecond):
				}
				continue
			}
			if err != nil || progress.Records != 1 || !progress.CycleComplete {
				t.Fatalf("lane %s page %d: %+v, %v", lane, j, progress, err)
			}
			if lane == "a" && j == 0 {
				var firstB bool
				err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM app.meli_notification_inbox
					WHERE store_id=$1 AND application_id=$2 AND topic=$3 AND source='missed_feed'
					AND resource_id='MLB12100')`, stores[1], replayApp, rawTopic).Scan(&firstB)
				if err != nil || !firstB {
					t.Fatalf("older process did not receive its first turn: %v", err)
				}
			}
			j++
		}
		return
	}
	ctx, p := b1bSetup(t)
	// The replay cursor does not cascade on store deletion. Give this test
	// its own application and remove only its own cursors on exit.
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := p.DB.Exec(cleanup, `DELETE FROM app.meli_missed_feed_replay
			WHERE application_id=$1 AND topic=$2 AND credential_store_id IN ($3,$4)`,
			replayApp, rawTopic, stores[0], stores[1]); err != nil {
			t.Errorf("cleanup replay fixture cursors: %v", err)
		}
	})
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_missed_feed_replay
		WHERE application_id=$1 AND topic=$2 AND credential_store_id IN ($3,$4)`,
		replayApp, rawTopic, stores[0], stores[1])
	ba, _ := b1bAllocate(t, ctx, p, b1bScope(testStoreA, testOwnerA, testParentA, testChildA, replayApp), 100, 0, 24, 24, 300)
	bb, _ := b1bAllocate(t, ctx, p, b1bScope(testStoreB, testOwnerB, testParentB, testChildB, replayApp), 100, 0, 24, 24, 300)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	type result struct {
		lane   string
		output []byte
		err    error
	}
	done := make(chan result, 2)
	held, err := p.D1IntentRegister(runCtx, d1IntentRequest{
		AppID: replayApp, Owner: "replay", Operation: "fixture-hold", PageKey: "fixture", Window: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.D1IntentAbort(runCtx, replayApp, held.Token, held.Epoch)
	for _, lane := range []string{"b", "a"} {
		go func(lane string) {
			cmd := exec.CommandContext(runCtx, binary, "-test.run=^TestWHPerfD1Stage4TwoProcessReplay$", "-test.count=1")
			cmd.Env = append(os.Environ(), "UNA_D1_TEST_REPLAY_LANE="+lane,
				"UNA_D1_TEST_REPLAY_DATABASE="+p.DB.Config().ConnConfig.Database)
			out, err := cmd.CombinedOutput()
			done <- result{lane, out, err}
		}(lane)
		i := 0
		if lane == "b" {
			i = 1
		}
		for {
			var waiting bool
			err := p.DB.QueryRow(runCtx, `SELECT EXISTS (SELECT 1 FROM app.wh_b1b_intent_waiter w
				JOIN app.wh_b1b_intent i USING (application_id)
				WHERE w.application_id=$1 AND w.operation=$2 AND i.epoch=$3
				AND i.state='PENDING' AND i.deadline>clock_timestamp())`,
				replayApp, "replay:"+rawTopic+":"+stores[i], held.Epoch).Scan(&waiting)
			if err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			if time.Now().After(held.Deadline) {
				t.Fatal("process did not wait behind the held grant before expiration")
			}
			select {
			case got := <-done:
				t.Fatalf("process %s exited before contention was established: %v %s", got.lane, got.err, got.output)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	if err := p.D1IntentAbort(runCtx, replayApp, held.Token, held.Epoch); err != nil {
		t.Fatal(err)
	}
	for range stores {
		if got := <-done; got.err != nil {
			t.Errorf("process %s: %v\n%s", got.lane, got.err, got.output)
		}
	}
	if t.Failed() {
		return
	}
	for _, store := range stores {
		assertCount(t, ctx, p, perSource, `SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND application_id=$2 AND topic=$3 AND source='missed_feed'`, store, replayApp, rawTopic)
		assertCount(t, ctx, p, perSource, `SELECT revision FROM app.meli_missed_feed_replay WHERE credential_store_id=$1 AND application_id=$2 AND topic=$3`, store, replayApp, rawTopic)
	}
	for _, id := range []string{ba, bb} {
		report, err := p.B1BReconcile(ctx, id)
		if err != nil || !report.Consistent() {
			t.Fatalf("replay accounting %s: %+v %v", id, report, err)
		}
	}
}
