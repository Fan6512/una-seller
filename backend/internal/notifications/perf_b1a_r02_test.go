package notifications

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// R02 synthetic durable fixture. Normal tables survive transaction/connection
// boundaries. No production writer, lease clock, schema or platform is used.
// One claimed round reserves two proof units (worst case). A normal result
// uses one, active terminal uses two; expired terminal additionally converts
// the protected recovery unit. Superseded rounds leave latest work ready.
// Logical times and fixed retention are test inputs, not production policy.
// Logical test ticks, not production durations. The retained outcome must
// cover the entire bounded replay/recovery window. At its exclusive end,
// replay/readback is UNKNOWN even when the expired row has not been pruned.
const (
	b1aClaimUnits     = 2
	b1aLeaseTicks     = 10
	b1aReplayTicks    = 100
	b1aRetentionTicks = b1aReplayTicks
)

var (
	errB1AProofFence   = errors.New("R02 synthetic identity or lease fence")
	errB1AProofUnknown = errors.New("R02 synthetic proof absent or outside window")
	errB1AProofAbort   = errors.New("R02 synthetic abort before commit")
)

type b1aProofKey struct {
	scope, job, op, token, result string
	inc, gen, seq                 int
}

type b1aProofFixture struct {
	t   *testing.T
	ctx context.Context
	p   PostgresInbox
}

func newB1AProofFixture(t *testing.T, cap int) b1aProofFixture {
	t.Helper()
	ctx, p := testDatabase(t)
	var version int
	if err := p.DB.QueryRow(ctx, `SELECT current_setting('server_version_num')::int`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Logf("PERF-B1A PostgreSQL server_version_num=%d", version)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r02_budget (
		id integer PRIMARY KEY CHECK(id=1), cap integer NOT NULL,
		used integer NOT NULL DEFAULT 0, normal integer NOT NULL DEFAULT 0, recovery integer NOT NULL DEFAULT 0,
		CHECK(used>=0 AND normal>=0 AND recovery>=0 AND used+normal+recovery<=cap),
		CHECK(recovery=0 OR recovery+2<=cap))`)
	if os.Getenv("TEST_RESTART_PHASE") != "before" {
		t.Cleanup(func() {
			mustExec(t, ctx, p, `DROP TABLE IF EXISTS public.perf_r02_child,public.perf_r02_op,public.perf_r02_job,public.perf_r02_budget; DROP SEQUENCE IF EXISTS public.perf_r02_inc`)
		})
	}
	mustExec(t, ctx, p, `CREATE SEQUENCE public.perf_r02_inc AS bigint NO CYCLE`)
	mustExec(t, ctx, p, `INSERT INTO public.perf_r02_budget(id,cap) VALUES(1,$1)`, cap)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r02_job (
		scope text NOT NULL, job text NOT NULL, inc integer NOT NULL, gen integer NOT NULL,
		seq integer NOT NULL DEFAULT 0, state text NOT NULL DEFAULT 'ready',
		op text NOT NULL DEFAULT '', token text NOT NULL DEFAULT '', lease_until integer NOT NULL DEFAULT 0,
		recovery boolean NOT NULL DEFAULT true, PRIMARY KEY(scope,job,inc), UNIQUE(scope,job),
		CHECK(state IN ('ready','leased','done','dead')),
		CHECK(recovery=(state IN ('ready','leased'))),
		CHECK((state='leased')=(op<>'' AND token<>'' AND lease_until>0)))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r02_op (
		op text PRIMARY KEY, result_id text NOT NULL UNIQUE, scope text NOT NULL, job text NOT NULL,
		inc integer NOT NULL, gen integer NOT NULL, seq integer NOT NULL, token text NOT NULL,
		kind text NOT NULL CHECK(kind IN ('normal','recovery','terminal')),
		outcome text NOT NULL CHECK(outcome IN ('claimed','retry','success','expired','terminal','superseded_retry','superseded_success','superseded_terminal','superseded_expired')),
		units integer NOT NULL, keep_until integer NOT NULL,
		recovery_op text NOT NULL DEFAULT '', recovery_result text NOT NULL DEFAULT '', recovery_terminal boolean NOT NULL DEFAULT false,
		CHECK((outcome='claimed' AND kind='normal' AND units=2 AND keep_until=0)
		   OR (outcome<>'claimed' AND units=0 AND keep_until>0)),
		CHECK(kind='normal' OR outcome='terminal'),
		CHECK((outcome IN ('expired','superseded_expired'))=(recovery_op<>'' AND recovery_result<>'')))`)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_r02_child (
		scope text NOT NULL, job text NOT NULL, inc integer NOT NULL, PRIMARY KEY(scope,job,inc),
		FOREIGN KEY(scope,job,inc) REFERENCES public.perf_r02_job(scope,job,inc) ON DELETE CASCADE)`)
	return b1aProofFixture{t: t, ctx: ctx, p: p}
}

func (f b1aProofFixture) tx(fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(f.ctx, f.p.DB, fn)
}

func (f b1aProofFixture) execOne(tx pgx.Tx, q string, args ...any) error {
	tag, err := tx.Exec(f.ctx, q, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("R02 exact delta rows=%d: %w", tag.RowsAffected(), errB1AProofFence)
	}
	return nil
}

// The stable resource fence survives deletion of a particular incarnation.
// Hash collisions only serialize unrelated synthetic resources; no hash is
// used as proof identity. No per-operation tombstone is needed.
func (f b1aProofFixture) fence(tx pgx.Tx, k b1aProofKey) error {
	_, err := tx.Exec(f.ctx, `SELECT pg_advisory_xact_lock(hashtext($1),hashtext($2))`, k.scope, k.job)
	return err
}

func (f b1aProofFixture) admit(k b1aProofKey) (b1aProofKey, error) {
	err := f.tx(func(tx pgx.Tx) error {
		if err := f.fence(tx, k); err != nil {
			return err
		}
		// Allocate rather than accept a caller-supplied incarnation. Sequence
		// gaps on abort are safe; no reset/cycle or reuse within this fixture.
		if err := tx.QueryRow(f.ctx, `SELECT nextval('public.perf_r02_inc')`).Scan(&k.inc); err != nil {
			return err
		}
		k = b1aCanonicalProofKey(k)
		if err := f.execOne(tx, `INSERT INTO public.perf_r02_job(scope,job,inc,gen) VALUES($1,$2,$3,$4)`,
			k.scope, k.job, k.inc, k.gen); err != nil {
			return err
		}
		if err := f.execOne(tx, `INSERT INTO public.perf_r02_child(scope,job,inc) VALUES($1,$2,$3)`, k.scope, k.job, k.inc); err != nil {
			return err
		}
		// Permanent recovery obligations must leave at least one complete
		// claim after transient normal/used proofs drain. Keep this bound
		// even while other claims are live; never borrow protected recovery.
		tag, err := tx.Exec(f.ctx, `UPDATE public.perf_r02_budget SET recovery=recovery+1
			WHERE id=1 AND used+normal+recovery<cap AND recovery+1<=cap-$1`, b1aClaimUnits)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrCapacity
		}
		return err
	})
	if err != nil {
		return b1aProofKey{}, err
	}
	return k, nil
}

func (f b1aProofFixture) mustAdmit(k b1aProofKey) b1aProofKey {
	f.t.Helper()
	got, err := f.admit(k)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

type b1aProofJob struct {
	gen, seq, until  int
	state, op, token string
	recovery         bool
}

func (f b1aProofFixture) lockJob(tx pgx.Tx, k b1aProofKey) (b1aProofJob, error) {
	j, err := f.lockCurrentJob(tx, k)
	if err == nil && j.gen != k.gen {
		return j, errB1AProofFence
	}
	return j, err
}

// Current generation may advance while an old lease is still held. The
// exact claimed identity remains in op/token/seq; never let old work remove
// the latest job or consume its protected recovery reservation.
func (f b1aProofFixture) lockCurrentJob(tx pgx.Tx, k b1aProofKey) (b1aProofJob, error) {
	var j b1aProofJob
	if err := f.fence(tx, k); err != nil {
		return j, err
	}
	err := tx.QueryRow(f.ctx, `SELECT gen,seq,state,op,token,lease_until,recovery FROM public.perf_r02_job
		WHERE scope=$1 AND job=$2 AND inc=$3 FOR UPDATE`, k.scope, k.job, k.inc).
		Scan(&j.gen, &j.seq, &j.state, &j.op, &j.token, &j.until, &j.recovery)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && j.gen < k.gen) {
		return j, errB1AProofFence
	}
	return j, err
}

type b1aProofRecord struct {
	key           b1aProofKey
	kind, outcome string
	units, keep   int
}

func (f b1aProofFixture) readOp(tx pgx.Tx, op string) (b1aProofRecord, error) {
	var r b1aProofRecord
	r.key.op = op
	err := tx.QueryRow(f.ctx, `SELECT scope,job,inc,gen,seq,token,result_id,kind,outcome,units,keep_until
		FROM public.perf_r02_op WHERE op=$1`, op).
		Scan(&r.key.scope, &r.key.job, &r.key.inc, &r.key.gen, &r.key.seq, &r.key.token, &r.key.result,
			&r.kind, &r.outcome, &r.units, &r.keep)
	return r, err
}

func (f b1aProofFixture) insertOp(tx pgx.Tx, k b1aProofKey, kind, outcome string, units, keep int) error {
	return f.execOne(tx, `INSERT INTO public.perf_r02_op(op,result_id,scope,job,inc,gen,seq,token,kind,outcome,units,keep_until)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		k.op, k.result, k.scope, k.job, k.inc, k.gen, k.seq, k.token, kind, outcome, units, keep)
}

// The stable resource fence is shared by claim, finish, recovery, lookup and prune.
// An absent record is never turned into success. Claim replay cannot recreate
// a deleted round because the durable sequence has already advanced.
func (f b1aProofFixture) claim(k b1aProofKey, now int, abort bool) error {
	return f.claimOn(f.p.DB, k, now, abort, nil)
}

func (f b1aProofFixture) claimOn(db interface {
	Begin(context.Context) (pgx.Tx, error)
}, k b1aProofKey, now int, abort bool, beforeCommit func()) error {
	if k != b1aCanonicalProofKey(k) || k.inc <= 0 || k.gen <= 0 || k.seq <= 0 {
		return errB1AProofFence
	}
	return pgx.BeginFunc(f.ctx, db, func(tx pgx.Tx) error {
		j, err := f.lockJob(tx, k)
		if err != nil {
			return err
		}
		r, err := f.readOp(tx, k.op)
		if err == nil {
			if r.key != k || r.kind != "normal" || r.outcome != "claimed" ||
				j.state != "leased" || j.op != k.op || j.token != k.token || j.seq != k.seq || now >= j.until {
				return errB1AProofFence
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if j.state != "ready" || !j.recovery || k.seq != j.seq+1 {
			return errB1AProofFence
		}
		if err := f.insertOp(tx, k, "normal", "claimed", 2, 0); err != nil {
			return err
		}
		if err := f.execOne(tx, `UPDATE public.perf_r02_job SET state='leased',seq=$4,op=$5,token=$6,lease_until=$7
			WHERE scope=$1 AND job=$2 AND inc=$3`, k.scope, k.job, k.inc, k.seq, k.op, k.token, now+b1aLeaseTicks); err != nil {
			return err
		}
		tag, err := tx.Exec(f.ctx, `/* r02 claim budget */ UPDATE public.perf_r02_budget SET normal=normal+$1
			WHERE id=1 AND used+normal+recovery+$1<=cap`, b1aClaimUnits)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrCapacity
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

func (f b1aProofFixture) resolve(tx pgx.Tx, k b1aProofKey, outcome string, now int) error {
	return f.execOne(tx, `UPDATE public.perf_r02_op SET outcome=$2,units=0,keep_until=$3
		WHERE op=$1 AND outcome='claimed' AND units=2`, k.op, outcome, now+b1aRetentionTicks)
}

func (f b1aProofFixture) setJob(tx pgx.Tx, k b1aProofKey, state string, recovery bool) error {
	return f.execOne(tx, `UPDATE public.perf_r02_job SET state=$4,op='',token='',lease_until=0,recovery=$5
		WHERE scope=$1 AND job=$2 AND inc=$3`, k.scope, k.job, k.inc, state, recovery)
}

func (f b1aProofFixture) finish(k b1aProofKey, outcome string, now int, abort bool) error {
	return f.finishOn(f.p.DB, k, outcome, now, abort, nil)
}

func (f b1aProofFixture) finishOn(db interface {
	Begin(context.Context) (pgx.Tx, error)
}, k b1aProofKey, outcome string, now int, abort bool, beforeCommit func()) error {
	if k != b1aCanonicalProofKey(k) || (outcome != "retry" && outcome != "success" && outcome != "terminal") {
		return errB1AProofFence
	}
	return pgx.BeginFunc(f.ctx, db, func(tx pgx.Tx) error {
		if err := f.fence(tx, k); err != nil {
			return err
		}
		r, err := f.readOp(tx, k.op)
		if errors.Is(err, pgx.ErrNoRows) {
			return errB1AProofUnknown
		}
		if err != nil {
			return err
		}
		if r.key != k || r.kind != "normal" {
			return errB1AProofFence
		}
		if r.outcome != "claimed" {
			if now >= r.keep {
				return errB1AProofUnknown
			}
			if r.outcome == "superseded_"+outcome {
				return nil
			}
			if r.outcome == outcome {
				if outcome == "terminal" {
					key := b1aTerminalProofKey(k)
					proof, err := f.readOp(tx, key.op)
					if errors.Is(err, pgx.ErrNoRows) {
						return errB1AProofUnknown
					}
					if err != nil {
						return err
					}
					if proof.key != key || proof.kind != "terminal" || proof.outcome != "terminal" {
						return errB1AProofFence
					}
					if now >= proof.keep {
						return errB1AProofUnknown
					}
				}
				return nil
			}
			return errB1AProofFence
		}
		j, err := f.lockCurrentJob(tx, k)
		if err != nil {
			return err
		}
		if j.state != "leased" || j.seq != k.seq || j.op != k.op || j.token != k.token || now >= j.until || !j.recovery {
			return errB1AProofFence
		}
		resolved := outcome
		if j.gen > k.gen {
			resolved = "superseded_" + outcome
		}
		if err := f.resolve(tx, k, resolved, now); err != nil {
			return err
		}
		state, recovery, release, used := "ready", true, 0, 1
		switch resolved {
		case "success":
			state, recovery, release = "done", false, 1
		case "terminal":
			state, recovery, release, used = "dead", false, 1, 2
			if err := f.insertOp(tx, b1aTerminalProofKey(k), "terminal", "terminal", 0, now+b1aRetentionTicks); err != nil {
				return err
			}
		}
		if err := f.setJob(tx, k, state, recovery); err != nil {
			return err
		}
		if err := f.execOne(tx, `UPDATE public.perf_r02_budget SET used=used+$2,normal=normal-2,recovery=recovery-$1
			WHERE id=1 AND normal>=2 AND recovery>=$1`, release, used); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		if beforeCommit != nil {
			beforeCommit()
		}
		return nil
	})
}

// Requeue uses the expired round's normal proof reservation; terminal recovery
// additionally consumes the protected unit for its distinct recovery outcome.
// No new headroom is required in either case.
func (f b1aProofFixture) recover(k, recoveryKey b1aProofKey, terminal bool, now int, abort bool) error {
	if k != b1aCanonicalProofKey(k) || recoveryKey.scope != k.scope || recoveryKey.job != k.job || recoveryKey.inc != k.inc ||
		recoveryKey.gen != k.gen || recoveryKey.seq != k.seq || recoveryKey.token != k.token ||
		recoveryKey.op != "recovery-"+k.op || recoveryKey.result != "recovery-"+k.result {
		return errB1AProofFence
	}
	return f.tx(func(tx pgx.Tx) error {
		if err := f.fence(tx, k); err != nil {
			return err
		}
		r, err := f.readOp(tx, k.op)
		if errors.Is(err, pgx.ErrNoRows) {
			return errB1AProofUnknown
		}
		if err != nil {
			return err
		}
		if r.key != k || r.kind != "normal" {
			return errB1AProofFence
		}
		if r.outcome != "claimed" && now >= r.keep {
			return errB1AProofUnknown
		}
		if r.outcome == "expired" || r.outcome == "superseded_expired" {
			var savedOp, savedResult string
			var savedTerminal bool
			if err := tx.QueryRow(f.ctx, `SELECT recovery_op,recovery_result,recovery_terminal FROM public.perf_r02_op WHERE op=$1`, k.op).
				Scan(&savedOp, &savedResult, &savedTerminal); err != nil {
				return err
			}
			if savedOp != recoveryKey.op || savedResult != recoveryKey.result || savedTerminal != terminal {
				return errB1AProofFence
			}
			if !terminal || r.outcome == "superseded_expired" {
				return nil
			}
			proof, err := f.readOp(tx, recoveryKey.op)
			if errors.Is(err, pgx.ErrNoRows) {
				return errB1AProofUnknown
			}
			if err != nil {
				return err
			}
			if proof.key != recoveryKey || proof.kind != "recovery" || proof.outcome != "terminal" {
				return errB1AProofFence
			}
			if now >= proof.keep {
				return errB1AProofUnknown
			}
			return nil
		}
		j, err := f.lockCurrentJob(tx, k)
		if err != nil {
			return err
		}
		if r.outcome != "claimed" || j.state != "leased" || j.seq != k.seq || j.op != k.op ||
			j.token != k.token || now < j.until || !j.recovery {
			return errB1AProofFence
		}
		resolved := "expired"
		if j.gen > k.gen {
			resolved = "superseded_expired"
		}
		if err := f.execOne(tx, `UPDATE public.perf_r02_op SET outcome=$6,units=0,keep_until=$5,
			recovery_op=$2,recovery_result=$3,recovery_terminal=$4 WHERE op=$1 AND outcome='claimed' AND units=2`,
			k.op, recoveryKey.op, recoveryKey.result, terminal, now+b1aRetentionTicks, resolved); err != nil {
			return err
		}
		state, keepRecovery, extra := "ready", true, 0
		if terminal && resolved == "expired" {
			state, keepRecovery, extra = "dead", false, 1
			if err := f.insertOp(tx, recoveryKey, "recovery", "terminal", 0, now+b1aRetentionTicks); err != nil {
				return err
			}
		}
		if err := f.setJob(tx, k, state, keepRecovery); err != nil {
			return err
		}
		if err := f.execOne(tx, `UPDATE public.perf_r02_budget SET used=used+1+$1,normal=normal-2,recovery=recovery-$1
			WHERE id=1 AND normal>=2 AND recovery>=$1`, extra); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

// Fresh transaction readback after taking the same job fence as writers.
// Missing/expired proof is UNKNOWN; it is not authorization to retry.
func (f b1aProofFixture) lookup(k b1aProofKey, now int) (string, error) {
	return f.lookupOn(f.p.DB, k, now)
}

func (f b1aProofFixture) lookupOn(db interface {
	Begin(context.Context) (pgx.Tx, error)
}, k b1aProofKey, now int) (string, error) {
	var outcome string
	err := pgx.BeginFunc(f.ctx, db, func(tx pgx.Tx) error {
		if err := f.fence(tx, k); err != nil {
			return err
		}
		r, err := f.readOp(tx, k.op)
		if errors.Is(err, pgx.ErrNoRows) {
			return errB1AProofUnknown
		}
		if err != nil {
			return err
		}
		if r.key != k {
			return errB1AProofFence
		}
		if r.outcome == "claimed" {
			j, err := f.lockCurrentJob(tx, k)
			if err != nil {
				return err
			}
			if j.gen != k.gen || j.state != "leased" || j.seq != k.seq || j.op != k.op || j.token != k.token || now >= j.until {
				return errB1AProofUnknown
			}
		} else if now >= r.keep {
			return errB1AProofUnknown
		} else if r.kind == "normal" && r.outcome == "terminal" {
			key := b1aTerminalProofKey(k)
			proof, err := f.readOp(tx, key.op)
			if errors.Is(err, pgx.ErrNoRows) {
				return errB1AProofUnknown
			}
			if err != nil {
				return err
			}
			if proof.key != key || proof.kind != "terminal" || proof.outcome != "terminal" || now >= proof.keep {
				return errB1AProofUnknown
			}
		}
		outcome = r.outcome
		return nil
	})
	return outcome, err
}

// One bounded deletion, with exact identity and the same writer fence.
// The used delta follows the actual deleted row, not merely its expiry.
func (f b1aProofFixture) prune(k b1aProofKey, now int, abort bool) error {
	return f.tx(func(tx pgx.Tx) error {
		if err := f.fence(tx, k); err != nil {
			return err
		}
		r, err := f.readOp(tx, k.op)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if r.key != k || r.outcome == "claimed" || now < r.keep {
			return errB1AProofFence
		}
		if err := f.execOne(tx, `DELETE FROM public.perf_r02_op WHERE op=$1 AND outcome<>'claimed' AND keep_until<=$2`, k.op, now); err != nil {
			return err
		}
		if err := f.execOne(tx, `UPDATE public.perf_r02_budget SET used=used-1 WHERE id=1 AND used>0`); err != nil {
			return err
		}
		if abort {
			return errB1AProofAbort
		}
		return nil
	})
}

func (f b1aProofFixture) want(err, expected error) {
	f.t.Helper()
	if !errors.Is(err, expected) {
		f.t.Fatalf("R02 got err=%v want=%v", err, expected)
	}
}

func (f b1aProofFixture) wantProof(k b1aProofKey, now int, outcome string, expected error) {
	f.t.Helper()
	got, err := f.lookup(k, now)
	if got != outcome || !errors.Is(err, expected) {
		f.t.Fatalf("R02 readback op=%s got=%q err=%v want=%q err=%v", k.op, got, err, outcome, expected)
	}
}

func (f b1aProofFixture) wantBudget(cap, used, normal, recovery int) {
	f.t.Helper()
	var c, u, n, r, actualU, actualN, actualR, broken int
	err := f.p.DB.QueryRow(f.ctx, `SELECT cap,used,normal,recovery,
		(SELECT count(*) FROM public.perf_r02_op WHERE outcome<>'claimed'),
		(SELECT coalesce(sum(units),0) FROM public.perf_r02_op WHERE outcome='claimed'),
		(SELECT count(*) FROM public.perf_r02_job WHERE recovery),
		(SELECT count(*) FROM public.perf_r02_job j WHERE j.state='leased' AND NOT EXISTS
			(SELECT 1 FROM public.perf_r02_op o WHERE o.op=j.op AND o.scope=j.scope AND o.job=j.job
			 AND o.inc=j.inc AND o.gen<=j.gen AND o.seq=j.seq AND o.token=j.token AND o.outcome='claimed'))
		+(SELECT count(*) FROM public.perf_r02_op o WHERE o.outcome='claimed' AND NOT EXISTS
			(SELECT 1 FROM public.perf_r02_job j WHERE j.op=o.op AND j.scope=o.scope AND j.job=o.job
			 AND j.inc=o.inc AND j.gen>=o.gen AND j.seq=o.seq AND j.token=o.token AND j.state='leased'))
		FROM public.perf_r02_budget WHERE id=1`).Scan(&c, &u, &n, &r, &actualU, &actualN, &actualR, &broken)
	if err != nil || c != cap || u != used || n != normal || r != recovery ||
		actualU != u || actualN != n || actualR != r || broken != 0 {
		f.t.Fatalf("R02 cap=%d ledger=%d/%d/%d actual=%d/%d/%d broken=%d want=%d/%d/%d/%d err=%v",
			c, u, n, r, actualU, actualN, actualR, broken, cap, used, normal, recovery, err)
	}
}

func (f b1aProofFixture) wantJob(k b1aProofKey, state string, seq int) {
	f.t.Helper()
	var gotState string
	var gotSeq int
	err := f.p.DB.QueryRow(f.ctx, `SELECT state,seq FROM public.perf_r02_job WHERE scope=$1 AND job=$2 AND inc=$3`,
		k.scope, k.job, k.inc).Scan(&gotState, &gotSeq)
	if err != nil || gotState != state || gotSeq != seq {
		f.t.Fatalf("R02 job=%s state=%s seq=%d want=%s/%d err=%v", k.job, gotState, gotSeq, state, seq, err)
	}
}

// Canonical injective text encoding of the complete synthetic round key.
// %q escapes separators; prefixes separate claim/result/recovery/terminal.
// No caller-chosen IDs and no reusable sequence after proof deletion.
func b1aCanonicalProofKey(k b1aProofKey) b1aProofKey {
	id := fmt.Sprintf("%q/%q/%d/%d/%d", k.scope, k.job, k.inc, k.gen, k.seq)
	k.op, k.result, k.token = "claim-"+id, "result-"+id, "synthetic-token-"+id
	return k
}

func b1aR02Key(job string, seq int) b1aProofKey {
	return b1aCanonicalProofKey(b1aProofKey{scope: "synthetic-owner", job: job, gen: 1, seq: seq})
}

func b1aNextProofKey(k b1aProofKey, seq int) b1aProofKey {
	k.seq = seq
	return b1aCanonicalProofKey(k)
}

func b1aTerminalProofKey(k b1aProofKey) b1aProofKey {
	k.op, k.result = "terminal-"+k.op, "terminal-"+k.result
	return k
}

func TestPERFB1APersistentProofRecovery(t *testing.T) {
	f := newB1AProofFixture(t, 5)
	a1 := f.mustAdmit(b1aR02Key("a", 1))
	a2 := b1aNextProofKey(a1, 2)
	b := f.mustAdmit(b1aR02Key("b", 1))
	f.wantBudget(5, 0, 0, 2)
	f.want(f.claim(a1, 10, true), errB1AProofAbort)
	f.wantJob(a1, "ready", 0)
	f.wantProof(a1, 10, "", errB1AProofUnknown)
	f.wantBudget(5, 0, 0, 2)

	// Pin a reader before the writer commits. Discard the successful reply
	// at the caller boundary, then recover using a different PG connection.
	reader, err := f.p.DB.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	f.want(f.claim(a1, 10, false), nil)
	got, err := f.lookupOn(reader, a1, 11)
	if err != nil || got != "claimed" {
		t.Fatalf("R02 committed claim readback on independent connection: %q %v", got, err)
	}
	t.Log("PERF-B1A R02 simulated lost reply readback on distinct PG connection PASS")
	f.wantProof(a1, 11, "claimed", nil)
	f.want(f.claim(a1, 11, false), nil)
	conflict := b
	conflict.op = a1.op
	f.want(f.claim(conflict, 11, false), errB1AProofFence)
	f.want(f.claim(b, 11, false), ErrCapacity)
	f.wantJob(b, "ready", 0)
	f.wantProof(b, 11, "", errB1AProofUnknown)
	f.wantBudget(5, 0, 2, 2)
	wrong := a1
	wrong.token = "different-token"
	f.want(f.finish(wrong, "retry", 12, false), errB1AProofFence)
	wrong = a1
	wrong.scope = "other-owner"
	f.wantProof(wrong, 12, "", errB1AProofFence)
	wrong = a1
	wrong.inc++
	f.wantProof(wrong, 12, "", errB1AProofFence)
	wrong = a1
	wrong.gen++
	f.wantProof(wrong, 12, "", errB1AProofFence)
	wrong = a1
	wrong.result = "wrong-result"
	f.wantProof(wrong, 12, "", errB1AProofFence)
	f.want(f.prune(a1, 1000, false), errB1AProofFence)
	f.want(f.finish(a1, "retry", 12, true), errB1AProofAbort)
	f.wantProof(a1, 12, "claimed", nil)
	f.wantJob(a1, "leased", 1)
	f.wantBudget(5, 0, 2, 2)

	f.want(f.finish(a1, "retry", 12, false), nil)
	f.wantProof(a1, 12, "retry", nil)
	f.want(f.finish(a1, "retry", 12, false), nil)
	f.want(f.finish(a1, "success", 12, false), errB1AProofFence)
	f.wantJob(a1, "ready", 1)
	f.wantBudget(5, 1, 0, 2)
	f.want(f.claim(a2, 13, false), nil)
	f.want(f.claim(b, 14, false), ErrCapacity)
	c := b1aR02Key("new-at-full", 1)
	_, err = f.admit(c)
	f.want(err, ErrCapacity)
	assertCount(t, f.ctx, f.p, 0, `SELECT count(*) FROM public.perf_r02_job WHERE job=$1`, c.job)
	f.wantBudget(5, 1, 2, 2)
	f.want(f.finish(a1, "retry", 14, false), nil)
	f.wantJob(a2, "leased", 2)
	f.want(f.finish(a2, "success", 23, false), errB1AProofFence)
	f.wantProof(a2, 23, "", errB1AProofUnknown)

	recovery := a2
	recovery.op, recovery.result = "recovery-"+a2.op, "recovery-"+a2.result
	f.want(f.recover(a2, recovery, true, 22, false), errB1AProofFence)
	f.want(f.recover(a2, recovery, true, 24, true), errB1AProofAbort)
	f.wantJob(a2, "leased", 2)
	f.wantProof(recovery, 24, "", errB1AProofUnknown)
	f.wantBudget(5, 1, 2, 2)
	f.want(f.recover(a2, recovery, true, 24, false), nil)
	f.wantProof(a2, 24, "expired", nil)
	f.wantProof(recovery, 24, "terminal", nil)
	got, err = f.lookupOn(reader, recovery, 24)
	if err != nil || got != "terminal" {
		t.Fatalf("R02 committed recovery readback on independent connection: %q %v", got, err)
	}
	f.want(f.recover(a2, recovery, true, 24, false), nil)
	f.want(f.recover(a2, recovery, false, 24, false), errB1AProofFence)
	wrongRecovery := recovery
	wrongRecovery.op = "other-recovery"
	f.want(f.recover(a2, wrongRecovery, true, 24, false), errB1AProofFence)
	f.want(f.finish(a2, "success", 24, false), errB1AProofFence)
	f.wantJob(a2, "dead", 2)
	f.wantBudget(5, 3, 0, 1)
	f.want(f.claim(b, 25, false), ErrCapacity)
	f.wantJob(b, "ready", 0)
	f.want(f.prune(a1, 111, false), errB1AProofFence)
	f.wantBudget(5, 3, 0, 1)
	f.want(f.prune(a1, 113, true), errB1AProofAbort)
	f.wantBudget(5, 3, 0, 1)
	assertCount(t, f.ctx, f.p, 1, `SELECT count(*) FROM public.perf_r02_op WHERE op=$1`, a1.op)
	f.wantProof(a1, 113, "", errB1AProofUnknown)
	f.want(f.prune(a1, 113, false), nil)
	f.want(f.prune(a1, 113, false), nil)
	f.wantProof(a1, 113, "", errB1AProofUnknown)
	f.want(f.claim(a1, 113, false), errB1AProofFence)
	f.wantBudget(5, 2, 0, 1)
	f.want(f.claim(b, 114, false), nil)
	f.wantBudget(5, 2, 2, 1)
	f.want(f.finish(b, "success", 115, false), nil)
	f.wantProof(b, 115, "success", nil)
	f.want(f.finish(b, "success", 115, false), nil)
	f.wantJob(b, "done", 1)
	f.wantBudget(5, 3, 0, 0)
	t.Log("PERF-B1A R02 durable multi-transaction claim/retry/full terminal/rollback/prune/re-admission PASS")
}

func TestPERFB1APersistentProofConcurrentExhaustion(t *testing.T) {
	f := newB1AProofFixture(t, 4)
	keys := []b1aProofKey{f.mustAdmit(b1aR02Key("c", 1)), f.mustAdmit(b1aR02Key("d", 1))}
	observer, err := f.p.DB.Acquire(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Release()
	blocker, err := f.p.DB.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(f.ctx)
	var pid int
	if err := blocker.QueryRow(f.ctx, `SELECT pg_backend_pid() FROM public.perf_r02_budget WHERE id=1 FOR NO KEY UPDATE`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	start, ready := make(chan struct{}), make(chan struct{}, 2)
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, k := range keys {
		wg.Add(1)
		go func(k b1aProofKey) {
			defer wg.Done()
			ready <- struct{}{}
			<-start
			results <- f.claim(k, 10, false)
		}(k)
	}
	<-ready
	<-ready
	close(start)
	defer func() {
		_ = blocker.Rollback(f.ctx)
		wg.Wait()
	}()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waiters, direct int
		err := observer.QueryRow(f.ctx, `SELECT count(*),count(*) FILTER (WHERE $1=ANY(pg_blocking_pids(pid))) FROM pg_stat_activity
			WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock'
			AND strpos(query,'r02 claim budget')>0`, pid).Scan(&waiters, &direct)
		if err != nil {
			t.Fatal(err)
		}
		if waiters == 2 && direct > 0 {
			t.Logf("PERF-B1A R02 actual concurrent ledger waiters=%d blocker=%d", waiters, pid)
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("R02 missing two concurrent PG lock waiters: %d", waiters)
		case <-f.ctx.Done():
			t.Fatal(f.ctx.Err())
		case <-ticker.C:
		}
	}
	f.want(blocker.Rollback(f.ctx), nil)
	wg.Wait()
	close(results)
	accepted, rejected := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, ErrCapacity):
			rejected++
		default:
			t.Fatal(err)
		}
	}
	if accepted != 1 || rejected != 1 {
		t.Fatalf("R02 concurrent accepted=%d rejected=%d want=1/1", accepted, rejected)
	}
	f.wantBudget(4, 0, 2, 2)
	var winner, loser b1aProofKey
	for _, k := range keys {
		outcome, err := f.lookup(k, 11)
		if err == nil && outcome == "claimed" {
			winner = k
		} else if errors.Is(err, errB1AProofUnknown) {
			loser = k
		} else {
			t.Fatalf("R02 unexpected readback %s %v", outcome, err)
		}
	}
	if winner.op == "" || loser.op == "" {
		t.Fatal("R02 expected exactly one committed claim and one unknown")
	}
	f.wantJob(loser, "ready", 0)
	f.want(f.claim(winner, 11, false), nil)
	f.wantBudget(4, 0, 2, 2)
	requeue := winner
	requeue.op, requeue.result = "recovery-"+winner.op, "recovery-"+winner.result
	f.want(f.recover(winner, requeue, false, 20, false), nil)
	f.want(f.recover(winner, requeue, false, 21, false), nil)
	f.want(f.recover(winner, requeue, true, 21, false), errB1AProofFence)
	wrongRecovery := requeue
	wrongRecovery.result = "different-recovery-result"
	f.want(f.recover(winner, wrongRecovery, false, 21, false), errB1AProofFence)
	f.want(f.finish(winner, "success", 21, false), errB1AProofFence)
	f.wantProof(winner, 21, "expired", nil)
	f.wantJob(winner, "ready", 1)
	f.wantBudget(4, 1, 0, 2)
	next := b1aNextProofKey(winner, 2)
	f.want(f.claim(next, 21, false), ErrCapacity)
	f.want(f.claim(loser, 21, false), ErrCapacity)
	f.want(f.prune(winner, 119, false), errB1AProofFence)
	f.want(f.prune(winner, 120, false), nil)
	f.wantProof(winner, 120, "", errB1AProofUnknown)
	f.want(f.claim(winner, 120, false), errB1AProofFence)
	f.wantBudget(4, 0, 0, 2)
	f.want(f.claim(next, 121, false), nil)
	f.want(f.finish(next, "success", 122, false), nil)
	f.wantBudget(4, 1, 0, 1)
	f.want(f.claim(loser, 123, false), nil)
	f.wantBudget(4, 1, 2, 1)
	f.want(f.finish(loser, "success", 124, false), nil)
	f.wantBudget(4, 2, 0, 0)
	t.Log("PERF-B1A R02 concurrent exhaustion, expired requeue, cleanup and blocked job resumes PASS")
}
