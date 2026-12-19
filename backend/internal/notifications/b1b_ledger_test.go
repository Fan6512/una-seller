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
    official_used integer NOT NULL DEFAULT 0 CONSTRAINT b1b_official_bound CHECK (official_used BETWEEN 0 AND official_limit),
    compensation_used integer NOT NULL DEFAULT 0 CONSTRAINT b1b_compensation_bound CHECK (compensation_used BETWEEN 0 AND compensation_limit),
    active_used integer NOT NULL DEFAULT 0 CONSTRAINT b1b_active_bound CHECK (active_used BETWEEN 0 AND active_limit),
    dead_used integer NOT NULL DEFAULT 0 CHECK (dead_used >= 0),
    CONSTRAINT b1b_envelope_bound CHECK (active_used + dead_used <= envelope)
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
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		// Official and missed-feed share retention; the short-retention
		// compensation namespace must not silently confirm a collision.
		var sameClass bool
		err = tx.QueryRow(ctx, `SELECT (source='compensation')=($8='compensation')
			FROM app.meli_notification_inbox WHERE store_id=$1 AND owner_user_id=$2
			  AND application_id=$3 AND notification_user_id=$4 AND topic=$5
			  AND resource_id=$6 AND event_key=$7`,
			store, owner, testApp, child, testOrder, resource, key, source).Scan(&sameClass)
		if err == nil && !sameClass {
			return errors.New("B1B candidate receipt retention conflict")
		}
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
			if !errors.As(err, &pgErr) || pgErr.Code != "23514" ||
				(pgErr.ConstraintName != "b1b_official_bound" &&
					pgErr.ConstraintName != "b1b_compensation_bound" &&
					pgErr.ConstraintName != "b1b_active_bound" &&
					pgErr.ConstraintName != "b1b_envelope_bound") {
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
	// A cross-retention collision must not confirm a short-lived receipt
	// as a durable official duplicate (or vice versa).
	exec("SAVEPOINT b1b_source")
	if err := b1bAdmit(ctx, tx, testStoreA, testOwnerA, testParentA, testChildA, "100", k1, "compensation"); err == nil {
		t.Fatal("expected retention class conflict")
	}
	exec("ROLLBACK TO SAVEPOINT b1b_source")
	exec("RELEASE SAVEPOINT b1b_source")
	want(testStoreA, 2, 1, 1, 0)

	// Two independent resources in bucket B expose UPDATE FROM's
	// multiple-source-row trap. Group actual affected rows before debiting.
	for _, resource := range []string{"100", "200"} {
		if err := b1bAdmit(ctx, tx, testStoreB, testOwnerB, testParentB, testChildB, resource, k1, "webhook"); err != nil {
			t.Fatal(err)
		}
	}
	want(testStoreB, 2, 0, 2, 0)
	terminal := func(store string) {
		t.Helper()
		var moved, recorded int
		err := tx.QueryRow(ctx, `WITH moved AS (
			UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp(),lease_token=NULL,lease_until=NULL
			WHERE store_id=$1 AND application_id=$2 AND dead_at IS NULL
			RETURNING store_id,owner_user_id,application_id
		), delta AS (
			SELECT store_id,owner_user_id,application_id,count(*)::integer AS n FROM moved
			GROUP BY store_id,owner_user_id,application_id
		), recorded AS (
			UPDATE app.wh_b1b_bucket b SET active_used=active_used-m.n,dead_used=dead_used+m.n
			FROM delta m WHERE (b.store_id,b.owner_user_id,b.application_id)=(m.store_id,m.owner_user_id,m.application_id)
			RETURNING m.n
		) SELECT (SELECT count(*) FROM moved),COALESCE((SELECT sum(n) FROM recorded),0)`,
			store, testApp).Scan(&moved, &recorded)
		if err != nil || moved != recorded {
			t.Fatalf("terminal moved=%d recorded=%d err=%v", moved, recorded, err)
		}
	}
	terminal(testStoreA)
	want(testStoreA, 2, 1, 0, 1)
	terminal(testStoreA)
	want(testStoreA, 2, 1, 0, 1)
	terminal(testStoreB)
	want(testStoreB, 2, 0, 0, 2)

	// Only actual expired dead rows release the original bucket envelope.
	exec(`UPDATE app.meli_notification_jobs SET dead_at=clock_timestamp()-interval '31 days'
		WHERE store_id=$1 AND resource_id='100'`, testStoreB)
	var removed, debited int
	err = tx.QueryRow(ctx, `WITH removed AS (
		DELETE FROM app.meli_notification_jobs
		WHERE store_id=$1 AND application_id=$2 AND dead_at<clock_timestamp()-interval '30 days'
		RETURNING store_id,owner_user_id,application_id
	), delta AS (
		SELECT store_id,owner_user_id,application_id,count(*)::integer AS n FROM removed
		GROUP BY store_id,owner_user_id,application_id
	), debited AS (
		UPDATE app.wh_b1b_bucket b SET dead_used=dead_used-m.n FROM delta m
		WHERE (b.store_id,b.owner_user_id,b.application_id)=(m.store_id,m.owner_user_id,m.application_id)
		RETURNING m.n
	) SELECT (SELECT count(*) FROM removed),COALESCE((SELECT sum(n) FROM debited),0)`,
		testStoreB, testApp).Scan(&removed, &debited)
	if err != nil || removed != 1 || debited != 1 {
		t.Fatalf("dead prune removed=%d debited=%d err=%v", removed, debited, err)
	}
	want(testStoreB, 2, 0, 0, 1)
	t.Log("B1B first slice: real migrated receipt/job rows; duplicate, merge, fixed bucket denial, rollback and A-to-D conservation")
}
