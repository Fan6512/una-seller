package notifications

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5"
)

// d1WebhookSink is the isolated Receiver-to-ledger adapter. Deliberately not
// registered in API startup. Until a restricted global scope resolver exists,
// row_security=off must fail closed if the fixture role cannot see all candidates.
type d1WebhookSink struct {
	inbox PostgresInbox
}

var _ Sink = (*d1WebhookSink)(nil)

var errD1AdmissionUnconfirmed = errors.New("notification admission not confirmed")

type d1AttemptContextKey struct{}

const d1AttemptResponseHeader = "X-Una-Isolated-Attempt-ID"

const d1AttemptTraceLimit = 64

type d1AttemptTraceKey struct{}

// d1AttemptTrace records the request-local lifecycle of one isolated HTTP
// attempt: pool acquisition, advisory locks, durable attempt proof and commit
// result. It lives only in the request context (fixed 64-entry bound) and is
// never shared between requests or retained after the handler returns.
type d1AttemptTrace struct {
	mu     sync.Mutex
	id     string
	stages []string
	proof  string
	state  string
}

func d1TraceFrom(ctx context.Context) *d1AttemptTrace {
	tr, _ := ctx.Value(d1AttemptTraceKey{}).(*d1AttemptTrace)
	return tr
}

func d1TraceStage(ctx context.Context, stage string) {
	tr := d1TraceFrom(ctx)
	if tr == nil {
		return
	}
	tr.mu.Lock()
	if len(tr.stages) < d1AttemptTraceLimit {
		tr.stages = append(tr.stages, stage)
	}
	tr.mu.Unlock()
}

func d1TraceState(ctx context.Context, state string) {
	tr := d1TraceFrom(ctx)
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.state = state
	tr.mu.Unlock()
}

func d1TraceProof(ctx context.Context, result string) {
	tr := d1TraceFrom(ctx)
	if tr == nil {
		return
	}
	tr.mu.Lock()
	tr.proof = result
	if len(tr.stages) < d1AttemptTraceLimit {
		tr.stages = append(tr.stages, "proof:"+result)
	}
	tr.mu.Unlock()
}

func (t *d1AttemptTrace) snapshot() (string, []string, string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	stages := make([]string, len(t.stages))
	copy(stages, t.stages)
	return t.id, stages, t.proof, t.state
}

// newD1Receiver binds a server-generated, request-local ID and trace to the
// real HTTP attempt. This wrapper is candidate-only; the production receiver
// is unchanged.
func newD1Receiver(appID, ingressToken string, sink Sink) (http.Handler, error) {
	handler, err := NewReceiver(appID, ingressToken, sink)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		attemptID := d1NewUUID()
		w.Header().Set(d1AttemptResponseHeader, attemptID)
		ctx := d1WithAttemptID(req.Context(), attemptID)
		ctx = context.WithValue(ctx, d1AttemptTraceKey{}, &d1AttemptTrace{id: attemptID})
		handler.ServeHTTP(w, req.WithContext(ctx))
	}), nil
}

// d1WithAttemptID binds an internally generated identifier to one request,
// not to global sink state. Do not accept this identifier from HTTP headers.
func d1WithAttemptID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, d1AttemptContextKey{}, id)
}

func (s *d1WebhookSink) Enqueue(ctx context.Context, event Event) error {
	if !idPattern.MatchString(event.ApplicationID) || !idPattern.MatchString(event.UserID) ||
		!ValidResourceID(event.Topic, event.ResourceID) || len(event.Key) != 64 ||
		event.ReceivedAt.IsZero() {
		return ErrB1BInvalidInput
	}
	attemptID, _ := ctx.Value(d1AttemptContextKey{}).(string)
	// Fail closed: an HTTP admission attempt must carry the server-generated
	// request credential. Never invent a detached credential in the sink.
	if !b1bValidUUID(attemptID) {
		return ErrB1BInvalidInput
	}

	d1TraceStage(ctx, "pool_acquire")
	execution := b1bRun(ctx, s.inbox.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL synchronous_commit=on`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SET LOCAL row_security=off`); err != nil {
			return err
		}
		if err := b1bLockWriter(ctx, tx); err != nil {
			return err
		}
		// Global store-ambiguity decision under the shared alias guard before
		// any readiness/authorization or ledger mutation.
		scope, auth, err := d1ResolveScopeGuarded(ctx, tx, event.UserID, event.ApplicationID)
		if err != nil {
			return err
		}
		if err := d1LockResource(ctx, tx, scope, event.Topic, event.ResourceID); err != nil {
			return err
		}
		prepared, err := d1PrepareBatch(ctx, tx, []B1BAdmission{{
			Scope: scope, Topic: event.Topic, ResourceID: event.ResourceID, EventKey: event.Key,
			Source: "webhook", ReceivedAt: event.ReceivedAt, AttemptID: attemptID,
			ExpectedAuthRevision: auth,
		}})
		if err != nil {
			return err
		}
		return d1ChargeBatch(ctx, tx, prepared, b1bAdmitAppMode{})
	})
	switch execution.State {
	case B1BCommitted:
		return nil
	case B1BConfirmedRollback:
		if execution.Err != nil {
			return execution.Err
		}
	}
	// Do not surface a tentative scope/receipt outcome on an uncertain commit.
	// Receiver maps this to 503; a later successful delivery cannot change it.
	return errD1AdmissionUnconfirmed
}
