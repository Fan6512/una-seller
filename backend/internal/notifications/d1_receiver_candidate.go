package notifications

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// d1WebhookSink is the isolated Receiver-to-ledger adapter. Deliberately not
// registered in API startup. Until a restricted global scope resolver exists,
// row_security=off must fail closed if the fixture role cannot see all candidates.
type d1WebhookSink struct {
	inbox PostgresInbox
}

var _ Sink = d1WebhookSink{}

var errD1AdmissionUnconfirmed = errors.New("notification admission not confirmed")

func (s d1WebhookSink) Enqueue(ctx context.Context, event Event) error {
	if !idPattern.MatchString(event.ApplicationID) || !idPattern.MatchString(event.UserID) ||
		!ValidResourceID(event.Topic, event.ResourceID) || len(event.Key) != 64 ||
		event.ReceivedAt.IsZero() {
		return ErrB1BInvalidInput
	}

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
		// Reuse the existing global candidate lookup, including unavailable
		// identities in the ambiguity decision, before mutating any ledger.
		scope, err := resolveScope(ctx, tx, event.UserID)
		if err != nil {
			return err
		}
		var outcome B1BAdmitResult
		return b1bAdmitInTx(ctx, tx, B1BAdmission{
			Scope: B1BScope{
				StoreID: scope.storeID, OwnerID: scope.ownerID, ParentID: scope.parentID,
				ChildID: event.UserID, ApplicationID: event.ApplicationID,
			},
			Topic: event.Topic, ResourceID: event.ResourceID, EventKey: event.Key,
			Source: "webhook", ReceivedAt: event.ReceivedAt,
		}, &outcome)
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
