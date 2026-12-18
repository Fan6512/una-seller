package notifications

import (
	"context"
	"errors"
	"fmt"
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
		epoch integer NOT NULL, keep_until integer NOT NULL, required_op text NOT NULL DEFAULT '')`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_job (
		id text PRIMARY KEY, bucket integer NOT NULL REFERENCES public.perf_r06_bucket(id),
		epoch integer NOT NULL, scope text NOT NULL, inc bigint NOT NULL UNIQUE, gen integer NOT NULL DEFAULT 1, seq integer NOT NULL DEFAULT 0,
		lease_until integer NOT NULL DEFAULT 0,
		state text NOT NULL DEFAULT 'ready', keep_until integer NOT NULL DEFAULT 0,
		CHECK(state IN ('ready','leased','dead','done')), CHECK((state='dead')=(keep_until>0)), CHECK((state='leased')=(lease_until>0)))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_proof (
		job text NOT NULL, scope text NOT NULL, inc bigint NOT NULL, seq integer NOT NULL, part integer NOT NULL, gen integer NOT NULL,
		op text NOT NULL UNIQUE, token text NOT NULL, result_id text NOT NULL UNIQUE, recovery_terminal boolean NOT NULL DEFAULT false,
		bucket integer NOT NULL REFERENCES public.perf_r06_bucket(id), epoch integer NOT NULL,
		outcome text NOT NULL, keep_until integer NOT NULL,
		PRIMARY KEY(job,inc,seq,part), CHECK(part IN (0,1)),
		CHECK(outcome IN ('claimed','retry','success','terminal','superseded_retry','superseded_success','superseded_terminal','expired','superseded_expired')),
		CHECK((outcome='claimed' AND part=0 AND keep_until=0) OR (outcome<>'claimed' AND keep_until>0)))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_move (
		id text PRIMARY KEY, donor integer NOT NULL, recipient integer NOT NULL, kind text NOT NULL,
		units integer NOT NULL, donor_epoch integer NOT NULL, recipient_epoch integer NOT NULL, keep_until integer NOT NULL)`)
	mustExec(t, ctx, p, `CREATE SEQUENCE public.perf_r06_inc AS bigint NO CYCLE`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_route(resource text PRIMARY KEY, scope text NOT NULL, bucket integer NOT NULL REFERENCES public.perf_r06_bucket(id))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_control(id integer PRIMARY KEY CHECK(id=1), cap integer NOT NULL, used integer NOT NULL CHECK(used>=0 AND used<=cap))`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_r06_control VALUES(1,16,0)`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r06_ceiling(domain text NOT NULL, kind text NOT NULL, hard integer NOT NULL, PRIMARY KEY(domain,kind))`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_r06_ceiling SELECT d,k,CASE d WHEN 'class:general' THEN 24 ELSE 16 END
		FROM (VALUES ('class:general'),('class:core'),('owner:owner-a'),('owner:shared')) domains(d)
		CROSS JOIN (VALUES ('r'),('a'),('e'),('o')) kinds(k)`)
	t.Cleanup(func() {
		mustExec(t, ctx, p, `DROP TABLE public.perf_r06_route,public.perf_r06_control,public.perf_r06_ceiling,public.perf_r06_move,public.perf_r06_proof,public.perf_r06_job,public.perf_r06_receipt,public.perf_r06_budget,public.perf_r06_bucket; DROP SEQUENCE public.perf_r06_inc`)
	})
	mustExec(t, ctx, p, `INSERT INTO public.perf_r06_bucket(id,class,owner_key) VALUES
		(0,'escrow',''),(1,'core','core'),(2,'owner','owner-a'),(3,'shared',''),(4,'override','owner-a')`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_r06_budget(bucket,kind,allocated,floor)
		SELECT id,k,CASE id WHEN 0 THEN 4 WHEN 4 THEN 0 ELSE 8 END,
			CASE WHEN id=1 THEN 3 WHEN id=2 AND k='o' THEN 3 WHEN id=2 THEN 2 ELSE 0 END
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

// Synthetic trusted control-plane mapping, not caller authorization. Scope is
// immutable for a resource; only an explicit owner-compatible remap changes
// the new-job destination. Live work retains its original bucket.
func (f r06Fixture) route(resource, scope string, bucket int) {
	f.t.Helper()
	f.want(f.setRoute(resource, scope, bucket), nil)
}

func (f r06Fixture) setRoute(resource, scope string, bucket int) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		if _, err := f.lockBucket(tx, bucket); err != nil {
			return err
		}
		var owner string
		if err := tx.QueryRow(f.ctx, `SELECT CASE WHEN class='shared' THEN 'shared' ELSE owner_key END FROM public.perf_r06_bucket WHERE id=$1`, bucket).Scan(&owner); err != nil {
			return err
		}
		if scope == "" || owner != scope {
			return errR06Fence
		}
		return f.one(tx, `INSERT INTO public.perf_r06_route VALUES($1,$2,$3) ON CONFLICT(resource) DO UPDATE SET bucket=excluded.bucket
			WHERE perf_r06_route.scope=excluded.scope`, resource, scope, bucket)
	})
}

// Control-plane only: ordered ceiling locks, then exact fresh snapshot. Hot
// requests need only per-bucket allocations; their sums bound each domain.
func (f r06Fixture) checkCeilings(tx pgx.Tx, kind string) error {
	rows, err := tx.Query(f.ctx, `SELECT domain,hard FROM public.perf_r06_ceiling WHERE kind=$1 ORDER BY domain FOR UPDATE`, kind)
	if err != nil {
		return err
	}
	type limit struct {
		domain string
		hard   int
	}
	var limits []limit
	for rows.Next() {
		var l limit
		if err := rows.Scan(&l.domain, &l.hard); err != nil {
			rows.Close()
			return err
		}
		limits = append(limits, l)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(limits) != 4 {
		return errR06Fence
	}
	for _, l := range limits {
		var allocated int
		err := tx.QueryRow(f.ctx, `SELECT coalesce(sum(b.allocated),0) FROM public.perf_r06_budget b JOIN public.perf_r06_bucket c ON c.id=b.bucket
			WHERE b.kind=$1 AND c.id<>0 AND ($2=CASE WHEN c.class='core' THEN 'class:core' ELSE 'class:general' END
			OR $2='owner:'||CASE WHEN c.class='shared' THEN 'shared' ELSE c.owner_key END)`, kind, l.domain).Scan(&allocated)
		if err != nil {
			return err
		}
		if allocated > l.hard {
			return ErrCapacity
		}
	}
	return nil
}

type r06Move struct {
	id                        string
	donor, recipient          int
	kind                      string
	units, fromEpoch, toEpoch int
}

func r06CanonicalMove(m r06Move) r06Move {
	m.id = fmt.Sprintf("move/%d/%d/%q/%d/%d/%d", m.donor, m.recipient, m.kind, m.units, m.fromEpoch, m.toEpoch)
	return m
}

func (f r06Fixture) transfer(m r06Move, abort bool) error {
	return f.transferOn(m, abort, nil)
}

func (f r06Fixture) transferOn(m r06Move, abort bool, beforeCommit func()) error {
	return f.transferAt(f.p.DB, m, 0, abort, beforeCommit)
}

func (f r06Fixture) transferAt(db interface {
	Begin(context.Context) (pgx.Tx, error)
}, m r06Move, now int, abort bool, beforeCommit func()) error {
	if m != r06CanonicalMove(m) || m.donor == m.recipient || m.units <= 0 ||
		(m.kind != "r" && m.kind != "a" && m.kind != "e" && m.kind != "o") {
		return errR06Fence
	}
	return pgx.BeginFunc(f.ctx, db, func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-move", m.id); err != nil {
			return err
		}
		var old r06Move
		old.id = m.id
		var keep int
		err := tx.QueryRow(f.ctx, `SELECT donor,recipient,kind,units,donor_epoch,recipient_epoch,keep_until FROM public.perf_r06_move WHERE id=$1`, m.id).
			Scan(&old.donor, &old.recipient, &old.kind, &old.units, &old.fromEpoch, &old.toEpoch, &keep)
		if err == nil {
			if old != m {
				return errR06Fence
			}
			if now >= keep {
				return errB1AProofUnknown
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
		if err := f.checkCeilings(tx, m.kind); err != nil {
			return err
		}
		tag, err = tx.Exec(f.ctx, `UPDATE public.perf_r06_control SET used=used+1 WHERE id=1 AND used<cap`)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCapacity
		}
		if err := f.one(tx, `INSERT INTO public.perf_r06_move VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
			m.id, m.donor, m.recipient, m.kind, m.units, m.fromEpoch, m.toEpoch, now+b1aRetentionTicks); err != nil {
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
	bucket, epoch, gen, seq, inc, until int
	state, scope                        string
}

func (f r06Fixture) job(tx pgx.Tx, id string) (r06Job, error) {
	var j r06Job
	err := tx.QueryRow(f.ctx, `SELECT bucket,epoch,gen,seq,inc,lease_until,state,scope FROM public.perf_r06_job WHERE id=$1 FOR UPDATE`, id).
		Scan(&j.bucket, &j.epoch, &j.gen, &j.seq, &j.inc, &j.until, &j.state, &j.scope)
	return j, err
}

// The requested bucket is the explicit mapping for a NEW resource. Existing
// resources keep attribution; a merge never silently migrates the old row.
// In this reduced fixture receipt and job attribution use the same mapping.
func (f r06Fixture) admit(resource, receipt string, bucket, expectedEpoch int, abort bool) error {
	return f.admitAt(resource, receipt, bucket, expectedEpoch, 0, abort)
}

func (f r06Fixture) admitAt(resource, receipt string, bucket, expectedEpoch, now int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-receipt", receipt); err != nil {
			return err
		}
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		var scope string
		var mapped int
		err := tx.QueryRow(f.ctx, `SELECT scope,bucket FROM public.perf_r06_route WHERE resource=$1`, resource).Scan(&scope, &mapped)
		if errors.Is(err, pgx.ErrNoRows) {
			return errR06Fence
		}
		if err != nil {
			return err
		}
		var existing string
		err = tx.QueryRow(f.ctx, `SELECT resource FROM public.perf_r06_receipt WHERE id=$1`, receipt).Scan(&existing)
		if err == nil {
			if existing != resource {
				return errR06Fence
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if mapped != bucket {
			return errR06Fence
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
			if scope != j.scope {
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
		if err := f.one(tx, `INSERT INTO public.perf_r06_receipt(id,resource,bucket,epoch,keep_until) VALUES($1,$2,$3,$4,$5)`, receipt, resource, bucket, epoch, now+b1aRetentionTicks); err != nil {
			return err
		}
		if err := f.delta(tx, bucket, "r", 1, 0, 0); err != nil {
			return err
		}
		if fresh {
			var inc int
			if err := tx.QueryRow(f.ctx, `SELECT nextval('public.perf_r06_inc')`).Scan(&inc); err != nil {
				return err
			}
			if err := f.one(tx, `INSERT INTO public.perf_r06_job(id,bucket,epoch,scope,inc) VALUES($1,$2,$3,$4,$5)`, resource, bucket, epoch, scope, inc); err != nil {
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

// The R02 canonical key is the sole round identity. Attribution is
// independently bound to the exact historical bucket/epoch.
type r06Round struct {
	b1aProofKey
	bucket, epoch int
}

func (f r06Fixture) round(resource string, seq int) r06Round {
	f.t.Helper()
	var k r06Round
	k.job, k.seq = resource, seq
	if err := f.p.DB.QueryRow(f.ctx, `SELECT scope,inc,gen,bucket,epoch FROM public.perf_r06_job WHERE id=$1`, resource).
		Scan(&k.scope, &k.inc, &k.gen, &k.bucket, &k.epoch); err != nil {
		f.t.Fatal(err)
	}
	k.b1aProofKey = b1aCanonicalProofKey(k.b1aProofKey)
	return k
}

func (k r06Round) valid() bool {
	return k.inc > 0 && k.gen > 0 && k.seq > 0 && k.bucket > 0 && k.epoch > 0 &&
		k.b1aProofKey == b1aCanonicalProofKey(k.b1aProofKey)
}

func (k r06Round) matches(j r06Job) bool {
	return k.inc == j.inc && k.scope == j.scope && k.bucket == j.bucket && k.epoch == j.epoch
}

type r06Proof struct {
	outcome          string
	keep             int
	recoveryTerminal bool
}

func (f r06Fixture) proof(tx pgx.Tx, k r06Round, part int) (r06Proof, error) {
	var p r06Proof
	var actual r06Round
	actual.job, actual.seq = k.job, k.seq
	err := tx.QueryRow(f.ctx, `SELECT scope,inc,gen,bucket,epoch,op,token,result_id,outcome,keep_until,recovery_terminal
		FROM public.perf_r06_proof WHERE job=$1 AND inc=$2 AND seq=$3 AND part=$4`,
		k.job, k.inc, k.seq, part).Scan(&actual.scope, &actual.inc, &actual.gen, &actual.bucket, &actual.epoch,
		&actual.op, &actual.token, &actual.result, &p.outcome, &p.keep, &p.recoveryTerminal)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errB1AProofUnknown
	}
	if err != nil {
		return p, err
	}
	expected := k
	if part == 1 {
		if p.recoveryTerminal {
			expected.op, expected.result = "recovery-"+k.op, "recovery-"+k.result
		} else {
			expected.b1aProofKey = b1aTerminalProofKey(k.b1aProofKey)
		}
	}
	if actual != expected {
		return p, errR06Fence
	}
	return p, nil
}

func (f r06Fixture) insertProof(tx pgx.Tx, k r06Round, part int, outcome string, keep int, recovery bool) error {
	if part == 1 {
		if recovery {
			k.op, k.result = "recovery-"+k.op, "recovery-"+k.result
		} else {
			k.b1aProofKey = b1aTerminalProofKey(k.b1aProofKey)
		}
	}
	return f.one(tx, `INSERT INTO public.perf_r06_proof(job,scope,inc,seq,part,gen,op,token,result_id,recovery_terminal,bucket,epoch,outcome,keep_until)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		k.job, k.scope, k.inc, k.seq, part, k.gen, k.op, k.token, k.result, recovery, k.bucket, k.epoch, outcome, keep)
}

func (f r06Fixture) claim(k r06Round, now int, abort bool) error {
	if !k.valid() {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", k.job); err != nil {
			return err
		}
		j, err := f.job(tx, k.job)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!k.matches(j) || k.gen != j.gen)) {
			return errR06Fence
		}
		if err != nil {
			return err
		}
		if j.state == "leased" && j.seq == k.seq {
			p, err := f.proof(tx, k, 0)
			if err != nil {
				return err
			}
			if p.outcome != "claimed" || now >= j.until {
				return errR06Fence
			}
			return nil
		}
		if j.state != "ready" || k.seq != j.seq+1 {
			return errR06Fence
		}
		if _, err := f.lockBucket(tx, j.bucket); err != nil {
			return err
		}
		if err := f.delta(tx, j.bucket, "o", 0, b1aClaimUnits, 0); err != nil {
			return err
		}
		if err := f.insertProof(tx, k, 0, "claimed", 0, false); err != nil {
			return err
		}
		if err := f.one(tx, `UPDATE public.perf_r06_job SET state='leased',seq=$2,lease_until=$3 WHERE id=$1`, k.job, k.seq, now+b1aLeaseTicks); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) finish(k r06Round, outcome string, now int, abort bool) error {
	if outcome != "retry" && outcome != "success" && outcome != "terminal" {
		return errR06Fence
	}
	return f.resolve(k, outcome, false, now, abort)
}

func (f r06Fixture) recover(k r06Round, recoveryKey b1aProofKey, terminal bool, now int, abort bool) error {
	expected := k.b1aProofKey
	expected.op, expected.result = "recovery-"+k.op, "recovery-"+k.result
	if recoveryKey != expected {
		return errR06Fence
	}
	return f.resolve(k, "expired", terminal, now, abort)
}

func (f r06Fixture) resolve(k r06Round, outcome string, recoveryTerminal bool, now int, abort bool) error {
	if !k.valid() {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", k.job); err != nil {
			return err
		}
		p, err := f.proof(tx, k, 0)
		if err != nil {
			return err
		}
		if p.outcome != "claimed" {
			if now >= p.keep {
				return errB1AProofUnknown
			}
			if (p.outcome != outcome && p.outcome != "superseded_"+outcome) || p.recoveryTerminal != recoveryTerminal {
				return errR06Fence
			}
			if p.outcome == "terminal" || (p.outcome == "expired" && recoveryTerminal) {
				extra, err := f.proof(tx, k, 1)
				if err != nil {
					return err
				}
				if extra.outcome != "terminal" || extra.recoveryTerminal != recoveryTerminal || now >= extra.keep {
					return errB1AProofUnknown
				}
			}
			return nil
		}
		j, err := f.job(tx, k.job)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!k.matches(j) || j.state != "leased" || j.seq != k.seq || k.gen > j.gen)) {
			return errR06Fence
		}
		if err != nil {
			return err
		}
		if (outcome == "expired") != (now >= j.until) {
			return errR06Fence
		}
		if _, err := f.lockBucket(tx, j.bucket); err != nil {
			return err
		}
		resolved := outcome
		if k.gen < j.gen {
			resolved = "superseded_" + outcome
		}
		if err := f.one(tx, `UPDATE public.perf_r06_proof SET outcome=$2,keep_until=$3,recovery_terminal=$4
			WHERE op=$1 AND outcome='claimed'`, k.op, resolved, now+b1aRetentionTicks, recoveryTerminal); err != nil {
			return err
		}
		state, used, release, keepDead := "ready", 1, 0, 0
		terminal := resolved == "terminal" || (resolved == "expired" && recoveryTerminal)
		if resolved == "success" || terminal {
			state, release = "done", 1
			if err := f.delta(tx, j.bucket, "a", -1, 0, 0); err != nil {
				return err
			}
			if !terminal {
				if err := f.delta(tx, j.bucket, "e", -1, 0, 0); err != nil {
					return err
				}
			} else {
				state, used, keepDead = "dead", 2, now+b1aRetentionTicks
				if err := f.insertProof(tx, k, 1, "terminal", now+b1aRetentionTicks, recoveryTerminal); err != nil {
					return err
				}
			}
		}
		if err := f.delta(tx, j.bucket, "o", used, -b1aClaimUnits, -release); err != nil {
			return err
		}
		if err := f.one(tx, `UPDATE public.perf_r06_job SET state=$2,keep_until=$3,lease_until=0 WHERE id=$1`, k.job, state, keepDead); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f r06Fixture) roundRead(k r06Round, now int) (string, error) {
	if !k.valid() {
		return "", errR06Fence
	}
	var outcome string
	err := f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", k.job); err != nil {
			return err
		}
		p, err := f.proof(tx, k, 0)
		if err != nil {
			return err
		}
		if p.outcome == "claimed" {
			j, err := f.job(tx, k.job)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && (!k.matches(j) || k.gen != j.gen || j.seq != k.seq || j.state != "leased" || now >= j.until)) {
				return errB1AProofUnknown
			}
			if err != nil {
				return err
			}
		} else if now >= p.keep {
			return errB1AProofUnknown
		} else if p.outcome == "terminal" || (p.outcome == "expired" && p.recoveryTerminal) {
			extra, err := f.proof(tx, k, 1)
			if err != nil {
				return err
			}
			if extra.outcome != "terminal" || extra.recoveryTerminal != p.recoveryTerminal || now >= extra.keep {
				return errB1AProofUnknown
			}
		}
		outcome = p.outcome
		return nil
	})
	return outcome, err
}

func (f r06Fixture) wantRound(k r06Round, now int, expected string, expectedErr error) {
	f.t.Helper()
	got, err := f.roundRead(k, now)
	if got != expected || !errors.Is(err, expectedErr) {
		f.t.Fatalf("R06 round readback got=%q err=%v want=%q err=%v", got, err, expected, expectedErr)
	}
}

func (f r06Fixture) pruneProof(k r06Round, part, now int, abort bool) error {
	if !k.valid() || (part != 0 && part != 1) {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-resource", k.job); err != nil {
			return err
		}
		p, err := f.proof(tx, k, part)
		if errors.Is(err, errB1AProofUnknown) {
			return nil
		}
		if err != nil {
			return err
		}
		if p.outcome == "claimed" || now < p.keep {
			return errR06Fence
		}
		if _, err := f.lockBucket(tx, k.bucket); err != nil {
			return err
		}
		if err := f.one(tx, `DELETE FROM public.perf_r06_proof WHERE job=$1 AND inc=$2 AND seq=$3 AND part=$4`, k.job, k.inc, k.seq, part); err != nil {
			return err
		}
		if err := f.delta(tx, k.bucket, "o", -1, 0, 0); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

// Receipt retention is independent of job state. Required proof dependency
// additionally prevents release until its outcome is safely past retention.
func (f r06Fixture) pruneReceipt(resource, receipt string, now int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-receipt", receipt); err != nil {
			return err
		}
		if err := f.guard(tx, "r06-resource", resource); err != nil {
			return err
		}
		var stored, required string
		var bucket, keep int
		err := tx.QueryRow(f.ctx, `SELECT resource,bucket,keep_until,required_op FROM public.perf_r06_receipt WHERE id=$1 FOR UPDATE`, receipt).
			Scan(&stored, &bucket, &keep, &required)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if stored != resource || now < keep {
			return errR06Fence
		}
		if required != "" {
			var needed bool
			if err := tx.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM public.perf_r06_proof WHERE op=$1 AND (outcome='claimed' OR keep_until>$2))`, required, now).Scan(&needed); err != nil {
				return err
			}
			if needed {
				return errR06Fence
			}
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

func (f r06Fixture) pruneJob(k r06Round, now int, abort bool) error {
	if !k.valid() {
		return errR06Fence
	}
	resource := k.job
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
		if !k.matches(j) || k.gen != j.gen || k.seq != j.seq || (j.state != "done" && j.state != "dead") {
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

// A receipt may itself be necessary evidence; this synthetic attachment
// models that dependency without making every active job pin all receipts.
func (f r06Fixture) requireReceipt(k r06Round, receipt string) error {
	if !k.valid() {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-receipt", receipt); err != nil {
			return err
		}
		if err := f.guard(tx, "r06-resource", k.job); err != nil {
			return err
		}
		p, err := f.proof(tx, k, 0)
		if err != nil {
			return err
		}
		if p.outcome != "claimed" {
			return errR06Fence
		}
		return f.one(tx, `UPDATE public.perf_r06_receipt SET required_op=$3 WHERE id=$1 AND resource=$2 AND bucket=$4 AND required_op='' `,
			receipt, k.job, k.op, k.bucket)
	})
}

func (f r06Fixture) moveRead(m r06Move, now int) error {
	if m != r06CanonicalMove(m) {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-move", m.id); err != nil {
			return err
		}
		var stored r06Move
		var keep int
		stored.id = m.id
		err := tx.QueryRow(f.ctx, `SELECT donor,recipient,kind,units,donor_epoch,recipient_epoch,keep_until FROM public.perf_r06_move WHERE id=$1`, m.id).
			Scan(&stored.donor, &stored.recipient, &stored.kind, &stored.units, &stored.fromEpoch, &stored.toEpoch, &keep)
		if errors.Is(err, pgx.ErrNoRows) {
			return errB1AProofUnknown
		}
		if err != nil {
			return err
		}
		if stored != m {
			return errR06Fence
		}
		if now >= keep {
			return errB1AProofUnknown
		}
		return nil
	})
}

func (f r06Fixture) pruneMove(m r06Move, now int, abort bool) error {
	if m != r06CanonicalMove(m) {
		return errR06Fence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.guard(tx, "r06-move", m.id); err != nil {
			return err
		}
		var keep int
		err := tx.QueryRow(f.ctx, `SELECT keep_until FROM public.perf_r06_move WHERE id=$1 FOR UPDATE`, m.id).Scan(&keep)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if now < keep {
			return errR06Fence
		}
		if err := f.one(tx, `DELETE FROM public.perf_r06_move WHERE id=$1 AND keep_until<=$2`, m.id, now); err != nil {
			return err
		}
		if err := f.one(tx, `UPDATE public.perf_r06_control SET used=used-1 WHERE id=1 AND used>0`); err != nil {
			return err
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
			AND NOT EXISTS(SELECT 1 FROM public.perf_r06_proof WHERE bucket=$1)
			AND NOT EXISTS(SELECT 1 FROM public.perf_r06_route WHERE bucket=$1)`, bucket)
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
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_control WHERE used<>(SELECT count(*) FROM public.perf_r06_move)`)
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_ceiling c WHERE hard<(SELECT coalesce(sum(b.allocated),0)
		FROM public.perf_r06_budget b JOIN public.perf_r06_bucket k ON k.id=b.bucket WHERE b.kind=c.kind AND k.id<>0
		AND (c.domain=CASE WHEN k.class='core' THEN 'class:core' ELSE 'class:general' END
		OR c.domain='owner:'||CASE WHEN k.class='shared' THEN 'shared' ELSE k.owner_key END))`)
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
		(SELECT 1 FROM public.perf_r06_proof p WHERE p.job=j.id AND p.inc=j.inc AND p.scope=j.scope AND p.seq=j.seq AND p.bucket=j.bucket AND p.epoch=j.epoch AND p.gen<=j.gen AND p.outcome='claimed')`)
	assertCount(f.t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_proof p WHERE outcome='claimed' AND NOT EXISTS
		(SELECT 1 FROM public.perf_r06_job j WHERE j.id=p.job AND j.inc=p.inc AND j.scope=p.scope AND j.seq=p.seq AND j.bucket=p.bucket AND j.epoch=p.epoch AND j.gen>=p.gen AND j.state='leased')`)
}

func TestPERFB1AR06ProtectedTransfer(t *testing.T) {
	f := newR06(t)
	f.route("core-a", "core", 1)
	f.want(f.admit("core-a", "r1", 1, 1, false), nil)
	k1 := f.round("core-a", 1)
	f.want(f.claim(k1, 1, false), nil)
	f.reconcile()
	// The core floor 3 is entirely covered by 2 normal+1 recovery.
	// Five units are genuinely free, not two (double-counted floor).
	m := r06CanonicalMove(r06Move{id: "core-proof", donor: 1, recipient: 4, kind: "o", units: 5, fromEpoch: 1, toEpoch: 1})
	tooMuch := m
	tooMuch.units = 6
	f.want(f.transfer(r06CanonicalMove(tooMuch), false), ErrCapacity)
	f.want(f.transfer(m, true), errB1AProofAbort)
	f.wantRow(1, "o", 8, 0, 2, 1)
	f.want(f.transfer(m, false), nil)
	f.want(f.transfer(m, false), nil)
	f.want(f.transfer(tooMuch, false), errR06Fence)
	f.wantRow(1, "o", 3, 0, 2, 1)
	f.wantRow(4, "o", 5, 0, 0, 0)
	f.wantRow(1, "r", 8, 1, 0, 0)
	f.want(f.retire(1), errR06Fence)
	f.want(f.finish(k1, "retry", 10, false), nil)
	// Even after Retry, transferring another proof unit would violate
	// both core floor and the minimum future claim obligation.
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "bad-core", donor: 1, recipient: 4, kind: "o", units: 1, fromEpoch: 2, toEpoch: 2}), false), ErrCapacity)
	f.want(f.pruneProof(k1, 0, 110, false), nil)
	k2 := f.round("core-a", 2)
	f.want(f.claim(k2, 110, false), nil)
	f.want(f.finish(k2, "terminal", 112, false), nil)
	f.wantRow(1, "a", 8, 0, 0, 0)
	f.wantRow(1, "e", 8, 1, 0, 0)
	f.wantRow(1, "o", 3, 2, 0, 0)
	f.want(f.pruneJob(k2, 211, false), errR06Fence)
	f.want(f.pruneJob(k2, 212, true), errB1AProofAbort)
	f.want(f.pruneJob(k2, 212, false), nil)
	f.want(f.pruneJob(k2, 212, false), nil)
	f.wantRow(1, "e", 8, 0, 0, 0)
	f.want(f.pruneReceipt("core-a", "r1", 99, false), errR06Fence)
	f.want(f.pruneReceipt("core-a", "r1", 100, true), errB1AProofAbort)
	f.want(f.pruneReceipt("core-a", "r1", 100, false), nil)
	f.want(f.pruneReceipt("core-a", "r1", 100, false), nil)
	f.wantRow(1, "r", 8, 0, 0, 0)

	// Owner floor is unused and cannot be exported. Separate receipt
	// allocations leave all other resource limits untouched.
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "bad-owner", donor: 2, recipient: 3, kind: "r", units: 7, fromEpoch: 1, toEpoch: 1}), false), ErrCapacity)
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "owner-r", donor: 2, recipient: 3, kind: "r", units: 6, fromEpoch: 1, toEpoch: 1}), false), nil)
	f.wantRow(2, "r", 2, 0, 0, 0)
	f.wantRow(2, "a", 8, 0, 0, 0)
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "escrow-e", donor: 0, recipient: 4, kind: "e", units: 4, fromEpoch: 1, toEpoch: 2}), false), nil)
	f.wantRow(0, "e", 0, 0, 0, 0)
	f.reconcile()
	t.Log("PERF-B1A R06 A/B/D net core/owner floors, independent units, escrow, rollback and durable move replay PASS")
}

func TestPERFB1AR06EpochContention(t *testing.T) {
	f := newR06(t)
	f.route("old-owner", "owner-a", 2)
	f.want(f.admit("old-owner", "old-r", 2, 1, false), nil)
	k1 := f.round("old-owner", 1)
	f.want(f.claim(k1, 1, false), nil)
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
		moveDone <- f.transferOn(r06CanonicalMove(r06Move{id: "old-o", donor: 2, recipient: 4, kind: "o", units: 5, fromEpoch: 1, toEpoch: 1}), false,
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
		finishDone <- f.finish(k1, "retry", 10, false)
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
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "stale", donor: 2, recipient: 4, kind: "r", units: 1, fromEpoch: 1, toEpoch: 1}), false), errR06Fence)
	f.route("old-owner", "owner-a", 4)
	f.want(f.admit("old-owner", "new-r", 4, 1, false), errR06Fence)
	f.want(f.admit("old-owner", "new-r", 4, 2, false), nil)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_job WHERE id='old-owner' AND bucket=2 AND epoch=1 AND gen=2`)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_receipt WHERE id='new-r' AND bucket=2 AND epoch=2`)
	f.want(f.admit("old-owner", "new-r", 4, 1, false), nil)
	f.want(f.pruneProof(k1, 0, 109, false), errR06Fence)
	f.want(f.pruneProof(k1, 0, 110, true), errB1AProofAbort)
	f.want(f.pruneProof(k1, 0, 110, false), nil)
	f.want(f.pruneProof(k1, 0, 110, false), nil)
	k2 := f.round("old-owner", 2)
	f.want(f.claim(k2, 110, false), nil)
	f.want(f.admit("old-owner", "r-gen3", 4, 2, false), nil)
	f.want(f.finish(k2, "success", 111, true), errB1AProofAbort)
	f.want(f.finish(k2, "success", 111, false), nil)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_job WHERE id='old-owner' AND gen=3 AND state='ready' AND epoch=1`)
	f.want(f.finish(k2, "success", 112, false), nil)
	f.want(f.pruneProof(k2, 0, 211, false), nil)
	k3 := f.round("old-owner", 3)
	f.want(f.claim(k3, 211, false), nil)
	f.want(f.finish(k3, "success", 212, false), nil)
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
		f.want(f.transfer(r06CanonicalMove(r06Move{id: "override-" + kind, donor: 0, recipient: 4, kind: kind, units: 3, fromEpoch: i + 1, toEpoch: i + 1}), false), nil)
	}
	f.route("owner-original", "owner-a", 2)
	f.route("owner-override", "owner-a", 4)
	f.route("blocked", "owner-a", 4)
	f.route("rollback", "owner-a", 2)
	f.want(f.admit("owner-original", "r-original", 2, 1, false), nil)
	f.want(f.admit("owner-override", "r-override", 4, 5, false), nil)
	// O is the tight dimension: all earlier R/A/E deltas must roll back.
	f.want(f.admit("blocked", "r-blocked", 4, 5, false), ErrCapacity)
	assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_receipt WHERE id='r-blocked'`)
	assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r06_job WHERE id='blocked'`)
	f.want(f.admit("rollback", "r-rollback", 2, 1, true), errB1AProofAbort)
	k1 := f.round("owner-override", 1)
	f.want(f.claim(k1, 1, true), errB1AProofAbort)
	f.want(f.claim(k1, 1, false), nil)
	f.want(f.claim(k1, 1, false), nil)
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "borrow-obligation", donor: 4, recipient: 3, kind: "o", units: 1, fromEpoch: 5, toEpoch: 1}), false), ErrCapacity)
	f.want(f.finish(k1, "retry", 10, false), nil)
	k2 := f.round("owner-override", 2)
	f.want(f.claim(k2, 11, false), ErrCapacity)
	// The R02 two-unit future claim guarantee is binding independent of
	// the (zero) override floor and the current used proof count.
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "borrow-headroom", donor: 4, recipient: 3, kind: "o", units: 1, fromEpoch: 5, toEpoch: 1}), false), ErrCapacity)
	f.want(f.pruneProof(k1, 0, 110, false), nil)
	f.want(f.claim(k2, 110, false), nil)
	f.want(f.finish(k2, "terminal", 111, false), nil)
	f.want(f.finish(k2, "terminal", 112, false), nil)
	f.wantRow(4, "r", 3, 1, 0, 0)
	f.wantRow(4, "a", 3, 0, 0, 0)
	f.wantRow(4, "e", 3, 1, 0, 0)
	f.wantRow(4, "o", 3, 2, 0, 0)
	f.wantRow(2, "o", 8, 0, 0, 1)
	f.want(f.retire(4), errR06Fence)
	// Retire an empty bucket only after every allocation has been returned.
	// Shared has no floor/obligations; return each independent resource.
	for i, kind := range []string{"r", "a", "e", "o"} {
		f.want(f.transfer(r06CanonicalMove(r06Move{id: "return-" + kind, donor: 3, recipient: 0, kind: kind, units: 8, fromEpoch: i + 1, toEpoch: i + 5}), false), nil)
	}
	f.want(f.retire(3), nil)
	f.want(f.transfer(r06CanonicalMove(r06Move{id: "retired-target", donor: 0, recipient: 3, kind: "r", units: 1, fromEpoch: 9, toEpoch: 6}), false), errR06Fence)
	f.reconcile()
	t.Log("PERF-B1A R06 E R/A/E/O joint rollback, R02 future claim floor, full terminal and retirement PASS")
}

func TestPERFB1AR06CompetingTransfers(t *testing.T) {
	f := newR06(t)
	first := r06CanonicalMove(r06Move{id: "forward", donor: 1, recipient: 2, kind: "a", units: 5, fromEpoch: 1, toEpoch: 1})
	second := r06CanonicalMove(r06Move{id: "reverse", donor: 2, recipient: 1, kind: "a", units: 6, fromEpoch: 1, toEpoch: 1})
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
	second = r06CanonicalMove(second)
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

func r06RecoveryKey(k r06Round) b1aProofKey {
	out := k.b1aProofKey
	out.op, out.result = "recovery-"+k.op, "recovery-"+k.result
	return out
}

func TestPERFB1AR06IdentityRebuild(t *testing.T) {
	f := newR06(t)
	for i, kind := range []string{"r", "a", "e", "o"} {
		f.want(f.transfer(r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: kind, units: 3, fromEpoch: i + 1, toEpoch: i + 1}), false), nil)
	}
	f.route("rebuild", "owner-a", 2)
	f.want(f.admit("rebuild", "old-receipt", 2, 1, false), nil)
	old := f.round("rebuild", 1)
	f.want(f.claim(old, 1, false), nil)
	f.want(f.finish(old, "success", 10, false), nil)
	f.want(f.pruneJob(old, 10, false), nil)
	f.want(f.finish(old, "success", 109, false), nil)
	f.wantRound(old, 109, "success", nil)
	f.want(f.pruneReceipt("rebuild", "old-receipt", 100, false), nil)
	f.want(f.pruneProof(old, 0, 110, false), nil)
	f.want(f.finish(old, "success", 110, false), errB1AProofUnknown)
	f.wantRound(old, 110, "", errB1AProofUnknown)
	f.route("rebuild", "owner-a", 4)
	f.want(f.admitAt("rebuild", "new-receipt", 4, 5, 111, false), nil)
	fresh := f.round("rebuild", 1)
	if fresh.inc <= old.inc || fresh.bucket == old.bucket || fresh.op == old.op || fresh.result == old.result || fresh.token == old.token {
		t.Fatal("R06 historical identity was reused")
	}
	f.want(f.claim(fresh, 111, false), nil)
	// Simultaneous old replay and legitimate new replay, serialized by the
	// stable resource fence. Old commands can never discover the new key.
	var wg sync.WaitGroup
	results := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		results <- f.finish(old, "success", 112, false)
	}()
	go func() {
		defer wg.Done()
		results <- f.claim(fresh, 112, false)
	}()
	wg.Wait()
	close(results)
	unknown, ok := 0, 0
	for err := range results {
		if errors.Is(err, errB1AProofUnknown) {
			unknown++
		} else if err == nil {
			ok++
		} else {
			t.Fatal(err)
		}
	}
	if unknown != 1 || ok != 1 {
		t.Fatalf("old/new replay unknown=%d ok=%d", unknown, ok)
	}
	f.want(f.claim(old, 112, false), errR06Fence)
	f.want(f.recover(old, r06RecoveryKey(old), true, 112, false), errB1AProofUnknown)
	f.want(f.pruneProof(old, 0, 112, false), nil)
	f.want(f.pruneJob(old, 112, false), errR06Fence)
	for _, corrupt := range []r06Round{
		{b1aProofKey: fresh.b1aProofKey, bucket: 2, epoch: fresh.epoch},
		{b1aProofKey: fresh.b1aProofKey, bucket: fresh.bucket, epoch: fresh.epoch + 1},
	} {
		f.want(f.finish(corrupt, "success", 112, false), errR06Fence)
		f.want(f.recover(corrupt, r06RecoveryKey(corrupt), true, 122, false), errR06Fence)
		f.want(f.pruneProof(corrupt, 0, 999, false), errR06Fence)
	}
	wrong := fresh
	wrong.token = old.token
	f.want(f.finish(wrong, "success", 112, false), errR06Fence)
	wrong = fresh
	wrong.result = old.result
	f.want(f.finish(wrong, "success", 112, false), errR06Fence)
	f.wantRow(4, "o", 3, 0, 2, 1)
	f.want(f.admitAt("rebuild", "new-gen", 4, 5, 112, false), nil)
	f.want(f.claim(fresh, 113, false), errR06Fence)
	f.want(f.finish(fresh, "success", 113, false), nil)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_job WHERE id='rebuild' AND gen=2 AND state='ready'`)
	f.wantRow(4, "o", 3, 1, 0, 1)
	f.wantRound(fresh, 114, "superseded_success", nil)
	f.wantRound(old, 114, "", errB1AProofUnknown)
	f.route("overlap", "owner-a", 2)
	f.want(f.admitAt("overlap", "overlap-old", 2, 1, 120, false), nil)
	prior := f.round("overlap", 1)
	f.want(f.claim(prior, 121, false), nil)
	f.want(f.finish(prior, "success", 122, false), nil)
	f.want(f.pruneJob(prior, 122, false), nil)
	f.want(f.admitAt("overlap", "overlap-new", 2, 1, 215, false), nil)
	current := f.round("overlap", 1)
	f.want(f.claim(current, 215, false), nil)
	f.wantRound(prior, 221, "success", nil)
	f.want(f.finish(prior, "success", 221, false), nil)
	f.wantRound(current, 221, "claimed", nil)
	f.want(f.pruneProof(prior, 0, 222, false), nil)
	f.wantRound(prior, 222, "", errB1AProofUnknown)
	f.wantRound(current, 222, "claimed", nil)
	f.want(f.finish(current, "success", 223, false), nil)
	f.reconcile()
	t.Log("PERF-B1A R06 F1 actual cross-bucket rebuild, old/new replay and exact attribution PASS")
}

func TestPERFB1AR06ApplicableRecovery(t *testing.T) {
	f := newR06(t)
	f.route("protected", "owner-a", 2)
	f.want(f.setRoute("protected", "core", 1), errR06Fence)
	f.want(f.setRoute("protected", "owner-a", 1), errR06Fence)
	f.want(f.admit("protected", "wrong-bucket", 1, 1, false), errR06Fence)
	f.want(f.admit("unmapped", "unknown", 2, 1, false), errR06Fence)
	f.want(f.transfer(r06CanonicalMove(r06Move{donor: 2, recipient: 4, kind: "o", units: 6, fromEpoch: 1, toEpoch: 1}), false), ErrCapacity)
	f.want(f.transfer(r06CanonicalMove(r06Move{donor: 2, recipient: 4, kind: "o", units: 5, fromEpoch: 1, toEpoch: 1}), false), nil)
	f.wantRow(2, "o", 3, 0, 0, 0)
	// Exact owner/class ceilings are distinct from the per-bucket floor.
	f.want(f.transfer(r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: "r", units: 4, fromEpoch: 1, toEpoch: 2}), false), nil)
	f.want(f.transfer(r06CanonicalMove(r06Move{donor: 3, recipient: 4, kind: "r", units: 5, fromEpoch: 1, toEpoch: 3}), false), ErrCapacity)
	f.want(f.transfer(r06CanonicalMove(r06Move{donor: 1, recipient: 3, kind: "r", units: 5, fromEpoch: 1, toEpoch: 1}), false), ErrCapacity)
	f.want(f.admit("protected", "required", 2, 2, false), nil)
	f.want(f.admit("protected", "independent", 2, 2, false), nil)
	f.want(f.admit("protected", "independent", 2, 2, false), nil)
	k := f.round("protected", 1)
	f.want(f.claim(k, 95, false), nil)
	f.want(f.requireReceipt(k, "required"), nil)
	f.want(f.pruneReceipt("protected", "required", 100, false), errR06Fence)
	f.want(f.pruneReceipt("protected", "independent", 99, false), errR06Fence)
	f.want(f.pruneReceipt("protected", "independent", 100, false), nil)
	f.want(f.admitAt("protected", "independent", 2, 2, 100, false), nil)
	f.want(f.pruneReceipt("protected", "independent", 101, false), errR06Fence)
	f.want(f.claim(k, 101, false), errR06Fence)
	recovery := r06RecoveryKey(k)
	f.want(f.recover(k, recovery, true, 104, false), errR06Fence)
	f.want(f.recover(k, recovery, true, 105, true), errB1AProofAbort)
	f.wantRow(2, "o", 3, 0, 2, 1)
	// Real transfer/expired recovery contention. Observe the exact writer
	// PID blocking the recovery's original bucket lock.
	writer, err := f.p.DB.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Release()
	pid := writer.Conn().PgConn().PID()
	staged, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	var wg sync.WaitGroup
	defer func() { unblock(); wg.Wait() }()
	moved, recovered := make(chan error, 1), make(chan error, 1)
	move := r06CanonicalMove(r06Move{donor: 2, recipient: 3, kind: "r", units: 1, fromEpoch: 2, toEpoch: 1})
	wg.Add(1)
	go func() {
		defer wg.Done()
		moved <- f.transferAt(writer, move, 105, false, func() { close(staged); <-release })
	}()
	select {
	case <-staged:
	case err := <-moved:
		t.Fatalf("move did not stage: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		recovered <- f.recover(k, recovery, true, 105, false)
	}()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiting bool
		if err := f.p.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND wait_event_type='Lock'
			AND strpos(query,'SELECT epoch,retired FROM public.perf_r06_bucket')>0
			AND $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case err := <-recovered:
			t.Fatalf("expired recovery escaped move fence: %v", err)
		case <-timer.C:
			t.Fatal("missing expired recovery lock wait")
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-ticker.C:
		}
	}
	unblock()
	f.want(<-moved, nil)
	f.want(<-recovered, nil)
	wg.Wait()
	writer.Release()
	f.want(f.recover(k, recovery, true, 106, false), nil)
	f.want(f.recover(k, recovery, false, 106, false), errR06Fence)
	f.wantRow(2, "o", 3, 1, 0, 1)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r06_proof WHERE outcome='superseded_expired'`)
	f.want(f.pruneReceipt("protected", "required", 204, false), errR06Fence)
	f.want(f.pruneReceipt("protected", "required", 205, false), nil)
	f.want(f.pruneProof(k, 0, 205, false), nil)
	k2 := f.round("protected", 2)
	f.want(f.claim(k2, 205, false), nil)
	f.want(f.recover(k2, r06RecoveryKey(k2), false, 215, false), nil)
	f.wantRow(2, "o", 3, 1, 0, 1)
	f.want(f.pruneProof(k2, 0, 315, false), nil)
	k3 := f.round("protected", 3)
	f.want(f.claim(k3, 315, false), nil)
	f.want(f.recover(k3, r06RecoveryKey(k3), true, 325, true), errB1AProofAbort)
	f.wantRow(2, "o", 3, 0, 2, 1)
	f.want(f.recover(k3, r06RecoveryKey(k3), true, 325, false), nil)
	f.want(f.recover(k3, r06RecoveryKey(k3), true, 326, false), nil)
	f.wantRow(2, "a", 8, 0, 0, 0)
	f.wantRow(2, "e", 8, 1, 0, 0)
	f.wantRow(2, "o", 3, 2, 0, 0)
	f.wantRound(k3, 326, "expired", nil)
	f.wantRound(k3, 425, "", errB1AProofUnknown)
	f.reconcile()
	t.Log("PERF-B1A R06 F2 applicable ceiling, executable floor, receipt dependency and expired recovery contention PASS")
}

func TestPERFB1AR06MoveProofLifecycle(t *testing.T) {
	f := newR06(t)
	mustExec(t, f.ctx, f.p, `UPDATE public.perf_r06_control SET cap=2 WHERE id=1`)
	var synchronousCommit, fsync string
	if err := f.p.DB.QueryRow(f.ctx, `SELECT current_setting('synchronous_commit'),current_setting('fsync')`).Scan(&synchronousCommit, &fsync); err != nil || synchronousCommit != "on" || fsync != "on" {
		t.Fatalf("R06 durable socket fixture requires synchronous_commit/fsync on: %s/%s err=%v", synchronousCommit, fsync, err)
	}
	m := r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: "r", units: 1, fromEpoch: 1, toEpoch: 1})
	for _, mode := range []string{"before", "after"} {
		conn, fault := b1aFaultConnection(t, b1aProofFixture{t: t, ctx: f.ctx, p: f.p}, mode)
		err := f.transferAt(conn, m, 10, false, func() { fault.armed.Store(true) })
		if err == nil || !fault.cut.Load() || !fault.sentCommit.Load() || fault.committed.Load() != (mode == "after") {
			t.Fatalf("R06 %s socket cut err=%v cut=%v serverCommit=%v", mode, err, fault.cut.Load(), fault.committed.Load())
		}
		if mode == "before" {
			f.want(f.moveRead(m, 11), errB1AProofUnknown)
			f.wantRow(4, "r", 0, 0, 0, 0)
		} else {
			f.want(f.moveRead(m, 11), nil)
			f.want(f.transferAt(f.p.DB, m, 11, false, nil), nil)
			f.wantRow(4, "r", 1, 0, 0, 0)
		}
		f.reconcile()
		t.Logf("PERF-B1A R06 F3 actual socket cut mode=%s server_commit=%v readback PASS", mode, fault.committed.Load())
	}
	second := r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: "a", units: 1, fromEpoch: 2, toEpoch: 2})
	f.want(f.transferAt(f.p.DB, second, 12, false, nil), nil)
	third := r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: "e", units: 1, fromEpoch: 3, toEpoch: 3})
	f.want(f.transferAt(f.p.DB, third, 13, false, nil), ErrCapacity)
	invalid := r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: "unknown", units: 1, fromEpoch: 3, toEpoch: 3})
	f.want(f.transferAt(f.p.DB, invalid, 13, false, nil), errR06Fence)
	f.wantRow(4, "e", 0, 0, 0, 0)
	f.want(f.pruneMove(m, 109, false), errR06Fence)
	f.want(f.moveRead(m, 110), errB1AProofUnknown)
	f.want(f.transferAt(f.p.DB, m, 110, false, nil), errB1AProofUnknown)
	f.want(f.pruneMove(m, 110, true), errB1AProofAbort)
	f.want(f.pruneMove(m, 110, false), nil)
	f.want(f.pruneMove(m, 110, false), nil)
	f.want(f.moveRead(m, 111), errB1AProofUnknown)
	f.want(f.transferAt(f.p.DB, m, 111, false, nil), errR06Fence)
	stale := m
	stale.fromEpoch, stale.toEpoch = 3, 3
	f.want(f.transferAt(f.p.DB, stale, 111, false, nil), errR06Fence)
	f.want(f.transferAt(f.p.DB, third, 111, false, nil), nil)
	f.wantRow(4, "e", 1, 0, 0, 0)
	f.reconcile()
	t.Log("PERF-B1A R06 F3 bounded control proof, expired UNKNOWN and stale replay PASS")
}

func TestPERFB1AR06HistoricalRetirement(t *testing.T) {
	f := newR06(t)
	for i, kind := range []string{"r", "a", "e", "o"} {
		f.want(f.transfer(r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: kind, units: 3, fromEpoch: i + 1, toEpoch: i + 1}), false), nil)
	}
	f.route("retire-history", "owner-a", 4)
	f.want(f.admit("retire-history", "historical-receipt", 4, 5, false), nil)
	k := f.round("retire-history", 1)
	f.want(f.claim(k, 1, false), nil)
	f.want(f.recover(k, r06RecoveryKey(k), true, 11, false), nil)
	f.want(f.retire(4), errR06Fence)
	f.want(f.pruneJob(k, 110, false), errR06Fence)
	f.want(f.pruneJob(k, 111, false), nil)
	f.want(f.pruneReceipt("retire-history", "historical-receipt", 111, false), nil)
	f.want(f.pruneProof(k, 0, 111, false), nil)
	f.want(f.pruneProof(k, 1, 111, false), nil)
	f.route("retire-history", "owner-a", 2)
	for i, kind := range []string{"r", "a", "e", "o"} {
		f.want(f.transferAt(f.p.DB, r06CanonicalMove(r06Move{donor: 4, recipient: 0, kind: kind, units: 3, fromEpoch: i + 5, toEpoch: i + 5}), 111, false, nil), nil)
	}
	f.want(f.retire(4), nil)
	f.want(f.transfer(r06CanonicalMove(r06Move{donor: 0, recipient: 4, kind: "r", units: 1, fromEpoch: 9, toEpoch: 10}), false), errR06Fence)
	f.want(f.claim(k, 112, false), errR06Fence)
	f.want(f.recover(k, r06RecoveryKey(k), true, 112, false), errB1AProofUnknown)
	f.reconcile()
	t.Log("PERF-B1A R06 F3 historical receipt/dead/proof cleared, returned capacity and retirement PASS")
}
