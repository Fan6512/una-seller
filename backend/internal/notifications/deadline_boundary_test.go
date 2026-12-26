package notifications

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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
