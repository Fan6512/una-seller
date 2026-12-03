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
			time.Sleep(1500 * time.Millisecond)
			gate.Unlock()
		}()
		start := time.Now()
		calls, providerCalls := 0, 0
		value, sent, err := retryBillingBusy(ctx, func(read context.Context) (int, error) {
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
		if err != nil || !sent || value != 42 || calls != 3 || providerCalls != 1 || time.Since(start) != 3*time.Second {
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
		{"persistent_busy", ErrOrderBusy, false, 3, 3 * time.Second},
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
				_, sent, err := retryBillingBusy(t.Context(), func(read context.Context) (int, error) {
					calls++
					if tc.sent {
						markBillingRequest(read)
					}
					return 0, tc.err
				})
				if !errors.Is(err, tc.err) || sent != tc.sent || calls != tc.wantCalls || time.Since(start) != tc.wantDelay {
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
		_, sent, err := retryBillingBusy(ctx, func(context.Context) (int, error) {
			calls++
			return 0, ErrOrderBusy
		})
		if sent || calls != 1 || !errors.Is(err, ErrOrderBusy) {
			t.Fatalf("cancel consumed an unsent attempt: sent=%v calls=%d err=%v", sent, calls, err)
		}
	})
}

func TestBillingBusyRetryCancelDuringSecondAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		_, sent, err := retryBillingBusy(ctx, func(read context.Context) (int, error) {
			calls++
			if calls == 1 {
				return 0, ErrOrderBusy
			}
			cancel()
			return 0, read.Err()
		})
		if sent || calls != 2 || !errors.Is(err, ErrOrderBusy) || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel during admission lost refundable reason: sent=%v calls=%d err=%v", sent, calls, err)
		}
	})
}
