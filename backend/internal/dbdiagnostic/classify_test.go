package dbdiagnostic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSafeDiagnosticClassifiesOnlyTrustedTypes(t *testing.T) {
	secret := "DO_NOT_LOG_user:secret@db.example.test SQL SELECT owner_uuid"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), "deadline"},
		{errors.Join(errors.New(secret), context.Canceled), "cancelled"},
		{fmt.Errorf("%s: %w", secret, &pgconn.PgError{Code: "42P01", Message: secret, Detail: secret, Hint: secret, Where: secret}), "postgres_sqlstate_42P01"},
		{errors.Join(errors.New(secret), &pgconn.PgError{Code: "42501", Message: secret}), "postgres_sqlstate_42501"},
		{&pgconn.PgError{Code: "28P01", Message: secret}, "postgres_sqlstate_28P01"},
		{pgconn.NewParseConfigError(secret, secret, errors.New(secret)), "invalid_config"},
		{&pgconn.PgError{Code: "AA123", Message: secret}, "postgres"},
		{&pgconn.PgError{Code: "42P01\n" + secret}, "postgres"},
		{&pgconn.PgError{Code: "42p01", Message: secret}, "postgres"},
		{&net.DNSError{Name: secret, Server: secret, Err: secret}, "dns"},
		{&net.OpError{Op: secret, Net: secret, Err: errors.New(secret)}, "network"},
		{tls.RecordHeaderError{Msg: secret}, "tls"},
		{x509.HostnameError{Host: secret, Certificate: &x509.Certificate{}}, "tls"},
		{&tls.CertificateVerificationError{Err: errors.New(secret)}, "tls"},
		{errors.New("42P01 " + secret), "unclassified"},
		{nil, "unclassified"},
	} {
		got := Classify(tc.err)
		if got != tc.want || strings.Contains(got, secret) || strings.Contains(got, "db.example.test") {
			t.Fatalf("safe category mismatch: %q want %q", got, tc.want)
		}
	}
}
