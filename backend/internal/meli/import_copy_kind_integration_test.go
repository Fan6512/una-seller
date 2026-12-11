package meli

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Batch fixtures exist intentionally, but the real single service must not
// claim, settle, replay, expose or cancel either batch kind.
func TestWB06D35ASingleCopyKindIsolation(t *testing.T) {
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
	defer tx.Rollback(groupCtx)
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
