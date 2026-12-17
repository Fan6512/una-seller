package notifications

import (
	"context"
	"fmt"
	"io"
	"log"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotificationPostgresPerformanceStorage(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	perfResetQueues(t, ctx, p)

	// Fresh physical relations: unlike A1, the per-row estimate does not
	// include bloat left by an earlier scenario. WAL is cluster-wide and
	// can include background activity, so label it as an observed delta.
	type size struct {
		table   int64
		indexes int64
	}
	measure := func() size {
		var s size
		if err := p.DB.QueryRow(ctx, `SELECT pg_table_size('app.meli_notification_inbox'),
			pg_indexes_size('app.meli_notification_inbox')`).Scan(&s.table, &s.indexes); err != nil {
			t.Fatal(err)
		}
		return s
	}
	var lsn string
	if err := p.DB.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&lsn); err != nil {
		t.Fatal(err)
	}
	before := measure()
	const expired, retained = 10000, 100
	mustExec(t, ctx, p, `INSERT INTO app.meli_notification_inbox
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,event_key,source_received_at,source,enqueued_at)
		SELECT $1,$2,'99001',$3,'99011','marketplace_orders',(1000000+n)::text,repeat('a',64),
		       now(),'webhook',CASE WHEN n<=$4 THEN now()-interval '8 days' ELSE now() END
		FROM generate_series(1,$5) n`, testStoreA, testOwnerA, testApp, expired, expired+retained)
	after := measure()
	var wal int64
	if err := p.DB.QueryRow(ctx, "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::bigint", lsn).Scan(&wal); err != nil {
		t.Fatal(err)
	}
	delta := after.table + after.indexes - before.table - before.indexes
	if delta <= 0 || wal <= 0 {
		t.Fatalf("invalid storage sample delta=%d wal=%d", delta, wal)
	}
	t.Logf("WH-PERF-01A compact_storage rows=%d table_delta=%d index_delta=%d bytes_per_row=%.2f cluster_wal_delta=%d wal_per_row=%.2f",
		expired+retained, after.table-before.table, after.indexes-before.indexes,
		float64(delta)/float64(expired+retained), wal, float64(wal)/float64(expired+retained))

	// Exercise real admission separately from bulk fixture WAL. Exclude the
	// subsequent pruning and compare retained receipt/job counts exactly.
	if err := p.DB.QueryRow(ctx, "SELECT pg_current_wal_insert_lsn()::text").Scan(&lsn); err != nil {
		t.Fatal(err)
	}
	h := testReceiver(t, p)
	for i := 0; i < 32; i++ {
		assertACK(t, h, 200, testOrder, fmt.Sprint(5000000+i), testChildA, fmt.Sprintf("storage-%d", i))
	}
	if err := p.DB.QueryRow(ctx, "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),$1::pg_lsn)::bigint", lsn).Scan(&wal); err != nil {
		t.Fatal(err)
	}
	t.Logf("WH-PERF-01A live_wal new=32 cluster_wal_delta=%d wal_per_new=%.2f", wal, float64(wal)/32)

	// A maintenance tick deletes at most 500 rows per table; call ticks
	// directly in the isolated DB to measure SQL cost, not the wall-clock
	// production scheduler's configured one-minute cadence.
	mustExec(t, ctx, p, `INSERT INTO app.meli_notification_jobs
		(store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id,dead_at)
		SELECT $1,$2,'99001',$3,'99011','marketplace_orders',(2000000+n)::text,now()-interval '31 days'
		FROM generate_series(1,$4) n`, testStoreA, testOwnerA, testApp, expired)
	mustExec(t, ctx, p, "ANALYZE app.meli_notification_inbox")
	mustExec(t, ctx, p, "ANALYZE app.meli_notification_jobs")
	var durations []time.Duration
	for remaining := expired; remaining > 0; remaining -= 500 {
		start := time.Now()
		if err := p.prune(ctx); err != nil {
			t.Fatal(err)
		}
		durations = append(durations, time.Since(start))
		assertCount(t, ctx, p, remaining-500+retained+32, "SELECT count(*) FROM app.meli_notification_inbox")
		assertCount(t, ctx, p, remaining-500, "SELECT count(*) FROM app.meli_notification_jobs WHERE dead_at IS NOT NULL")
	}
	assertCount(t, ctx, p, 32, "SELECT count(*) FROM app.meli_notification_jobs WHERE dead_at IS NULL")
	slices.Sort(durations)
	var total time.Duration
	for _, d := range durations {
		total += d
	}
	t.Logf("WH-PERF-01A prune ticks=%d expired_receipts=%d expired_dead=%d retained_receipts=%d active_jobs=32 total_sql_wall=%s tick_p50=%s tick_max=%s",
		len(durations), expired, expired, retained+32, total, durations[len(durations)/2], durations[len(durations)-1])
}

func TestNotificationPostgresPerformanceWorker(t *testing.T) {
	perfRequireIsolation(t)
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	perfResetQueues(t, ctx, p)
	h := testReceiver(t, p)
	// The provider callback is a mock. Its Apply uses the actual fenced
	// transaction and a synthetic projection table in this isolated DB.
	mustExec(t, ctx, p, "CREATE TABLE public.wh_perf_mock_projection (resource_id text PRIMARY KEY)")
	defer mustExec(t, ctx, p, "DROP TABLE public.wh_perf_mock_projection")
	var calls atomic.Int64
	prepare := func(_ context.Context, j Job) (VerifiedResource, error) {
		calls.Add(1)
		return VerifiedResource{
			Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
			Apply: func(ctx context.Context, writer LocalWriter) error {
				_, err := writer.Exec(ctx, "INSERT INTO public.wh_perf_mock_projection(resource_id) VALUES($1)", j.ResourceID)
				return err
			},
		}, nil
	}
	w := NewWorker(p, testApp, map[string]Prepare{testOrder: prepare})

	// A synthetic provider 429 must persist a cooldown and refund the
	// attempt. Other stores may continue. Advance simulated availability
	// with isolated fixture SQL rather than wait for a real minute.
	assertACK(t, h, 200, testOrder, "6000001", testChildA, "limited")
	limited := NewWorker(p, testApp, map[string]Prepare{testOrder: func(context.Context, Job) (VerifiedResource, error) {
		return VerifiedResource{}, &RateLimited{RetryAfter: time.Minute}
	}})
	if err := limited.runOnce(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_cooldowns WHERE store_id=$1 AND available_at>now()", testStoreA)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='6000001'
		AND attempts=0 AND lease_until IS NULL AND dead_at IS NULL AND last_failure='rate_limited'`)
	assertACK(t, h, 200, testOrder, "6000002", testChildB, "other-store")
	if err := w.runOnce(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM public.wh_perf_mock_projection WHERE resource_id='6000002'")
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='6000001'")
	mustExec(t, ctx, p, "UPDATE app.meli_notification_cooldowns SET available_at=now()-interval '1 second' WHERE store_id=$1", testStoreA)
	mustExec(t, ctx, p, "UPDATE app.meli_notification_jobs SET available_at=now()-interval '1 second' WHERE resource_id='6000001'")
	if err := w.runOnce(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM public.wh_perf_mock_projection")
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_jobs")
	t.Log("WH-PERF-01A worker_cooldown synthetic_429=1 cross_store_completed=1 recovered=1 external_requests=0")

	// Real Run ticker, real claim/finish, synthetic provider. The measured
	// pacing is distinct from direct runOnce calls above.
	for i := 0; i < 8; i++ {
		for repeat := 0; repeat < 3; repeat++ {
			assertACK(t, h, 200, testOrder, fmt.Sprint(7000000+i), testChildA, fmt.Sprintf("paced-%d-%d", i, repeat))
		}
	}
	assertCount(t, ctx, p, 8, "SELECT count(*) FROM app.meli_notification_jobs WHERE generation=3")
	beforeCalls := calls.Load()
	runCtx, cancel := context.WithTimeout(ctx, 4200*time.Millisecond)
	defer cancel()
	start := time.Now()
	w.Run(runCtx, log.New(io.Discard, "", 0))
	elapsed := time.Since(start)
	var completed int64
	if err := p.DB.QueryRow(ctx, "SELECT count(*) FROM public.wh_perf_mock_projection WHERE resource_id LIKE '700000%'").Scan(&completed); err != nil {
		t.Fatal(err)
	}
	claimed := calls.Load() - beforeCalls
	if completed < 1 || completed > 4 || claimed < completed || claimed > completed+1 {
		t.Fatalf("unexpected paced worker claims=%d completed=%d", claimed, completed)
	}
	assertCount(t, ctx, p, int(8-completed), "SELECT count(*) FROM app.meli_notification_jobs")
	assertCount(t, ctx, p, int(2+completed), "SELECT count(*) FROM public.wh_perf_mock_projection")
	t.Logf("WH-PERF-01A worker_paced receipts=24 initial_jobs=8 completed=%d claimed=%d remaining=%d wall=%s completed_per_s=%.3f external_requests=0",
		completed, claimed, 8-completed, elapsed, float64(completed)/elapsed.Seconds())

	// Cancel during a synthetic provider read, after claim but before
	// Apply. The durable job must survive and the projection must not
	// appear until an isolated lease-expiry recovery completes it.
	assertACK(t, h, 200, testShipment, "8000001", testChildA, "cancelled-read")
	entered := make(chan struct{})
	cancelling := NewWorker(p, testApp, map[string]Prepare{testShipment: func(ctx context.Context, _ Job) (VerifiedResource, error) {
		close(entered)
		<-ctx.Done()
		return VerifiedResource{}, ctx.Err()
	}})
	cancelCtx, cancelRead := context.WithCancel(ctx)
	defer cancelRead()
	finished := make(chan error, 1)
	go func() { finished <- cancelling.runOnce(cancelCtx) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		cancelRead()
		<-finished
		t.Fatal("cancel test did not enter provider read")
	}
	cancelRead()
	<-finished
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM public.wh_perf_mock_projection WHERE resource_id='8000001'")
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='8000001' AND dead_at IS NULL")
	mustExec(t, ctx, p, "UPDATE app.meli_notification_jobs SET lease_until=CASE WHEN lease_token IS NULL THEN NULL ELSE now()-interval '1 second' END,available_at=now()-interval '1 second' WHERE resource_id='8000001'")
	recovery := NewWorker(p, testApp, map[string]Prepare{testShipment: prepare})
	if err := recovery.runOnce(ctx); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, "SELECT count(*) FROM public.wh_perf_mock_projection WHERE resource_id='8000001'")
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='8000001'")
	t.Log("WH-PERF-01A worker_cancellation pending_preserved=PASS no_premature_projection=PASS recovered=PASS")
}
