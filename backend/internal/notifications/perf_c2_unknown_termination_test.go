package notifications

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Server timeout is a separate arm from U4.2. The actual receipt INSERT
// is interrupted on the server while the original ACK context is live.
func perfC2ServerTermination(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		lock bool
		want int
	}{
		{"short_sql", "PERFORM pg_sleep(0.080);", false, 1},
		{"statement_timeout", "PERFORM pg_sleep(0.350);", false, 0},
		{"lock_timeout", "PERFORM pg_advisory_xact_lock(-141038990043::bigint);", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			seedStores(t, ctx, p)
			p = perfTracedPool(t, ctx, p)
			defer cleanStores(t, ctx, p)
			mustExec(t, ctx, p, fmt.Sprintf(`CREATE FUNCTION public.perf_c2_u43_delay() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN %s RETURN NEW; END; $$`, tc.body))
			defer mustExec(t, ctx, p, "DROP FUNCTION public.perf_c2_u43_delay()")
			mustExec(t, ctx, p, `CREATE TRIGGER perf_c2_u43_delay BEFORE INSERT ON app.meli_notification_inbox
				FOR EACH ROW WHEN (NEW.resource_id='49999431')
				EXECUTE FUNCTION public.perf_c2_u43_delay()`)
			defer mustExec(t, ctx, p, "DROP TRIGGER perf_c2_u43_delay ON app.meli_notification_inbox")
			var holder pgx.Tx
			if tc.lock {
				conn, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close(ctx)
				holder, err = conn.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Rollback(ctx)
				if _, err := holder.Exec(ctx, "SELECT pg_advisory_xact_lock(-141038990043::bigint)"); err != nil {
					t.Fatal(err)
				}
			}
			sink := newPerfC2BoundedSink(p)
			sink.serverTimeout = true
			h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
			if err != nil {
				t.Fatal(err)
			}
			req := perfCommercialRequest{
				perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, "49999431", "c2-u43-timeout"),
				"c2-u43-timeout",
			}
			results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
			r := results[0]
			if holder != nil {
				if err := holder.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "short_sql":
				if r.status != 200 || r.reason != "committed" || sink.commitStarted.Load() != 1 {
					t.Fatalf("short SQL control: %+v", r)
				}
			default:
				if r.status != 503 || r.reason != "precommit_budget" || r.stage != "receipt_sql" || sink.commitStarted.Load() != 0 {
					t.Fatalf("expected confirmed precommit rollback, not inferred absence: %+v", r)
				}
				if (tc.lock && sink.lockAborts.Load() != 1) || (!tc.lock && sink.statementAborts.Load() != 1) {
					t.Fatal("missing affirmative server timeout and rollback evidence")
				}
			}
			actual := perfFencedReceiptSet(t, p)
			if len(actual) != tc.want || actual[req.identity] != (tc.want == 1) {
				t.Fatal("U4.3 receipt conservation failed")
			}
			assertCount(t, ctx, p, tc.want, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2 AND generation=1", req.identity.store, req.identity.resource)
			sink.assertEvidence(t, tc.name)
			t.Logf("C2 U43 termination case=%s status=%d reason=%s statement_rollback=%d lock_rollback=%d commits=%d receipt_job=%d latency=%s",
				tc.name, r.status, r.reason, sink.statementAborts.Load(), sink.lockAborts.Load(), sink.commitStarted.Load(), tc.want, r.latency)
		})
	}
}

// S03 durable attempt proof prototype, using actual receipt/job SQL.
// The synthetic scope and epoch are fixtures, not production authorization.
// Each new attempt obtains its Rank1 lock before the legacy admission guard.
type perfC2ProofSink struct {
	p       PostgresInbox
	id      int32
	scope   perfIdentity
	epoch   int
	abort   bool
	lose    bool
}

func (s perfC2ProofSink) Enqueue(ctx context.Context, e Event) error {
	return perfTrackEnqueue(ctx, e, s.enqueue)
}

func (s perfC2ProofSink) enqueue(ctx context.Context, e Event) error {
	k := s.scope
	if e.Key != k.key || e.ResourceID != k.resource || e.ApplicationID != k.app || e.Topic != k.topic || e.UserID != k.user || s.epoch != 1 {
		return ErrScope
	}
	tx, err := s.p.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(131001,$1::int)", s.id); err != nil {
		return err
	}
	if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
		return err
	}
	outcome, err := enqueueReceiptOutcome(ctx, tx, e, "webhook", webhookReceiptSQL, pgx.QueryExecModeExec)
	if err != nil {
		return err
	}
	// Insert the proof only if the receipt exists with the full exact scope.
	// A proof for a different attempt, scope or epoch cannot match.
	tag, err := tx.Exec(ctx, `INSERT INTO public.perf_c2_u43_proof
		(attempt,store_id,owner_id,parent_id,app_id,user_id,topic,resource_id,event_key,epoch,outcome)
		SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11
		WHERE EXISTS (SELECT 1 FROM app.meli_notification_inbox
			WHERE store_id=$2::text::uuid AND owner_user_id=$3::text::uuid AND parent_seller_id=$4
			AND application_id=$5 AND notification_user_id=$6 AND topic=$7 AND resource_id=$8 AND event_key=$9)`,
		s.id, k.store, k.owner, k.parent, k.app, k.user, k.topic, k.resource, k.key, s.epoch, string(outcome))
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("proof scope mismatch")
	}
	if s.abort {
		if err := tx.Rollback(ctx); err != nil {
			return err
		}
		return errors.New("synthetic lost rollback result")
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if s.lose {
		return errors.New("synthetic lost commit result")
	}
	return nil
}

func perfC2ReadAttempt(t *testing.T, ctx context.Context, p PostgresInbox, id int32, k perfIdentity, epoch int) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	// Independent connection and a fresh statement after fencing the
	// original operation. A missing proof alone never means rollback.
	conn, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var acquired bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(131001,$1::int)", id).Scan(&acquired); err != nil {
		t.Fatal(err)
	}
	if !acquired {
		return "inflight_unknown"
	}
	var outcome string
	err = tx.QueryRow(ctx, `SELECT outcome FROM public.perf_c2_u43_proof
		WHERE attempt=$1 AND store_id=$2 AND owner_id=$3 AND parent_id=$4 AND app_id=$5
		AND user_id=$6 AND topic=$7 AND resource_id=$8 AND event_key=$9 AND epoch=$10`,
		id, k.store, k.owner, k.parent, k.app, k.user, k.topic, k.resource, k.key, epoch).Scan(&outcome)
	if errors.Is(err, pgx.ErrNoRows) {
		return "absent_unknown"
	}
	if err != nil {
		t.Fatal(err)
	}
	return outcome
}

func perfC2DurableAttemptProof(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	mustExec(t, ctx, p, `CREATE TABLE public.perf_c2_u43_proof (
		attempt int PRIMARY KEY, store_id text NOT NULL, owner_id text NOT NULL,
		parent_id text NOT NULL, app_id text NOT NULL, user_id text NOT NULL,
		topic text NOT NULL, resource_id text NOT NULL, event_key text NOT NULL,
		epoch int NOT NULL, outcome text NOT NULL CHECK (outcome IN ('accepted_new','accepted_duplicate')))`)
	defer mustExec(t, ctx, p, "DROP TABLE public.perf_c2_u43_proof")
	for _, tc := range []struct {
		name string
		id int32
		abort bool
	}{
		{"rolled_back", 431, true},
		{"committed_reply_lost", 441, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource := fmt.Sprint(49999400 + int(tc.id))
			req := perfCommercialRequest{
				perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, resource, "c2-u43-"+tc.name),
				"c2-u43-"+tc.name,
			}
			// In-flight negative control: proof absence is not read while
			// the original operation guard is held by another transaction.
			holder, err := p.DB.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Rollback(ctx)
			if _, err := holder.Exec(ctx, "SELECT pg_advisory_xact_lock(131001,$1::int)", tc.id); err != nil {
				t.Fatal(err)
			}
			if got := perfC2ReadAttempt(t, ctx, p, tc.id, req.identity, 1); got != "inflight_unknown" {
				t.Fatalf("inflight attempt: %s", got)
			}
			if err := holder.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
			run := func(id int32, abort, lose bool) perfCommercialResult {
				t.Helper()
				sink := perfC2ProofSink{p: p, id: id, scope: req.identity, epoch: 1, abort: abort, lose: lose}
				h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
				if err != nil {
					t.Fatal(err)
				}
				results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
				return results[0]
			}
			first := run(tc.id, tc.abort, true)
			if first.status != 503 || first.reason != "persistence_unresolved" {
				t.Fatalf("original synthetic lost result was changed: %+v", first)
			}
			want := string(receiptNew)
			if tc.abort {
				want = "absent_unknown"
			}
			if got := perfC2ReadAttempt(t, ctx, p, tc.id, req.identity, 1); got != want {
				t.Fatalf("original attempt proof=%s want=%s", got, want)
			}
			// Explicit independent redelivery, not an automatic retry.
			second := run(tc.id+1, false, false)
			if second.status != 200 || second.reason != "committed" {
				t.Fatalf("explicit redelivery: %+v", second)
			}
			wantSecond := string(receiptDuplicate)
			if tc.abort {
				wantSecond = string(receiptNew)
			}
			if got := perfC2ReadAttempt(t, ctx, p, tc.id+1, req.identity, 1); got != wantSecond {
				t.Fatalf("redelivery proof=%s want=%s", got, wantSecond)
			}
			if got := perfC2ReadAttempt(t, ctx, p, tc.id, req.identity, 1); got != want {
				t.Fatalf("redelivery rewrote original attempt: %s", got)
			}
			wrong := req.identity
			wrong.owner = testOwnerB
			if perfC2ReadAttempt(t, ctx, p, tc.id+1, wrong, 1) != "absent_unknown" ||
				perfC2ReadAttempt(t, ctx, p, tc.id+1, req.identity, 2) != "absent_unknown" {
				t.Fatal("proof crossed owner or epoch")
			}
			assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_inbox WHERE store_id=$1 AND resource_id=$2", req.identity.store, resource)
			assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2 AND generation=1", req.identity.store, resource)
			// Reuse of an attempt ID must not overwrite the original proof.
			reused := run(tc.id+1, false, false)
			if reused.status != 503 || reused.reason != "persistence_unresolved" ||
				perfC2ReadAttempt(t, ctx, p, tc.id+1, req.identity, 1) != wantSecond {
				t.Fatal("attempt reuse rewrote evidence")
			}
			assertCount(t, ctx, p, 1, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2 AND generation=1", req.identity.store, resource)
			t.Logf("C2 U43 attempt case=%s original_http=%d original_proof=%s explicit_redelivery_http=%d redelivery_proof=%s generation=1 inflight_and_scope_epoch_negative=PASS reuse_rejected=true original_ack_unchanged=true synthetic_lost_reply=true",
				tc.name, first.status, want, second.status, wantSecond)
		})
	}
	assertCount(t, ctx, p, 3, "SELECT count(*) FROM public.perf_c2_u43_proof")
}
