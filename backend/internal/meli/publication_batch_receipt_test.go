package meli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPublicationBatchReceiptPostgres(t *testing.T) {
	s, db, owner, store := setupRefreshTest(t)
	s.cfg.PublicationWorkerEnabled = true
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	if err := s.CheckPublicationWorkerSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections SET publication_enabled=true, operations_enabled=true, read_only_protection=false WHERE id=$1`, store); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM app.cbt_publication_jobs WHERE owner_user_id=$1`,
			`DELETE FROM app.cbt_publication_batch_seals WHERE owner_user_id=$1`,
			`DELETE FROM app.own_products WHERE owner_user_id=$1`,
		} {
			if _, err := db.Exec(context.Background(), q, owner); err != nil {
				t.Error(err)
			}
		}
	})
	uuid := func() string {
		t.Helper()
		var id string
		if err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	product := func() string {
		t.Helper()
		var id string
		if err := db.QueryRow(ctx, `INSERT INTO app.own_products
 (owner_user_id,source_platform,source_site,source_url,source_title,title)
 VALUES($1,'amazon','US','https://example.invalid/publication-receipt','source','synthetic')
 RETURNING id::text`, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	newBatch := func(id string, products ...string) PublicationBatch {
		t.Helper()
		var b PublicationBatch
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"batch_id":%q,"settings":{"store_id":%q,"site_ids":["MLB","MLM"],"title_mode":"platform_auto"},"items":[{"product_id":%q,"expected_revision":1}]}`, id, store, products[0])), &b); err != nil {
			t.Fatal(err)
		}
		for _, p := range products[1:] {
			b.Items = append(b.Items, b.Items[0])
			b.Items[len(b.Items)-1].Product = p
		}
		return b
	}
	check := func(id, status string, close bool, products int) PublicationBatchReceipt {
		t.Helper()
		got, err := s.PublicationBatchReceipt(ctx, owner, id, close)
		if err != nil || got.ID != id || got.Status != status || len(got.Admitted) != products {
			t.Fatalf("batch=%s want %s/products=%d, got %+v %v", id, status, products, got, err)
		}
		if status == "registered" {
			if got.StoreID != store || len(got.Jobs) != products*2 {
				t.Fatalf("registered batch projection incomplete: %+v", got)
			}
			for _, j := range got.Jobs {
				if j.ID != id || j.StoreID != store || len(j.RequestedSites) != 2 || j.RequestedSites[0] != "MLB" || j.RequestedSites[1] != "MLM" {
					t.Fatalf("wrong scope: %+v", j)
				}
			}
		} else if got.StoreID != "" || len(got.Jobs) != 0 {
			t.Fatalf("unexpected projection: %+v", got)
		}
		return got
	}

	t.Run("rolled_back_conflict_and_explicit_close", func(t *testing.T) {
		id, p := uuid(), product()
		b := newBatch(id, p)
		b.Settings.RulesRevision = 1 // Rules at revision 0: reject/rollback.
		if err := s.QueuePublication(ctx, owner, &b); !errors.Is(err, ErrPublicationConflict) {
			t.Fatalf("wanted preflight conflict, got %v", err)
		}
		check(id, "not_registered", false, 0)
		check(id, "sealed", true, 0)
		check(id, "sealed", true, 0) // replay the same recovery, not a second batch.
		check(id, "sealed", false, 0)
		b.Settings.RulesRevision = 0
		if err := s.QueuePublication(ctx, owner, &b); !errors.Is(err, ErrPublicationConflict) {
			t.Fatalf("sealed late submission was not rejected: %v", err)
		}
		// The database also fences a direct/old-binary insert that has not
		// learned about the sealing API.
		_, err := db.Exec(ctx, `INSERT INTO app.cbt_publication_jobs
 (owner_user_id,batch_id,own_product_id,store_id,position,settings,targets)
 VALUES($1,$2,$3,$4,0,'{"site_ids":["MLB"]}','{"MLB":-1}')`, owner, id, p, store)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Fatalf("old writer bypassed fence: %v", err)
		}
		var otherOwner string
		if err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&otherOwner); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, `INSERT INTO app.users(id) VALUES($1)`, otherOwner); err != nil {
			t.Fatal(err)
		}
		defer db.Exec(context.Background(), `DELETE FROM app.users WHERE id=$1`, otherOwner)
		got, err := s.PublicationBatchReceipt(ctx, otherOwner, id, false)
		if err != nil || got.Status != "not_registered" {
			t.Fatalf("cross-owner seal disclosure: %+v %v", got, err)
		}
	})

	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprintf("archive_wins_against_admission_retry_%t", retry), func(t *testing.T) {
			id, p := uuid(), product()
			b := newBatch(id, p)
			if retry {
				if err := s.QueuePublication(ctx, owner, &b); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=true WHERE owner_user_id=$1 AND batch_id=$2`, owner, id); err != nil {
					t.Fatal(err)
				}
				b = PublicationBatch{}
				if err := json.Unmarshal([]byte(fmt.Sprintf(`{"batch_id":%q,"retry":[{"product_id":%q,"generation":0,"revision":1,"sites":{"MLB":-1}}]}`, id, p)), &b); err != nil {
					t.Fatal(err)
				}
			}
			archiver, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer archiver.Rollback(ctx)
			if _, err = archiver.Exec(ctx, `UPDATE app.own_products SET archived_at=now(),revision=revision+1 WHERE id=$1`, p); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { result <- s.QueuePublication(ctx, owner, &b) }()
			deadline := time.Now().Add(3 * time.Second)
			for {
				var waiting bool
				if err = archiver.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks l WHERE NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(l.pid)))`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("admission did not wait for archive")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err = archiver.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if err = <-result; !errors.Is(err, ErrPublicationConflict) {
				t.Fatal("admitted archived product", err)
			}
			var jobs int
			if err = db.QueryRow(ctx, `SELECT count(*) FROM app.cbt_publication_jobs WHERE batch_id=$1 AND (NOT done OR generation<>0)`, id).Scan(&jobs); err != nil || jobs != 0 {
				t.Fatal("archive left runnable jobs", jobs, err)
			}
		})
	}

	t.Run("close_wins_against_request_waiting_for_store", func(t *testing.T) {
		id, p := uuid(), product()
		b := newBatch(id, p)
		blocker, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer blocker.Rollback(ctx)
		if _, err = blocker.Exec(ctx, `SELECT id FROM app.meli_store_connections WHERE id=$1 FOR UPDATE`, store); err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() { result <- s.QueuePublication(ctx, owner, &b) }()
		deadline := time.Now().Add(3 * time.Second)
		for {
			var waiting bool
			err = db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND pid<>pg_backend_pid() AND query ILIKE '%publication_enabled%' AND query ILIKE '%FOR SHARE%')`).Scan(&waiting)
			if err != nil {
				t.Fatal(err)
			}
			if waiting {
				break
			}
			select {
			case err := <-result:
				t.Fatalf("admission did not wait for store: %v", err)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("original admission never reached locked store")
			}
			time.Sleep(10 * time.Millisecond)
		}
		check(id, "not_registered", false, 0)
		check(id, "sealed", true, 0)
		if err = blocker.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case err = <-result:
			if !errors.Is(err, ErrPublicationConflict) {
				t.Fatalf("late admission accepted: %v", err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		check(id, "sealed", false, 0)
	})

	t.Run("registration_wins_and_timeout_never_seals", func(t *testing.T) {
		id, p := uuid(), product()
		original, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer original.Rollback(ctx)
		// Simulate original transaction after job INSERT, before durable
		// acknowledgement. The trigger holds the original UUID lock.
		_, err = original.Exec(ctx, `INSERT INTO app.cbt_publication_jobs
 (owner_user_id,batch_id,own_product_id,store_id,position,settings,targets)
 VALUES($1,$2,$3,$4,0,'{"site_ids":["MLB","MLM"]}','{"MLB":-1,"MLM":-1}')`, owner, id, p, store)
		if err != nil {
			t.Fatal(err)
		}
		check(id, "not_registered", false, 0)
		waitCtx, stop := context.WithTimeout(ctx, 75*time.Millisecond)
		_, err = s.PublicationBatchReceipt(waitCtx, owner, id, true)
		stop()
		if err == nil {
			t.Fatal("reported a sealed receipt before the original transaction finished")
		}
		// A recovery that actually waited for the original COMMIT must use a
		// fresh post-lock snapshot, not the pre-lock missing observation.
		type result struct {
			receipt PublicationBatchReceipt
			err     error
		}
		waiter := make(chan result, 1)
		go func() {
			r, e := s.PublicationBatchReceipt(ctx, owner, id, true)
			waiter <- result{r, e}
		}()
		deadline := time.Now().Add(3 * time.Second)
		for {
			var blocked bool
			err = db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database()
 AND wait_event_type='Lock' AND wait_event='advisory' AND pid<>pg_backend_pid()
 AND query ILIKE '%pg_advisory_xact_lock%')`).Scan(&blocked)
			if err != nil {
				t.Fatal(err)
			}
			if blocked {
				break
			}
			select {
			case r := <-waiter:
				t.Fatalf("recovery did not wait: %+v", r)
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("recovery never reached advisory lock")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err = original.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case r := <-waiter:
			if r.err != nil || r.receipt.Status != "registered" {
				t.Fatalf("post-lock snapshot did not see original commit: %+v", r)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		got := check(id, "registered", true, 1)
		if got.Jobs[0].Done || got.Jobs[1].Done {
			t.Fatal("recovery cancelled an owned live job")
		}
		if _, err = db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=true WHERE owner_user_id=$1 AND batch_id=$2`, owner, id); err != nil {
			t.Fatal(err)
		}
		var sealed bool
		if err = db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_batch_seals WHERE owner_user_id=$1 AND batch_id=$2)`, owner, id).Scan(&sealed); err != nil || sealed {
			t.Fatalf("registered UUID sealed: %t %v", sealed, err)
		}
	})

	t.Run("registered_batch_outside_history_window", func(t *testing.T) {
		p := product()
		id := uuid()
		b := newBatch(id, p)
		if err := s.QueuePublication(ctx, owner, &b); err != nil {
			t.Fatal(err)
		}
		wait := check(id, "registered", false, 1)
		if wait.Jobs[0].State != "queued" {
			t.Fatalf("expected queued job: %+v", wait)
		}
		if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=true,created_at=clock_timestamp()-interval '1 day'
 WHERE owner_user_id=$1 AND batch_id=$2`, owner, id); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 11; i++ {
			newID := uuid()
			b := newBatch(newID, p)
			if err := s.QueuePublication(ctx, owner, &b); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET done=true WHERE owner_user_id=$1 AND batch_id=$2`, owner, newID); err != nil {
				t.Fatal(err)
			}
		}
		history, err := s.PublicationJobs(ctx, owner, 0)
		if err != nil || len(history) != 20 {
			t.Fatalf("history %d %v", len(history), err)
		}
		for _, r := range history {
			if r.ID == id {
				t.Fatal("test did not leave the recent history window")
			}
		}
		got := check(id, "registered", false, 1)
		for _, r := range got.Jobs {
			if !r.Done || r.State != "not_submitted" || r.Retry == nil || *r.Retry != -1 {
				t.Fatalf("old scope not recovered: %+v", r)
			}
		}
	})

	t.Run("rls_filtered_absence_is_not_evidence", func(t *testing.T) {
		id := uuid()
		check(id, "sealed", true, 0)
		role := "una_seal_fixture_" + strings.ReplaceAll(uuid(), "-", "")
		if _, err := db.Exec(ctx, "CREATE ROLE "+role+" NOLOGIN"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			for _, q := range []string{
				"REVOKE SELECT,INSERT ON app.cbt_publication_batch_seals,app.cbt_publication_jobs FROM " + role,
				"REVOKE USAGE ON SCHEMA app FROM " + role,
				"DROP ROLE " + role,
			} {
				if _, err := db.Exec(context.Background(), q); err != nil {
					t.Error(err)
				}
			}
		})
		if _, err := db.Exec(ctx, "GRANT USAGE ON SCHEMA app TO "+role); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, "GRANT SELECT,INSERT ON app.cbt_publication_batch_seals,app.cbt_publication_jobs TO "+role); err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, "SET LOCAL ROLE "+role); err != nil {
			t.Fatal(err)
		}
		var filtered bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM app.cbt_publication_batch_seals WHERE owner_user_id=$1 AND batch_id=$2)`, owner, id).Scan(&filtered); err != nil || filtered {
			t.Fatalf("fixture RLS did not hide sealed row: %t %v", filtered, err)
		}
		if _, err = tx.Exec(ctx, "SET LOCAL row_security=off"); err != nil {
			t.Fatal(err)
		}
		got, err := readPublicationBatch(ctx, tx, owner, id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("RLS-filtered absence did not fail closed as access unavailable: %+v %v", got, err)
		}
	})

	t.Run("seal_requires_exact_insert_trigger", func(t *testing.T) {
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err = checkPublicationBatchFence(ctx, tx); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, `DROP TRIGGER cbt_publication_reject_sealed_batch ON app.cbt_publication_jobs;
 CREATE TRIGGER cbt_publication_reject_sealed_batch BEFORE UPDATE ON app.cbt_publication_jobs
 FOR EACH ROW EXECUTE FUNCTION app.reject_sealed_publication_batch()`); err != nil {
			t.Fatal(err)
		}
		if err = checkPublicationBatchFence(ctx, tx); !errors.Is(err, ErrPublicationReceiptFence) {
			t.Fatalf("wrong trigger event passed seal gate: %v", err)
		}
	})

	t.Run("complete_admission_excludes_only_skipped_products", func(t *testing.T) {
		p, q := product(), product()
		first := newBatch(uuid(), p)
		if err := s.QueuePublication(ctx, owner, &first); err != nil {
			t.Fatal(err)
		}
		second := newBatch(uuid(), p, q)
		if err := s.QueuePublication(ctx, owner, &second); err != nil || second.Busy != 1 {
			t.Fatalf("mixed admission: busy=%d %v", second.Busy, err)
		}
		got := check(second.ID, "registered", false, 1)
		if got.Admitted[0] != q {
			t.Fatalf("unexpected admitted product: %+v", got.Admitted)
		}
		if _, err := db.Exec(ctx, `UPDATE app.cbt_publication_jobs SET settings='{"site_ids":[]}' WHERE batch_id=$1 AND owner_user_id=$2`, second.ID, owner); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PublicationBatchReceipt(ctx, owner, second.ID, true); !errors.Is(err, ErrPublicationConflict) {
			t.Fatalf("damaged job scope was reported safe: %v", err)
		}
	})
}
