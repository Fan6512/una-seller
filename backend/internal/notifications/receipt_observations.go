package notifications

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync/atomic"
	"time"
)

const slowReceiptCapacity = 64

// Only admitted topics have receipt counters. Observation-only aliases still
// use safeTopicCode on rejection; they cannot create arbitrary counter keys.
var receiptTopics = [...]string{
	"marketplace_orders", "marketplace_shipments", "marketplace_claims",
	"marketplace_items", "marketplace_questions", "marketplace_messages", "other",
}

func receiptTopicIndex(topic string) int {
	for i, known := range receiptTopics {
		if topic == known {
			return i
		}
	}
	return len(receiptTopics) - 1
}

type receiptCounts struct {
	new, duplicate atomic.Uint64
}

// ReceiptObservations is one bounded, process-local observation set per live
// receiver. It is not a durable ledger or proof of delivery of HTTP 200.
type ReceiptObservations struct {
	started      time.Time
	counts       [len(receiptTopics)]receiptCounts
	slow         chan string
	slowDropped  atomic.Uint64
	outputErrors atomic.Uint64
	running      atomic.Bool
}

func NewReceiptObservations() *ReceiptObservations {
	return &ReceiptObservations{
		started: time.Now(),
		slow:    make(chan string, slowReceiptCapacity),
	}
}

// record is called only after a confirmed COMMIT. No logging, locks, blocking
// send, I/O, or per-request goroutine is required for this success counter.
func (o *ReceiptObservations) record(topic string, result receiptAdmission) {
	counter := &o.counts[receiptTopicIndex(topic)]
	switch result {
	case receiptNew:
		counter.new.Add(1)
	case receiptDuplicate:
		counter.duplicate.Add(1)
	}
}

func (o *ReceiptObservations) offerSlow(line string) {
	select {
	case o.slow <- line:
	default:
		o.slowDropped.Add(1)
	}
}

func (o *ReceiptObservations) totals(topic string) (uint64, uint64) {
	counter := &o.counts[receiptTopicIndex(topic)]
	return counter.new.Load(), counter.duplicate.Load()
}

// Cumulative counters are never reset on output. A later successful snapshot
// covers earlier failed writes in the same epoch. Atomic fields are sampled
// individually, not as an instantaneous cross-topic transaction.
func (o *ReceiptObservations) summary() string {
	var line strings.Builder
	fmt.Fprintf(&line, "notification committed_receipts schema=wh01b3_v1 epoch_unix_ns=%d uptime_ms=%d",
		o.started.UnixNano(), time.Since(o.started).Milliseconds())
	for _, topic := range receiptTopics {
		newCount, duplicate := o.totals(topic)
		fmt.Fprintf(&line, " %s_accepted_new_total=%d %s_accepted_duplicate_total=%d",
			topic, newCount, topic, duplicate)
	}
	fmt.Fprintf(&line, " slow_pending=%d slow_dropped_total=%d output_errors_total=%d",
		len(o.slow), o.slowDropped.Load(), o.outputErrors.Load())
	return line.String()
}

func (o *ReceiptObservations) output(logger *log.Logger, line string) {
	if err := logger.Output(2, line); err != nil {
		o.outputErrors.Add(1)
	}
}

// Run owns the single reporter, outside the receiver and resource worker.
// A blocked sink can stall this reporter, not the successful ACK path. It
// cannot grow the buffer or spawn more reporters. Missing snapshots remain
// an operational warning; shutdown does not wait for a blocked log sink.
func (o *ReceiptObservations) Run(ctx context.Context, logger *log.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	o.run(ctx, logger, ticker.C)
}

func (o *ReceiptObservations) run(ctx context.Context, logger *log.Logger, ticks <-chan time.Time) {
	if !o.running.CompareAndSwap(false, true) {
		return
	}
	defer o.running.Store(false)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			o.output(logger, o.summary())
		case line := <-o.slow:
			o.output(logger, line)
		}
	}
}
