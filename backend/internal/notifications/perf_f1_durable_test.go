package notifications

import (
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Durable slot + completion proof candidate on synthetic rows. The real
// queue/Worker and B1A proof budget are deliberately not modified here.
func TestPERFF1DurableSlotAndProof(t *testing.T) {
	ctx, p := testDatabase(t)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_slots (id integer PRIMARY KEY, used integer NOT NULL CHECK(used BETWEEN 0 AND 1))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_jobs (id integer PRIMARY KEY, token text UNIQUE)`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_proof (operation text PRIMARY KEY, job_id integer NOT NULL, token text NOT NULL)`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_f1_proof,public.perf_f1_jobs,public.perf_f1_slots`)
	})
	mustExec(t, ctx, p, `INSERT INTO public.perf_f1_slots VALUES(1,0)`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_f1_jobs(id) VALUES(1),(2)`)
	busy := errors.New("durable execution slot exhausted")
	claim := func(id int, token string) error {
		return pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE public.perf_f1_jobs SET token=$2 WHERE id=$1 AND token IS NULL`, id, token)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return busy
			}
			tag, err = tx.Exec(ctx, `UPDATE public.perf_f1_slots SET used=used+1 WHERE id=1 AND used<1`)
			if err == nil && tag.RowsAffected() != 1 {
				return busy
			}
			return err
		})
	}
	if err := claim(1, "token-a"); err != nil {
		t.Fatal(err)
	}
	if err := claim(2, "token-b"); !errors.Is(err, busy) {
		t.Fatalf("second claimant=%v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_jobs WHERE id=2 AND token IS NULL`)
	assertCount(t, ctx, p, 1, `SELECT used FROM public.perf_f1_slots WHERE id=1`)
	// A failed attempt must roll back the proof, job deletion and slot release.
	finish := func(operation string, rollback bool) error {
		return pgx.BeginFunc(ctx, p.DB, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `DELETE FROM public.perf_f1_jobs WHERE id=1 AND token='token-a'`)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return errLeaseLost
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_proof VALUES($1,1,'token-a')`, operation); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE public.perf_f1_slots SET used=used-1 WHERE id=1`); err != nil {
				return err
			}
			if rollback {
				return busy
			}
			return nil
		})
	}
	if err := finish("op-a", true); !errors.Is(err, busy) {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_proof`)
	assertCount(t, ctx, p, 1, `SELECT used FROM public.perf_f1_slots WHERE id=1`)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_jobs WHERE id=1 AND token='token-a'`)
	if err := finish("op-a", false); err != nil {
		t.Fatal(err)
	}
	// Fresh transaction readback proves this particular operation, not just
	// absence of the job. Simulate discarding the successful client result.
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_proof WHERE operation='op-a' AND job_id=1 AND token='token-a'`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_proof WHERE operation='different-operation'`)
	if err := finish("op-a", false); !errors.Is(err, errLeaseLost) {
		t.Fatalf("repeat finish=%v", err)
	}
	assertCount(t, ctx, p, 0, `SELECT used FROM public.perf_f1_slots WHERE id=1`)
	if err := claim(2, "token-b"); err != nil {
		t.Fatal(err)
	}
	assertCount(t, ctx, p, 1, `SELECT used FROM public.perf_f1_slots WHERE id=1`)
	t.Log("PERF-F1 durable slot rollback, exact operation readback, replay fence and reuse PASS")
}

// R07 post-final-CAS delay: the job row remains exclusively locked past the
// original expiry. This uses real PG locks/clock but a synthetic job and an
// injected delay BEFORE COMMIT, not a measured slow WAL flush or lost reply.
func TestPERFF1PostCASDelay(t *testing.T) {
	ctx, p := testDatabase(t)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_cas_job (id integer PRIMARY KEY, token text NOT NULL, generation bigint NOT NULL, lease_until timestamptz NOT NULL)`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_cas_proof (id integer PRIMARY KEY, token text NOT NULL, generation bigint NOT NULL)`)
	t.Cleanup(func() { mustExec(t, ctx, p, `DROP TABLE public.perf_f1_cas_proof,public.perf_f1_cas_job`) })
	mustExec(t, ctx, p, `INSERT INTO public.perf_f1_cas_job VALUES(1,'old',1,clock_timestamp()+interval '1 minute')`)
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var deadline time.Time
	if err := tx.QueryRow(ctx, `UPDATE public.perf_f1_cas_job SET lease_until=clock_timestamp()+interval '2 seconds' WHERE id=1 RETURNING lease_until`).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	// Prepare all side effects before the final protected CAS.
	if _, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_cas_proof VALUES(1,'old',1)`); err != nil {
		t.Fatal(err)
	}
	tag, err := tx.Exec(ctx, `DELETE FROM public.perf_f1_cas_job WHERE id=1 AND token='old' AND generation=1 AND lease_until>clock_timestamp()`)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("final CAS affected=%d err=%v", tag.RowsAffected(), err)
	}
	casAt := time.Now()
	if _, err := tx.Exec(ctx, `SELECT pg_sleep(GREATEST(0,EXTRACT(EPOCH FROM ($1::timestamptz-clock_timestamp())))+0.05)`, deadline); err != nil {
		t.Fatal(err)
	}
	other, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(ctx)
	var id int
	err = other.QueryRow(ctx, `SELECT id FROM public.perf_f1_cas_job WHERE id=1 FOR UPDATE SKIP LOCKED`).Scan(&id)
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("competitor obtained job during post-CAS delay: %v", err)
	}
	if err := other.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	commitAt := time.Now()
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	commitElapsed := time.Since(commitAt)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_cas_job`)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_cas_proof WHERE id=1 AND token='old' AND generation=1`)
	t.Logf("PERF-F1 R07 post-CAS injected delay=%s commit_roundtrip=%s competitor_fenced=PASS", commitAt.Sub(casAt), commitElapsed)
}
