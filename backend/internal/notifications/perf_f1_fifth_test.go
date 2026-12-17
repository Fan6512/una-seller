package notifications

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Attach a candidate slot and exact proof to the real Worker.finish
// transaction via Apply. Claim-to-slot acquisition is NOT atomic here;
// production recovery and the R02 API remain a separate integration gate.
func TestPERFF1FifthRealFinishProof(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_fifth_slot (job_id uuid PRIMARY KEY, token uuid NOT NULL)`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_f1_fifth_proof (job_id uuid NOT NULL, token uuid NOT NULL, generation bigint NOT NULL, resource_id text NOT NULL, PRIMARY KEY(job_id,token))`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_f1_fifth_proof,public.perf_f1_fifth_slot`)
	})
	h := testReceiver(t, p)
	assertACK(t, h, 200, testOrder, "997001", testChildA, "f1-fifth")
	w := NewWorker(p, testApp, map[string]Prepare{testOrder: func(context.Context, Job) (VerifiedResource, error) {
		return VerifiedResource{}, errors.New("claim/finish fixture only")
	}})
	j, err := w.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, p, `INSERT INTO public.perf_f1_fifth_slot VALUES($1,$2)`, j.ID, j.leaseToken)
	other, err := pgxpool.NewWithConfig(ctx, p.DB.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	abort := errors.New("injected before commit")
	resource := func(fail bool) VerifiedResource {
		return VerifiedResource{Topic: j.Topic, ResourceID: j.ResourceID, SellerID: j.NotificationUserID,
			Apply: func(ctx context.Context, tx LocalWriter) error {
				tag, err := tx.Exec(ctx, `DELETE FROM public.perf_f1_fifth_slot WHERE job_id=$1 AND token=$2`, j.ID, j.leaseToken)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return errLeaseLost
				}
				if _, err := tx.Exec(ctx, `INSERT INTO public.perf_f1_fifth_proof VALUES($1,$2,$3,$4)`, j.ID, j.leaseToken, j.generation, j.ResourceID); err != nil {
					return err
				}
				if fail {
					return abort
				}
				return nil
			}}
	}
	if err := w.finish(ctx, j, resource(true)); !errors.Is(err, abort) {
		t.Fatalf("rollback error=%v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_fifth_slot WHERE job_id=$1 AND token=$2`, j.ID, j.leaseToken)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_fifth_proof`)
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1 AND lease_token=$2`, j.ID, j.leaseToken)
	if err := w.finish(ctx, j, resource(false)); err != nil {
		t.Fatal(err)
	}
	// Separate-pool readback models recovery after a lost client result.
	// This is not a wire-level COMMIT fault.
	var count int
	if err := pgx.BeginFunc(ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM public.perf_f1_fifth_proof WHERE job_id=$1 AND token=$2 AND generation=$3 AND resource_id=$4`, j.ID, j.leaseToken, j.generation, j.ResourceID).Scan(&count)
	}); err != nil || count != 1 {
		t.Fatalf("exact proof count=%d err=%v", count, err)
	}
	if err := w.finish(ctx, j, resource(false)); !errors.Is(err, errLeaseLost) {
		t.Fatalf("stale replay=%v", err)
	}
	assertCount(t, ctx, p, 1, `SELECT count(*) FROM public.perf_f1_fifth_proof`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_f1_fifth_slot`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM app.meli_notification_jobs WHERE id=$1`, j.ID)
	t.Log("PERF-F1 fifth real_finish_proof PASS rollback=true exact_readback=true stale_replay=true separate_pool=true")
}
