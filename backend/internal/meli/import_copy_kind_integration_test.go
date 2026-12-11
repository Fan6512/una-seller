package meli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The production claim query is intentionally global. Run this test in a
// disposable database so unrelated package fixtures can never be claimed or
// mutated by D3.5A/B assertions.
func useWB06D35AIsolatedTestDatabase(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required for isolated D3.5A/B PostgreSQL evidence")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(cfg.ConnConfig.Database, "_test") {
		t.Fatal("D3.5A requires a disposable _test database as its source")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.ConnectConfig(ctx, cfg.ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("wb06d35a_%d_test", time.Now().UnixNano())
	identifier := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier); err != nil {
		_ = admin.Close(ctx)
		t.Fatal(err)
	}
	target, err := url.Parse(dsn)
	if err != nil || (target.Scheme != "postgres" && target.Scheme != "postgresql") {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, _ = admin.Exec(cleanup, "DROP DATABASE "+identifier)
		_ = admin.Close(cleanup)
		t.Fatalf("TEST_DATABASE_URL must be a PostgreSQL URL: %v", err)
	}
	target.Path = "/" + name
	target.RawPath = ""
	t.Setenv("TEST_DATABASE_URL", target.String())
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP DATABASE "+identifier); err != nil {
			t.Errorf("drop isolated D3.5A database: %v", err)
		}
		if err := admin.Close(cleanup); err != nil {
			t.Errorf("close D3.5A admin connection: %v", err)
		}
	})
}

// Batch fixtures exist intentionally, but the real single service must not
// claim, settle, replay, expose or cancel either batch kind.
func TestWB06D35ASingleCopyKindIsolation(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	f, ctx := newWB06D34BFixture(t)
	g, groupCtx := newWB06D34BFixture(t)
	groupID, childID := g.releaseGroup(t, groupCtx)
	s := &Service{db: f.db, cfg: Config{CopyTasksEnabled: true}}
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		owner   string
		store   string
		request string
		task    string
	}{
		{f.owner, f.store, f.batch, f.coordinator},
		{g.owner, g.store, groupID, childID},
	} {
		input := CopyTaskInput{RequestID: tc.request, StoreID: tc.store, Site: "MLB", Logistic: "remote", ItemID: "MLB900001"}
		if _, err := s.StartCopyTask(ctx, tc.owner, input); !errors.Is(err, ErrCopyRequestConflict) {
			t.Fatalf("batch request ID replayed as single: %v", err)
		}
		if _, err := s.GetCopyTask(ctx, tc.owner, tc.task); !errors.Is(err, ErrCopyTaskNotFound) {
			t.Fatalf("batch task exposed by single status: %v", err)
		}
		if _, err := s.CancelCopyTask(ctx, tc.owner, tc.task); !errors.Is(err, ErrCopyTaskNotFound) {
			t.Fatalf("batch task accepted by single cancel: %v", err)
		}
		if changed, err := s.cancelCopyTask(ctx, tc.owner, tc.task); err != nil || changed {
			t.Fatalf("internal single cancellation changed batch: %t %v", changed, err)
		}
	}
	// Both batch kinds are due. Neither can be claimed with no single due.
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("batch claim accepted: %v", err)
	}
	var lease string
	if err := f.db.QueryRow(ctx, `UPDATE app.meli_copy_tasks SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second',failures=4
 WHERE id=$1::uuid RETURNING lease_token::text`, f.coordinator).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	var childLease string
	if err := g.db.QueryRow(groupCtx, `UPDATE app.meli_copy_tasks SET state='running',
 lease_token=gen_random_uuid(),lease_until=clock_timestamp()+interval '60 seconds',
 identity_recovery_state='pending',provider_get_attempts_reserved=1,failures=4
 WHERE id=$1::uuid RETURNING lease_token::text`, childID).Scan(&childLease); err != nil {
		t.Fatal(err)
	}
	// Even a live, matching batch lease cannot authorize the single path.
	c := copyTask{ID: childID, Owner: g.owner, Store: g.store, Merchant: g.merchant, Child: "987654",
		Item: "MLB900001", Lease: childLease, Scope: ListingScope{Site: "MLB", Logistic: "remote"}}
	tx, err := g.db.Begin(groupCtx)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockCopyLease(groupCtx, tx, c); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("single lease guard accepted batch child: %v", err)
	}
	if err := tx.Rollback(groupCtx); err != nil {
		t.Fatal(err)
	}
	if err := s.finishCopyStep(groupCtx, c, tokenSnapshot{}, nil, errors.New("synthetic failure")); !errors.Is(err, errCopyLeaseLost) {
		t.Fatalf("single finish path accepted batch child: %v", err)
	}
	if err := s.resolveCopyCompletion(groupCtx, c, tokenSnapshot{}, errors.New("synthetic unknown commit")); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("single readback path accepted batch child: %v", err)
	}
	if _, err := g.db.Exec(groupCtx, `UPDATE app.meli_copy_tasks SET lease_until=clock_timestamp()-interval '1 second'
 WHERE id=$1::uuid`, childID); err != nil {
		t.Fatal(err)
	}
	// A normal single task behind expired batch tasks still executes first.
	var singleID string
	if err := f.db.QueryRow(ctx, `INSERT INTO app.meli_copy_tasks
 (owner_user_id,request_id,store_id,merchant_id,child_seller_id,site_id,logistic_type,item_id,task_kind)
 VALUES($1::uuid,gen_random_uuid(),$2::uuid,$3,'987654','MLB','remote','MLB900004','single_copy')
 RETURNING id::text`, f.owner, f.store, f.merchant).Scan(&singleID); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.claimCopyTask(ctx)
	if err != nil || claimed.ID != singleID {
		t.Fatalf("single claim: id=%s err=%v", claimed.ID, err)
	}
	if _, err := s.claimCopyTask(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expired batch claim accepted: %v", err)
	}
	for _, tc := range []struct {
		task  string
		lease string
		gets  int
	}{
		{f.coordinator, lease, 0},
		{childID, childLease, 1},
	} {
		var state, token string
		var failures, gets int
		if err := f.db.QueryRow(ctx, `SELECT state,lease_token::text,failures,provider_get_attempts_reserved
 FROM app.meli_copy_tasks WHERE id=$1::uuid`, tc.task).Scan(&state, &token, &failures, &gets); err != nil ||
			state != "running" || token != tc.lease || failures != 4 || gets != tc.gets {
			t.Fatalf("batch state changed: state=%s failures=%d gets=%d err=%v", state, failures, gets, err)
		}
	}
	var marker string
	if err := g.db.QueryRow(groupCtx, `SELECT identity_recovery_state FROM app.meli_copy_tasks WHERE id=$1::uuid`, childID).Scan(&marker); err != nil || marker != "pending" {
		t.Fatalf("batch recovery marker changed: %q %v", marker, err)
	}
	if _, err := s.CancelCopyTask(ctx, f.owner, singleID); err != nil {
		t.Fatalf("single cancel regression: %v", err)
	}
}

func TestWB06D35AEnqueueWritesSingleCopyKind(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, owner, store := setupRefreshTest(t)
	s.cfg.CopyTasksEnabled = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		t.Fatal(err)
	}
	// Remove the database default so this test proves enqueueCopyTask writes
	// task_kind explicitly instead of silently relying on 0043's default.
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_tasks ALTER COLUMN task_kind DROP DEFAULT"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE app.meli_store_connections
 SET access_token_expires_at=clock_timestamp()+interval '30 minutes'
 WHERE id=$1::uuid AND owner_user_id=$2::uuid`, store, owner); err != nil {
		t.Fatal(err)
	}
	const request = "aa000000-0000-4000-8000-000000000051"
	out, err := s.StartCopyTask(ctx, owner, CopyTaskInput{
		RequestID: request, StoreID: store, Site: "MLB", Logistic: "remote", ItemID: "MLB900051",
	})
	if err != nil {
		t.Fatalf("single-copy start: %v", err)
	}
	var kind string
	if err := db.QueryRow(ctx, `SELECT task_kind FROM app.meli_copy_tasks
 WHERE id=$1::uuid AND owner_user_id=$2::uuid`, out.ID, owner).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != "single_copy" {
		t.Fatalf("new single task kind=%q want single_copy", kind)
	}
}

func TestWB06D35ASchemaPreflightRejectsPartial0043(t *testing.T) {
	useWB06D35AIsolatedTestDatabase(t)
	s, db, _, _ := setupRefreshTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		t.Fatalf("complete 0043 schema rejected: %v", err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_tasks ALTER COLUMN task_kind DROP DEFAULT"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCopyTaskSchema(ctx); err == nil {
		t.Fatal("partial 0043 schema without task_kind default was accepted")
	}
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_tasks ALTER COLUMN task_kind SET DEFAULT 'single_copy'"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		t.Fatalf("restored 0043 schema rejected: %v", err)
	}
	if _, err := db.Exec(ctx, "DROP TRIGGER meli_copy_tasks_batch_guard ON app.meli_copy_tasks"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCopyTaskSchema(ctx); err == nil {
		t.Fatal("0043 schema without the task batch-guard trigger was accepted")
	}
	if _, err := db.Exec(ctx, `CREATE TRIGGER meli_copy_tasks_batch_guard
 BEFORE INSERT OR UPDATE OR DELETE ON app.meli_copy_tasks
 FOR EACH ROW EXECUTE FUNCTION app.meli_copy_task_guard()`); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCopyTaskSchema(ctx); err != nil {
		t.Fatalf("restored task batch-guard trigger rejected: %v", err)
	}
	if _, err := db.Exec(ctx, "ALTER TABLE app.meli_copy_tasks DROP CONSTRAINT meli_copy_tasks_kind_association_check"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCopyTaskSchema(ctx); err == nil {
		t.Fatal("0043 schema without the kind association constraint was accepted")
	}
}

func TestWB06D35ADisableCopyTasksClosesService(t *testing.T) {
	s := &Service{cfg: Config{CopyTasksEnabled: true}}
	if !s.CopyTasksEnabled() {
		t.Fatal("fixture must start with copy tasks enabled")
	}
	s.DisableCopyTasks()
	if s.CopyTasksEnabled() {
		t.Fatal("copy task startup downgrade did not disable the service")
	}
	ctx := context.Background()
	if _, err := s.StartCopyTask(ctx, "", CopyTaskInput{}); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("disabled start returned %v", err)
	}
	if _, err := s.GetCopyTask(ctx, "", ""); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("disabled status returned %v", err)
	}
	if _, err := s.CancelCopyTask(ctx, "", ""); !errors.Is(err, ErrCopyTasksDisabled) {
		t.Fatalf("disabled cancel returned %v", err)
	}
}
