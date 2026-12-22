package notifications

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type perfIdentity struct {
	store, owner, parent, app, user, topic, resource, key string
}

func perfEventIdentity(store, owner, parent, user, topic, resource, event string) perfIdentity {
	return perfIdentity{store, owner, parent, testApp, user, topic, resource, fmt.Sprintf("%x", sha256.Sum256([]byte("id:"+event)))}
}

func perfReceiptSet(t *testing.T, ctx context.Context, p PostgresInbox) map[perfIdentity]bool {
	t.Helper()
	return perfReadReceiptSet(t, ctx, p.DB)
}

type perfReceiptReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func perfReadReceiptSet(t *testing.T, ctx context.Context, reader perfReceiptReader) map[perfIdentity]bool {
	t.Helper()
	rows, err := reader.Query(ctx, `SELECT store_id::text,owner_user_id::text,parent_seller_id,application_id,
		notification_user_id,topic,resource_id,event_key FROM app.meli_notification_inbox`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := make(map[perfIdentity]bool)
	for rows.Next() {
		var k perfIdentity
		if err := rows.Scan(&k.store, &k.owner, &k.parent, &k.app, &k.user, &k.topic, &k.resource, &k.key); err != nil {
			t.Fatal(err)
		}
		if out[k] {
			t.Fatal("duplicate persisted receipt identity")
		}
		out[k] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func perfAssertReceiptSet(t *testing.T, ctx context.Context, p PostgresInbox, expected map[perfIdentity]bool) {
	t.Helper()
	got := perfReceiptSet(t, ctx, p)
	for k := range expected {
		if !got[k] {
			t.Fatalf("missing acknowledged identity: %+v", k)
		}
	}
	for k := range got {
		if !expected[k] {
			t.Fatalf("unaccounted persisted identity (including unresolved commit if applicable): %+v", k)
		}
	}
}

func perfLatency(a []time.Duration) string {
	if len(a) == 0 {
		return "n=0"
	}
	slices.Sort(a)
	return fmt.Sprintf("n=%d p50=%s p95=%s p99=%s max=%s", len(a), a[(len(a)*50+99)/100-1],
		a[(len(a)*95+99)/100-1], a[(len(a)*99+99)/100-1], a[len(a)-1])
}

// Test-only response classification. Do not expose diagnostic headers in
// production. Unwrap preserves the actual receiver's read-deadline support.
type perfReasonWriter struct {
	http.ResponseWriter
	reason               string
	includeSuccessPhases bool
}

func (w *perfReasonWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *perfReasonWriter) WriteHeader(status int) {
	if w.reason == "" {
		w.reason = fmt.Sprintf("pre_enqueue_%d", status)
	}
	w.Header().Set("X-Perf-Reason", w.reason)
	w.ResponseWriter.WriteHeader(status)
}

type perfReasonKey struct{}

type perfTrackedSink struct {
	p PostgresInbox
}

func (s perfTrackedSink) Enqueue(ctx context.Context, e Event) error {
	return perfTrackEnqueue(ctx, e, s.p.Enqueue)
}

func perfTrackEnqueue(ctx context.Context, e Event, enqueue func(context.Context, Event) error) error {
	trace := &perfQueryTrace{started: time.Now(), stage: "acquire"}
	err := enqueue(context.WithValue(ctx, perfQueryTraceKey{}, trace), e)
	if trace.stage == "acquire" {
		trace.acquire = time.Since(trace.started)
	}
	if w, ok := ctx.Value(perfReasonKey{}).(*perfReasonWriter); ok {
		if err != nil {
			w.Header().Set("X-Perf-Error", ackFailureClass(err))
		}
		if err != nil || w.includeSuccessPhases {
			w.Header().Set("X-Perf-Stage", trace.stage)
			w.Header().Set("X-Perf-Phases", trace.format())
			w.Header().Set("X-Perf-Backend", fmt.Sprint(trace.backendPID))
		}
		switch {
		case err == nil:
			w.reason = "committed"
		case errors.Is(err, ErrScope):
			w.reason = "scope"
		case errors.Is(err, ErrScopeUnavailable):
			w.reason = "scope_unavailable"
		case errors.Is(err, ErrCapacity):
			w.reason = "capacity"
		case errors.Is(err, ErrAdmissionBudget):
			w.reason = "precommit_budget"
		default:
			// A deadline or transport failure at COMMIT is not evidence of
			// rollback. Keep it unresolved, never classify it as rejected-new.
			w.reason = "persistence_unresolved"
		}
	}
	return err
}

func perfTracked(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrapped := &perfReasonWriter{ResponseWriter: w}
		h.ServeHTTP(wrapped, r.WithContext(context.WithValue(r.Context(), perfReasonKey{}, wrapped)))
	})
}

// Prototype only: keep the real receiver's eight active slots unchanged,
// bound additional waiting requests, and consume the same 400ms total
// deadline. No body is buffered and no response is acknowledged here.
func perfWaitGate(h http.Handler, waiters int, wait time.Duration) http.Handler {
	return perfWaitGateObserved(h, waiters, wait, nil)
}

// The optional callback is only used by deterministic gate contract tests.
func perfWaitGateObserved(h http.Handler, waiters int, wait time.Duration, reserved func()) http.Handler {
	active := make(chan struct{}, 8)
	waiting := make(chan struct{}, waiters)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := sha256.Sum256([]byte(token))
		provided := sha256.Sum256([]byte(r.Header.Get(ingressHeader)))
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare(expected[:], provided[:]) != 1 {
			h.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), ackBudget)
		defer cancel()
		reject := func(reason string) {
			w.Header().Set("X-Perf-Reason", reason)
			w.Header().Set("Connection", "close")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		var waitDeadline time.Time
		select {
		case active <- struct{}{}:
		default:
			select {
			case waiting <- struct{}{}:
			default:
				reject("wait_full")
				return
			}
			waitDeadline = time.Now().Add(wait)
			timer := time.NewTimer(time.Until(waitDeadline))
			if reserved != nil {
				reserved()
			}
			select {
			case active <- struct{}{}:
				timer.Stop()
				<-waiting
			case <-ctx.Done():
				timer.Stop()
				<-waiting
				reject("wait_cancelled")
				return
			case <-timer.C:
				<-waiting
				reject("wait_timeout")
				return
			}
		}
		defer func() { <-active }()
		if ctx.Err() != nil {
			reject("wait_cancelled")
			return
		}
		if !waitDeadline.IsZero() && !time.Now().Before(waitDeadline) {
			reject("wait_timeout")
			return
		}
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Test-only pgx query tracer: no SQL arguments or raw errors are emitted.
// This observes the actual Enqueue statements, not a duplicate implementation.
// QueryEnd runs on the same goroutine as QueryStart; each HTTP sink invocation
// carries its own state. Rollback does not overwrite the failing phase.
type perfQueryTraceKey struct{}

type perfQueryTrace struct {
	started, queryStart                        time.Time
	stage                                      string
	backendPID                                 uint32
	acquire, begin, admission, receipt, commit time.Duration
}

func (t *perfQueryTrace) format() string {
	phase := func(d time.Duration) string {
		if d == 0 {
			return "N/A"
		}
		return d.String()
	}
	return fmt.Sprintf("acquire=%s;begin=%s;admission=%s;receipt_sql=%s;commit=%s",
		phase(t.acquire), phase(t.begin), phase(t.admission), phase(t.receipt), phase(t.commit))
}

type perfAdmissionTracer struct{}

func (perfAdmissionTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if trace, ok := ctx.Value(perfQueryTraceKey{}).(*perfQueryTrace); ok {
		now := time.Now()
		trace.backendPID = conn.PgConn().PID()
		switch {
		case data.SQL == "begin":
			trace.acquire = now.Sub(trace.started)
			trace.stage = "begin"
		case strings.Contains(data.SQL, "pg_advisory_xact_lock") || strings.Contains(data.SQL, "pg_try_advisory_xact_lock"):
			trace.stage = "admission"
		case data.SQL == webhookReceiptSQL:
			trace.stage = "receipt_sql"
		case data.SQL == "commit":
			trace.stage = "commit"
		default:
			return ctx
		}
		trace.queryStart = now
	}
	return ctx
}

func (perfAdmissionTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if trace, ok := ctx.Value(perfQueryTraceKey{}).(*perfQueryTrace); ok && !trace.queryStart.IsZero() {
		elapsed := time.Since(trace.queryStart)
		switch trace.stage {
		case "begin":
			trace.begin = elapsed
		case "admission":
			trace.admission = elapsed
		case "receipt_sql":
			trace.receipt = elapsed
		case "commit":
			trace.commit = elapsed
		}
		trace.queryStart = time.Time{}
	}
}

func perfTracedPool(t *testing.T, ctx context.Context, p PostgresInbox) PostgresInbox {
	t.Helper()
	cfg := p.DB.Config()
	cfg.ConnConfig.Tracer = perfAdmissionTracer{}
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	p.DB.Close()
	p.DB = db
	return p
}

// Read in a fresh transaction after the request handlers and mock worker
// have drained. The unchanged admission lock fences earlier transactions;
// no replay, repair, ACK, or write is performed during this readback.
// A missing row is absent at this fenced snapshot, not proof the client
// knew rollback at the time of the original 503.
func perfFencedReceiptSet(t *testing.T, p PostgresInbox) map[perfIdentity]bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := lockAdmission(ctx, tx, pgx.QueryExecModeExec); err != nil {
		t.Fatal(err)
	}
	return perfReadReceiptSet(t, ctx, tx)
}
