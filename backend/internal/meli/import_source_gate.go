package meli

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	importSourceRequestInterval = 100 * time.Millisecond
	importSourceDefaultCooldown = 5 * time.Second
)

var ErrImportSourceBudgetExceeded = errors.New("marketplace import source request budget exceeded")

// importSourceRequestGate is process-wide per Service, separate from order
// quotas. It serializes import reads, paces their GETs and remembers upstream
// 429 Retry-After cooldowns for subsequent reads.
type importSourceRequestGate struct {
	once       sync.Once
	slot       chan struct{}
	next       time.Time
	retryUntil time.Time
	interval   time.Duration // injectable only for fast deterministic tests
}

// acquire owns the single request slot on success. The caller must release it.
// Waiting for the slot, as well as waiting for pacing/cooldown, is cancellable.
func (g *importSourceRequestGate) acquire(ctx context.Context) error {
	g.once.Do(func() { g.slot = make(chan struct{}, 1) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case g.slot <- struct{}{}:
	}
	next := g.next
	if g.retryUntil.After(next) {
		next = g.retryUntil
	}
	if delay := time.Until(next); delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			<-g.slot
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		<-g.slot
		return err
	}
	interval := g.interval
	if interval <= 0 {
		interval = importSourceRequestInterval
	}
	g.next = time.Now().Add(interval)
	return nil
}

func (g *importSourceRequestGate) release(status int, retryAfter string) {
	if status == http.StatusTooManyRequests {
		until := importSourceRetryDeadline(retryAfter, time.Now())
		if until.After(g.retryUntil) {
			g.retryUntil = until
		}
	}
	<-g.slot
}

func importSourceRetryDeadline(value string, now time.Time) time.Time {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		maxSeconds := int64((time.Duration(1<<63 - 1)) / time.Second)
		if seconds <= maxSeconds {
			return now.Add(time.Duration(seconds) * time.Second)
		}
	}
	if date, err := http.ParseTime(value); err == nil {
		if date.After(now) {
			return date
		}
		return now
	}
	return now.Add(importSourceDefaultCooldown)
}
