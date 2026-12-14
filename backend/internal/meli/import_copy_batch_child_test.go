package meli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWB06D35EChildLocalReadFailureKeepsRetryableState(t *testing.T) {
	f := wb06StartBatch(t, 1, nil)
	f.stop()
	ctx, s := t.Context(), f.s
	s.cfg.BatchCopyTasksEnabled = false
	id, err := s.createCopyBatchRecord(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runCopyBatchCoordinator(ctx, task); err != nil {
		t.Fatal(err)
	}
	before := f.calls.Load()
	// The claim and release do not need this authorization snapshot column;
	// force just the child's catalog read to fail in the disposable DB.
	if _, err = s.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN refresh_lock TO refresh_lock_test_unavailable"); err != nil {
		t.Fatal(err)
	}
	worked, readErr := s.processCopyBatchChild(ctx)
	if _, err = s.db.Exec(ctx, "ALTER TABLE app.meli_store_connections RENAME COLUMN refresh_lock_test_unavailable TO refresh_lock"); err != nil {
		t.Fatal(err)
	}
	if !worked || readErr != nil || f.calls.Load() != before {
		t.Fatalf("local read failure: worked=%t err=%v calls_before=%d calls_after=%d", worked, readErr, before, f.calls.Load())
	}
	var retry bool
	if err = s.db.QueryRow(ctx, `SELECT t.state='retry_wait' AND t.error_code='transient'
 AND t.failures=1 AND t.lease_token IS NULL AND t.lease_until IS NULL AND t.checkpoint IS NULL
 AND t.provider_get_attempts_reserved=0 AND t.identity_recovery_state IS NULL AND g.state='released'
 FROM app.meli_copy_tasks t JOIN app.meli_copy_batch_groups g
 ON (g.owner_user_id,g.batch_id,g.id)=(t.owner_user_id,t.batch_id,t.batch_group_id)
 WHERE t.batch_id=$1 AND t.task_kind='batch_group_copy'`, id).Scan(&retry); err != nil || !retry {
		t.Fatalf("authorization query failure was not a fenced retry: retry=%t err=%v", retry, err)
	}
}

func TestWB06D35FChildGETReservationWindowRechecksQueuedSingle(t *testing.T) {
	f := wb06StartBatch(t, 1, nil)
	f.stop()
	ctx, s := t.Context(), f.s
	s.cfg.BatchCopyTasksEnabled = false
	id, err := s.createCopyBatchRecord(ctx, f.owner, f.input)
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runCopyBatchCoordinator(ctx, coordinator); err != nil {
		t.Fatal(err)
	}
	c, err := s.claimCopyBatchChild(ctx)
	if err != nil || c.Batch != id {
		t.Fatalf("child claim: batch=%s err=%v", c.Batch, err)
	}
	if err = s.reserveCopyBatchChildGETs(ctx, &c, copyBatchChildGETReservationChunk); err != nil {
		t.Fatal(err)
	}
	var reserved int
	if err = s.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_tasks WHERE id=$1`, c.ID).Scan(&reserved); err != nil || reserved != copyBatchChildGETReservationChunk {
		t.Fatalf("durable reservation window: reserved=%d err=%v", reserved, err)
	}
	row := f.input.Selections[0]
	if _, err = s.StartCopyTask(ctx, f.owner, CopyTaskInput{
		StoreID: row.StoreID, Site: row.Site, Logistic: row.Logistic,
		ItemID: row.ItemID, RequestID: "aa000000-0000-4000-8000-000000000893",
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.reserveCopyBatchChildGETs(ctx, &c, 1); !errors.Is(err, ErrCopyBatchCoordinatorStepYield) {
		t.Fatalf("batch reserved beyond its window while single-copy was queued: %v", err)
	}
	var after int
	if err = s.db.QueryRow(ctx, `SELECT provider_get_attempts_reserved FROM app.meli_copy_tasks WHERE id=$1`, c.ID).Scan(&after); err != nil || after != reserved {
		t.Fatalf("blocked reservation changed durable count: before=%d after=%d err=%v", reserved, after, err)
	}
}

func TestWB06D35EChildSettlementFences(t *testing.T) {
	for _, scenario := range []string{"crash", "drift", "authorization", "cancel", "clean_yield", "missing_evidence"} {
		t.Run(scenario, func(t *testing.T) {
			var drift atomic.Bool
			f := wb06StartBatch(t, 2, func(_ *wb06BatchRun, w http.ResponseWriter, r *http.Request) bool {
				if drift.Load() && strings.HasSuffix(r.URL.Path, "/mapping") {
					fmt.Fprint(w, `[]`)
					return true
				}
				return false
			})
			f.stop()
			ctx, s := t.Context(), f.s
			s.cfg.BatchCopyTasksEnabled = false // Drive the queue directly with the scheduler stopped.
			id, err := s.createCopyBatchRecord(ctx, f.owner, f.input)
			if err != nil {
				t.Fatal(err)
			}
			coordinator, err := s.claimCopyBatchCoordinatorTask(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.runCopyBatchCoordinator(ctx, coordinator); err != nil {
				t.Fatal(err)
			}
			c, err := s.claimCopyBatchChild(ctx)
			if err != nil || c.Batch != id {
				t.Fatalf("claim %v %v", c.Batch, err)
			}
			reason := "identity_conflict"
			switch scenario {
			case "crash", "clean_yield":
				if err = s.reserveCopyBatchChildGET(ctx, &c); err != nil {
					t.Fatal(err)
				}
				if scenario == "clean_yield" {
					if err = s.releaseCopyBatchChild(ctx, &c, "segment_pending", time.Second, nil, false); err != nil {
						t.Fatal(err)
					}
					if _, err = s.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=now()-interval '1 hour' WHERE id=$1`, c.ID); err != nil {
						t.Fatal(err)
					}
					renewed, err := s.claimCopyBatchChild(ctx)
					if err != nil || renewed.Lease == c.Lease || renewed.Recovery != "pending" || renewed.Failures != 0 {
						t.Fatalf("clean yield: %s %d %v", renewed.Recovery, renewed.Failures, err)
					}
					if err = s.finishCopyBatchChild(ctx, &c, "identity_conflict", true); !errors.Is(err, errCopyLeaseLost) {
						t.Fatalf("stale lease: %v", err)
					}
					return
				}
				for i := 0; i < 2; i++ {
					if _, err = s.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET lease_until=now()-interval '1 second' WHERE id=$1`, c.ID); err != nil {
						t.Fatal(err)
					}
					renewed, err := s.claimCopyBatchChild(ctx)
					if err != nil || renewed.Recovery != "block_required" || renewed.Reserved != 1 || renewed.Failures != 1 || renewed.Attempts != 1 {
						t.Fatalf("recovery: %s %d %d %v", renewed.Recovery, renewed.Failures, renewed.Attempts, err)
					}
					c = renewed
				}
				before := f.calls.Load()
				if err = s.finishCopyBatchChild(ctx, &c, "", true); err != nil || f.calls.Load() != before {
					t.Fatalf("local recovery err=%v", err)
				}
			case "drift":
				drift.Store(true)
				if err = s.readCopyBatchChild(ctx, &c); !errors.Is(err, ErrImportSourceIncomplete) && !errors.Is(err, ErrListingIdentity) {
					t.Fatalf("fresh mapping drift %v", err)
				}
				if err = s.finishCopyBatchChild(ctx, &c, "identity_conflict", true); err != nil {
					t.Fatal(err)
				}
			case "authorization", "cancel", "missing_evidence":
				if err = s.readCopyBatchChild(ctx, &c); err != nil {
					t.Fatal(err)
				}
				if scenario == "missing_evidence" {
					tx, err := s.db.Begin(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback(ctx)
					if _, err = insertCopyProduct(ctx, tx, c.copyTask, c.Candidate, c.Batch, c.Group); !errors.Is(err, errCopyLeaseLost) {
						t.Fatalf("product completion without final evidence: %v", err)
					}
					return
				}
				if scenario == "cancel" {
					if err = s.cancelCopyBatchRecord(ctx, f.owner, id); err != nil {
						t.Fatal(err)
					}
					if err = s.finishCopyBatchChild(ctx, &c, "", false); err == nil {
						t.Fatal("completed after cancel")
					}
					status, err := s.getCopyBatch(ctx, f.owner, id)
					if err != nil || status.State != "cancelled" || status.Stats.CompletedProducts != 0 {
						t.Fatalf("cancel %v %v", status.Stats, err)
					}
					return
				}
				reason = "authorization_changed"
				if _, err = s.db.Exec(ctx, `UPDATE app.meli_store_connections SET access_token_expires_at=now() WHERE id=$1`, c.Store); err != nil {
					t.Fatal(err)
				}
				if err = s.finishCopyBatchChild(ctx, &c, "", false); err != nil {
					t.Fatal(err)
				}
			}
			var blocked bool
			if err = s.db.QueryRow(ctx, `SELECT state='needs_review' AND sealed_merchant_partitions#>>'{partitions,0,blocked_reason}'=$2
 AND (SELECT count(*) FROM app.meli_copy_tasks WHERE batch_id=$1 AND state='needs_review' AND task_kind='batch_group_copy'
 AND identity_recovery_state IS NULL AND lease_token IS NULL AND checkpoint IS NULL AND product_id IS NULL)=2
 AND NOT EXISTS(SELECT FROM app.meli_copy_batch_group_evidence WHERE batch_id=$1)
 FROM app.meli_copy_batches WHERE id=$1`, id, reason).Scan(&blocked); err != nil || !blocked {
				t.Fatalf("partition recovery %v %v", blocked, err)
			}
		})
	}
}

func TestWB06D35DLegacyProof(t *testing.T) {
	for _, migrated := range []bool{false, true} {
		t.Run(fmt.Sprintf("migrated=%t", migrated), func(t *testing.T) {
			f := wb06StartBatch(t, 1, nil)
			f.stop()
			ctx, s := t.Context(), f.s
			s.cfg.BatchCopyTasksEnabled = false // Drive the queue directly with the scheduler stopped.
			store := f.input.Selections[0].StoreID
			var merchant string
			if err := s.db.QueryRow(ctx, `UPDATE app.meli_store_connections SET marketplaces='[{"user_id":987654,"site_id":"MLB","logistic_type":"remote"}]' WHERE id=$1 RETURNING seller_id`, store).Scan(&merchant); err != nil {
				t.Fatal(err)
			}
			fixtures := wb06D32Fixture(merchant)
			migrationPath := "/marketplace/items/CBT90/migration_live_listing"
			if migrated {
				m := wb06CompletedMigration("CBT90")
				m.Variants[0].Variation, m.Variants[0].Parent = "10", "CBT1"
				m.Variants[1].Variation, m.Variants[1].Parent = "20", "CBT2"
				raw, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				fixtures[migrationPath] = string(raw)
			}
			for path, body := range fixtures {
				if strings.Contains(path, "CBT90") || strings.Contains(path, "MLB90") {
					fixtures[strings.ReplaceAll(path, "90", "91")] = strings.NewReplacer("CBT90", "CBT91", "MLB90", "MLB91").Replace(body)
				}
			}
			var mapping, legacy, other, migration atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.RequestURI()
				switch {
				case path == migrationPath:
					migration.Add(1)
				case strings.HasSuffix(path, "/migration_live_listing"):
					other.Add(1)
				case strings.HasSuffix(path, "/mapping"):
					mapping.Add(1)
				case strings.HasSuffix(path, "/marketplace_items"):
					legacy.Add(1)
				}
				body, ok := fixtures[path]
				if !ok {
					t.Errorf("unexpected request %q", path)
					http.NotFound(w, r)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			s.apiURL, s.client = server.URL, server.Client()
			id, err := s.createCopyBatchRecord(ctx, f.owner, wb06D35BInput(f.input.RequestID, store, "MLB90", "MLB91"))
			if err != nil {
				t.Fatal(err)
			}
			coordinator, err := s.claimCopyBatchCoordinatorTask(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err = s.runCopyBatchCoordinator(ctx, coordinator); err != nil {
				t.Fatal(err)
			}
			if migration.Load() != 1 || other.Load() != 1 {
				t.Fatalf("planning migration calls %d + %d", migration.Load(), other.Load())
			}
			mapping.Store(0)
			legacy.Store(0)
			count := 0
			for {
				claimed, err := s.processCopyBatchChild(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !claimed {
					break
				}
				count++
			}
			status, err := s.getCopyBatch(ctx, f.owner, id)
			if err != nil || status.State != "completed" || status.Stats.CompletedRows != 2 {
				t.Fatalf("legacy: %+v %v", status, err)
			}
			if migrated {
				if count != 1 || migration.Load() != 2 || other.Load() != 1 || mapping.Load() != 2 {
					t.Fatalf("migrated reads children=%d migration=%d,%d mappings=%d", count, migration.Load(), other.Load(), mapping.Load())
				}
			} else if count != 2 || legacy.Load() != 4 || mapping.Load() != 0 {
				t.Fatalf("legacy reads children=%d mapping=%d legacy=%d", count, mapping.Load(), legacy.Load())
			}
		})
	}
}

func TestWB06D35DMaxFamilySegments(t *testing.T) {
	f := wb06StartBatch(t, 1, nil)
	f.stop()
	ctx, s := t.Context(), f.s
	s.cfg.BatchCopyTasksEnabled = false
	store := f.input.Selections[0].StoreID
	var merchant string
	if err := s.db.QueryRow(ctx, `SELECT seller_id FROM app.meli_store_connections WHERE id=$1`, store).Scan(&merchant); err != nil {
		t.Fatal(err)
	}
	sample := wb06D33BuildSample(t, 100, 1, 2, 7000, 5000)
	var mappings, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		raw, ok := sample.Fixtures[path]
		if !ok {
			t.Errorf("unexpected GET %s", path)
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(path, "/mapping") {
			mappings.Add(1)
		}
		calls.Add(1)
		fmt.Fprint(w, strings.NewReplacer(wb06D33Merchant, merchant, "example.invalid/MLM", "articulo.mercadolibre.com.mx/MLM").Replace(string(raw)))
	}))
	defer server.Close()
	s.apiURL, s.client = server.URL, server.Client()
	input := CopyBatchInput{RequestID: f.input.RequestID}
	for _, row := range sample.Rows {
		input.Selections = append(input.Selections, CopyBatchSelectionInput{store, row.Scope.Site, row.Scope.Logistic, row.Item})
	}
	id, err := s.createCopyBatchRecord(ctx, f.owner, input)
	if err != nil {
		t.Fatal(err)
	}
	coordinator, err := s.claimCopyBatchCoordinatorTask(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.runCopyBatchCoordinator(ctx, coordinator); err != nil {
		t.Fatal(err)
	}
	mappings.Store(0)
	calls.Store(0)
	for step, want := range []int32{200, 200, 101, 104} {
		if step > 0 {
			if _, err = s.db.Exec(ctx, `UPDATE app.meli_copy_tasks SET next_due_at=now() WHERE batch_id=$1 AND state='retry_wait'`, id); err != nil {
				t.Fatal(err)
			}
		}
		before := calls.Load()
		started := time.Now()
		if claimed, err := s.processCopyBatchChild(ctx); err != nil || !claimed {
			t.Fatalf("step %d claimed=%t err=%v", step, claimed, err)
		}
		var state string
		var reserved, checkpoint int
		if err = s.db.QueryRow(ctx, `SELECT state,provider_get_attempts_reserved,COALESCE(octet_length(checkpoint),0) FROM app.meli_copy_tasks WHERE batch_id=$1 AND task_kind='batch_group_copy'`, id).Scan(&state, &reserved, &checkpoint); err != nil {
			t.Fatal(err)
		}
		used := calls.Load() - before
		t.Logf("100 members step %d elapsed=%v GET=%d total=%d mappings=%d checkpoint=%d state=%s", step, time.Since(started), used, reserved, mappings.Load(), checkpoint, state)
		if used != want || reserved != int(calls.Load()) {
			t.Fatal("unexpected GET count")
		}
		if step < 3 {
			if state != "retry_wait" || checkpoint == 0 || mappings.Load() != 0 {
				t.Fatal("invalid source checkpoint")
			}
		} else if state != "completed" || checkpoint != 0 || mappings.Load() != 100 {
			t.Fatal("fresh proof did not complete in a single step")
		}
	}
}
