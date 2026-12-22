package notifications

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A minimal transaction double checks the commit/rollback decision itself,
// without a database or a timing-dependent network fault.
type b1bCommitResultTx struct {
	pgx.Tx
	commitErr, rollbackErr error
	commits, rollbacks     int
}

func (tx *b1bCommitResultTx) Begin(context.Context) (pgx.Tx, error) {
	return tx, nil
}
func (tx *b1bCommitResultTx) Commit(context.Context) error {
	tx.commits++
	return tx.commitErr
}
func (tx *b1bCommitResultTx) Rollback(ctx context.Context) error {
	tx.rollbacks++
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return tx.rollbackErr
}

func TestWHPerfB1BCommitOutcomeClassification(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want B1BCommitState
	}{
		{"success", nil, B1BCommitted},
		{"explicit_rollback", pgx.ErrTxCommitRollback, B1BConfirmedRollback},
		{"serialization", &pgconn.PgError{Severity: "ERROR", Code: "40001"}, B1BConfirmedRollback},
		{"deferred_constraint", &pgconn.PgError{Severity: "ERROR", Code: "23514"}, B1BConfirmedRollback},
		{"statement_completion_unknown", &pgconn.PgError{Severity: "ERROR", Code: "40003"}, B1BCommitUnknown},
		{"transaction_resolution_unknown", &pgconn.PgError{Severity: "ERROR", Code: "08007"}, B1BCommitUnknown},
		{"server_shutdown", &pgconn.PgError{Severity: "FATAL", Code: "57P01"}, B1BCommitUnknown},
		{"fatal_even_with_abort_code", &pgconn.PgError{Severity: "FATAL", Code: "40001"}, B1BCommitUnknown},
		{"deadline", context.DeadlineExceeded, B1BCommitUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &b1bCommitResultTx{commitErr: tc.err}
			got := b1bRun(context.Background(), tx, func(pgx.Tx) error { return nil })
			if got.State != tc.want || !errors.Is(got.Err, tc.err) || tx.commits != 1 || tx.rollbacks != 0 {
				t.Fatalf("result=%+v commits=%d rollbacks=%d", got, tx.commits, tx.rollbacks)
			}
		})
	}
}

func TestWHPerfB1BExpiredBeforeCommit(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rollbackErr error
		want        B1BCommitState
	}{
		{"confirmed", nil, B1BConfirmedRollback},
		{"unconfirmed", errors.New("rollback response lost"), B1BCommitUnknown},
		{"closed_without_proof", pgx.ErrTxClosed, B1BCommitUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tx := &b1bCommitResultTx{rollbackErr: tc.rollbackErr}
			got := b1bRun(ctx, tx, func(pgx.Tx) error { cancel(); return nil })
			if got.State != tc.want || !errors.Is(got.Err, context.Canceled) || tx.commits != 0 || tx.rollbacks != 1 {
				t.Fatalf("result=%+v commits=%d rollbacks=%d", got, tx.commits, tx.rollbacks)
			}
		})
	}
}

func TestWHPerfD1UnknownNeverBecomesRetryable(t *testing.T) {
	for _, cause := range []error{ErrD1IntentBusy, ErrD1IntentConflict, ErrScope, ErrScopeUnavailable, ErrCapacity, ErrD1Water, pgx.ErrNoRows} {
		tx := &b1bCommitResultTx{rollbackErr: errors.New("rollback response lost")}
		exec := b1bRun(context.Background(), tx, func(pgx.Tx) error { return cause })
		aborted := 0
		err := d1PageExecutionError(exec, func() error { aborted++; return nil })
		if !errors.Is(err, ErrD1OutcomeUnknown) || errors.Is(err, cause) || aborted != 0 {
			t.Fatalf("unknown %v: got %v, aborts=%d", cause, err, aborted)
		}
		if err := d1ExecutionError(exec); !errors.Is(err, ErrD1OutcomeUnknown) || errors.Is(err, cause) {
			t.Fatalf("control boundary exposed %v: %v", cause, err)
		}
	}
	for _, tc := range []struct {
		name     string
		exec     B1BExecution
		abortErr error
		want     error
		aborts   int
	}{
		{"committed", B1BExecution{State: B1BCommitted}, nil, nil, 0},
		{"rollback_and_abort_confirmed", B1BExecution{State: B1BConfirmedRollback, Err: ErrCapacity}, nil, ErrCapacity, 1},
		{"abort_unconfirmed", B1BExecution{State: B1BConfirmedRollback, Err: ErrCapacity}, ErrD1OutcomeUnknown, ErrD1OutcomeUnknown, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aborts := 0
			got := d1PageExecutionError(tc.exec, func() error { aborts++; return tc.abortErr })
			if !errors.Is(got, tc.want) || aborts != tc.aborts || tc.want == ErrD1OutcomeUnknown && errors.Is(got, ErrCapacity) {
				t.Fatalf("error=%v, aborts=%d", got, aborts)
			}
		})
	}
}

func TestLegacyAdmissionBudgetRequiresConfirmedRollback(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"confirmed", nil},
		{"closed", pgx.ErrTxClosed},
		{"connection_lost", errors.New("connection lost")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &b1bCommitResultTx{rollbackErr: tc.err}
			err := legacyRejectBudget(context.Background(), tx)
			if errors.Is(err, ErrAdmissionBudget) != (tc.err == nil) ||
				tx.rollbacks != 1 || tx.commits != 0 {
				t.Fatalf("rollback=%d commit=%d error=%v", tx.rollbacks, tx.commits, err)
			}
		})
	}
}
