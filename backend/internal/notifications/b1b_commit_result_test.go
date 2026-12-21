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
