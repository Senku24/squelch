package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/fusion/internal/metrics"
	"github.com/squelch/squelch/services/fusion/internal/track"
)

// Kafka consumes positions.raw in a consumer group (partitioned by icao24, so each instance owns
// a disjoint set of aircraft) and produces positions.fused and adsb.lol fixes on positions.raw.
type Kafka struct {
	cl         *kgo.Client
	group      string
	rawTopic   string
	fusedTopic string

	mu       sync.Mutex
	lag      map[int32]int64
	onRevoke func(context.Context)
}

// KafkaConfig configures the client.
type KafkaConfig struct {
	Brokers    []string
	Group      string
	RawTopic   string
	FusedTopic string
	FromStart  bool // a new group starts at the earliest retained fix instead of the newest
}

// NewKafka connects. SetOnRevoke must be called before Poll.
func NewKafka(c KafkaConfig) (*Kafka, error) {
	k := &Kafka{group: c.Group, rawTopic: c.RawTopic, fusedTopic: c.FusedTopic, lag: map[int32]int64{}}
	reset := kgo.NewOffset().AtEnd()
	if c.FromStart {
		reset = kgo.NewOffset().AtStart()
	}
	revoked := func(ctx context.Context, cl *kgo.Client, _ map[string][]int32) {
		k.mu.Lock()
		f := k.onRevoke
		k.lag = map[int32]int64{}
		k.mu.Unlock()
		if f != nil {
			f(ctx) // flush and commit before the partitions move
		}
	}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(c.Brokers...),
		kgo.ConsumerGroup(c.Group),
		kgo.ConsumeTopics(c.RawTopic),
		kgo.ConsumeResetOffset(reset),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(revoked),
		kgo.OnPartitionsLost(revoked),
		kgo.AllowAutoTopicCreation(), // dev; production topics are created by infra
		kgo.ProducerLinger(5*time.Millisecond),
		kgo.RecordRetries(3),
	)
	if err != nil {
		return nil, err
	}
	k.cl = cl
	return k, nil
}

// SetOnRevoke sets the flush called when partitions are revoked or lost. f must commit.
func (k *Kafka) SetOnRevoke(f func(context.Context)) {
	k.mu.Lock()
	k.onRevoke = f
	k.mu.Unlock()
}

// Commit commits everything polled so far.
func (k *Kafka) Commit(ctx context.Context) error { return k.cl.CommitUncommittedOffsets(ctx) }

// Poll returns the next batch of positions.raw values. Rebalances are allowed only here, after
// the previous batch was handled, so a revoke never commits unhandled fixes.
func (k *Kafka) Poll(ctx context.Context) ([][]byte, error) {
	k.cl.AllowRebalance()
	fetches := k.cl.PollRecords(ctx, 20_000)
	var errs []error
	fetches.EachError(func(_ string, _ int32, err error) {
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			errs = append(errs, err)
		}
	})
	var out [][]byte
	k.mu.Lock()
	fetches.EachPartition(func(p kgo.FetchTopicPartition) {
		if n := len(p.Records); n > 0 {
			k.lag[p.Partition] = max(0, p.HighWatermark-(p.Records[n-1].Offset+1))
		}
		for _, r := range p.Records {
			out = append(out, r.Value)
		}
	})
	var total int64
	for _, l := range k.lag {
		total += l
	}
	k.mu.Unlock()
	metrics.ConsumerLag.WithLabelValues(k.group, k.rawTopic).Set(float64(total))
	return out, errors.Join(errs...)
}

// Publish produces positions.fused.
func (k *Kafka) Publish(ctx context.Context, rows []track.Fused) error {
	recs := make([]*kgo.Record, 0, len(rows))
	for _, f := range rows {
		src := f.Source
		b, err := json.Marshal(contracts.TopicPositionFused{
			SchemaVersion: 1, Icao24: f.Icao24, Ts: f.Ts, Lat: f.Lat, Lon: f.Lon, AltFt: f.AltFt, GsKt: f.GsKt,
			TrackDeg: f.TrackDeg, VrateFpm: f.VrateFpm, Squawk: f.Squawk, Callsign: f.Callsign, OnGround: f.OnGround,
			Phase: f.Phase, Category: f.Category, TypeCode: f.TypeCode, Source: &src,
		})
		if err != nil {
			return err
		}
		recs = append(recs, &kgo.Record{Topic: k.fusedTopic, Key: []byte(f.Icao24), Value: b})
	}
	return k.cl.ProduceSync(ctx, recs...).FirstErr()
}

// PublishRaw produces adsb.lol fixes on positions.raw (keyed by icao24 like ingest's).
func (k *Kafka) PublishRaw(ctx context.Context, obs []track.Obs) error {
	recs := make([]*kgo.Record, 0, len(obs))
	for _, o := range obs {
		b, err := json.Marshal(contracts.TopicPositionRaw{
			SchemaVersion: 1, Icao24: o.Icao24, Ts: o.Ts, Lat: o.Lat, Lon: o.Lon, AltFt: o.AltFt, GsKt: o.GsKt,
			TrackDeg: o.TrackDeg, VrateFpm: o.VrateFpm, Squawk: o.Squawk, Callsign: o.Callsign, OnGround: o.OnGround,
			Source: o.Source, Registration: o.Registration, TypeCode: o.TypeCode, Category: o.Category,
		})
		if err != nil {
			return err
		}
		recs = append(recs, &kgo.Record{Topic: k.rawTopic, Key: []byte(o.Icao24), Value: b})
	}
	return k.cl.ProduceSync(ctx, recs...).FirstErr()
}

// Ping checks the brokers.
func (k *Kafka) Ping(ctx context.Context) error { return k.cl.Ping(ctx) }

// Close leaves the group. With BlockRebalanceOnPoll a plain Close would wait forever for the
// leave-group rebalance; the revoke callback still flushes and commits.
func (k *Kafka) Close() { k.cl.CloseAllowingRebalance() }
