package notifications

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Delay only the marked receiver request, at a known pgx call boundary.
// Diagnostics/fixture cleanup keep using independent, uncancelled contexts.
type perfC2BeginBoundaryTracer struct {
	perfAdmissionTracer
	afterAcquire     bool
	acquires, begins int
}

func (*perfC2BeginBoundaryTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	return ctx
}

func (b *perfC2BeginBoundaryTracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, d pgxpool.TraceAcquireEndData) {
	if ctx.Value(perfQueryTraceKey{}) != nil && d.Err == nil && d.Conn != nil {
		b.acquires++
		if b.afterAcquire {
			<-ctx.Done()
		}
	}
}

func (b *perfC2BeginBoundaryTracer) TraceQueryStart(ctx context.Context, c *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	ctx = b.perfAdmissionTracer.TraceQueryStart(ctx, c, d)
	if ctx.Value(perfQueryTraceKey{}) != nil && d.SQL == "begin" {
		b.begins++
		if !b.afterAcquire {
			<-ctx.Done()
		}
	}
	return ctx
}

func perfC2BoundedBeginBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		afterAcquire bool
		begins       int
	}{
		{"acquired_before_cutoff_observed", "precommit_budget", true, 0},
		{"begin_invoked_unconfirmed", "persistence_unresolved", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p := testDatabase(t)
			seedStores(t, ctx, p)
			defer cleanStores(t, ctx, p)
			cfg := p.DB.Config()
			tracer := &perfC2BeginBoundaryTracer{afterAcquire: tc.afterAcquire}
			cfg.ConnConfig.Tracer = tracer
			db, err := pgxpool.NewWithConfig(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			sink := newPerfC2BoundedSink(PostgresInbox{DB: db})
			h, err := NewReceiverForTopics(testApp, token, sink, []string{testOrder})
			if err != nil {
				t.Fatal(err)
			}
			req := perfCommercialRequest{perfEventIdentity(testStoreA, testOwnerA, testParentA, testChildA, testOrder, "49999304", "c2-begin-boundary"), "c2-begin-boundary"}
			results, _, _ := perfCommercialRun(t, ctx, perfTracked(h), []perfCommercialRequest{req}, 0, 1)
			r := results[0]
			if r.status != http.StatusServiceUnavailable || r.reason != tc.reason || tracer.acquires != 1 || tracer.begins != tc.begins {
				t.Fatalf("status=%d reason=%s successful_acquires=%d begin_invocations=%d", r.status, r.reason, tracer.acquires, tracer.begins)
			}
			if sink.probes.Load() != 0 || sink.commitStarted.Load() != 0 || db.Stat().AcquiredConns() != 0 {
				t.Fatal("post-BEGIN probe, COMMIT, or checked-out connection")
			}
			if len(perfFencedReceiptSet(t, p)) != 0 {
				t.Fatal("unexpected receipt")
			}
			assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_jobs WHERE store_id=$1 AND resource_id=$2", req.identity.store, req.identity.resource)
			sink.assertEvidence(t, tc.name)
		})
	}
}
