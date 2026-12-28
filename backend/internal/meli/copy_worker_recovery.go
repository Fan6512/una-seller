package meli

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5/pgconn"
)

func waitForCopyRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func retryCopySession(err error) bool {
	// A joined transport error must never mask a safety stop.
	for _, stop := range []error{
		context.Canceled, copycontrol.ErrWorkerLockBusy, copycontrol.ErrWorkerEpochStale,
		copycontrol.ErrWorkerPolicyStale, copycontrol.ErrWorkerContractClosed,
		copycontrol.ErrSessionMode, copycontrol.ErrSendPending, copycontrol.ErrSendUnknown,
		errCopyWorkerSendClosed, ErrCopyTaskSchemaUnavailable, errCopyWorkerEpochSchema,
		errCopyWorkerStepDeadline,
	} {
		if errors.Is(err, stop) {
			return false
		}
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == "08006" || pg.Code == "57P01" || pg.Code == "57P02" || pg.Code == "57P03"
	}
	var transport *net.OpError
	return errors.Is(err, copycontrol.ErrWorkerLockLost) || errors.Is(err, errCopyWorkerLaneUnhealthy) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &transport)
}

// Each call joins every lane and closes its dedicated connection before
// returning. Never restart an initially unarmed worker or replay a request.
func superviseCopyWorker(ctx context.Context, logger *log.Logger,
	run func(context.Context, *log.Logger, int64, func(int64)) error,
	wait func(context.Context, time.Duration) error,
) error {
	delays := [...]time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute}
	var previous int64
	var failedAt time.Time
	attempt := 0
	for ctx.Err() == nil {
		var started time.Time
		err := run(ctx, logger, previous, func(epoch int64) {
			started = time.Now()
			previous = epoch
			if attempt > 0 {
				logger.Printf("controlled copy worker recovered epoch=%d attempts=%d elapsed=%s", epoch, attempt, started.Sub(failedAt).Round(time.Second))
			}
		})
		if ctx.Err() != nil || err == nil || previous == 0 || !retryCopySession(err) {
			return err
		}
		if !started.IsZero() && time.Since(started) >= time.Minute {
			attempt = 0
		}
		if attempt == 0 {
			failedAt = time.Now()
		}
		delay := delays[min(attempt, len(delays)-1)]
		attempt++
		logger.Printf("controlled copy worker retry reason=%s epoch=%d attempt=%d delay=%s persistent=%t", copyWorkerStopReason(err), previous, attempt, delay, attempt >= len(delays))
		if err := wait(ctx, delay); err != nil {
			return err
		}
	}
	return ctx.Err()
}
