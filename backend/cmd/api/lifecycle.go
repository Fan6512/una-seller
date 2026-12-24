package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Keep one shared deadline with margin below systemd TimeoutStopSec=15s.
const shutdownBudget = 10 * time.Second

// runHTTPServer owns the normal HTTP and worker lifetime independently of
// feature flags. closeDB may block while a connection is checked out: only
// attempt it after both HTTP and workers have drained, within the same budget.
func runHTTPServer(ctx context.Context, stop context.CancelFunc, server *http.Server, serve func() error, workers []func(context.Context), closeDB func(), budget time.Duration) error {
	var wg sync.WaitGroup
	workerPanic := make(chan struct{}, 1)
	for _, run := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recover() != nil {
					select {
					case workerPanic <- struct{}{}:
					default:
					}
					stop()
				}
			}()
			if ctx.Err() == nil {
				run(ctx)
			}
		}()
	}
	served := make(chan error, 1)
	go func() { served <- serve() }()

	var serveErr error
	var serveFinished bool
	select {
	case <-ctx.Done():
	case serveErr = <-served:
		serveFinished = true
	}
	stop()
	drain, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	if err := server.Shutdown(drain); err != nil {
		_ = server.Close()
		return fmt.Errorf("HTTP drain incomplete: %w", err)
	}

	workersDone := make(chan struct{})
	go func() { wg.Wait(); close(workersDone) }()
	select {
	case <-workersDone:
	case <-drain.Done():
		_ = server.Close()
		return fmt.Errorf("worker drain incomplete: %w", drain.Err())
	}
	if drain.Err() != nil {
		return fmt.Errorf("shutdown budget exhausted: %w", drain.Err())
	}
	if closeDB != nil {
		dbDone := make(chan struct{})
		go func() { closeDB(); close(dbDone) }()
		select {
		case <-dbDone:
		case <-drain.Done():
			_ = server.Close()
			return fmt.Errorf("database pool close incomplete: %w", drain.Err())
		}
	}
	if !serveFinished {
		select {
		case serveErr = <-served:
		case <-drain.Done():
			return fmt.Errorf("HTTP listener exit incomplete: %w", drain.Err())
		}
	}
	select {
	case <-workerPanic:
		return errors.New("background worker panic: process stopped; outcomes not inferred")
	default:
	}
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("HTTP listener failed: %w", serveErr)
	}
	return nil
}
