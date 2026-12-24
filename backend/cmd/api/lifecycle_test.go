package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHTTPServerLifecycleDrainsWithCopyOffOrOn(t *testing.T) {
	for _, copyOn := range []bool{false, true} {
		name := "copy_off"
		if copyOn {
			name = "copy_on"
		}
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			entered, releaseHTTP := make(chan struct{}), make(chan struct{})
			workerEntered, workerStopped := make(chan struct{}), make(chan struct{})
			releaseWorker := make(chan struct{})
			poolClosed := make(chan struct{})
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-releaseHTTP
				w.WriteHeader(http.StatusNoContent)
			})}
			var workers []func(context.Context)
			// Ordinary background jobs run even when copy is OFF.
			workers = append(workers, func(ctx context.Context) {
				close(workerEntered)
				<-ctx.Done()
				close(workerStopped)
				<-releaseWorker
			})
			if copyOn {
				workers = append(workers, func(ctx context.Context) { <-ctx.Done() })
			}
			result := make(chan error, 1)
			go func() {
				result <- runHTTPServer(ctx, stop, server, func() error { return server.Serve(listener) }, workers, func() { close(poolClosed) }, 3*time.Second)
			}()
			clientDone := make(chan error, 1)
			go func() {
				resp, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + listener.Addr().String())
				if err == nil {
					resp.Body.Close()
					if resp.StatusCode != http.StatusNoContent {
						err = errors.New("in-flight response lost")
					}
				}
				clientDone <- err
			}()
			await(t, entered)
			await(t, workerEntered)
			stop()
			await(t, workerStopped)
			select {
			case <-poolClosed:
				t.Fatal("pool closed before in-flight request and worker completed")
			default:
			}
			close(releaseHTTP)
			if err := <-clientDone; err != nil {
				t.Fatal(err)
			}
			select {
			case <-poolClosed:
				t.Fatal("pool closed while background worker still finishing")
			default:
			}
			close(releaseWorker)
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			await(t, poolClosed)
		})
	}
}

func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("lifecycle test did not reach expected boundary")
	}
}

func TestHTTPServerLifecycleBoundedFailures(t *testing.T) {
	for _, name := range []string{"worker", "database", "http"} {
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			entered, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			poolCalled := make(chan struct{})
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-release
			})}
			var workers []func(context.Context)
			if name == "worker" {
				workers = append(workers, func(context.Context) { close(entered); <-release })
			}
			closePool := func() {
				close(poolCalled)
				if name == "database" {
					<-release
				}
			}
			result := make(chan error, 1)
			go func() {
				result <- runHTTPServer(ctx, stop, server, func() error { return server.Serve(listener) }, workers, closePool, 100*time.Millisecond)
			}()
			clientDone := make(chan struct{})
			if name == "http" {
				go func() {
					defer close(clientDone)
					resp, err := (&http.Client{Timeout: time.Second}).Get("http://" + listener.Addr().String())
					if err == nil {
						resp.Body.Close()
					}
				}()
			}
			if name != "database" {
				await(t, entered)
			}
			stop()
			select {
			case err := <-result:
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), name) || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("wrong timeout classification: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("shutdown exceeded shared deadline")
			}
			if name == "database" {
				await(t, poolCalled)
			} else {
				select {
				case <-poolCalled:
					t.Fatal("pool close must not race unfinished work")
				default:
				}
			}
			if name == "http" {
				await(t, clientDone)
			}
		})
	}
}

func TestHTTPServerLifecycleListenerFailureStillClosesPool(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	poolClosed := false
	bindErr := errors.New("bind failed")
	err := runHTTPServer(ctx, stop, &http.Server{}, func() error { return bindErr }, nil, func() { poolClosed = true }, time.Second)
	if !errors.Is(err, bindErr) || !poolClosed {
		t.Fatalf("listener failure did not close pool: %v %t", err, poolClosed)
	}
}

func TestWorkerPanicStopsAndDrainsWithoutLeakingValue(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	closed := false
	err := runHTTPServer(ctx, stop, &http.Server{}, func() error { <-ctx.Done(); return http.ErrServerClosed }, []func(context.Context){func(context.Context) { panic("sensitive-panic") }}, func() { closed = true }, time.Second)
	if err == nil || !strings.Contains(err.Error(), "background worker panic") || strings.Contains(err.Error(), "sensitive") || !closed {
		t.Fatal("worker panic did not drain and halt safely")
	}
}
