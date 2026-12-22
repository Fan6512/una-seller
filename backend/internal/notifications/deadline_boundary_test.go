package notifications

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Stall only BEGIN until the preparation context expires. The real PG driver
// still runs; no receipt statement or COMMIT may follow the failed BEGIN.
type beginDeadlineTracer struct {
	perfAdmissionTracer
	begins, afterBegin int
}

func (tr *beginDeadlineTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	ctx = tr.perfAdmissionTracer.TraceQueryStart(ctx, conn, data)
	if data.SQL == "begin" {
		tr.begins++
		<-ctx.Done()
	} else {
		tr.afterBegin++
	}
	return ctx
}

func TestNotificationPostgresLegacyBeginDeadlineIsKnownNoWrite(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)

	tracer := &beginDeadlineTracer{}
	cfg := p.DB.Config()
	cfg.ConnConfig.Tracer = tracer
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Warm a connection so this proves BEGIN timing, not pool acquisition.
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	tracer.afterBegin = 0

	raw, err := NewReceiver(testApp, token, perfTrackedSink{PostgresInbox{DB: db}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(eventBody(testOrder, "976", testChildA, "legacy-begin-deadline")))
	req.Header.Set(ingressHeader, token)
	w := httptest.NewRecorder()
	perfTracked(raw).ServeHTTP(w, req)
	if w.Code != 503 || w.Header().Get("X-Perf-Reason") != "precommit_budget" || w.Header().Get("X-Perf-Stage") != "begin" {
		t.Errorf("HTTP=%d reason=%s stage=%s phases=%s", w.Code, w.Header().Get("X-Perf-Reason"), w.Header().Get("X-Perf-Stage"), w.Header().Get("X-Perf-Phases"))
	}
	if tracer.begins != 1 || tracer.afterBegin != 0 {
		t.Errorf("begin=%d other SQL=%d; want one BEGIN and no subsequent SQL", tracer.begins, tracer.afterBegin)
	}
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_inbox WHERE resource_id='976'")
	assertCount(t, ctx, p, 0, "SELECT count(*) FROM app.meli_notification_jobs WHERE resource_id='976'")
}

type d1DeadlineSinkFunc func(context.Context, Event) error

func (s d1DeadlineSinkFunc) Enqueue(ctx context.Context, e Event) error { return s(ctx, e) }

// Flush the status at the decision, rather than letting net/http buffer it
// until ServeHTTP returns and clears its temporary connection deadline.
type d1FlushStatusWriter struct{ http.ResponseWriter }

func (w d1FlushStatusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w d1FlushStatusWriter) WriteHeader(status int) {
	w.ResponseWriter.WriteHeader(status)
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func TestWHPerfD1Stage4DeadlineResponseReachesClient(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"timed_out", context.DeadlineExceeded},
		{"late_commit", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := make(chan bool, 1)
			h, err := newD1Receiver(testApp, token, d1DeadlineSinkFunc(func(ctx context.Context, _ Event) error {
				deadline, ok := ctx.Deadline()
				withinBudget := ok && time.Until(deadline) <= 400*time.Millisecond
				<-ctx.Done()
				seen <- withinBudget && errors.Is(ctx.Err(), context.DeadlineExceeded)
				return tc.err
			}))
			if err != nil {
				t.Fatal(err)
			}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.ServeHTTP(d1FlushStatusWriter{w}, r)
			}))
			defer s.Close()
			client := s.Client()
			client.Timeout = 2 * time.Second
			req, err := http.NewRequest(http.MethodPost, s.URL+Path, strings.NewReader(eventBody(testOrder, "976", testChildA, "d1-deadline")))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(ingressHeader, token)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("deadline decision never reached client: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get(d1AttemptResponseHeader) == "" {
				t.Fatalf("HTTP=%d, attempt header present=%t", resp.StatusCode, resp.Header.Get(d1AttemptResponseHeader) != "")
			}
			select {
			case withinBudget := <-seen:
				if !withinBudget {
					t.Fatal("sink did not expire inside the unchanged 400ms processing budget")
				}
			default:
				t.Fatal("receiver returned without testing the sink deadline")
			}
		})
	}
}
