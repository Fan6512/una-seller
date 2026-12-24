// Package dbdiagnostic returns safe, low-cardinality operational diagnosis.
// Never format or retain an originating error, query, DSN, server address,
// diagnostic detail or arbitrary error fields.
package dbdiagnostic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"

	"github.com/jackc/pgx/v5/pgconn"
)

// SQLSTATE is only read from pgconn's typed PostgreSQL error. Unknown classes
// or malformed codes are not disclosed (including in a compromised response).
func validSQLState(code string) bool {
	if len(code) != 5 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if c := code[i]; !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	switch code[:2] {
	case "00", "01", "02", "03", "08", "09", "0A", "0B", "0F", "0L", "0P", "0Z",
		"20", "21", "22", "23", "24", "25", "26", "27", "28", "2B", "2D", "2F", "34",
		"38", "39", "3B", "3D", "3F", "40", "42", "44", "53", "54", "55", "57", "58", "72",
		"F0", "HV", "P0", "XX":
		return true
	default:
		return false
	}
}

// sanitizedError retains only a category produced by this package, not the
// original error. Safe to return through a caller which may format the error.
type sanitizedError struct{ category string }

func (e sanitizedError) Error() string { return "database query failed: category=" + e.category }

// Redact intentionally discards the raw error while preserving its safe type diagnosis.
func Redact(err error) error {
	if err == nil {
		return nil
	}
	return sanitizedError{category: Classify(err)}
}

// Classify returns only fixed categories or a validated PostgreSQL SQLSTATE.
// It intentionally does not infer a cause from an error's text.
func Classify(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var safe sanitizedError
	if errors.As(err, &safe) {
		return safe.category
	}
	var parse *pgconn.ParseConfigError
	if errors.As(err, &parse) {
		return "invalid_config"
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg != nil {
		if validSQLState(pg.Code) {
			return "postgres_sqlstate_" + pg.Code
		}
		return "postgres"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns"
	}
	var cert *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalidCertificate x509.CertificateInvalidError
	var systemRoots x509.SystemRootsError
	if errors.As(err, &cert) || errors.As(err, &record) || errors.As(err, &alert) ||
		errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &invalidCertificate) || errors.As(err, &systemRoots) {
		return "tls"
	}
	var network net.Error
	if errors.As(err, &network) && network != nil {
		if network.Timeout() {
			return "network_timeout"
		}
		return "network"
	}
	var connection *pgconn.ConnectError
	if errors.As(err, &connection) {
		return "connect"
	}
	return "unclassified"
}
