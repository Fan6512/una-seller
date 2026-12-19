package notifications

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Stage 2 first slice: execute against the existing migrated receipt/job
// relations, using a candidate ledger in a rollback-only transaction.
// Do not register this DDL or wire it to the live receiver.
const b1bLedgerDDL = `
CREATE TABLE app.wh_b1b_bucket (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    epoch uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    store_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    application_id text NOT NULL,
    UNIQUE (store_id,owner_user_id,application_id),
    FOREIGN KEY (store_id,owner_user_id)
        REFERENCES app.meli_store_connections(id,owner_user_id) ON DELETE RESTRICT,
    official_limit integer NOT NULL CHECK (official_limit BETWEEN 0 AND 20000),
    compensation_limit integer NOT NULL CHECK (compensation_limit BETWEEN 0 AND 20000),
    active_limit integer NOT NULL CHECK (active_limit BETWEEN 0 AND envelope),
    envelope integer NOT NULL CHECK (envelope BETWEEN 0 AND 20000),
    official_used integer NOT NULL DEFAULT 0 CHECK (official_used BETWEEN 0 AND official_limit),
    compensation_used integer NOT NULL DEFAULT 0 CHECK (compensation_used BETWEEN 0 AND compensation_limit),
    active_used integer NOT NULL DEFAULT 0 CHECK (active_used BETWEEN 0 AND active_limit),
    dead_used integer NOT NULL DEFAULT 0 CHECK (dead_used >= 0),
    CHECK (active_used + dead_used <= envelope)
);
ALTER TABLE app.wh_b1b_bucket ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.wh_b1b_bucket FROM PUBLIC;
`

// A candidate admission transaction for the scoped stage-2 case only.
// The receipt identity is unchanged. Use two statements for job insert vs
// generation update: an actual INSERT row count, not xmax or accepted_new,
// distinguishes the extra active resource. The existing global transaction
// guard is retained for this slice; phase 3 replaces it only after joint tests.
func b1bAdmit(ctx context.Context, tx pgx.Tx, store, owner, parent, child, resource, key, source string) error {
	if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO app.meli_notification_inbox
		    (store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,
		     topic,resource_id,event_key,source_received_at,source)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,clock_timestamp(),$9)
		ON CONFLICT (store_id,owner_user_id,application_id,notification_user_id,topic,resource_id,event_key)
		DO NOTHING`, store, owner, parent, testApp, child, testOrder, resource, key, source)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	tag, err = tx.Exec(ctx, `
		INSERT INTO app.meli_notification_jobs
		    (store_id,owner_user_id,parent_seller_id,application_id,notification_user_id,topic,resource_id)
		VALUES($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (store_id,owner_user_id,parent_seller_id,application_id,topic,resource_id)
		WHERE dead_at IS NULL DO NOTHING`, store, owner, parent, testApp, child, testOrder, resource)
	if err != nil {
		return err
	}
	active := tag.RowsAffected()
	if active == 0 {
		tag, err = tx.Exec(ctx, `
			UPDATE app.meli_notification_jobs
			SET generation=generation+1,notification_user_id=$5,attempts=0,
			    pending_since=clock_timestamp(),last_failure=NULL
			WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller_id=$3
			  AND application_id=$4 AND topic=$6 AND resource_id=$7 AND dead_at IS NULL`,
			store, owner, parent, testApp, child, testOrder, resource)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("B1B candidate active job changed")
		}
	}
	tag, err = tx.Exec(ctx, `
		UPDATE app.wh_b1b_bucket SET
		  official_used=official_used+CASE WHEN $4='compensation' THEN 0 ELSE 1 END,
		  compensation_used=compensation_used+CASE WHEN $4='compensation' THEN 1 ELSE 0 END,
		  active_used=active_used+$5::integer
		WHERE store_id=$1 AND owner_user_id=$2 AND application_id=$3`, store, owner, testApp, source, active)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("B1B candidate missing allocation")
	}
	return err
}

func TestWHPerfB1BReceiptJobConservation(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(b1bLedgerDDL, pgx.QueryExecModeSimpleProtocol)
	// Synthetic allocation only; no proposed production quantities.
	exec(`INSERT INTO app.wh_b1b_bucket
		(store_id,owner_user_id,application_id,official_limit,compensation_limit,active_limit,envelope)
		VALUES ($1,$2,$5,2,1,1,1),($3,$4,$5,2,1,2,2)`,
		testStoreA, testOwnerA, testStoreB, testOwnerB, testApp)
	var ro, rc, a, envelope int
	if err := tx.QueryRow(ctx, `SELECT sum(official_limit),sum(compensation_limit),sum(active_limit),sum(envelope)
		FROM app.wh_b1b_bucket`).Scan(&ro, &rc, &a, &envelope); err != nil ||
		ro != 4 || rc != 2 || a != 3 || envelope != 3 || ro+rc > queueCapacity || envelope > queueCapacity {
		t.Fatalf("allocation official=%d compensation=%d active=%d envelope=%d err=%v", ro, rc, a, envelope, err)
	}
	// Exact reconciliation on the same protected transaction snapshot.
	want := func(store string, official, compensation, active, dead int) {
		t.Helper()
		var actual, ledger [4]int
		err := tx.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM app.meli_notification_inbox i WHERE i.store_id=b.store_id AND i.owner_user_id=b.owner_user_id AND i.application_id=b.application_id AND source<>'compensation'),
			(SELECT count(*) FROM app.meli_notification_inbox i WHERE i.store_id=b.store_id AND i.owner_user_id=b.owner_user_id AND i.application_id=b.application_id AND source='compensation'),
			(SELECT count(*) FROM app.meli_notification_jobs j WHERE j.store_id=b.store_id AND j.owner_user_id=b.owner_user_id AND j.application_id=b.application_id AND dead_at IS NULL),
			(SELECT count(*) FROM app.meli_notification_jobs j WHERE j.store_id=b.store_id AND j.owner_user_id=b.owner_user_id AND j.application_id=b.application_id AND dead_at IS NOT NULL),
			official_used,compensation_used,active_used,dead_used
			FROM app.wh_b1b_bucket b WHERE store_id=$1 AND application_id=$2`, store, testApp).
			Scan(&actual[0], &actual[1], &actual[2], &actual[3], &ledger[0], &ledger[1], &ledger[2], &ledger[3])
		expected := [4]int{official, compensation, active, dead}
		if err != nil || actual != expected || ledger != expected {
			t.Fatalf("store=%s actual=%v ledger=%v expected=%v err=%v", store, actual, ledger, expected, err)
		}
	}
	admit := func(resource, key, source string, capacity bool) {
		t.Helper()
		exec("SAVEPOINT b1b_admit")
		err := b1bAdmit(ctx, tx, testStoreA, testOwnerA, testParentA, testChildA, resource, key, source)
		if capacity {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
				t.Fatalf("expected ledger check violation, got %v", err)
			}
			exec("ROLLBACK TO SAVEPOINT b1b_admit")
		} else if err != nil {
			t.Fatal(err)
		}
		exec("RELEASE SAVEPOINT b1b_admit")
	}
	k1 := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	k2 := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	k3 := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	want(testStoreA, 0, 0, 0, 0)
	admit("100", k1, "webhook", false)
	want(testStoreA, 1, 0, 1, 0)
	admit("100", k2, "webhook", false)
	want(testStoreA, 2, 0, 1, 0)
	admit("100", k2, "webhook", false) // duplicate at full receipt limit
	want(testStoreA, 2, 0, 1, 0)
	var generation int
	if err := tx.QueryRow(ctx, `SELECT generation FROM app.meli_notification_jobs
		WHERE store_id=$1 AND application_id=$2`, testStoreA, testApp).Scan(&generation); err != nil || generation != 2 {
		t.Fatalf("duplicate must not advance generation: %d %v", generation, err)
	}
	admit("100", k3, "webhook", true)
	want(testStoreA, 2, 0, 1, 0)
	admit("200", k3, "compensation", true) // receipt space, no job space
	want(testStoreA, 2, 0, 1, 0)
	want(testStoreB, 0, 0, 0, 0) // no implicit borrowing
	admit("100", k3, "compensation", false)
	want(testStoreA, 2, 1, 1, 0)
	// Terminal conversion uses the UPDATE's affected row count.
	exec(`WITH moved AS (
		UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()
		WHERE store_id=$1 AND application_id=$2 AND dead_at IS NULL AND resource_id='100'
		RETURNING store_id,owner_user_id,application_id
	) UPDATE app.wh_b1b_bucket b SET active_used=active_used-1,dead_used=dead_used+1
		FROM moved m WHERE (b.store_id,b.owner_user_id,b.application_id)=(m.store_id,m.owner_user_id,m.application_id)`,
		testStoreA, testApp)
	want(testStoreA, 2, 1, 0, 1)
	// Idempotent terminal reapplication cannot debit active again.
	exec(`WITH moved AS (
		UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()
		WHERE store_id=$1 AND application_id=$2 AND dead_at IS NULL AND resource_id='100'
		RETURNING store_id,owner_user_id,application_id
	) UPDATE app.wh_b1b_bucket b SET active_used=active_used-1,dead_used=dead_used+1
		FROM moved m WHERE (b.store_id,b.owner_user_id,b.application_id)=(m.store_id,m.owner_user_id,m.application_id)`,
		testStoreA, testApp)
	want(testStoreA, 2, 1, 0, 1)
	t.Log("B1B first slice: real migrated receipt/job rows; duplicate, merge, fixed bucket denial, rollback and A-to-D conservation")
}
