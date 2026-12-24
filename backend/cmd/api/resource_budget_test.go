package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

func TestRuntimePoolBudgetAndObservation(t *testing.T) {
	for _, c := range []struct {
		raw  string
		copy bool
		want int32
	}{{"", false, 3}, {"2", false, 2}, {"3", true, 3}, {"4", false, 4}, {"5", false, 5}, {"1", false, 0}, {"6", false, 0}, {"bad-secret", false, 0}, {"2", true, 0}, {"4", true, 0}, {"5", true, 0}} {
		got, e := runtimePoolMax(c.raw, c.copy)
		if got != c.want || (e != nil) != (c.want == 0) {
			t.Fatal("pool budget classification")
		}
		if e != nil && strings.Contains(e.Error(), "bad-secret") {
			t.Fatal("configuration value leaked")
		}
	}
	var b bytes.Buffer
	logger := log.New(&b, "", 0)
	observePool(logger, poolObservation{}, poolObservation{}, 5*time.Minute)
	if b.Len() != 0 {
		t.Fatal("idle metric noise")
	}
	observePool(logger, poolObservation{acquired: 3, empty: 1, cancelled: 1, acquireTime: 4 * time.Millisecond, emptyWait: 2 * time.Millisecond}, poolObservation{acquired: 7, empty: 3, cancelled: 2, acquireTime: 21 * time.Millisecond, emptyWait: 11 * time.Millisecond, max: 3, total: 3, active: 2, idle: 1}, 5*time.Minute)
	for _, s := range []string{"window_ms=300000", "max=3", "active=2", "acquired=4", "empty_acquired=2", "cancelled=1", "acquire_total_ms=17", "empty_wait_ms=9"} {
		if !strings.Contains(b.String(), s) {
			t.Fatal("incorrect interval counters")
		}
	}
}
func TestRuntimePoolActualBoundedAcquisitionPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("missing disposable PG")
		}
		t.Skip("requires PG")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, size := range []int32{2, 3, 4, 5} {
		store, e := collections.OpenWithMaxConns(ctx, dsn, size)
		if e != nil {
			t.Fatal(e)
		}
		func() {
			defer store.DB.Close()
			acquired := []func(){}
			defer func() {
				for _, release := range acquired {
					if release != nil {
						release()
					}
				}
			}()
			if store.DB.Stat().MaxConns() != size {
				t.Fatal("wrong maximum")
			}
			for range size {
				c, e := store.DB.Acquire(ctx)
				if e != nil {
					t.Fatal(e)
				}
				acquired = append(acquired, c.Release)
			}
			before := snapshotPool(store.DB.Stat())
			wait, stop := context.WithTimeout(ctx, 20*time.Millisecond)
			defer stop()
			c, e := store.DB.Acquire(wait)
			if e == nil {
				c.Release()
				t.Fatal("exceeded configured pool capacity")
			}
			after := snapshotPool(store.DB.Stat())
			if after.cancelled != before.cancelled+1 || after.active != size {
				t.Fatal("cancelled wait or capacity missing")
			}
			// Hold every slot until a real waiting Acquire succeeds.
			release := acquired[0]
			acquired[0] = nil
			ready := make(chan struct{})
			go func() { <-ready; time.Sleep(40 * time.Millisecond); release() }()
			close(ready)
			c, e = store.DB.Acquire(ctx)
			if e != nil {
				t.Fatal(e)
			}
			c.Release()
			waited := snapshotPool(store.DB.Stat())
			if waited.empty <= after.empty || waited.emptyWait <= after.emptyWait || waited.acquired != after.acquired+1 {
				t.Fatal("successful empty-pool wait not observed")
			}

		}()
	}
}
