package notifications

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// E1 is a fixed two-bucket synthetic application counter, not the
// production R02/R06 ledger or a migration. Each shard is exact.
// All actual active deltas share an app transaction fence; a background
// admission takes its strongest (exclusive) mode from the outset.
var errA25EWaterline = errors.New("A2.5-E background application waterline")

type a25EDelta struct {
	receipts int
	active   int
	dead     int
}

func a25EFence(ctx context.Context, tx pgx.Tx, app int, exclusive bool) error {
	var isolation string
	if err := tx.QueryRow(ctx, "SHOW transaction_isolation").Scan(&isolation); err != nil {
		return err
	}
	if isolation != "read committed" {
		return errors.New("A2.5-E requires fresh READ COMMITTED statement snapshot")
	}
	q := "SELECT pg_advisory_xact_lock_shared(292050,$1::int)"
	if exclusive {
		q = "SELECT pg_advisory_xact_lock(292050,$1::int)"
	}
	_, err := tx.Exec(ctx, q, app)
	return err
}

func a25ECount(ctx context.Context, tx pgx.Tx, app int) (int, error) {
	var total, shards int
	err := tx.QueryRow(ctx, "SELECT coalesce(sum(active),0)::int,count(*)::int FROM public.perf_a25e_shard WHERE app=$1", app).Scan(&total, &shards)
	if err == nil && shards != 2 {
		err = errors.New("A2.5-E missing fixed shard")
	}
	return total, err
}

// Called only after every lower-rank resource/receipt/proof operation
// has finished. No late resource locks or shared-to-exclusive upgrade.
// Separate SQL after the exclusive fence obtains a fresh snapshot.
func a25EApply(ctx context.Context, tx pgx.Tx, app int, backgroundLength int, delta [2]a25EDelta) error {
	if backgroundLength > 0 || delta[0].active != 0 || delta[1].active != 0 {
		if err := a25EFence(ctx, tx, app, backgroundLength > 0); err != nil {
			return err
		}
		if backgroundLength > 0 {
			active, err := a25ECount(ctx, tx, app)
			if err != nil {
				return err
			}
			if active+backgroundLength > 32 {
				return errA25EWaterline
			}
		}
	}
	// Rank 5: application shard rows first, then bucket rows, both
	// in ascending order. No aggregate scan on the realtime delta path.
	for i, d := range delta {
		if d.active != 0 {
			if err := a2One(ctx, tx, "UPDATE public.perf_a25e_shard SET active=active+$3 WHERE app=$1 AND bucket=$2 AND active+$3>=0", app, i+1, d.active); err != nil {
				return err
			}
		}
	}
	for i, d := range delta {
		if d == (a25EDelta{}) {
			continue
		}
		if err := a2One(ctx, tx, `UPDATE public.perf_a2_budget SET receipts=receipts+$2,active=active+$3,dead=dead+$4,
			proof_reserved=proof_reserved+$3,proof_used=proof_used+$4 WHERE bucket=$1
			AND receipts+$2 BETWEEN 0 AND allocated AND active+$3>=0 AND dead+$4>=0
			AND active+dead+$3+$4<=allocated AND proof_reserved+$3>=0 AND proof_used+$4>=0
			AND proof_reserved+proof_used+$3+$4<=allocated`, i+1, d.receipts, d.active, d.dead); err != nil {
			return err
		}
	}
	return nil
}

// The fixture assumes immutable resource-to-bucket identity. Every page
// prelocks all resource keys before writing, in one stable order.
func a25EStage(ctx context.Context, tx pgx.Tx, source string, e a2Event) (a25EDelta, bool, error) {
	var d a25EDelta
	var bucket int
	var terminal bool
	err := tx.QueryRow(ctx, "SELECT bucket,terminal FROM public.perf_a2_job WHERE app=$1 AND resource=$2 FOR UPDATE", e.app, e.resource).Scan(&bucket, &terminal)
	isNew := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !isNew {
		return d, false, err
	}
	if !isNew && bucket != e.bucket {
		return d, false, errors.New("A2.5-E immutable bucket mismatch")
	}
	var duplicate bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM public.perf_a2_receipt WHERE app=$1 AND resource=$2 AND event=$3)", e.app, e.resource, e.event).Scan(&duplicate); err != nil {
		return d, false, err
	}
	if duplicate {
		if isNew {
			return d, false, errors.New("A2.5-E orphan receipt")
		}
		return d, true, nil
	}
	if source == "compensation" && !isNew {
		// Synthetic existing-resource suppression; cooldown and actual
		// source/coverage identity require real-path verification.
		return d, true, nil
	}
	if terminal {
		return d, false, errors.New("A2.5-E terminal lifecycle outside fixture")
	}
	if isNew {
		if err := a2One(ctx, tx, "INSERT INTO public.perf_a2_job(app,resource,bucket,generation) VALUES($1,$2,$3,1)", e.app, e.resource, e.bucket); err != nil {
			return d, false, err
		}
		d.active = 1
	} else if err := a2One(ctx, tx, "UPDATE public.perf_a2_job SET generation=generation+1 WHERE app=$1 AND resource=$2", e.app, e.resource); err != nil {
		return d, false, err
	}
	if err := a2One(ctx, tx, "INSERT INTO public.perf_a2_receipt VALUES($1,$2,$3,$4)", e.app, e.resource, e.event, e.bucket); err != nil {
		return d, false, err
	}
	d.receipts = 1
	return d, false, nil
}

func a25EPrepare(ctx context.Context, tx pgx.Tx, source string, events []a2Event) error {
	switch source {
	case "webhook", "compensation", "discovery":
		if len(events) != 1 {
			return errors.New("A2.5-E single-event source")
		}
	case "replay":
		if len(events) < 1 || len(events) > 32 {
			return errors.New("A2.5-E page length outside fixture")
		}
	default:
		return errors.New("A2.5-E invalid source")
	}
	app := events[0].app
	keys := make([]int, 0, len(events))
	for _, e := range events {
		if e.app != app || e.app < 1 || e.app > 2 || e.bucket < 1 || e.bucket > 2 || e.resource <= 0 || e.event <= 0 {
			return errors.New("A2.5-E invalid scope")
		}
		keys = append(keys, e.resource)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	for _, key := range keys {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+app, key); err != nil {
			return err
		}
	}
	var delta [2]a25EDelta
	for _, e := range events {
		d, covered, err := a25EStage(ctx, tx, source, e)
		if err != nil {
			return err
		}
		if covered && (source == "discovery" || source == "compensation") {
			return nil
		}
		delta[e.bucket-1].receipts += d.receipts
		delta[e.bucket-1].active += d.active
	}
	length := 0
	if source != "webhook" {
		// Replay uses the conservative original length even for duplicates.
		length = len(events)
	}
	return a25EApply(ctx, tx, app, length, delta)
}

func a25EAdmit(ctx context.Context, db *pgxpool.Pool, source string, events ...a2Event) error {
	return pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		return a25EPrepare(ctx, tx, source, events)
	})
}

func a25ETerminal(ctx context.Context, db *pgxpool.Pool, e a2Event) error {
	if e.app < 1 || e.app > 2 || e.bucket < 1 || e.bucket > 2 || e.resource <= 0 {
		return errors.New("A2.5-E invalid terminal scope")
	}
	return pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1::int,$2::int)", 292020+e.app, e.resource); err != nil {
			return err
		}
		if err := a2One(ctx, tx, "UPDATE public.perf_a2_job SET terminal=true WHERE app=$1 AND resource=$2 AND bucket=$3 AND NOT terminal", e.app, e.resource, e.bucket); err != nil {
			return err
		}
		if err := a2One(ctx, tx, "INSERT INTO public.perf_a2_proof VALUES($1,$2,$3)", e.app, e.resource, e.bucket); err != nil {
			return err
		}
		var delta [2]a25EDelta
		delta[e.bucket-1] = a25EDelta{active: -1, dead: 1}
		return a25EApply(ctx, tx, e.app, 0, delta)
	})
}

func a25ESetup(t *testing.T, ctx context.Context, p PostgresInbox, small bool) {
	t.Helper()
	if small {
		a2Setup(t, ctx, p)
	} else {
		a2HotSetup(t, ctx, p)
	}
	// One-time fixture conversion, no mixed writers. The legacy scalar
	// is removed so accidental use of it fails rather than drifts.
	for _, q := range []string{
		"CREATE TABLE public.perf_a25e_shard(app integer NOT NULL,bucket integer NOT NULL,active integer NOT NULL CHECK(active>=0),PRIMARY KEY(app,bucket),CHECK(app BETWEEN 1 AND 2),CHECK(bucket BETWEEN 1 AND 2))",
		"INSERT INTO public.perf_a25e_shard SELECT a.app,b.bucket,(SELECT count(*)::int FROM public.perf_a2_job j WHERE j.app=a.app AND j.bucket=b.bucket AND NOT j.terminal) FROM public.perf_a2_app a CROSS JOIN public.perf_a2_budget b",
		"DROP TABLE public.perf_a2_app",
	} {
		mustExec(t, ctx, p, q)
	}
}

func a25ECheck(t *testing.T, ctx context.Context, p PostgresInbox, receipts, active, capacity int) {
	t.Helper()
	assertCount(t, ctx, p, 4, "SELECT count(*) FROM public.perf_a25e_shard")
	assertCount(t, ctx, p, active, "SELECT sum(active)::int FROM public.perf_a25e_shard")
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a25e_shard s WHERE s.active<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.app=s.app AND j.bucket=s.bucket AND NOT j.terminal)`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_job j LEFT JOIN public.perf_a25e_shard s USING(app,bucket) WHERE s.app IS NULL`)
	assertCount(t, ctx, p, 2, "SELECT count(*) FROM public.perf_a2_budget")
	assertCount(t, ctx, p, capacity, "SELECT sum(allocated)::int FROM public.perf_a2_budget")
	assertCount(t, ctx, p, receipts, "SELECT count(*) FROM public.perf_a2_receipt")
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_budget b WHERE
		b.receipts<>(SELECT count(*) FROM public.perf_a2_receipt r WHERE r.bucket=b.bucket) OR
		b.active<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND NOT j.terminal) OR
		b.dead<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND j.terminal) OR
		b.proof_reserved<>(SELECT count(*) FROM public.perf_a2_job j WHERE j.bucket=b.bucket AND NOT j.terminal) OR
		b.proof_used<>(SELECT count(*) FROM public.perf_a2_proof o WHERE o.bucket=b.bucket) OR b.proof_used<>b.dead`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_receipt r LEFT JOIN public.perf_a2_job j USING(app,resource) WHERE j.resource IS NULL OR j.bucket<>r.bucket`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_proof o LEFT JOIN public.perf_a2_job j USING(app,resource) WHERE j.resource IS NULL OR NOT j.terminal OR j.bucket<>o.bucket`)
	assertCount(t, ctx, p, 0, `SELECT count(*) FROM public.perf_a2_job j WHERE j.generation<>(SELECT count(*) FROM public.perf_a2_receipt r WHERE r.app=j.app AND r.resource=j.resource AND r.bucket=j.bucket)`)
}
