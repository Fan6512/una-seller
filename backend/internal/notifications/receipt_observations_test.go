package notifications

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

type blockedReceiptWriter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockedReceiptWriter() *blockedReceiptWriter {
	return &blockedReceiptWriter{entered: make(chan struct{}), release: make(chan struct{})}
}

func (w *blockedReceiptWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(p), nil
}

type failingReceiptWriter struct{}

func (failingReceiptWriter) Write([]byte) (int, error) {
	return 0, errors.New("synthetic output failure")
}

func TestReceiptObservationsBoundedReporter(t *testing.T) {
	o := NewReceiptObservations()
	writer := newBlockedReceiptWriter()
	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		o.run(ctx, log.New(writer, "", 0), ticks)
	}()
	defer func() {
		cancel()
		close(writer.release)
		<-done
	}()
	ticks <- time.Now()
	select {
	case <-writer.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("reporter did not enter blocked writer")
	}

	// Hold the only reporter in its output call while filling the fixed
	// slow-diagnostic buffer. Neither counting nor offering may wait on I/O.
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for range slowReceiptCapacity + 3 {
			o.record("marketplace_orders", receiptNew)
			o.record("marketplace_orders", receiptDuplicate)
			o.offerSlow("synthetic bounded diagnostic")
		}
		o.record("private topic\nforged=true", receiptNew)
		o.record("marketplace_orders", receiptAdmission("unconfirmed"))
	}()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("receipt accounting blocked on writer")
	}
	if n, d := o.totals("marketplace_orders"); n != slowReceiptCapacity+3 || d != slowReceiptCapacity+3 {
		t.Fatalf("unexpected totals: %d/%d", n, d)
	}
	if n, d := o.totals("other"); n != 1 || d != 0 {
		t.Fatalf("unexpected fallback totals: %d/%d", n, d)
	}
	if len(o.slow) != slowReceiptCapacity || cap(o.slow) != slowReceiptCapacity || o.slowDropped.Load() != 3 {
		t.Fatalf("buffer not bounded or overflow not counted: pending=%d dropped=%d", len(o.slow), o.slowDropped.Load())
	}
	summary := o.summary()
	for _, field := range []string{
		"schema=wh01b3_v1", "epoch_unix_ns=", "uptime_ms=",
		"marketplace_orders_accepted_new_total=67",
		"marketplace_orders_accepted_duplicate_total=67",
		"other_accepted_new_total=1", "slow_dropped_total=3",
	} {
		if !strings.Contains(summary, field) {
			t.Fatalf("missing summary field %s: %s", field, summary)
		}
	}
	if strings.Contains(summary, "private") || strings.Contains(summary, "forged") {
		t.Fatal("untrusted topic reached summary")
	}

	// Failed writes must not drain/reset the cumulative counters; a later
	// successful snapshot can recover their totals in the same epoch.
	o.output(log.New(failingReceiptWriter{}, "", 0), summary)
	var recovered bytes.Buffer
	o.output(log.New(&recovered, "", 0), o.summary())
	if !strings.Contains(recovered.String(), "output_errors_total=1") ||
		!strings.Contains(recovered.String(), "marketplace_orders_accepted_new_total=67") {
		t.Fatalf("failed output lost counters or error evidence: %q", recovered.String())
	}
}

func TestReceiptObservationsConcurrentTotals(t *testing.T) {
	o := NewReceiptObservations()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				o.record("marketplace_orders", receiptNew)
				o.record("marketplace_orders", receiptDuplicate)
				o.record("marketplace_claims", receiptNew)
			}
		})
	}
	wg.Wait()
	if n, d := o.totals("marketplace_orders"); n != 8000 || d != 8000 {
		t.Fatalf("lost concurrent order counts: %d/%d", n, d)
	}
	if n, d := o.totals("marketplace_claims"); n != 8000 || d != 0 {
		t.Fatalf("lost or misattributed claim counts: %d/%d", n, d)
	}
	if n, d := o.totals("marketplace_shipments"); n != 0 || d != 0 {
		t.Fatalf("unexpected shipment counts: %d/%d", n, d)
	}
}
