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
	mu         sync.Mutex
	next       time.Time
	retryUntil time.Time
	interval   time.Duration // injectable only for fast deterministic tests
}

// acquire returns with mu held. The caller must always call release.
func (g *importSourceRequestGate) acquire(ctx context.Context) error {
	g.mu.Lock()
	next := g.next
	if g.retryUntil.After(next) {
		next = g.retryUntil
	}
	if delay := time.Until(next); delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			g.mu.Unlock()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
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
	g.mu.Unlock()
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
