// Package bus publishes to Redpanda (contracts/events.md). The audio path never waits on it:
// messages go into a bounded queue and a single goroutine produces them with retries, so a
// broker outage pauses captions downstream while audio continues, and resumes without loss
// (up to the queue size) when the broker returns.
package bus

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// Topics produced by ingest.
const (
	TopicTransmissionsClosed = "transmissions.closed"
	TopicFeedHealth          = "feed.health"
	TopicPositionsRaw        = "positions.raw"
)

// Message is one record.
type Message struct {
	Topic   string
	Key     string
	TraceID string // header trace_id
	Value   []byte
}

// JSON builds a message with a JSON value.
func JSON(topic, key, traceID string, v any) (Message, error) {
	b, err := json.Marshal(v)
	return Message{Topic: topic, Key: key, TraceID: traceID, Value: b}, err
}

// Producer sends a batch synchronously.
type Producer interface {
	Produce(ctx context.Context, msgs []Message) error
	Ping(ctx context.Context) error
	Close()
}

// Kafka is a franz-go producer.
type Kafka struct{ cl *kgo.Client }

// NewKafka connects to brokers.
func NewKafka(brokers []string) (*Kafka, error) {
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.AllowAutoTopicCreation(), // dev; production topics are created by infra
		kgo.ProducerLinger(5*time.Millisecond),
		kgo.RecordRetries(3),
		kgo.RequiredAcks(kgo.AllISRAcks()),
	)
	if err != nil {
		return nil, err
	}
	return &Kafka{cl: cl}, nil
}

func (k *Kafka) Produce(ctx context.Context, msgs []Message) error {
	recs := make([]*kgo.Record, len(msgs))
	for i, m := range msgs {
		r := &kgo.Record{Topic: m.Topic, Key: []byte(m.Key), Value: m.Value}
		if m.TraceID != "" {
			r.Headers = []kgo.RecordHeader{{Key: "trace_id", Value: []byte(m.TraceID)}}
		}
		recs[i] = r
	}
	return k.cl.ProduceSync(ctx, recs...).FirstErr()
}

func (k *Kafka) Ping(ctx context.Context) error { return k.cl.Ping(ctx) }
func (k *Kafka) Close()                         { k.cl.Close() }

// Publisher queues messages for a Producer.
type Publisher struct {
	p       Producer
	log     *slog.Logger
	q       chan Message
	done    chan struct{}
	once    sync.Once
	Dropped atomic.Uint64 // queue full
	Sent    atomic.Uint64
	Retries atomic.Uint64
	Backlog func() int
}

// NewPublisher starts a publisher with a queue of size n.
func NewPublisher(p Producer, n int, log *slog.Logger) *Publisher {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	pub := &Publisher{p: p, log: log, q: make(chan Message, n), done: make(chan struct{})}
	pub.Backlog = func() int { return len(pub.q) }
	go pub.run()
	return pub
}

// Publish enqueues m without blocking; false if the queue is full (the message is dropped).
func (pub *Publisher) Publish(m Message) bool {
	select {
	case pub.q <- m:
		return true
	default:
		pub.Dropped.Add(1)
		pub.log.Error("bus queue full; message dropped", "topic", m.Topic, "key", m.Key)
		return false
	}
}

func (pub *Publisher) run() {
	defer close(pub.done)
	backoff := 100 * time.Millisecond
	var batch []Message
	for {
		if len(batch) == 0 {
			m, ok := <-pub.q
			if !ok {
				return
			}
			batch = append(batch, m)
		}
	fill:
		for len(batch) < 500 {
			select {
			case m, ok := <-pub.q:
				if !ok {
					break fill
				}
				batch = append(batch, m)
			default:
				break fill
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := pub.p.Produce(ctx, batch)
		cancel()
		if err != nil {
			pub.Retries.Add(1)
			pub.log.Warn("bus produce failed; retrying", "err", err, "batch", len(batch), "retry_in", backoff)
			time.Sleep(backoff)
			backoff = min(backoff*2, 5*time.Second)
			continue
		}
		pub.Sent.Add(uint64(len(batch)))
		batch, backoff = batch[:0], 100*time.Millisecond
	}
}

// Close stops accepting messages and waits up to timeout for the queue to drain.
func (pub *Publisher) Close(timeout time.Duration) {
	pub.once.Do(func() { close(pub.q) })
	select {
	case <-pub.done:
	case <-time.After(timeout):
		pub.log.Warn("bus closed with unsent messages", "backlog", len(pub.q))
	}
}

// Mem records produced messages (tests).
type Mem struct {
	mu   sync.Mutex
	Msgs []Message
	Fail func() error
}

func (m *Mem) Produce(_ context.Context, msgs []Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		if err := m.Fail(); err != nil {
			return err
		}
	}
	m.Msgs = append(m.Msgs, msgs...)
	return nil
}
func (m *Mem) Ping(context.Context) error { return nil }
func (m *Mem) Close()                     {}

// Topic returns the messages on a topic.
func (m *Mem) Topic(topic string) []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Message
	for _, x := range m.Msgs {
		if x.Topic == topic {
			out = append(out, x)
		}
	}
	return out
}
