package notifications

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// R06 is a synthetic, test-only joint ledger. R/A/E/O are separate resource
// units: receipt, active, active+dead envelope, and outcome proof. Core and
// owner floors occupy disjoint buckets; every obligation in such a bucket
// counts toward its own floor once. Bucket 0 is unallocated escrow, not a
// hot-path admission bucket. The R02 adapter exercises joint deltas, not
// a replacement for the full R02 identity/fault fixture or production writer.
var errR06Fence = errors.New("R06 synthetic configuration or identity fence")

type r06Fixture struct {
	t   *testing.T
	ctx context.Context
	p   PostgresInbox
}

func newR06(t *testing.T) r06Fixture {
	t.Helper()
	ctx, p := testDatabase(t)
	var version int
	if err := p.DB.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("PERF-B1A PostgreSQL server_version_num=%d", version)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_bucket (
		id integer PRIMARY KEY, class text NOT NULL, owner_key text NOT NULL,
		epoch integer NOT NULL DEFAULT 1, retired boolean NOT NULL DEFAULT false,
		CHECK(class IN ('escrow','core','owner','shared','override')))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_budget (
		bucket integer REFERENCES public.perf_r06_bucket(id), kind text NOT NULL,
		allocated integer NOT NULL, floor integer NOT NULL,
		used integer NOT NULL DEFAULT 0, normal integer NOT NULL DEFAULT 0, recovery integer NOT NULL DEFAULT 0,
		PRIMARY KEY(bucket,kind), CHECK(kind IN ('r','a','e','o')),
		CHECK(floor>=0 AND floor<=allocated AND used>=0 AND normal>=0 AND recovery>=0 AND used+normal+recovery<=allocated),
		CHECK(kind='o' OR (normal=0 AND recovery=0)),
		CHECK(recovery=0 OR recovery+2<=allocated))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_receipt (
		id text PRIMARY KEY, resource text NOT NULL, bucket integer NOT NULL REFERENCES public.perf_r06_bucket(id),
		epoch integer NOT NULL, keep_until integer NOT NULL)`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_job (
		id text PRIMARY KEY, bucket integer NOT NULL REFERENCES public.perf_r06_bucket(id),
		epoch integer NOT NULL, gen integer NOT NULL DEFAULT 1, seq integer NOT NULL DEFAULT 0,
		state text NOT NULL DEFAULT 'ready', keep_until integer NOT NULL DEFAULT 0,
		CHECK(state IN ('ready','leased','dead','done')), CHECK((state='dead')=(keep_until>0)))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_proof (
		job text NOT NULL, seq integer NOT NULL, part integer NOT NULL, gen integer NOT NULL,
		bucket integer NOT NULL REFERENCES public.perf_r06_bucket(id), epoch integer NOT NULL,
		outcome text NOT NULL, keep_until integer NOT NULL,
		PRIMARY KEY(job,seq,part), CHECK(part IN (0,1)),
		CHECK(outcome IN ('claimed','retry','success','terminal','superseded_retry','superseded_success','superseded_terminal')),
		CHECK((outcome='claimed' AND part=0 AND keep_until=0) OR (outcome<>'claimed' AND keep_until>0)))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_move (
		id text PRIMARY KEY, donor integer NOT NULL, recipient integer NOT NULL, kind text NOT NULL,
		units integer NOT NULL, donor_epoch integer NOT NULL, recipient_epoch integer NOT NULL)`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_r06_move,public.perf_r06_proof,public.perf_r06_job,public.perf_r06_receipt,public.perf_r06_budget,public.perf_r06_bucket`)
	})
	mustExec(t, ctx, p, `INSERT INTO public.perf_r06_bucket(id,class,owner_key) VALUES
		(0,'escrow',''),(1,'core','core'),(2,'owner','owner-a'),(3,'shared',''),(4,'override','owner-a')`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_r06_budget(bucket,kind,allocated,floor)
		SELECT id,k,CASE id WHEN 0 THEN 4 WHEN 4 THEN 0 ELSE 8 END,
			CASE id WHEN 1 THEN 3 WHEN 2 THEN 2 ELSE 0 END
		FROM public.perf_r06_bucket CROSS JOIN (VALUES ('r'),('a'),('e'),('o')) AS kinds(k)`)
	return r06Fixture{t: t, ctx: ctx, p: p}
}

func (f r06Fixture) tx(fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(f.ctx, f.p.DB, fn)
}

func (f r06Fixture) one(tx pgx.Tx, sql string, args ...any) error {
	tag, err := tx.Exec(f.ctx, sql, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errR06Fence
	}
	return nil
}

func (f r06Fixture) guard(tx pgx.Tx, domain, id string) error {
	_, err := tx.Exec(f.ctx, `SELECT pg_advisory_xact_lock(hashtext($1),hashtext($2))`, domain, id)
	return err
}

// Resource/operation guard first; then relevant bucket locks in canonical
// order, never an unrelated global row or per-event global aggregate.
func (f r06Fixture) lockBucket(tx pgx.Tx, bucket int) (int, error) {
	var epoch int
	var retired bool
	err := tx.QueryRow(f.ctx, `SELECT epoch,retired FROM public.perf_r06_bucket WHERE id=$1 FOR UPDATE`, bucket).Scan(&epoch, &retired)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && retired) {
		return 0, errR06Fence
	}
	return epoch, err
}

type r06Move struct {
	id                        string
	donor, recipient          int
	kind                      string
	units, fromEpoch, toEpoch int
}

func (f r06Fixture) transfer(m r06Move, abort bool) error {
	return f.transferOn(m, abort, nil)
}

func (f r06Fixture) transferOn(m r06Move, abort bool, beforeCommit func()) error {
	if m.id == "" || m.donor == m.recipient || m.units <= 0 {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-move", m.id); err != nil {
			return err
		}
		var old r06Move
		old.id = m.id
		err := tx.QueryRow(f.ctx, `SELECT donor,recipient,kind,units,donor_epoch,recipient_epoch FROM public.perf_r06_move WHERE id=$1`, m.id).
			Scan(&old.donor, &old.recipient, &old.kind, &old.units, &old.fromEpoch, &old.toEpoch)
		if err == nil {
			if old != m {
				return errR06Fence
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		first, second := min(m.donor, m.recipient), max(m.donor, m.recipient)
		e1, err := f.lockBucket(tx, first)
		if err != nil {
			return err
		}
		e2, err := f.lockBucket(tx, second)
		if err != nil {
			return err
		}
		if first == m.recipient {
			e1, e2 = e2, e1
		}
		if e1 != m.fromEpoch || e2 != m.toEpoch {
			return errR06Fence
		}
		// Net unused floor = max(0,gross floor - obligations already
		// covered by it). Recovery/normal reservations are counted once.
		// A proof donor must also retain the R02 minimum future claim
		// headroom whenever it still has a recovery obligation.
		tag, err := tx.Exec(f.ctx, `UPDATE public.perf_r06_budget SET allocated=allocated-$3
			WHERE bucket=$1 AND kind=$2
			AND $3<=allocated-used-normal-recovery-greatest(0,floor-used-normal-recovery)
			AND (recovery=0 OR allocated-$3>=recovery+2)`, m.donor, m.kind, m.units)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCapacity
		}
		if err := f.one(tx, `UPDATE public.perf_r06_budget SET allocated=allocated+$3 WHERE bucket=$1 AND kind=$2`,
			m.recipient, m.kind, m.units); err != nil {
			return err
		}
		for _, bucket := range []int{first, second} {
			if err := f.one(tx, `UPDATE public.perf_r06_bucket SET epoch=epoch+1 WHERE id=$1`, bucket); err != nil {
				return err
			}
		}
		if err := f.one(tx, `INSERT INTO public.perf_r06_move VALUES($1,$2,$3,$4,$5,$6,$7)`,
			m.id, m.donor, m.recipient, m.kind, m.units, m.fromEpoch, m.toEpoch); err != nil {
			return err
		}
		if beforeCommit != nil {
			beforeCommit()
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) delta(tx pgx.Tx, bucket int, kind string, used, normal, recovery int) error {
	tag, err := tx.Exec(f.ctx, `UPDATE public.perf_r06_budget SET used=used+$3,normal=normal+$4,recovery=recovery+$5
		WHERE bucket=$1 AND kind=$2 AND used+$3>=0 AND normal+$4>=0 AND recovery+$5>=0
		AND used+$3+normal+$4+recovery+$5<=allocated
		AND (recovery+$5=0 OR recovery+$5+2<=allocated)`, bucket, kind, used, normal, recovery)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrCapacity
	}
	return nil
}

type r06Job struct {
	bucket, epoch, gen, seq int
	state                   string
}

func (f r06Fixture) job(tx pgx.Tx, id string) (r06Job, error) {
	var j r06Job
	err := tx.QueryRow(f.ctx, `SELECT bucket,epoch,gen,seq,state FROM public.perf_r06_job WHERE id=$1 FOR UPDATE`, id).
		Scan(&j.bucket, &j.epoch, &j.gen, &j.seq, &j.state)
	return j, err
}

// The requested bucket is the explicit mapping for a NEW resource. Existing
// resources keep attribution; a merge never silently migrates the old row.
// In this reduced fixture receipt and job attribution use the same mapping.
func (f r06Fixture) admit(resource, receipt string, bucket, expectedEpoch int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		var existing string
		err := tx.QueryRow(f.ctx, `SELECT resource FROM public.perf_r06_receipt WHERE id=$1`, receipt).Scan(&existing)
		if err == nil {
			if existing != resource {
				return errR06Fence
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		j, err := f.job(tx, resource)
		fresh := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !fresh {
			return err
		}
		if !fresh {
			if j.state == "done" || j.state == "dead" {
				return errR06Fence
			}
			bucket = j.bucket
		}
		if bucket == 0 {
			return errR06Fence
		}
		epoch, err := f.lockBucket(tx, bucket)
		if err != nil {
			return err
		}
		if expectedEpoch != epoch {
			return errR06Fence
		}
		if err := f.one(tx, `INSERT INTO public.perf_r06_receipt VALUES($1,$2,$3,$4,$5)`, receipt, resource, bucket, epoch, b1aRetentionTicks); err != nil {
			return err
		}
		if err := f.delta(tx, bucket, "r", 1, 0, 0); err != nil {
			return err
		}
		if fresh {
			var historical bool
			if err := tx.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM public.perf_r06_proof WHERE job=$1)`, resource).Scan(&historical); err != nil {
				return err
			}
			if historical {
				return errR06Fence
			}
			if err := f.one(tx, `INSERT INTO public.perf_r06_job(id,bucket,epoch) VALUES($1,$2,$3)`, resource, bucket, epoch); err != nil {
				return err
			}
			for _, kind := range []string{"a", "e"} {
				if err := f.delta(tx, bucket, kind, 1, 0, 0); err != nil {
					return err
				}
			}
			if err := f.delta(tx, bucket, "o", 0, 0, 1); err != nil {
				return err
			}
		} else {
			if err := f.one(tx, `UPDATE public.perf_r06_job SET gen=gen+1 WHERE id=$1`, resource); err != nil {
				return err
			}
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) claim(resource string, seq int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		j, err := f.job(tx, resource)
		if err != nil {
			return err
		}
		if j.state == "leased" && j.seq == seq {
			return nil
		}
		if j.state != "ready" || seq != j.seq+1 {
			return errR06Fence
		}
		if _, err := f.lockBucket(tx, j.bucket); err != nil {
			return err
		}
		if err := f.delta(tx, j.bucket, "o", 0, 2, 0); err != nil {
			return err
		}
		if err := f.one(tx, `INSERT INTO public.perf_r06_proof VALUES($1,$2,0,$3,$4,$5,'claimed',0)`, resource, seq, j.gen, j.bucket, j.epoch); err != nil {
			return err
		}
		if err := f.one(tx, `UPDATE public.perf_r06_job SET state='leased',seq=$2 WHERE id=$1`, resource, seq); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) finish(resource string, seq int, outcome string, now int, abort bool) error {
	if outcome != "retry" && outcome != "success" && outcome != "terminal" {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		var prior string
		var keep, claimedGen int
		err := tx.QueryRow(f.ctx, `SELECT outcome,keep_until,gen FROM public.perf_r06_proof WHERE job=$1 AND seq=$2 AND part=0`,
			resource, seq).Scan(&prior, &keep, &claimedGen)
		if errors.Is(err, pgx.ErrNoRows) {
			return errB1AProofUnknown
		}
		if err != nil {
			return err
		}
		if prior != "claimed" {
			if now >= keep {
				return errB1AProofUnknown
			}
			if prior != outcome && prior != "superseded_"+outcome {
				return errR06Fence
			}
			if prior == "terminal" {
				var terminalProof bool
				if err := tx.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM public.perf_r06_proof WHERE job=$1 AND seq=$2 AND part=1 AND gen=$3 AND outcome='terminal' AND keep_until>$4)`,
					resource, seq, claimedGen, now).Scan(&terminalProof); err != nil {
					return err
				}
				if !terminalProof {
					return errB1AProofUnknown
				}
			}
			return nil
		}
		j, err := f.job(tx, resource)
		if err != nil {
			return err
		}
		if j.state != "leased" || j.seq != seq || claimedGen > j.gen {
			return errR06Fence
		}
		// Historical epoch is attribution, not a reason to reject release.
		// Lock the CURRENT original bucket and use its current allocations.
		if _, err := f.lockBucket(tx, j.bucket); err != nil {
			return err
		}
		resolved := outcome
		if claimedGen < j.gen {
			resolved = "superseded_" + outcome
		}
		if err := f.one(tx, `UPDATE public.perf_r06_proof SET outcome=$3,keep_until=$4
			WHERE job=$1 AND seq=$2 AND part=0 AND outcome='claimed'`, resource, seq, resolved, now+b1aRetentionTicks); err != nil {
			return err
		}
		state, used, release, keepDead := "ready", 1, 0, 0
		if resolved == "success" || resolved == "terminal" {
			state, release = "done", 1
			if err := f.delta(tx, j.bucket, "a", -1, 0, 0); err != nil {
				return err
			}
			if outcome == "success" {
				if err := f.delta(tx, j.bucket, "e", -1, 0, 0); err != nil {
					return err
				}
			} else {
				state, used, keepDead = "dead", 2, now+b1aRetentionTicks
				if err := f.one(tx, `INSERT INTO public.perf_r06_proof VALUES($1,$2,1,$3,$4,$5,'terminal',$6)`,
					resource, seq, claimedGen, j.bucket, j.epoch, now+b1aRetentionTicks); err != nil {
					return err
				}
			}
		}
		if err := f.delta(tx, j.bucket, "o", used, -2, -release); err != nil {
			return err
		}
		if err := f.one(tx, `UPDATE public.perf_r06_job SET state=$2,keep_until=$3 WHERE id=$1`, resource, state, keepDead); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) pruneProof(resource string, seq, part, now int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		var bucket, keep int
		var outcome string
		err := tx.QueryRow(f.ctx, `SELECT bucket,outcome,keep_until FROM public.perf_r06_proof
			WHERE job=$1 AND seq=$2 AND part=$3 FOR UPDATE`, resource, seq, part).Scan(&bucket, &outcome, &keep)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if outcome == "claimed" || now < keep {
			return errR06Fence
		}
		if _, err := f.lockBucket(tx, bucket); err != nil {
			return err
		}
		if err := f.one(tx, `DELETE FROM public.perf_r06_proof WHERE job=$1 AND seq=$2 AND part=$3`, resource, seq, part); err != nil {
			return err
		}
		if err := f.delta(tx, bucket, "o", -1, 0, 0); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

// Receipts are admitted at logical tick zero in this reduced fixture. Prune
// only after the synthetic window; release uses the immutable receipt bucket.
func (f r06Fixture) pruneReceipt(resource, receipt string, now int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		var stored string
		var bucket, keep int
		err := tx.QueryRow(f.ctx, `SELECT resource,bucket,keep_until FROM public.perf_r06_receipt WHERE id=$1 FOR UPDATE`, receipt).
			Scan(&stored, &bucket, &keep)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if stored != resource || now < keep {
			return errR06Fence
		}
		if _, err := f.lockBucket(tx, bucket); err != nil {
			return err
		}
		if err := f.one(tx, `DELETE FROM public.perf_r06_receipt WHERE id=$1`, receipt); err != nil {
			return err
		}
		if err := f.delta(tx, bucket, "r", -1, 0, 0); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) pruneJob(resource string, now int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		j, err := f.job(tx, resource)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if j.state != "done" && j.state != "dead" {
			return errR06Fence
		}
		if j.state == "dead" {
			var keep int
			if err := tx.QueryRow(f.ctx, `SELECT keep_until FROM public.perf_r06_job WHERE id=$1`, resource).Scan(&keep); err != nil {
				return err
			}
			if now < keep {
				return errR06Fence
			}
		}
		if _, err := f.lockBucket(tx, j.bucket); err != nil {
			return err
		}
		if err := f.one(tx, `DELETE FROM public.perf_r06_job WHERE id=$1`, resource); err != nil {
			return err
		}
		if j.state == "dead" {
			if err := f.delta(tx, j.bucket, "e", -1, 0, 0); err != nil {
				return err
			}
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) retire(bucket int) error {
	return f.tx(func(tx pgx.Tx) error {
		if _, err := f.lockBucket(tx, bucket); err != nil {
			return err
		}
		return f.one(tx, `UPDATE public.perf_r06_bucket SET retired=true,epoch=epoch+1 WHERE id=$1 AND id<>0
			AND NOT EXISTS(SELECT 1 FROM public.perf_r06_budget WHERE bucket=$1 AND (allocated<>0 OR used<>0 OR normal<>0 OR recovery<>0 OR floor<>0))
			AND NOT EXISTS(SELECT 1 FROM public.perf_r06_receipt WHERE bucket=$1)
			AND NOT EXISTS(SELECT 1 FROM public.perf_r06_job WHERE bucket=$1)
			AND NOT EXISTS(SELECT 1 FROM public.perf_r06_proof WHERE bucket=$1)`, bucket)
	})
}

func (f r06Fixture) want(err, expected error) {
	f.t.Helper()
	if !errors.Is(err, expected) {
		f.t.Fatalf("R06 got %v want %v", err, expected)
	}
}

func (f r06Fixture) wantRow(bucket int, kind string, allocated, used, normal, recovery int) {
	f.t.Helper()
	var a, u, n, r int
	err := f.p.DB.QueryRow(f.ctx, `SELECT allocated,used,normal,recovery FROM public.perf_r06_budget WHERE bucket=$1 AND kind=$2`,
		bucket, kind).Scan(&a, &u, &n, &r)
	if err != nil || a != allocated || u != used || n != normal || r != recovery {
		f.t.Fatalf("R06 bucket=%d kind=%s got %d/%d/%d/%d want %d/%d/%d/%d err=%v", bucket, kind, a, u, n, r, allocated, used, normal, recovery, err)
	}
}

// Called at quiescent checkpoints only: actual rows, not a hot-path COUNT.
// Every resource total includes the unallocated bucket, independently.
func (f r06Fixture) reconcile() {
	f.t.Helper()
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM
		(SELECT kind FROM public.perf_r06_budget GROUP BY kind HAVING sum(allocated)<>28) wrong`)
	assertCount(f.t, f.ctx, f.p, 20, `SELECT count(*) FROM public.perf_r06_budget`)
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_budget b WHERE
		used<>CASE kind
			WHEN 'r' THEN (SELECT count(*) FROM public.perf_r06_receipt WHERE bucket=b.bucket)
			WHEN 'a' THEN (SELECT count(*) FROM public.perf_r06_job WHERE bucket=b.bucket AND state IN ('ready','leased'))
			WHEN 'e' THEN (SELECT count(*) FROM public.perf_r06_job WHERE bucket=b.bucket AND state IN ('ready','leased','dead'))
			WHEN 'o' THEN (SELECT count(*) FROM public.perf_r06_proof WHERE bucket=b.bucket AND outcome<>'claimed') END
		OR normal<>CASE WHEN kind='o' THEN 2*(SELECT count(*) FROM public.perf_r06_proof WHERE bucket=b.bucket AND outcome='claimed') ELSE 0 END
		OR recovery<>CASE WHEN kind='o' THEN (SELECT count(*) FROM public.perf_r06_job WHERE bucket=b.bucket AND state IN ('ready','leased')) ELSE 0 END`)
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_job j WHERE state='leased' AND NOT EXISTS
		(SELECT 1 FROM public.perf_r06_proof p WHERE p.job=j.id AND p.seq=j.seq AND p.bucket=j.bucket AND p.epoch=j.epoch AND p.gen<=j.gen AND p.outcome='claimed')`)
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_proof p WHERE outcome='claimed' AND NOT EXISTS
		(SELECT 1 FROM public.perf_r06_job j WHERE j.id=p.job AND j.seq=p.seq AND j.bucket=p.bucket AND j.epoch=p.epoch AND j.gen>=p.gen AND j.state='leased')`)
}

func TestPERFB1AR06ProtectedTransfer(t *testing.T) {
	f := newR06(t)
	f.want(f.admit("core-a", "r1", 1, 1, false), nil)
	f.want(f.claim("core-a", 1, false), nil)
	f.reconcile()
	// The core floor 3 is entirely covered by 2 normal+1 recovery.
	// Five units are genuinely free, not two (double-counted floor).
	m := r06Move{id: "core-proof", donor: 1, recipient: 4, kind: "o", units: 5, fromEpoch: 1, toEpoch: 1}
	tooMuch := m
	tooMuch.units = 6
	f.want(f.transfer(tooMuch, false), ErrCapacity)
	f.want(f.transfer(m, true), errB1AProofAbort)
	f.wantRow(1, "o", 8, 0, 2, 1)
	f.want(f.transfer(m, false), nil)
	f.want(f.transfer(m, false), nil)
	f.want(f.transfer(tooMuch, false), errR06Fence)
	f.wantRow(1, "o", 3, 0, 2, 1)
	f.wantRow(4, "o", 5, 0, 0, 0)
	f.wantRow(1, "r", 8, 1, 0, 0)
	f.want(f.retire(1), errR06Fence)
	f.want(f.finish("core-a", 1, "retry", 10, false), nil)
	// Even after Retry, transferring another proof unit would violate
	// both core floor and the minimum future claim obligation.
	f.want(f.transfer(r06Move{id: "bad-core", donor: 1, recipient: 4, kind: "o", units: 1, fromEpoch: 2, toEpoch: 2}, false), ErrCapacity)
	f.want(f.pruneProof("core-a", 1, 0, 110, false), nil)
	f.want(f.claim("core-a", 2, false), nil)
	f.want(f.finish("core-a", 2, "terminal", 112, false), nil)
	f.wantRow(1, "a", 8, 0, 0, 0)
	f.wantRow(1, "e", 8, 1, 0, 0)
	f.wantRow(1, "o", 3, 2, 0, 0)
	f.want(f.pruneJob("core-a", 211, false), errR06Fence)
	f.want(f.pruneJob("core-a", 212, true), errB1AProofAbort)
	f.want(f.pruneJob("core-a", 212, false), nil)
	f.want(f.pruneJob("core-a", 212, false), nil)
	f.wantRow(1, "e", 8, 0, 0, 0)
	f.want(f.pruneReceipt("core-a", "r1", 99, false), errR06Fence)
	f.want(f.pruneReceipt("core-a", "r1", 100, true), errB1AProofAbort)
	f.want(f.pruneReceipt("core-a", "r1", 100, false), nil)
	f.want(f.pruneReceipt("core-a", "r1", 100, false), nil)
	f.wantRow(1, "r", 8, 0, 0, 0)

	// Owner floor is unused and cannot be exported. Separate receipt
	// allocations leave all other resource limits untouched.
	f.want(f.transfer(r06Move{id: "bad-owner", donor: 2, recipient: 3, kind: "r", units: 7, fromEpoch: 1, toEpoch: 1}, false), ErrCapacity)
	f.want(f.transfer(r06Move{id: "owner-r", donor: 2, recipient: 3, kind: "r", units: 6, fromEpoch: 1, toEpoch: 1}, false), nil)
	f.wantRow(2, "r", 2, 0, 0, 0)
	f.wantRow(2, "a", 8, 0, 0, 0)
	f.want(f.transfer(r06Move{id: "escrow-e", donor: 0, recipient: 4, kind: "e", units: 4, fromEpoch: 1, toEpoch: 2}, false), nil)
	f.wantRow(0, "e", 0, 0, 0, 0)
	f.reconcile()
	t.Log("PERF-B1A R06 A/B/D net core/owner floors, independent units, escrow, rollback and durable move replay PASS")
}

func TestPERFB1AR06EpochContention(t *testing.T) {
	f := newR06(t)
	f.want(f.admit("old-owner", "old-r", 2, 1, false), nil)
	f.want(f.claim("old-owner", 1, false), nil)
	f.reconcile()

	// Move proof capacity while the old job is leased. Concurrent
	// completion must wait on the original bucket's current configuration.
	staged, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var wg sync.WaitGroup
	defer func() { unblock(); wg.Wait() }()
	moveDone, finishDone := make(chan error, 1), make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		moveDone <- f.transferOn(r06Move{id: "old-o", donor: 2, recipient: 4, kind: "o", units: 5, fromEpoch: 1, toEpoch: 1}, false,
			func() { close(staged); <-release })
	}()
	select {
	case <-staged:
	case err := <-moveDone:
		t.Fatalf("move did not stage: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		finishDone <- f.finish("old-owner", 1, "retry", 10, false)
	}()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		err := f.p.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock'
			AND strpos(query,'SELECT epoch,retired FROM public.perf_r06_bucket')>0
			AND cardinality(pg_blocking_pids(pid))>0)`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-finishDone:
			t.Fatalf("historical finish escaped bucket lock: %v", err)
		case <-deadline.C:
			t.Fatal("missing PG bucket contention")
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-ticker.C:
		}
	}
	unblock()
	f.want(<-moveDone, nil)
	f.want(<-finishDone, nil)
	wg.Wait()
	f.wantRow(2, "o", 3, 1, 0, 1)
	f.wantRow(4, "o", 5, 0, 0, 0)
	// Stale control-plane epoch cannot execute a new move, but historical
	// job proof still releases against its original bucket.
	f.want(f.transfer(r06Move{id: "stale", donor: 2, recipient: 4, kind: "r", units: 1, fromEpoch: 1, toEpoch: 1}, false), errR06Fence)
	f.want(f.admit("old-owner", "new-r", 4, 1, false), errR06Fence)
	f.want(f.admit("old-owner", "new-r", 4, 2, false), nil)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_job WHERE id='old-owner' AND bucket=2 AND epoch=1 AND gen=2`)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_receipt WHERE id='new-r' AND bucket=2 AND epoch=2`)
	f.want(f.admit("old-owner", "new-r", 4, 1, false), nil)
	f.want(f.pruneProof("old-owner", 1, 0, 109, false), errR06Fence)
	f.want(f.pruneProof("old-owner", 1, 0, 110, true), errB1AProofAbort)
	f.want(f.pruneProof("old-owner", 1, 0, 110, false), nil)
	f.want(f.pruneProof("old-owner", 1, 0, 110, false), nil)
	f.want(f.claim("old-owner", 2, false), nil)
	f.want(f.admit("old-owner", "r-gen3", 4, 2, false), nil)
	f.want(f.finish("old-owner", 2, "success", 111, true), errB1AProofAbort)
	f.want(f.finish("old-owner", 2, "success", 111, false), nil)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_job WHERE id='old-owner' AND gen=3 AND state='ready' AND epoch=1`)
	f.want(f.finish("old-owner", 2, "success", 112, false), nil)
	f.want(f.pruneProof("old-owner", 2, 0, 211, false), nil)
	f.want(f.claim("old-owner", 3, false), nil)
	f.want(f.finish("old-owner", 3, "success", 212, false), nil)
	f.want(f.retire(2), errR06Fence)
	f.wantRow(2, "a", 8, 0, 0, 0)
	f.wantRow(2, "o", 3, 1, 0, 0)
	f.wantRow(4, "o", 5, 0, 0, 0)
	f.reconcile()
	t.Log("PERF-B1A R06 C/D actual move/old-epoch completion contention, stale config rejection and original attribution PASS")
}

func TestPERFB1AR06JointBudgets(t *testing.T) {
	f := newR06(t)
	// Allocate override from escrow; R/A/E/O remain independent. New
	// mapping is explicit, not automatic reshuffle of existing resources.
	for i, kind := range []string{"r", "a", "e", "o"} {
		f.want(f.transfer(r06Move{id: "override-" + kind, donor: 0, recipient: 4, kind: kind, units: 3, fromEpoch: i + 1, toEpoch: i + 1}, false), nil)
	}
	f.want(f.admit("owner-original", "r-original", 2, 1, false), nil)
	f.want(f.admit("owner-override", "r-override", 4, 5, false), nil)
	// O is the tight dimension: all earlier R/A/E deltas must roll back.
	f.want(f.admit("blocked", "r-blocked", 4, 5, false), ErrCapacity)
	assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_receipt WHERE id='r-blocked'`)
	assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_job WHERE id='blocked'`)
	f.want(f.admit("rollback", "r-rollback", 2, 1, true), errB1AProofAbort)
	f.want(f.claim("owner-override", 1, true), errB1AProofAbort)
	f.want(f.claim("owner-override", 1, false), nil)
	f.want(f.claim("owner-override", 1, false), nil)
	f.want(f.transfer(r06Move{id: "borrow-obligation", donor: 4, recipient: 3, kind: "o", units: 1, fromEpoch: 5, toEpoch: 1}, false), ErrCapacity)
	f.want(f.finish("owner-override", 1, "retry", 10, false), nil)
	f.want(f.claim("owner-override", 2, false), ErrCapacity)
	// The R02 two-unit future claim guarantee is binding independent of
	// the (zero) override floor and the current used proof count.
	f.want(f.transfer(r06Move{id: "borrow-headroom", donor: 4, recipient: 3, kind: "o", units: 1, fromEpoch: 5, toEpoch: 1}, false), ErrCapacity)
	f.want(f.pruneProof("owner-override", 1, 0, 110, false), nil)
	f.want(f.claim("owner-override", 2, false), nil)
	f.want(f.finish("owner-override", 2, "terminal", 111, false), nil)
	f.want(f.finish("owner-override", 2, "terminal", 112, false), nil)
	f.wantRow(4, "r", 3, 1, 0, 0)
	f.wantRow(4, "a", 3, 0, 0, 0)
	f.wantRow(4, "e", 3, 1, 0, 0)
	f.wantRow(4, "o", 3, 2, 0, 0)
	f.wantRow(2, "o", 8, 0, 0, 1)
	f.want(f.retire(4), errR06Fence)
	// Retire an empty bucket only after every allocation has been returned.
	// Shared has no floor/obligations; return each independent resource.
	for i, kind := range []string{"r", "a", "e", "o"} {
		f.want(f.transfer(r06Move{id: "return-" + kind, donor: 3, recipient: 0, kind: kind, units: 8, fromEpoch: i + 1, toEpoch: i + 5}, false), nil)
	}
	f.want(f.retire(3), nil)
	f.want(f.transfer(r06Move{id: "retired-target", donor: 0, recipient: 3, kind: "r", units: 1, fromEpoch: 9, toEpoch: 6}, false), errR06Fence)
	f.reconcile()
	t.Log("PERF-B1A R06 E R/A/E/O joint rollback, R02 future claim floor, full terminal and retirement PASS")
}

func TestPERFB1AR06CompetingTransfers(t *testing.T) {
	f := newR06(t)
	first := r06Move{id: "forward", donor: 1, recipient: 2, kind: "a", units: 5, fromEpoch: 1, toEpoch: 1}
	second := r06Move{id: "reverse", donor: 2, recipient: 1, kind: "a", units: 6, fromEpoch: 1, toEpoch: 1}
	staged, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var wg sync.WaitGroup
	defer func() { unblock(); wg.Wait() }()
	done1, done2 := make(chan error, 1), make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		done1 <- f.transferOn(first, false, func() { close(staged); <-release })
	}()
	select {
	case <-staged:
	case err := <-done1:
		t.Fatalf("first move did not stage: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		done2 <- f.transfer(second, false)
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := f.p.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock'
			AND strpos(query,'SELECT epoch,retired FROM public.perf_r06_bucket')>0
			AND cardinality(pg_blocking_pids(pid))>0)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-done2:
			t.Fatalf("opposite move escaped ordered locks: %v", err)
		case <-timer.C:
			t.Fatal("missing opposite move lock wait")
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-ticker.C:
		}
	}
	unblock()
	f.want(<-done1, nil)
	f.want(<-done2, errR06Fence)
	wg.Wait()
	f.wantRow(1, "a", 3, 0, 0, 0)
	f.wantRow(2, "a", 13, 0, 0, 0)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_move`)
	f.want(f.transfer(first, false), nil)
	second.fromEpoch, second.toEpoch = 2, 2
	f.want(f.transfer(second, true), errB1AProofAbort)
	f.wantRow(1, "a", 3, 0, 0, 0)
	f.wantRow(2, "a", 13, 0, 0, 0)
	f.want(f.transfer(second, false), nil)
	f.want(f.transfer(second, false), nil)
	f.wantRow(1, "a", 9, 0, 0, 0)
	f.wantRow(2, "a", 7, 0, 0, 0)
	assertCount(t, f.ctx, f.p, 2, `SELECT count(*) FROM public.perf_r06_move`)
	f.reconcile()
	t.Log("PERF-B1A R06 D opposite transfers actual lock wait, stale epoch, rollback and exactly-once replay PASS")
}
