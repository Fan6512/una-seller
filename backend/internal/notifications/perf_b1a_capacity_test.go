package notifications

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

// B1A first slice: a synthetic ledger, never called by production writers.
// The transaction owns the actual resource row and then the capacity delta.
func TestPERFB1AExactCapacity(t *testing.T) {
	ctx, p := testDatabase(t)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_b1a_budget (
		bucket integer PRIMARY KEY, allocated integer NOT NULL, active integer NOT NULL DEFAULT 0,
		dead integer NOT NULL DEFAULT 0, CHECK(active>=0 AND dead>=0 AND active+dead<=allocated))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_b1a_resource (
		id integer PRIMARY KEY, bucket integer NOT NULL, terminal boolean NOT NULL DEFAULT false)`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_b1a_budget(bucket,allocated) VALUES(1,4),(2,4)`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_b1a_resource,public.perf_b1a_budget`)
	})
	admit := func(id, bucket int) error {
		return pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `INSERT INTO public.perf_b1a_resource(id,bucket) VALUES($1,$2) ON CONFLICT DO NOTHING`, id, bucket)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			tag, err = tx.Exec(ctx, `UPDATE public.perf_b1a_budget SET active=active+1 WHERE bucket=$1 AND active+dead<allocated`, bucket)
			if err == nil && tag.RowsAffected() != 1 {
				return ErrCapacity
			}
			return err
		})
	}
	var wg sync.WaitGroup
	results := make(chan error, 12)
	for i := 1; i <= 12; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			results <- admit(id, 1)
		}(i)
	}
	wg.Wait()
	close(results)
	accepted := 0
	for err := range results {
		if err == nil {
			accepted++
		} else if !errors.Is(err, ErrCapacity) {
			t.Fatal(err)
		}
	}
	if accepted != 4 {
		t.Fatalf("accepted=%d want=4", accepted)
	}
	assertCount(t, ctx, p, 4, `SELECT count(*) FROM public.perf_b1a_resource WHERE bucket=1`)
	assertCount(t, ctx, p, 4, `SELECT active FROM public.perf_b1a_budget WHERE bucket=1`)
	var id int
	if err := p.DB.QueryRow(ctx, `SELECT min(id) FROM public.perf_b1a_resource WHERE bucket=1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := admit(id, 1); err != nil {
		t.Fatal(err)
	}
	if err := admit(100, 2); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE public.perf_b1a_resource SET terminal=true WHERE id=$1`, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE public.perf_b1a_budget SET active=active-1,dead=dead+1 WHERE bucket=1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 3, `SELECT active FROM public.perf_b1a_budget WHERE bucket=1`)
	assertCount(t, ctx, p, 1, `SELECT dead FROM public.perf_b1a_budget WHERE bucket=1`)
	if err := admit(101, 1); !errors.Is(err, ErrCapacity) {
		t.Fatalf("terminal envelope failed: %v", err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_b1a_resource WHERE id=101`)
	t.Log("PERF-B1A concurrent hard envelope, full duplicate, terminal conversion and rollback PASS")
}

// R02 first slice: each claim needs its own operation reservation in addition
// to the recovery reservation. Exhaustion cannot consume that recovery space.
func TestPERFB1AProofReservation(t *testing.T) {
	ctx, p := testDatabase(t)
	err := pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE b1a_proof_budget (
			used integer NOT NULL, reserved integer NOT NULL, cap integer NOT NULL,
			CHECK(used>=0 AND reserved>=0 AND used+reserved<=cap)) ON COMMIT DROP`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO b1a_proof_budget VALUES(0,1,3)`); err != nil {
			return err
		}
		change := func(query string, want int64) {
			t.Helper()
			tag, err := tx.Exec(ctx, query)
			if err != nil || tag.RowsAffected() != want {
				t.Fatalf("proof transition affected=%d want=%d err=%v", tag.RowsAffected(), want, err)
			}
		}
		for i := 0; i < 2; i++ {
			change(`UPDATE b1a_proof_budget SET reserved=reserved+1 WHERE used+reserved<cap`, 1)
			change(`UPDATE b1a_proof_budget SET reserved=reserved-1,used=used+1 WHERE reserved>1`, 1)
		}
		change(`UPDATE b1a_proof_budget SET reserved=reserved+1 WHERE used+reserved<cap`, 0)
		change(`UPDATE b1a_proof_budget SET reserved=reserved-1,used=used+1 WHERE reserved=1`, 1)
		var used, reserved int
		if err := tx.QueryRow(ctx, `SELECT used,reserved FROM b1a_proof_budget`).Scan(&used, &reserved); err != nil {
			return err
		}
		if used != 3 || reserved != 0 {
			t.Fatalf("proof used=%d reserved=%d", used, reserved)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Log("PERF-B1A proof budget exhaustion and reserved recovery conversion PASS")
}
