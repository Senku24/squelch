// Package bus is the notifier's Redpanda plumbing (franz-go): at-least-once consumer groups that
// commit only after a whole batch is handled, retry transient failures in place, move poison
// records to <topic>.dlq.<group>, and a producer for push.requests.
package bus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/squelch/squelch/services/notifier/internal/metrics"
)

// PermanentError marks a record that can never succeed (bad JSON, constraint violation): it is
// dead-lettered instead of retried.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return "permanent: " + e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent wraps err as a PermanentError.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &PermanentError{Err: err}
}

// IsPermanent reports whether err (or anything it wraps) is permanent.
func IsPermanent(err error) bool {
	var p *PermanentError
	return errors.As(err, &p)
}

// Handler handles one record. nil commits it; a permanent error dead-letters it; any other
// error is retried with backoff (the partition waits; offsets are not committed past it).
type Handler func(ctx context.Context, r *kgo.Record) error

// Consumer is one consumer group on one topic.
type Consumer struct {
	cl          *kgo.Client
	group       string
	topic       string
	dlq         string
	handle      Handler
	concurrency int
	log         *slog.Logger

	mu  sync.Mutex
	lag map[int32]int64
}

// ConsumerConfig configures a Consumer.
type ConsumerConfig struct {
	Brokers     []string
	Group       string
	Topic       string
	FromStart   bool // a brand-new group starts at the earliest retained record
	Concurrency int  // records of one batch handled in parallel (order is not needed: handlers are idempotent per key)
	Handle      Handler
	Log         *slog.Logger
}

// NewConsumer connects.
func NewConsumer(c ConsumerConfig) (*Consumer, error) {
	k := &Consumer{group: c.Group, topic: c.Topic, dlq: c.Topic + ".dlq." + c.Group, handle: c.Handle,
		concurrency: max(1, c.Concurrency), log: c.Log.With("group", c.Group, "topic", c.Topic), lag: map[int32]int64{}}
	reset := kgo.NewOffset().AtEnd()
	if c.FromStart {
		reset = kgo.NewOffset().AtStart()
	}
	revoked := func(context.Context, *kgo.Client, map[string][]int32) {
		k.mu.Lock()
		k.lag = map[int32]int64{}
		k.mu.Unlock()
	}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(c.Brokers...),
		kgo.ConsumerGroup(c.Group),
		kgo.ConsumeTopics(c.Topic),
		kgo.ConsumeResetOffset(reset),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(), // a batch is fully handled and committed before partitions move
		kgo.OnPartitionsRevoked(revoked),
		kgo.OnPartitionsLost(revoked),
		kgo.AllowAutoTopicCreation(), // dev; production topics are created by infra
		kgo.RecordRetries(5),
	)
	if err != nil {
		return nil, err
	}
	k.cl = cl
	return k, nil
}

// Run polls until ctx ends.
func (k *Consumer) Run(ctx context.Context) {
	for ctx.Err() == nil {
		k.cl.AllowRebalance()
		fetches := k.cl.PollRecords(ctx, 500)
		fetches.EachError(func(_ string, _ int32, err error) {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				k.log.Warn("fetch error", "err", err)
			}
		})
		var recs []*kgo.Record
		k.mu.Lock()
		fetches.EachPartition(func(p kgo.FetchTopicPartition) {
			if n := len(p.Records); n > 0 {
				k.lag[p.Partition] = max(0, p.HighWatermark-(p.Records[n-1].Offset+1))
			}
			recs = append(recs, p.Records...)
		})
		var total int64
		for _, l := range k.lag {
			total += l
		}
		k.mu.Unlock()
		metrics.ConsumerLag.WithLabelValues(k.group, k.topic).Set(float64(total))
		if len(recs) == 0 {
			continue
		}
		if !k.handleBatch(ctx, recs) {
			return // ctx ended mid-batch: leave offsets uncommitted, the batch replays (idempotent)
		}
		if err := k.cl.CommitUncommittedOffsets(ctx); err != nil && ctx.Err() == nil {
			k.log.Warn("commit failed; the batch may replay", "err", err)
		}
	}
}

// handleBatch handles every record; false when ctx ended first.
func (k *Consumer) handleBatch(ctx context.Context, recs []*kgo.Record) bool {
	sem := make(chan struct{}, k.concurrency)
	var wg sync.WaitGroup
	for _, r := range recs {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return false
		}
		wg.Go(func() {
			defer func() { <-sem }()
			k.handleOne(ctx, r)
		})
	}
	wg.Wait()
	return ctx.Err() == nil
}

func (k *Consumer) handleOne(ctx context.Context, r *kgo.Record) {
	backoff := 500 * time.Millisecond
	for {
		err := k.handle(ctx, r)
		if err == nil {
			return
		}
		if IsPermanent(err) {
			k.deadLetter(ctx, r, err)
			return
		}
		if ctx.Err() != nil {
			return
		}
		k.log.Warn("handler failed; retrying", "partition", r.Partition, "offset", r.Offset, "err", err, "in", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (k *Consumer) deadLetter(ctx context.Context, r *kgo.Record, cause error) {
	headers := append([]kgo.RecordHeader{}, r.Headers...)
	headers = append(headers,
		kgo.RecordHeader{Key: "dlq_error", Value: []byte(cause.Error())},
		kgo.RecordHeader{Key: "dlq_source", Value: fmt.Appendf(nil, "%s/%d/%d", r.Topic, r.Partition, r.Offset)})
	rec := &kgo.Record{Topic: k.dlq, Key: r.Key, Value: r.Value, Headers: headers}
	backoff := time.Second
	for ctx.Err() == nil {
		if err := k.cl.ProduceSync(ctx, rec).FirstErr(); err == nil {
			metrics.DLQ.WithLabelValues(r.Topic).Inc()
			k.log.Error("record dead-lettered", "dlq", k.dlq, "partition", r.Partition, "offset", r.Offset, "err", cause)
			return
		} else {
			k.log.Warn("dead-letter produce failed; retrying", "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// Ping checks the brokers.
func (k *Consumer) Ping(ctx context.Context) error { return k.cl.Ping(ctx) }

// Close leaves the group (BlockRebalanceOnPoll needs CloseAllowingRebalance).
func (k *Consumer) Close() { k.cl.CloseAllowingRebalance() }

// Producer produces records (push.requests).
type Producer struct{ cl *kgo.Client }

// NewProducer connects.
func NewProducer(brokers []string) (*Producer, error) {
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.AllowAutoTopicCreation(),
		kgo.ProducerLinger(5*time.Millisecond), kgo.RecordRetries(5))
	if err != nil {
		return nil, err
	}
	return &Producer{cl: cl}, nil
}

// Produce writes records and waits for every acknowledgement.
func (p *Producer) Produce(ctx context.Context, recs ...*kgo.Record) error {
	if len(recs) == 0 {
		return nil
	}
	return p.cl.ProduceSync(ctx, recs...).FirstErr()
}

// Ping checks the brokers.
func (p *Producer) Ping(ctx context.Context) error { return p.cl.Ping(ctx) }

// Close flushes and closes.
func (p *Producer) Close() { p.cl.Close() }

// TraceHeader returns the trace_id header of r, if any (carried onto produced records).
func TraceHeader(r *kgo.Record) []kgo.RecordHeader {
	for _, h := range r.Headers {
		if h.Key == "trace_id" {
			return []kgo.RecordHeader{h}
		}
	}
	return nil
}
