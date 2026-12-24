package media

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Fan6512/una-seller/backend/internal/dbdiagnostic"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type schemaProbeDB struct{ assetTestDB }

func (schemaProbeDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	panic("schema check unexpectedly wrote")
}

func TestCopyImageSchemaPreflightSafeDiagnostic(t *testing.T) {
	const secret = "DO_NOT_LOG fixture-password user@host SQL"
	for _, tc := range []struct {
		ready   bool
		err     error
		want    string
		missing bool
	}{
		{true, nil, "", false},
		{false, nil, "", true},
		{false, &pgconn.PgError{Code: "42P01", Message: secret, Detail: secret}, "postgres_sqlstate_42P01", false},
		{true, &pgconn.PgError{Code: "42501", Message: secret}, "postgres_sqlstate_42501", false},
		{false, fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), "deadline", false},
		{false, errors.Join(errors.New(secret), context.Canceled), "cancelled", false},
		{false, errors.New(secret), "unclassified", false},
	} {
		calls := 0
		w := &CopyImageWorker{db: schemaProbeDB{assetTestDB{row: func(string, ...any) pgx.Row {
			calls++
			return assetTestRow(func(args ...any) error { *args[0].(*bool) = tc.ready; return tc.err })
		}}}}
		err := w.CheckSchema(t.Context())
		if calls != 1 {
			t.Fatal("unexpected schema query count")
		}
		if tc.missing {
			if !errors.Is(err, ErrCopyImageSchemaUnavailable) {
				t.Fatal("missing structure did not fail closed")
			}
			continue
		}
		if tc.err == nil {
			if err != nil {
				t.Fatal("ready schema was rejected")
			}
			continue
		}
		if err == nil || errors.Is(err, ErrCopyImageSchemaUnavailable) || dbdiagnostic.Classify(err) != tc.want {
			t.Fatal("query failure classification missing")
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(fmt.Sprintf("%#v", err), secret) || errors.Unwrap(err) != nil {
			t.Fatal("raw schema query error retained")
		}
	}
}
