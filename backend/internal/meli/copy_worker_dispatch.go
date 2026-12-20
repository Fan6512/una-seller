package meli

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/copycontrol"
	"github.com/jackc/pgx/v5"
)

type copyWorkerSingleTaskKey struct{}
type copyWorkerSendBindingKey struct{}

type copyWorkerSendBinding struct {
	reserve func(context.Context) (copycontrol.SendAttempt, error)
	budget  *copyBatchCoordinatorGETBudget
	lease   string
}

func copyWorkerSendBindingFromContext(ctx context.Context) *copyWorkerSendBinding {
	binding, _ := ctx.Value(copyWorkerSendBindingKey{}).(*copyWorkerSendBinding)
	return binding
}

func withCopyWorkerSendBinding(ctx context.Context, binding *copyWorkerSendBinding) context.Context {
	return context.WithValue(ctx, copyWorkerSendBindingKey{}, binding)
}

func (s *Service) bindCopyWorkerSingle(ctx context.Context, owner, store string, scope ListingScope, item, child string, row tokenSnapshot) (context.Context, error) {
	if copyWorkerEpochFromContext(ctx) == nil {
		return ctx, nil
	}
	c, ok := ctx.Value(copyWorkerSingleTaskKey{}).(copyTask)
	if !ok || c.Owner != owner || c.Store != store || c.Scope != scope || c.Item != item || c.Child != child || c.Merchant != row.sellerID {
		return ctx, errCopyWorkerSendClosed
	}
	return withCopyWorkerSendBinding(ctx, &copyWorkerSendBinding{
		reserve: func(cctx context.Context) (copycontrol.SendAttempt, error) {
			return s.reserveCopyWorkerSingleSend(cctx, c, row)
		},
		lease: c.Lease,
	}), nil
}

// A fresh HTTP/1 connection per GET and no redirects prevent transparent
// retry or forwarding credentials outside the explicitly allowed origin.
type copyWorkerOriginTransport struct {
	origin    string
	scheme    string
	transport *http.Transport
}

func (t *copyWorkerOriginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.URL.Scheme != t.scheme || req.URL.Host != t.origin || req.URL.User != nil {
		return nil, errCopyWorkerSendClosed
	}
	return t.transport.RoundTrip(req)
}

func newCopyWorkerOneShotClient(base string) (*http.Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" ||
		net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, errCopyWorkerSendClosed
	}
	return newCopyWorkerOriginClient(u), nil
}

// Production never accepts an operator-provided alternative API endpoint.
func newCopyWorkerOfficialClient(base string) (*http.Client, error) {
	if base != apiEndpoint {
		return nil, errCopyWorkerSendClosed
	}
	u, err := url.Parse(apiEndpoint)
	if err != nil {
		return nil, err
	}
	return newCopyWorkerOriginClient(u), nil
}

func (s *Service) copyWorkerHTTPClient() (*http.Client, error) {
	if s.copyControl != nil {
		return newCopyWorkerOfficialClient(s.apiURL)
	}
	return newCopyWorkerOneShotClient(s.apiURL)
}

func newCopyWorkerOriginClient(u *url.URL) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext:           dialer.DialContext,
		DisableKeepAlives:     true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: 80 * time.Second,
	}
	return &http.Client{
		Transport: &copyWorkerOriginTransport{origin: u.Host, scheme: u.Scheme, transport: transport},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// The fair in-memory gate is held by the caller for this entire operation.
// No legacy budget or transport fallback is legal after an uncertain
// reservation or response. The only automatic recovery is readback of an
// exact committed response receipt; an unknown reservation never sends.
func (s *Service) dispatchCopyWorkerGET(ctx context.Context, token, path string, target *json.RawMessage, timing *listingGETTiming) (int, error) {
	run := copyWorkerEpochFromContext(ctx)
	binding := copyWorkerSendBindingFromContext(ctx)
	if err := checkCopyWorkerSend(ctx); err != nil {
		return 0, err
	}
	// Do not start a new reservation after the common read cutoff, even
	// when a nested caller has constructed a longer local deadline.
	if start, ok := ctx.Value(copyWorkerStepStartKey{}).(time.Time); ok {
		readCtx, cancel := context.WithDeadline(ctx, start.Add(copyWorkerReadLimit))
		defer cancel()
		ctx = readCtx
		if err := ctx.Err(); err != nil {
			return 0, err
		}
	}
	attempt, err := binding.reserve(ctx)
	if errors.Is(err, copycontrol.ErrSendCooling) {
		until, readErr := copycontrol.ReadSendCooldown(ctx, s.db)
		if readErr != nil {
			run.stop(readErr)
			return 0, readErr
		}
		timing.retryAfter = until.UTC().Format(http.TimeFormat)
		return http.StatusTooManyRequests, ListingPlatformError(http.StatusTooManyRequests)
	}
	if err != nil {
		if errors.Is(err, copycontrol.ErrSendPending) || errors.Is(err, copycontrol.ErrSendUnknown) {
			run.stop(err)
			return 0, errors.Join(errCopyBatchGETReservationUnknown, err)
		}
		return 0, err
	}
	if binding.budget != nil {
		binding.budget.attempts++
	}
	// Never send after the captured run retired, even if PostgreSQL has
	// committed the reservation. Leave the slot as unknown for verification.
	probe, stop := context.WithTimeout(ctx, 3*time.Second)
	err = run.session.VerifyWithRetirement(probe, run.stop)
	if err == nil {
		err = copycontrol.CheckSendPermitWithAccess(probe, s.db, run.session.Epoch(), *run.policy, attempt, binding.lease, func(ctx context.Context, tx pgx.Tx) error {
			if run.access == nil {
				return nil
			}
			var owner string
			var batch *string
			if err := tx.QueryRow(ctx, "SELECT owner_user_id::text,batch_id::text FROM app.meli_copy_tasks WHERE id=$1::uuid", attempt.TaskID).Scan(&owner, &batch); err != nil {
				return err
			}
			if batch != nil {
				return run.access.lockBatch(ctx, tx, owner, *batch)
			}
			return run.access.lockSingle(ctx, tx, owner, attempt.TaskID)
		})
	}
	stop()
	if err == nil {
		err = context.Cause(run.ctx)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		run.stop(err)
		return 0, errors.Join(errCopyBatchGETReservationUnknown, err)
	}
	status, readErr := s.listingGETWithClient(ctx, run.client, token, path, target, timing)
	if status < 200 || status > 599 {
		run.stop(copycontrol.ErrSendUnknown)
		return status, errors.Join(errCopyBatchGETReservationUnknown, copycontrol.ErrSendUnknown, readErr)
	}
	// A final header status is evidence even if the body failed to decode.
	// Acknowledge under a short cleanup deadline, never a new business lease.
	deadline := time.Now().Add(3 * time.Second)
	if original, ok := ctx.Deadline(); ok {
		deadline = copyWorkerMinTime(deadline, original.Add(10*time.Second))
	}
	if start, ok := ctx.Value(copyWorkerStepStartKey{}).(time.Time); ok {
		deadline = copyWorkerMinTime(deadline, start.Add(copyWorkerCleanupLimit))
	}
	ackCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	err = copycontrol.AcknowledgeSendWithCommit(ackCtx, s.db, run.session.Epoch(), attempt, status, timing.retryAfter, run.ackCommit)
	if err != nil {
		receipt, receiptErr := copycontrol.ReadSendReceipt(ackCtx, s.db, attempt)
		if receiptErr != nil || receipt.ResolvedEpoch != attempt.Epoch || receipt.Outcome != "response" || receipt.Status != status {
			run.stop(errors.Join(copycontrol.ErrSendUnknown, err, receiptErr))
			return status, errors.Join(errCopyBatchGETReservationUnknown, copycontrol.ErrSendUnknown, err, receiptErr)
		}
	}
	if cause := context.Cause(run.ctx); cause != nil {
		return status, cause
	}
	return status, readErr
}

func copyWorkerMinTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
