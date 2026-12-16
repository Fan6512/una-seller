package notifications

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestACKFailureClass(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "committed"},
		{fmt.Errorf("wrapped: %w", context.DeadlineExceeded), "deadline"},
		{context.Canceled, "cancelled"},
		{fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "57014"}), "query_cancelled"},
		{&pgconn.PgError{Code: "23505"}, "storage_error"},
		{ErrScope, "scope_rejected"},
		{ErrScopeUnavailable, "scope_unavailable"},
		{ErrCapacity, "capacity"},
		{errors.New("private driver message"), "storage_error"},
	} {
		if got := ackFailureClass(tc.err); got != tc.want {
			t.Fatalf("classification=%q want=%q", got, tc.want)
		}
	}
}

func TestACKTraceOnlyReportsConfirmedReceipt(t *testing.T) {
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)
	observations := NewReceiptObservations()

	for _, outcome := range []receiptAdmission{receiptNew, receiptDuplicate} {
		trace := newACKTrace()
		trace.topic = "marketplace_orders"
		trace.next("commit")
		trace.receipt = outcome
		trace.next("committed")
		trace.report(nil, observations)
	}
	if n, d := observations.totals("marketplace_orders"); n != 1 || d != 1 || output.Len() != 0 {
		t.Fatalf("fast successes should only update counters: new=%d duplicate=%d logs=%q", n, d, output.String())
	}

	// Retain the original slow-success diagnostic without synchronous output.
	trace := newACKTrace()
	trace.started = trace.started.Add(-250 * time.Millisecond)
	trace.topic = "marketplace_orders"
	trace.next("commit")
	trace.receipt = receiptNew
	trace.next("committed")
	trace.report(nil, observations)
	select {
	case line := <-observations.slow:
		if !strings.Contains(line, "outcome=committed final_stage=committed") ||
			!strings.Contains(line, "topic=marketplace_orders sample=slow") || strings.Contains(line, "receipt=") {
			t.Fatalf("unexpected slow diagnostic: %q", line)
		}
	default:
		t.Fatal("missing slow diagnostic")
	}
	if output.Len() != 0 {
		t.Fatal("slow success used synchronous logging")
	}
	for _, err := range []error{context.DeadlineExceeded, context.Canceled, errors.New("private driver detail")} {
		output.Reset()
		trace := newACKTrace()
		trace.topic = "private topic\nforged=true"
		trace.next("commit")
		trace.receipt = receiptNew // a tentative outcome must not count as success
		trace.report(err, observations)
		got := output.String()
		if strings.Contains(got, "receipt=") || strings.Contains(got, "outcome=committed") ||
			!strings.Contains(got, "final_stage=commit") || !strings.Contains(got, "topic=other") ||
			strings.Contains(got, "private") || strings.Contains(got, "forged") {
			t.Fatalf("unconfirmed or unsafe receipt diagnostic: %q", got)
		}
	}
	if n, d := observations.totals("marketplace_orders"); n != 2 || d != 1 {
		t.Fatalf("confirmed totals changed after failed commits: %d/%d", n, d)
	}
	if n, d := observations.totals("other"); n != 0 || d != 0 {
		t.Fatal("failed admission counted in other")
	}
}
