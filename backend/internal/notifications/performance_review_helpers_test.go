package notifications

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

type perfIdentity struct {
	store, owner, parent, app, user, topic, resource, key string
}

func perfEventIdentity(store, owner, parent, user, topic, resource, event string) perfIdentity {
	return perfIdentity{store, owner, parent, testApp, user, topic, resource, fmt.Sprintf("%x", sha256.Sum256([]byte("id:"+event)))}
}

func perfReceiptSet(t *testing.T, ctx context.Context, p PostgresInbox) map[perfIdentity]bool {
	t.Helper()
	rows, err := p.DB.Query(ctx, `SELECT store_id::text,owner_user_id::text,parent_seller_id,application_id,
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
	reason string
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
	err := s.p.Enqueue(ctx, e)
	if w, ok := ctx.Value(perfReasonKey{}).(*perfReasonWriter); ok {
		switch {
		case err == nil:
			w.reason = "committed"
		case errors.Is(err, ErrScope):
			w.reason = "scope"
		case errors.Is(err, ErrScopeUnavailable):
			w.reason = "scope_unavailable"
		case errors.Is(err, ErrCapacity):
			w.reason = "capacity"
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
		select {
		case active <- struct{}{}:
		default:
			select {
			case waiting <- struct{}{}:
			default:
				reject("wait_full")
				return
			}
			timer := time.NewTimer(wait)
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
		h.ServeHTTP(w, r.WithContext(ctx))
	})
}
