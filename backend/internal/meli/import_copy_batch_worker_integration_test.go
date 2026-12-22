package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWB06D35FWorkerGate(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	ctx := t.Context()
	s.cfg.CopyTasksEnabled = true
	s.cfg.BatchCopyTasksEnabled = true
	in := wb06D35BInput("aa000000-0000-4000-8000-000000000888", store, "MLB1", "MLB2")
	if _, err := s.StartCopyBatch(ctx, owner, in); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatal("accepted before worker start", err)
	}
	if err := s.checkBatchWorkerSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_batch_groups DISABLE TRIGGER meli_copy_batch_groups_integrity_deferred"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Exec(cleanupCtx, "ALTER TABLE app.meli_copy_batch_groups ENABLE TRIGGER meli_copy_batch_groups_integrity_deferred"); err != nil {
			t.Errorf("restore batch group integrity trigger: %v", err)
		}
	})
	if err := s.checkBatchWorkerSchema(ctx); err == nil || !s.CopyTasksEnabled() {
		t.Fatal("partial schema did not isolate batch queue")
	}
}

type wb06BatchRun struct {
	s     *Service
	owner string
	input CopyBatchInput
	calls atomic.Int32
	stop  func()
}

func (f *wb06BatchRun) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.s.RunCopyWorker(ctx, nil) }()
	f.stop = func() { cancel(); <-done }
	t.Cleanup(f.stop)
	deadline := time.Now().Add(6 * time.Second)
	for !f.s.CopyBatchAPIsEnabled() {
		if time.Now().After(deadline) {
			t.Fatal("batch worker not ready")
		}
		time.Sleep(time.Millisecond)
	}
}

// Each Family contains two SKUs, each visible on two sites by default. The
// shaped helper also builds a single 100-member Family for the D3.5F hard gate.
func wb06StartBatch(t *testing.T, families int, intercept func(*wb06BatchRun, http.ResponseWriter, *http.Request) bool) *wb06BatchRun {
	return wb06StartBatchShape(t, 2, 2, 4, families, intercept)
}

func wb06StartBatchShape(t *testing.T, skuCount, siteCount, maxRows, families int, intercept func(*wb06BatchRun, http.ResponseWriter, *http.Request) bool) *wb06BatchRun {
	t.Helper()
	f := wb06PrepareBatchShape(t, skuCount, siteCount, maxRows, families, intercept)
	f.start(t)
	return f
}

// Prepare the real synthetic source and DB fixture without starting a
// worker. E1-B1 uses the same provider shapes through the isolated epoch.
func wb06PrepareBatchShape(t *testing.T, skuCount, siteCount, maxRows, families int, intercept func(*wb06BatchRun, http.ResponseWriter, *http.Request) bool) *wb06BatchRun {
	t.Helper()
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Exec(ctx, "DELETE FROM app.own_products WHERE owner_user_id=$1", owner); err != nil {
			t.Error(err)
		}
	})
	f := &wb06BatchRun{s: s, owner: owner, input: CopyBatchInput{RequestID: "aa000000-0000-4000-8000-000000000890"}}
	s.cfg.CopyTasksEnabled = true
	s.cfg.BatchCopyTasksEnabled = true
	if os.Getenv("WB06D35_REAL_PACING") != "1" {
		s.importSourceRequests.interval = time.Millisecond
	}
	samples := make([]wb06D33Sample, 0, families)
	for i := 0; i < families; i++ {
		samples = append(samples, wb06D33BuildSample(t, skuCount, siteCount, maxRows, 8100+i, 1000+skuCount*i))
	}
	marketsJSON, err := json.Marshal(samples[0].Markets)
	if err != nil {
		t.Fatal(err)
	}
	var merchant string
	if err := db.QueryRow(t.Context(), `UPDATE app.meli_store_connections SET access_token_expires_at=now()+interval '3 hours',
 marketplaces=$2::jsonb WHERE id=$1::uuid RETURNING seller_id`, store, string(marketsJSON)).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{}
	for _, sample := range samples {
		for path, raw := range sample.Fixtures {
			body := strings.NewReplacer(wb06D33Merchant, merchant, "example.invalid/MLB", "produto.mercadolivre.com.br/MLB", "example.invalid/MLM", "articulo.mercadolibre.com.mx/MLM").Replace(string(raw))
			if strings.HasPrefix(path, "/marketplace/items/CBT") && strings.Contains(path, "?include_attributes") {
				var parent ImportSourceItem
				if err := json.Unmarshal([]byte(body), &parent); err != nil {
					t.Fatal(err)
				}
				parent.SKU = json.RawMessage(fmt.Sprintf("%q", "SKU-"+parent.ID))
				parent.Pictures = json.RawMessage(fmt.Sprintf(`[{"id":"%s","secure_url":"https://http2.mlstatic.com/%s.jpg"}]`, parent.ID, parent.ID))
				data, err := json.Marshal(parent)
				if err != nil {
					t.Fatal(err)
				}
				body = string(data)
			}
			fixtures[path] = body
		}
		for _, row := range sample.Rows {
			f.input.Selections = append(f.input.Selections, CopyBatchSelectionInput{store, row.Scope.Site, row.Scope.Logistic, row.Item})
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		path := r.URL.RequestURI()
		body, ok := fixtures[path]
		if !ok || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer synthetic_old_access" {
			t.Errorf("unexpected platform request %s %s", r.Method, path)
			http.NotFound(w, r)
			return
		}
		if intercept != nil && intercept(f, w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	s.apiURL, s.client = server.URL, server.Client()
	return f
}

func (f *wb06BatchRun) submit(t *testing.T) string {
	t.Helper()
	status, err := f.s.StartCopyBatch(t.Context(), f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	return status.ID
}

func (f *wb06BatchRun) wait(t *testing.T, id string, limit time.Duration) CopyBatchStatus {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		status, err := f.s.GetCopyBatch(t.Context(), f.owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if status.FinishedAt != nil {
			return status
		}
		if time.Now().After(deadline) {
			var tasks string
			err = f.s.db.QueryRow(t.Context(), `SELECT string_agg(task_kind||':'||state||':'||error_code||':'||attempts,',') FROM app.meli_copy_tasks WHERE batch_id=$1`, id).Scan(&tasks)
			t.Fatalf("worker stalled %+v tasks=%s err=%v GET=%d", status.Stats, tasks, err, f.calls.Load())
		}
		time.Sleep(min(100*time.Millisecond, limit/500))
	}
}

func TestWB06D35DCrossSiteProductCopy(t *testing.T) {
	f := wb06StartBatch(t, 2, nil)
	rows := f.input.Selections
	f.input.Selections = []CopyBatchSelectionInput{rows[0], rows[1], rows[4]}
	id := f.submit(t)
	if f.submit(t) != id {
		t.Fatal("active replay duplicated batch")
	}
	result := f.wait(t, id, 25*time.Second)
	if result.State != "completed" || result.Stats.CompletedProducts != 2 || result.Stats.CompletedRows != 3 || result.Stats.DeduplicatedRows != 1 {
		t.Fatalf("cross-site outcome %+v", result)
	}
	if f.submit(t) != id {
		t.Fatal("terminal replay duplicated batch")
	}
	ctx := t.Context()
	var products, complete, refs int
	err := f.s.db.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE p.title LIKE 'Synthetic product %' AND p.description LIKE 'Synthetic description %'
 AND jsonb_array_length(p.listing_fields->'variants')=2 AND p.listing_fields#>>'{variants,0,seller_sku}' LIKE 'SKU-CBT%'
 AND p.listing_fields#>>'{variants,1,seller_sku}' LIKE 'SKU-CBT%' AND t.publication_blocked)
 FROM app.own_products p LEFT JOIN app.meli_copy_tasks t ON t.product_id=p.id AND t.batch_id=$2 WHERE p.owner_user_id=$1`, f.owner, id).Scan(&products, &complete)
	if err != nil || products != 2 || complete != 2 {
		t.Fatalf("products=%d complete=%d err=%v", products, complete, err)
	}
	if err := f.s.db.QueryRow(ctx, `SELECT count(*) FROM app.media_refs WHERE owner_user_id=$1 AND state='pending' AND variant_key<>'' AND source_url LIKE 'https://http2.mlstatic.com/CBT%'`, f.owner).Scan(&refs); err != nil || refs != 4 {
		t.Fatalf("SKU image refs=%d err=%v", refs, err)
	}
	// Explicit new requests own independent records. Earlier user edits survive.
	if _, err := f.s.db.Exec(ctx, "UPDATE app.own_products SET title='Edited' WHERE owner_user_id=$1", f.owner); err != nil {
		t.Fatal(err)
	}
	f.input.RequestID = "aa000000-0000-4000-8000-000000000891"
	again := f.wait(t, f.submit(t), 25*time.Second)
	if err := f.s.db.QueryRow(ctx, "SELECT count(*),count(*) FILTER(WHERE title='Edited') FROM app.own_products WHERE owner_user_id=$1", f.owner).Scan(&products, &complete); err != nil || products != 4 || complete != 2 || again.State != "completed" {
		t.Fatalf("independent copies=%d edited=%d err=%v", products, complete, err)
	}
}

func TestWB06D35EGroupFailureIsolated(t *testing.T) {
	f := wb06StartBatch(t, 2, func(_ *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/marketplace/items/CBT001003/description") {
			fmt.Fprint(w, `{"plain_text":{"invalid":true}}`)
			return true
		}
		return false
	})
	result := f.wait(t, f.submit(t), 25*time.Second)
	if result.State != "partial" || result.Stats.CompletedProducts != 1 || result.Stats.NeedsReviewRows != 4 || result.Stats.ActiveRows != 0 {
		t.Fatalf("partial outcome %+v", result)
	}
}

func TestWB06D35FHundredSelections(t *testing.T) {
	var limited, resumed atomic.Int64
	f := wb06StartBatch(t, 25, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if f.calls.Load() == 3 {
			limited.Store(time.Now().UnixNano())
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		if f.calls.Load() == 4 {
			resumed.Store(time.Now().UnixNano())
		}
		return false
	})
	start := time.Now()
	id := f.submit(t)
	result := f.wait(t, id, 6*time.Minute)
	elapsed := time.Since(start)
	cooldown := time.Duration(resumed.Load() - limited.Load())
	t.Logf("100 selections / 25 Families / 50 SKUs, worker=1, configured interval=%v (0=default), elapsed=%v GET=%d injected 429=1 Retry-After=1s observed=%v stats=%+v", f.s.importSourceRequests.interval, elapsed, f.calls.Load(), cooldown, result.Stats)
	if f.calls.Load() > 1058 || limited.Load() == 0 || resumed.Load() == 0 {
		t.Fatalf("request budget or cooldown evidence missing: GET=%d", f.calls.Load())
	}
	if result.State != "completed" || result.Stats.CompletedProducts != 25 || result.Stats.CompletedRows != 100 || result.Stats.DeduplicatedRows != 75 || cooldown < time.Second {
		t.Fatalf("batch outcome %s first=%+v", result.State, result.Selections[0])
	}
}
func TestWB06D35ECancelRunningGroup(t *testing.T) {
	entered := make(chan struct{}, 1)
	unblock := make(chan struct{}, 1)
	f := wb06StartBatch(t, 25, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "/description") {
			return false
		}
		var completed int
		if err := f.s.db.QueryRow(r.Context(), `SELECT count(*) FROM app.meli_copy_tasks WHERE owner_user_id=$1 AND task_kind='batch_group_copy' AND state='completed'`, f.owner).Scan(&completed); err != nil {
			t.Error(err)
			return true
		}
		if completed == 0 {
			return false
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
		return false
	})
	defer close(unblock)
	id := f.submit(t)
	select {
	case <-entered:
	case <-time.After(3 * time.Minute):
		t.Fatal("second child never entered")
	}
	before := f.calls.Load()
	start := time.Now()
	result, err := f.s.CancelCopyBatch(t.Context(), f.owner, id)
	if err != nil || result.CancelledAt == nil || result.State != "partial" || result.Stats.CompletedProducts != 1 || result.Stats.CancelledRows != 96 || result.Stats.ActiveRows != 0 {
		t.Fatalf("cancel state=%s %+v err=%v", result.State, result.Stats, err)
	}
	elapsed := time.Since(start)
	if elapsed > 5*time.Second {
		t.Fatalf("cancel exceeded deadline: %v", elapsed)
	}
	t.Logf("100 rows cancellation took %v GET=%d stats=%+v", elapsed, before, result.Stats)
	unblock <- struct{}{}
	time.Sleep(200 * time.Millisecond)
	again, err := f.s.CancelCopyBatch(t.Context(), f.owner, id)
	if err != nil || again.Stats != result.Stats || f.calls.Load() != before {
		t.Fatalf("post-cancel progress %+v err=%v calls=%d", again.Stats, err, f.calls.Load())
	}
}

func TestWB06D35ERestartDuringBackoff(t *testing.T) {
	f := wb06StartBatch(t, 2, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if f.calls.Load() != 12 {
			return false
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	ctx := t.Context()
	id := f.submit(t)
	deadline := time.Now().Add(12 * time.Second)
	for {
		var saved bool
		if err := f.s.db.QueryRow(ctx, `SELECT state='retry_wait' AND error_code='rate_limited' AND failures=0 AND octet_length(checkpoint)>0
 FROM app.meli_copy_tasks WHERE batch_id=$1 AND task_kind='batch_resolve'`, id).Scan(&saved); err != nil {
			t.Fatal(err)
		}
		if saved {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no durable cooldown")
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.stop()
	if _, err := f.s.StartCopyBatch(ctx, f.owner, f.input); !errors.Is(err, ErrCopyBatchesDisabled) {
		t.Fatal("worker exit left create route active")
	}
	next, err := NewService(f.s.db, f.s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	next.client, next.apiURL, next.importSourceRequests.interval = f.s.client, f.s.apiURL, f.s.importSourceRequests.interval
	f.s = next
	f.start(t)
	if f.submit(t) != id {
		t.Fatal("lost batch after restart")
	}
	result := f.wait(t, id, 25*time.Second)
	if result.State != "completed" || result.Stats.CompletedProducts != 2 {
		t.Fatalf("restart outcome %+v", result)
	}
}
func TestWB06D35FSinglePreemptsBatch(t *testing.T) {
	arrived := make(chan struct{})
	releaseCoordinator := make(chan struct{})
	singleStarted := make(chan time.Time, 1)
	var blocked atomic.Bool
	f := wb06StartBatch(t, 2, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if strings.Contains(r.URL.RequestURI(), "001001") {
			select {
			case singleStarted <- time.Now():
			default:
			}
		}
		if f.calls.Load() == 3 && blocked.CompareAndSwap(false, true) {
			close(arrived)
			select {
			case <-releaseCoordinator:
			case <-r.Context().Done():
				return true
			}
		}
		return false
	})
	ctx := t.Context()
	singleRow := f.input.Selections[0]
	f.input.Selections = append([]CopyBatchSelectionInput(nil), f.input.Selections[4:]...)
	id := f.submit(t)
	select {
	case <-arrived:
	case <-time.After(10 * time.Second):
		t.Fatal("no coordinator GET")
	}
	single, err := f.s.StartCopyTask(ctx, f.owner, CopyTaskInput{
		StoreID: singleRow.StoreID, Site: singleRow.Site, Logistic: singleRow.Logistic,
		ItemID: singleRow.ItemID, RequestID: "aa000000-0000-4000-8000-000000000892",
	})
	if err != nil {
		t.Fatal(err)
	}
	queueDeadline := time.Now().Add(5 * time.Second)
	for {
		f.s.importSourceRequests.mu.Lock()
		queued := len(f.s.importSourceRequests.queues[importSourceLaneSingle]) > 0
		f.s.importSourceRequests.mu.Unlock()
		if queued {
			break
		}
		if time.Now().After(queueDeadline) {
			t.Fatal("single lane did not queue a provider GET")
		}
		time.Sleep(time.Millisecond)
	}
	queuedAt := time.Now()
	close(releaseCoordinator)
	select {
	case started := <-singleStarted:
		if delay := started.Sub(queuedAt); delay > time.Second {
			t.Fatalf("single GET wait exceeded 1s after gate enqueue: %s", delay)
		}
		t.Logf("single GET started after %s while batch lanes remained active", started.Sub(queuedAt))
	case <-time.After(time.Second):
		t.Fatal("single lane did not receive the next fair request slot within 1s")
	}
	result := f.wait(t, id, 45*time.Second)
	var done bool
	if err = f.s.db.QueryRow(ctx, `SELECT state='completed' AND product_id IS NOT NULL FROM app.meli_copy_tasks WHERE id=$1`, single.ID).Scan(&done); err != nil || !done || result.Stats.CompletedProducts != 1 {
		t.Fatalf("single=%t batch=%+v err=%v", done, result.Stats, err)
	}
}

func TestWB06D35FFairBatchProgressWithSingleBacklog(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var blocked atomic.Bool
	// Keep single-copy demand sustained through Coordinator and Child startup.
	// Only the first two families belong to the eight-row batch below.
	f := wb06StartBatch(t, 8, func(_ *wb06BatchRun, _ http.ResponseWriter, r *http.Request) bool {
		if blocked.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return true
			}
		}
		return false
	})
	ctx := t.Context()
	f.s.importSourceRequests.mu.Lock()
	f.s.importSourceRequests.interval = time.Millisecond
	f.s.importSourceRequests.mu.Unlock()

	taskIDs := make([]string, 0, len(f.input.Selections))
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, id := range taskIDs {
			status, err := f.s.GetCopyTask(cleanupCtx, f.owner, id)
			if err != nil || status.State == "completed" || status.State == "cancelled" {
				continue
			}
			if _, err := f.s.CancelCopyTask(cleanupCtx, f.owner, id); err != nil && !errors.Is(err, ErrCopyTaskTerminal) {
				t.Errorf("cancel remaining single task %s: %v", id, err)
			}
		}
	})

	firstRow := f.input.Selections[0]
	first, err := f.s.StartCopyTask(ctx, f.owner, CopyTaskInput{
		RequestID: "aa000000-0000-4000-8000-000000009000",
		StoreID:   firstRow.StoreID, Site: firstRow.Site, Logistic: firstRow.Logistic, ItemID: firstRow.ItemID,
	})
	if err != nil {
		t.Fatal(err)
	}
	taskIDs = append(taskIDs, first.ID)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("single-copy request did not enter the provider fixture")
	}
	for i, row := range f.input.Selections[1:] {
		status, err := f.s.StartCopyTask(ctx, f.owner, CopyTaskInput{
			RequestID: fmt.Sprintf("aa000000-0000-4000-8000-%012d", 9001+i),
			StoreID:   row.StoreID, Site: row.Site, Logistic: row.Logistic, ItemID: row.ItemID,
		})
		if err != nil {
			t.Fatalf("queue single task %d: %v", i+1, err)
		}
		taskIDs = append(taskIDs, status.ID)
	}

	f.input.Selections = f.input.Selections[:8]
	batchID := f.submit(t)
	queueDeadline := time.Now().Add(10 * time.Second)
	for {
		f.s.importSourceRequests.mu.Lock()
		coordinatorQueued := len(f.s.importSourceRequests.queues[importSourceLaneCoordinator]) > 0
		f.s.importSourceRequests.mu.Unlock()
		if coordinatorQueued {
			break
		}
		if time.Now().After(queueDeadline) {
			t.Fatal("Coordinator did not queue a GET while the first single GET remained in flight")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)

	deadline := time.Now().Add(30 * time.Second)
	for {
		var completedGroups, pendingSingles int
		err := f.s.db.QueryRow(ctx, `SELECT
 count(*) FILTER (WHERE task_kind='batch_group_copy' AND state='completed'),
 count(*) FILTER (WHERE task_kind='single_copy' AND state IN ('queued','running','retry_wait'))
 FROM app.meli_copy_tasks
 WHERE owner_user_id=$1 AND ((batch_id=$2::uuid AND task_kind='batch_group_copy') OR task_kind='single_copy')`,
			f.owner, batchID).Scan(&completedGroups, &pendingSingles)
		if err != nil {
			t.Fatal(err)
		}
		if completedGroups > 0 {
			if pendingSingles == 0 {
				t.Fatal("batch made progress only after the single-copy backlog drained")
			}
			t.Logf("batch groups completed=%d while %d single tasks remained queued/running/retry_wait", completedGroups, pendingSingles)
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("batch did not make progress while single-copy backlog remained")
		}
		time.Sleep(2 * time.Millisecond)
	}
	result := f.wait(t, batchID, 45*time.Second)
	if result.State != "completed" || result.Stats.CompletedProducts != 2 ||
		result.Stats.CompletedRows != 8 || result.Stats.DeduplicatedRows != 6 {
		t.Fatalf("mixed-load batch outcome %+v", result.Stats)
	}
}

func TestWB06D35FHundredMemberFamilyWithin90Seconds(t *testing.T) {
	f := wb06StartBatchShape(t, 100, 1, 100, 1, nil)
	f.s.importSourceRequests.mu.Lock()
	f.s.importSourceRequests.interval = importSourceRequestInterval
	f.s.importSourceRequests.mu.Unlock()
	started := time.Now()
	id := f.submit(t)
	result := f.wait(t, id, 90*time.Second)
	elapsed := time.Since(started)
	if elapsed > 90*time.Second || result.State != "completed" ||
		result.Stats.SelectionCount != 100 || result.Stats.CompletedProducts != 1 ||
		result.Stats.CompletedRows != 100 || result.Stats.DeduplicatedRows != 99 {
		t.Fatalf("100-member Family did not complete within 90s: elapsed=%s state=%s stats=%+v",
			elapsed, result.State, result.Stats)
	}
	var attempts int
	if err := f.s.db.QueryRow(t.Context(), `SELECT attempts FROM app.meli_copy_tasks
 WHERE batch_id=$1::uuid AND task_kind='batch_group_copy'`, id).Scan(&attempts); err != nil || attempts < 1 {
		t.Fatalf("100-member Family Child task was not claimed: attempts=%d err=%v", attempts, err)
	}
	f.s.importSourceRequests.mu.Lock()
	pacing := f.s.importSourceRequests.interval
	f.s.importSourceRequests.mu.Unlock()
	var productCount, variantCount int
	if err := f.s.db.QueryRow(t.Context(), `SELECT count(DISTINCT p.id),
 COALESCE(max(jsonb_array_length(p.listing_fields->'variants')),0)
 FROM app.meli_copy_tasks task
 JOIN app.own_products p ON p.owner_user_id=task.owner_user_id AND p.id=task.product_id
 WHERE task.batch_id=$1::uuid AND task.task_kind='batch_group_copy' AND task.product_id IS NOT NULL`, id).
		Scan(&productCount, &variantCount); err != nil {
		t.Fatal(err)
	}
	if productCount != 1 || variantCount != 100 {
		t.Fatalf("100-member Family persisted products=%d variants=%d; want one product with 100 variants", productCount, variantCount)
	}
	t.Logf("100-member Family: selections=100 products=%d variants=%d deduplicated=99 elapsed=%s child_attempts=%d provider_GET=%d pacing=%s",
		productCount, variantCount, elapsed, attempts, f.calls.Load(), pacing)
}
func TestWB06D35CSharedMigrationWait(t *testing.T) {
	w := copyBatchWork{Waits: map[string]copyBatchWait{"parent": {Ordinals: []int{1, 2}, Deadline: time.Unix(10000, 0)}}}
	row := copyBatchSelection{ItemID: "MLB1"}
	w.Progress.Selection = row
	w.removeWaitRow("parent", 1, row)
	if w.Progress.Selection == row {
		t.Fatal("expired row kept the Family cursor")
	}
	wait := w.Waits["parent"]
	if len(wait.Ordinals) != 1 || wait.Ordinals[0] != 2 || wait.Deadline.Unix() != 10000 {
		t.Fatal("lost sibling deadline")
	}
	w.removeWaitRow("parent", 2, copyBatchSelection{ItemID: "MLB2"})
	if len(w.Waits) != 0 {
		t.Fatal("finished parent retained")
	}
}

func TestWB06D35EReleaseRetryPreservesCooldown(t *testing.T) {
	f := wb06StartBatch(t, 1, func(_ *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/description") {
			return false
		}
		w.Header().Set("Retry-After", "180")
		w.WriteHeader(429)
		return true
	})
	ctx := t.Context()
	_, err := f.s.db.Exec(ctx, `CREATE SEQUENCE fail_once;
 CREATE FUNCTION reject_first_release() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
 IF nextval('fail_once')=1 THEN RAISE EXCEPTION 'injected rollback'; END IF;
 RETURN NEW; END $$;
 CREATE TRIGGER fail_release BEFORE UPDATE ON app.meli_copy_tasks FOR EACH ROW
 WHEN (NEW.task_kind='batch_group_copy' AND NEW.state='retry_wait') EXECUTE FUNCTION reject_first_release()`)
	if err != nil {
		t.Fatal(err)
	}
	id := f.submit(t)
	deadline := time.Now().Add(20 * time.Second)
	for {
		var code string
		var preserved bool
		err = f.s.db.QueryRow(ctx, `SELECT COALESCE(max(error_code),''),COALESCE(bool_and(next_due_at>now()+interval '150 seconds' AND checkpoint IS NOT NULL),false)
 FROM app.meli_copy_tasks WHERE batch_id=$1 AND state='retry_wait' AND task_kind='batch_group_copy'`, id).Scan(&code, &preserved)
		if err != nil {
			t.Fatal(err)
		}
		if code != "" || time.Now().After(deadline) {
			if code != "rate_limited" || !preserved {
				t.Fatalf("release lost cooldown: %s %t", code, preserved)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// A26-shaped fixture: the local published row still reports active and a
// historical CBT key, whereas the provider's inactive item has no parent.
// Run each worker lane against the real PG17 persistence boundary.
func TestWB06D35EA26ParentDriftNeverWrites(t *testing.T) {
	for _, tc := range []struct {
		name string
		lane importSourceLane
	}{
		{"single", importSourceLaneSingle},
		{"coordinator", importSourceLaneCoordinator},
		{"child", importSourceLaneChild},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var blocked atomic.Bool
			var missingReads atomic.Int32
			blocked.Store(true)
			f := wb06StartBatch(t, 1, func(f *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
				if !blocked.Load() {
					return false
				}
				rawSelections := make([]copyBatchSelection, 0, len(f.input.Selections))
				for _, selection := range f.input.Selections {
					rawSelections = append(rawSelections, copyBatchSelection{selection.StoreID, selection.Site, selection.Logistic, selection.ItemID})
				}
				normalized, _, normalizeErr := normalizeCopyBatchSelections(rawSelections)
				if normalizeErr != nil || len(normalized) == 0 {
					t.Errorf("normalize intercepted selections: rows=%d err=%v", len(normalized), normalizeErr)
					return true
				}
				row := normalized[0]
				if r.URL.Path != "/marketplace/items/"+row.ItemID {
					return false
				}
				f.s.importSourceRequests.mu.Lock()
				active := f.s.importSourceRequests.active
				match := active != nil && active.lane == tc.lane
				f.s.importSourceRequests.mu.Unlock()
				if !match {
					return false
				}
				_, seller, err := f.s.listingScope(r.Context(), f.owner, row.StoreID, ListingScope{row.Site, row.Logistic})
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return true
				}
				missingReads.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusPartialContent)
				fmt.Fprintf(w, `{"id":%q,"site_id":%q,"seller_id":%s,"user_logistic_type":%q,"status":"inactive","title":"A26","category_id":%q,"pictures":[{"id":"p"}],"attributes":[{"id":"BRAND","value_name":"Test"}],"variations":[]}`,
					row.ItemID, row.Site, seller, row.Logistic, row.Site+"123")
				return true
			})
			ctx := t.Context()
			rawSelections := make([]copyBatchSelection, 0, len(f.input.Selections))
			for _, selection := range f.input.Selections {
				rawSelections = append(rawSelections, copyBatchSelection{selection.StoreID, selection.Site, selection.Logistic, selection.ItemID})
			}
			normalized, _, err := normalizeCopyBatchSelections(rawSelections)
			if err != nil || len(normalized) == 0 {
				t.Fatalf("normalize fixture selections: rows=%d err=%v", len(normalized), err)
			}
			// The coordinator processes the canonical sorted order, not the
			// fixture insertion order (MLB sorts before MLM).
			row := CopyBatchSelectionInput{StoreID: normalized[0].StoreID, Site: normalized[0].Site,
				Logistic: normalized[0].Logistic, ItemID: normalized[0].ItemID}
			_, seller, err := f.s.listingScope(ctx, f.owner, row.StoreID, ListingScope{row.Site, row.Logistic})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.db.Exec(ctx, `INSERT INTO app.meli_published_listings
 (store_id,site_id,logistic_type,listing_id,details)
 VALUES($1::uuid,$2,$3,$4,jsonb_build_object('id',$4::text,'seller_id',$5::text,
 'status','active','cbt_item_id','CBT999999'))`, row.StoreID, row.Site, row.Logistic, row.ItemID, seller); err != nil {
				t.Fatal(err)
			}
			assertNoWrite := func() {
				t.Helper()
				var products int
				var status, parent string
				if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.own_products WHERE owner_user_id=$1", f.owner).Scan(&products); err != nil || products != 0 {
					t.Fatalf("unexpected OwnProduct count=%d err=%v", products, err)
				}
				if err := f.s.db.QueryRow(ctx, `SELECT details->>'status',details->>'cbt_item_id'
 FROM app.meli_published_listings WHERE store_id=$1 AND site_id=$2 AND logistic_type=$3 AND listing_id=$4`,
					row.StoreID, row.Site, row.Logistic, row.ItemID).Scan(&status, &parent); err != nil || status != "active" || parent != "CBT999999" {
					t.Fatalf("source snapshot was mutated: status=%q parent=%q err=%v", status, parent, err)
				}
			}
			if tc.lane == importSourceLaneSingle {
				started, err := f.s.StartCopyTask(ctx, f.owner, CopyTaskInput{
					RequestID: "aa000000-0000-4000-8000-000000009126",
					StoreID:   row.StoreID, Site: row.Site, Logistic: row.Logistic, ItemID: row.ItemID,
				})
				if err != nil {
					t.Fatal(err)
				}
				deadline := time.Now().Add(25 * time.Second)
				for {
					status, err := f.s.GetCopyTask(ctx, f.owner, started.ID)
					if err != nil {
						t.Fatal(err)
					}
					if status.FinishedAt != nil {
						if status.State != "needs_review" || status.ProductID != nil {
							t.Fatalf("unexpected single outcome %+v", status)
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("single task did not settle")
					}
					time.Sleep(10 * time.Millisecond)
				}
			} else {
				id := f.submit(t)
				result := f.wait(t, id, 25*time.Second)
				if result.State != "needs_review" || result.Stats.CompletedProducts != 0 || result.Stats.ActiveRows != 0 {
					t.Fatalf("unexpected batch outcome %+v", result)
				}
				if tc.lane == importSourceLaneCoordinator {
					var groups int
					if err := f.s.db.QueryRow(ctx, "SELECT count(*) FROM app.meli_copy_batch_groups WHERE batch_id=$1", id).Scan(&groups); err != nil || groups != 0 {
						t.Fatalf("unverified parent generated groups=%d err=%v", groups, err)
					}
				}
			}
			if missingReads.Load() != 2 {
				t.Fatalf("partial parent GETs=%d, expected one initial and one bounded recovery", missingReads.Load())
			}
			assertNoWrite()
			// A new request may succeed only after the provider supplies
			// authoritative identity again; the stale local row is unchanged.
			blocked.Store(false)
			f.input.RequestID = "aa000000-0000-4000-8000-000000009127"
			recovered := f.wait(t, f.submit(t), 25*time.Second)
			if recovered.State != "completed" || recovered.Stats.CompletedProducts != 1 {
				t.Fatalf("fresh authoritative recovery failed %+v", recovered)
			}
		})
	}
}
