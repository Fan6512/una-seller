// Package billing implements the built-in collector.meli.billing lifecycle.
// Finance owns authorization, batching, persisted evidence and net arithmetic.
package billing

import (
	"context"
	"log"
	"time"
)

const ID = "collector.meli.billing"

// Interval is the normal due-work check, independent of provider failure backoff.
const Interval = 5 * time.Minute
const RetryInterval = 2 * time.Hour
const MaxBatch = 10
const MaxAttempts = 3

// Offset the first scheduled pass once; later passes retain the shifted phase
// at five-minute intervals. Startup still runs immediately.
const startupPhaseOffset = 37 * time.Second

// Run performs one bounded reconciliation pass per interval, never on the
// order sync, notification ACK or interactive profit read path.
func Run(ctx context.Context, logger *log.Logger, refresh func(context.Context, time.Time) error) {
	delay := Interval + startupPhaseOffset
	for {
		if ctx.Err() != nil {
			return
		}
		// Anchor the next pass to this pass's start, not its completion. A timer
		// created after capturing now also avoids waking before retry_unix is due.
		now := time.Now()
		timer := time.NewTimer(delay)
		delay = Interval
		pass, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := refresh(pass, now.UTC())
		cancel()
		if err != nil && ctx.Err() == nil {
			// Never log provider bodies, tokens or order identifiers.
			logger.Printf("%s pass unavailable; check due work at next interval", ID)
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
