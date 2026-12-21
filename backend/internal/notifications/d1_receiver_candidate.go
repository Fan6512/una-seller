package notifications

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5"
)

// d1WebhookSink is the isolated Receiver-to-ledger adapter. Deliberately not
// registered in API startup. Until a restricted global scope resolver exists,
// row_security=off must fail closed if the fixture role cannot see all candidates.
type d1WebhookSink struct {
	inbox PostgresInbox

	mu         sync.Mutex
	attemptIDs []string
}

var _ Sink = (*d1WebhookSink)(nil)

var errD1AdmissionUnconfirmed = errors.New("notification admission not confirmed")

func (s *d1WebhookSink) LastAttemptID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.attemptIDs) == 0 {
		return ""
	}
	return s.attemptIDs[len(s.attemptIDs)-1]
}

func (s *d1WebhookSink) Enqueue(ctx context.Context, event Event) error {
	if !idPattern.MatchString(event.ApplicationID) || !idPattern.MatchString(event.UserID) ||
		!ValidResourceID(event.Topic, event.ResourceID) || len(event.Key) != 64 ||
		event.ReceivedAt.IsZero() {
		return ErrB1BInvalidInput
	}
	attemptID := d1NewUUID()
	s.mu.Lock()
	s.attemptIDs = append(s.attemptIDs, attemptID)
	s.mu.Unlock()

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
		var outcome B1BAdmitResult
		return b1bAdmitInTxMode(ctx, tx, B1BAdmission{
			Scope: scope, Topic: event.Topic, ResourceID: event.ResourceID, EventKey: event.Key,
			Source: "webhook", ReceivedAt: event.ReceivedAt, AttemptID: attemptID,
			ExpectedAuthRevision: auth,
		}, &outcome, b1bAdmitAppMode{})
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
