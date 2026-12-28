package meli

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
)

const (
	copyWorkerHealthTTL    = 15 * time.Second
	copyWorkerReadLimit    = 90 * time.Second
	copyWorkerStepLimit    = 100 * time.Second
	copyWorkerCleanupLimit = 110 * time.Second
)

// The controlled lane starts one conservative absolute clock before claim.
// Claim waiting counts against the step; a read or recovery cannot restart it.
// Legacy callers keep their original independent timeouts.
type copyWorkerStepStartKey struct{}
type copyWorkerLocalCleanupKey struct{}

func copyWorkerStepContext(parent context.Context) (context.Context, context.CancelFunc) {
	start, ok := parent.Value(copyWorkerStepStartKey{}).(time.Time)
	if !ok {
		run := copyWorkerEpochFromContext(parent)
		if run == nil || run.policy == nil {
			return context.WithTimeout(parent, copyWorkerStepLimit)
		}
		start = time.Now()
		parent = context.WithValue(parent, copyWorkerStepStartKey{}, start)
	}
	return context.WithDeadline(parent, start.Add(copyWorkerStepLimit))
}

func copyWorkerReadContext(parent context.Context, deadline time.Time, cause error) (context.Context, context.CancelFunc) {
	if start, ok := parent.Value(copyWorkerStepStartKey{}).(time.Time); ok {
		deadline = copyWorkerMinTime(deadline, start.Add(copyWorkerReadLimit))
	}
	return context.WithDeadlineCause(parent, deadline, cause)
}

func copyWorkerCleanupContext(parent context.Context, maximum time.Duration) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(maximum)
	if start, ok := parent.Value(copyWorkerStepStartKey{}).(time.Time); ok {
		deadline = copyWorkerMinTime(deadline, start.Add(copyWorkerCleanupLimit))
	}
	return context.WithDeadline(context.WithoutCancel(parent), deadline)
}

// Only explicit local settlement entry points may use the final 10s,
// never a provider reservation, claim or fresh product read.
func copyWorkerLocalCleanupContext(parent context.Context, maximum time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := copyWorkerCleanupContext(parent, maximum)
	return context.WithValue(ctx, copyWorkerLocalCleanupKey{}, true), cancel
}

func copyWorkerDeadlineCleanup(ctx context.Context, run *copyWorkerEpochRun) bool {
	local, _ := ctx.Value(copyWorkerLocalCleanupKey{}).(bool)
	start, ok := ctx.Value(copyWorkerStepStartKey{}).(time.Time)
	return local && ok && run.policy != nil && errors.Is(context.Cause(run.ctx), errCopyWorkerStepDeadline) &&
		ctx.Err() == nil && time.Now().Before(start.Add(copyWorkerCleanupLimit))
}

var errCopyWorkerLaneUnhealthy = errors.New("copy worker lane health deadline exceeded")
var errCopyWorkerStepDeadline = errors.New("copy worker step deadline exceeded")

type copyWorkerLaneHealth struct {
	mu       sync.Mutex
	lanes    int
	lastOK   [3]time.Time
	deadline [3]time.Time
}

func (h *copyWorkerLaneHealth) activeLanes() int {
	if h.lanes < 1 || h.lanes > len(h.lastOK) {
		return len(h.lastOK)
	}
	return h.lanes
}

func (h *copyWorkerLaneHealth) initialize(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := 0; i < h.activeLanes(); i++ {
		h.lastOK[i] = now
	}
}

func (h *copyWorkerLaneHealth) start(lane int, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lane < 0 || lane >= h.activeLanes() || h.lastOK[lane].IsZero() || now.Sub(h.lastOK[lane]) >= copyWorkerHealthTTL {
		return false
	}
	h.deadline[lane] = now.Add(copyWorkerStepLimit)
	return true
}

func (h *copyWorkerLaneHealth) finish(lane int, now time.Time, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lane < 0 || lane >= h.activeLanes() {
		return
	}
	h.deadline[lane] = time.Time{}
	if ok {
		h.lastOK[lane] = now
	}
}

func (h *copyWorkerLaneHealth) healthy(now time.Time) bool {
	return h.failure(now) == nil
}

func (h *copyWorkerLaneHealth) failure(now time.Time) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := 0; i < h.activeLanes(); i++ {
		last := h.lastOK[i]
		if h.deadline[i].IsZero() && (last.IsZero() || now.Sub(last) >= copyWorkerHealthTTL) {
			return errCopyWorkerLaneUnhealthy
		}
	}
	for i := 0; i < h.activeLanes(); i++ {
		deadline := h.deadline[i]
		if !deadline.IsZero() && !now.Before(deadline) {
			return errCopyWorkerStepDeadline
		}
	}
	return nil
}

// All three lanes must initialize behind a private barrier. Only after the
// exact policy and unique owning session are confirmed may health be
// published. This never sets the legacy public admission pointer.
func (s *Service) runCopyWorkerPolicyLanes(parent context.Context, logger *log.Logger, session *copycontrol.WorkerSession, policy copycontrol.ExecutionPolicy, batch bool) error {
	return s.runCopyWorkerPolicyLanesReady(parent, logger, session, policy, batch, nil)
}

func (s *Service) runCopyWorkerPolicyLanesReady(parent context.Context, logger *log.Logger, session *copycontrol.WorkerSession, policy copycontrol.ExecutionPolicy, batch bool, readyEpoch func(int64)) error {
	client, err := s.copyWorkerHTTPClient()
	if err != nil {
		return err
	}
	if s.copyWorkerAccess != nil && !s.copyWorkerAccess.matches(policy) {
		return copycontrol.ErrWorkerPolicyStale
	}
	run, ctx := newCopyWorkerEpochPolicyRun(parent, session, policy)
	run.access = s.copyWorkerAccess
	run.client = client
	defer run.stop(context.Canceled)

	lanes := 1
	if batch {
		lanes = 3
	}
	health := &copyWorkerLaneHealth{lanes: lanes}
	ready := make(chan struct{}, lanes)
	start := make(chan struct{})
	var workers sync.WaitGroup
	launch := func(lane int, poll time.Duration, step func(context.Context) (bool, error)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer run.stop(context.Canceled)
			ready <- struct{}{}
			select {
			case <-start:
			case <-ctx.Done():
				return
			}
			s.runCopyWorkerLane(ctx, logger, poll, func(parent context.Context) (bool, error) {
				if !health.start(lane, time.Now()) {
					run.stop(errCopyWorkerLaneUnhealthy)
					return false, errCopyWorkerLaneUnhealthy
				}
				stepCtx, cancel := copyWorkerStepContext(parent)
				retire := context.AfterFunc(stepCtx, func() {
					if errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
						run.stop(errCopyWorkerStepDeadline)
					}
				})
				worked, stepErr := step(stepCtx)
				if errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
					run.stop(errCopyWorkerStepDeadline)
				}
				retire()
				cancel()
				health.finish(lane, time.Now(), stepErr == nil)
				return worked, stepErr
			})
		}()
	}
	launch(0, 250*time.Millisecond, s.runCopyTaskStep)
	if batch {
		launch(1, 500*time.Millisecond, s.runCopyBatchCoordinatorStep)
		launch(2, 500*time.Millisecond, s.runCopyBatchChildStep)
	}
	for i := 0; i < lanes; i++ {
		select {
		case <-ready:
		case <-ctx.Done():
			workers.Wait()
			return context.Cause(ctx)
		}
	}
	publish, cancel := context.WithTimeout(ctx, 3*time.Second)
	err = session.StartPolicyHealth(publish, policy, copyWorkerHealthTTL)
	cancel()
	if err != nil {
		run.stop(err)
		workers.Wait()
		return err
	}
	health.initialize(time.Now())
	if readyEpoch != nil {
		readyEpoch(session.Epoch().Number)
	}
	close(start)

	// On retirement the existing holder withdraws readiness. The separate
	// bounded cleanup fence can still settle only a valid current lease.
	workers.Add(1)
	go func() {
		defer workers.Done()
		<-ctx.Done()
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := session.WithdrawPolicyHealth(stopCtx, policy); err != nil {
			session.Close()
		}
	}()

	workers.Add(1)
	go func() {
		defer workers.Done()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := ctx.Err(); err != nil {
					return
				}
				if err := health.failure(time.Now()); err != nil {
					run.stop(err)
					return
				}
				// The drain watcher withdraws readiness on the same session.
				// Do not cancel a live probe merely because a step timed out:
				// that could close a still-valid holder before local cleanup.
				probe, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				err := session.PublishHealthWithRetirement(probe, policy, copyWorkerHealthTTL, false, run.stop)
				stop()
				if err != nil {
					run.stop(err)
					return
				}
			}
		}
	}()
	workers.Wait()
	return context.Cause(ctx)
}
