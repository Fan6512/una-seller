package meli

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestBillingBusyRetryRecoversAfterGateRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := backgroundOrderRead(t.Context())
		var gate orderRequestGate
		gate.Lock()
		go func() {
			time.Sleep(8 * time.Second)
			gate.Unlock()
		}()
		start := time.Now()
		calls, providerCalls := 0, 0
		stats := billingPassStats{}
		value, sent, err := retryBillingBusy(ctx, &stats, func(read context.Context) (int, error) {
			calls++
			if !isBackgroundOrderRead(read) {
				t.Fatal("retry lost background priority")
			}
			if err := gate.acquire(read, true); err != nil {
				return 0, err
			}
			defer gate.Unlock()
			markBillingRequest(read)
			providerCalls++
			return 42, nil
		})
		if err != nil || !sent || value != 42 || calls != 4 || stats.retries != 3 || providerCalls != 1 || time.Since(start) != 11*time.Second {
			t.Fatalf("busy recovery: value=%d sent=%v err=%v calls=%d provider=%d elapsed=%v", value, sent, err, calls, providerCalls, time.Since(start))
		}
	})
}

func TestBillingBusyRetryBoundsAndNoReplay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		sent      bool
		wantCalls int
		wantDelay time.Duration
	}{
		{"persistent_busy", ErrOrderBusy, false, 4, 11 * time.Second},
		{"busy_after_provider", ErrOrderBusy, true, 1, 0},
		{"rate_limit", &OrderRateLimitError{}, false, 1, 0},
		{"auth_changed", ErrOrderAuthorizationChanged, false, 1, 0},
		{"deadline", context.DeadlineExceeded, false, 1, 0},
		{"success", nil, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				calls := 0
				stats := billingPassStats{}
				_, sent, err := retryBillingBusy(t.Context(), &stats, func(read context.Context) (int, error) {
					calls++
					if tc.sent {
						markBillingRequest(read)
					}
					return 0, tc.err
				})
				if !errors.Is(err, tc.err) || sent != tc.sent || calls != tc.wantCalls || stats.retries != tc.wantCalls-1 || time.Since(start) != tc.wantDelay {
					t.Fatalf("retry policy: sent=%v err=%v calls=%d elapsed=%v", sent, err, calls, time.Since(start))
				}
			})
		})
	}
}

func TestBillingBusyRetryCancelPreservesUnsentReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			time.Sleep(500 * time.Millisecond)
			cancel()
		}()
		calls := 0
		stats := billingPassStats{}
		_, sent, err := retryBillingBusy(ctx, &stats, func(context.Context) (int, error) {
			calls++
			return 0, ErrOrderBusy
		})
		reason, refundable := billingCollectionFailureReason(err)
		if sent || calls != 1 || stats.retries != 0 || !errors.Is(err, ErrOrderBusy) ||
			!errors.Is(err, context.Canceled) || reason != "request_interrupted" || !refundable {
			t.Fatalf("cancel consumed an unsent attempt: sent=%v calls=%d err=%v", sent, calls, err)
		}
	})
}

func TestBillingBusyRetryCancelDuringSecondAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		stats := billingPassStats{}
		_, sent, err := retryBillingBusy(ctx, &stats, func(read context.Context) (int, error) {
			calls++
			if calls == 1 {
				return 0, ErrOrderBusy
			}
			cancel()
			return 0, read.Err()
		})
		reason, refundable := billingCollectionFailureReason(err)
		if sent || calls != 2 || stats.retries != 1 || !errors.Is(err, ErrOrderBusy) ||
			!errors.Is(err, context.Canceled) || reason != "request_interrupted" || !refundable {
			t.Fatalf("cancel during admission lost refundable reason: sent=%v calls=%d err=%v", sent, calls, err)
		}
	})
}

func TestBillingBusyRetryPassDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		stats := billingPassStats{}
		start := time.Now()
		_, sent, err := retryBillingBusy(ctx, &stats, func(context.Context) (int, error) {
			return 0, ErrOrderBusy
		})
		reason, refundable := billingCollectionFailureReason(err)
		if sent || stats.retries != 2 || time.Since(start) != 5*time.Second ||
			!errors.Is(err, context.DeadlineExceeded) || reason != "request_interrupted" || !refundable {
			t.Fatalf("deadline exceeded retry budget: sent=%v retries=%d reason=%s refundable=%v err=%v", sent, stats.retries, reason, refundable, err)
		}
	})
}

func TestBillingCollectionUnsentDeadlineRefundable(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled} {
		reason, refundable := billingCollectionFailureReason(cause)
		if reason != "request_interrupted" || !refundable {
			t.Fatalf("unsent interruption not refundable: %s/%t", reason, refundable)
		}
	}
}

func TestBillingRelationStopPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		stop bool
	}{
		{"provider_500", ListingPlatformError(500), true},
		{"provider_503", ListingPlatformError(503), true},
		{"transport", ErrListingTransport, true},
		{"wrapped_transport", errors.Join(ErrListingTransport, errors.New("detail")), true},
		{"deadline", context.DeadlineExceeded, true},
		{"canceled", context.Canceled, true},
		{"busy", ErrOrderBusy, false},
		{"rate_limit", &OrderRateLimitError{}, false},
		{"scope_changed", ErrOrderAuthorizationChanged, false},
		{"order_missing", ErrOrderNotFound, false},
		{"invalid_response", ErrOrderInvalidResponse, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := billingRelationShouldStop(tc.err); got != tc.stop {
				t.Fatalf("stop=%t want=%t", got, tc.stop)
			}
		})
	}
}

func TestBillingPassResult(t *testing.T) {
	providerErr := ListingPlatformError(503)
	for _, tc := range []struct {
		name  string
		stats billingPassStats
		err   error
		want  string
	}{
		{"ok", billingPassStats{targets: 2, done: 2}, nil, "ok"},
		{"empty", billingPassStats{}, nil, "ok"},
		{"some_deferred_with_progress", billingPassStats{targets: 2, done: 1}, nil, "ok"},
		{"all_deferred", billingPassStats{targets: 10}, nil, "deferred"},
		{"busy", billingPassStats{lockBusy: true}, nil, "lock_busy"},
		{"busy_precedes_deferred", billingPassStats{targets: 10, lockBusy: true}, nil, "lock_busy"},
		{"persistence_precedes_deferred", billingPassStats{targets: 10, persistenceFailed: true}, providerErr, "persistence_failed"},
		{"unavailable", billingPassStats{targets: 2}, providerErr, "unavailable"},
		{"partial_done", billingPassStats{targets: 2, done: 1}, providerErr, "partial"},
		{"partial_review", billingPassStats{targets: 2, review: 1}, providerErr, "partial"},
		{"persistence_failure_after_progress", billingPassStats{targets: 2, done: 1, persistenceFailed: true}, providerErr, "persistence_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := billingPassResult(tc.stats, tc.err); got != tc.want {
				t.Fatalf("result=%s want=%s", got, tc.want)
			}
		})
	}
}

func TestBillingPassRemainingBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		if !billingPassCanStart(ctx) {
			t.Fatal("20 seconds should allow new work")
		}
		time.Sleep(5 * time.Second)
		if !billingPassCanStart(ctx) {
			t.Fatal("exactly 15 seconds should allow new work")
		}
		time.Sleep(time.Millisecond)
		if billingPassCanStart(ctx) {
			t.Fatal("less than 15 seconds must defer new work")
		}
		cancel()
		if billingPassCanStart(ctx) {
			t.Fatal("cancelled pass must not start new work")
		}
		if !billingPassCanStart(context.Background()) {
			t.Fatal("context without a deadline should retain existing behavior")
		}
	})
}

func TestBillingStorePauseBeforeRequestRefundable(t *testing.T) {
	reason, refundable := billingCollectionFailureReason(ErrStoreOperationsPaused)
	if reason != "store_paused" || !refundable {
		t.Fatalf("unsent pause must refund: %s/%t", reason, refundable)
	}
}
