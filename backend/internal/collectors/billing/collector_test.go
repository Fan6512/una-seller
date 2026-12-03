package billing

import (
	"context"
	"io"
	"log"
	"reflect"
	"testing"
	"testing/synctest"
	"time"
)

func TestCollectorStartupPhaseOffset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var starts []time.Duration
		Run(ctx, log.New(io.Discard, "", 0), func(pass context.Context, now time.Time) error {
			starts = append(starts, now.Sub(start))
			if deadline, ok := pass.Deadline(); !ok || deadline.Sub(now) != 2*time.Minute {
				t.Fatalf("pass budget changed: %v %v", deadline, ok)
			}
			// Actual work must not add to the following interval.
			time.Sleep(27 * time.Second)
			if len(starts) == 3 {
				cancel()
			}
			return nil
		})
		want := []time.Duration{0, Interval + startupPhaseOffset, 2*Interval + startupPhaseOffset}
		if !reflect.DeepEqual(starts, want) {
			t.Fatalf("pass start offsets = %v, want %v", starts, want)
		}
	})
}

func TestCollectorCancelBeforeScheduledPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			time.Sleep(time.Minute)
			cancel()
		}()
		start := time.Now()
		calls := 0
		Run(ctx, log.New(io.Discard, "", 0), func(context.Context, time.Time) error {
			calls++
			return nil
		})
		if calls != 1 || time.Since(start) != time.Minute {
			t.Fatalf("cancel did not stop waiting: calls=%d elapsed=%v", calls, time.Since(start))
		}
	})
}
