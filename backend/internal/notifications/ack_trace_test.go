package notifications

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"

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

	for _, outcome := range []receiptAdmission{receiptNew, receiptDuplicate} {
		output.Reset()
		trace := newACKTrace()
		trace.topic = "marketplace_orders"
		trace.next("commit")
		trace.receipt = outcome
		trace.next("committed")
		trace.report(nil)
		if !strings.Contains(output.String(), "outcome=committed final_stage=committed") ||
			!strings.Contains(output.String(), "topic=marketplace_orders receipt="+string(outcome)) ||
			strings.Count(output.String(), "notification admission ") != 1 {
			t.Fatalf("confirmed admission not counted once: %q", output.String())
		}
	}
	for _, err := range []error{context.DeadlineExceeded, context.Canceled, errors.New("private driver detail")} {
		output.Reset()
		trace := newACKTrace()
		trace.topic = "private topic\nforged=true"
		trace.next("commit")
		trace.receipt = receiptNew // even a tentative outcome cannot leak as success
		trace.report(err)
		got := output.String()
		if strings.Contains(got, "receipt=") || strings.Contains(got, "outcome=committed") ||
			!strings.Contains(got, "final_stage=commit") || !strings.Contains(got, "topic=other") ||
			strings.Contains(got, "private") || strings.Contains(got, "forged") {
			t.Fatalf("unconfirmed or unsafe receipt diagnostic: %q", got)
		}
	}
}
