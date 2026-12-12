package positions

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

// Topic is the fused positions topic (contracts/events.md).
const Topic = contracts.TopicNamePositionsFused

var (
	ingested = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "positions_ingested_total",
		Help: "Fused positions offered to the gateway buffer by result."}, []string{"result"})
	bufferAircraft = prometheus.NewGauge(prometheus.GaugeOpts{Name: "positions_buffer_aircraft",
		Help: "Aircraft held in the gateway's positions buffer."})
	consumerLag = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "consumer_lag_messages",
		Help: "Messages behind the partition high watermark."}, []string{"group", "topic"})
	blocklistAge = prometheus.NewGauge(prometheus.GaugeOpts{Name: "positions_blocklist_last_refresh_timestamp_seconds",
		Help: "Unix time of the last successful block list load."})
)

// Metrics returns the package's collectors for registration.
func Metrics() []prometheus.Collector {
	return []prometheus.Collector{ingested, bufferAircraft, consumerLag, blocklistAge}
}

// Source delivers fused positions to sink until ctx ends. KafkaSource is the production
// implementation; tests feed a Buffer directly.
type Source interface {
	Run(ctx context.Context, sink func(contracts.TopicPositionFused)) error
}

// KafkaSource tails positions.fused WITHOUT a consumer group: every API replica reads every
// partition, starting Prefill back so the delayed (free tier) view is full right after start.
type KafkaSource struct {
	Brokers []string
	Topic   string // default Topic (tests use their own)
	Prefill time.Duration
	Log     *slog.Logger
}

// LagGroup labels consumer_lag_messages for this (group-less) reader.
const LagGroup = "api-ws"

// Run consumes until ctx ends.
func (k KafkaSource) Run(ctx context.Context, sink func(contracts.TopicPositionFused)) error {
	log := k.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	topic := k.Topic
	if topic == "" {
		topic = Topic
	}
	start := kgo.NewOffset().AtEnd()
	if k.Prefill > 0 {
		start = kgo.NewOffset().AfterMilli(time.Now().Add(-k.Prefill).UnixMilli())
	}
	cl, err := kgo.NewClient(kgo.SeedBrokers(k.Brokers...), kgo.ClientID("squelch-api-ws"),
		kgo.ConsumeTopics(topic), kgo.ConsumeResetOffset(start), kgo.FetchMaxWait(500*time.Millisecond))
	if err != nil {
		return err
	}
	defer cl.Close()
	lag := consumerLag.WithLabelValues(LagGroup, topic)
	lags := map[int32]int64{}
	var bad int
	for {
		fs := cl.PollFetches(ctx)
		if ctx.Err() != nil {
			return nil
		}
		fs.EachError(func(t string, p int32, err error) {
			log.Warn("positions fetch failed", "topic", t, "partition", p, "err", err)
		})
		fs.EachPartition(func(p kgo.FetchTopicPartition) {
			for _, r := range p.Records {
				var m contracts.TopicPositionFused
				if err := json.Unmarshal(r.Value, &m); err != nil {
					ingested.WithLabelValues("invalid").Inc()
					if bad++; bad%1000 == 1 { // sampled: a bad producer would flood the log
						log.Warn("undecodable positions.fused record", "partition", p.Partition, "offset", r.Offset, "err", err)
					}
					continue
				}
				sink(m)
			}
			if n := len(p.Records); n > 0 {
				lags[p.Partition] = max(0, p.HighWatermark-(p.Records[n-1].Offset+1))
			}
		})
		var total int64
		for _, v := range lags {
			total += v
		}
		lag.Set(float64(total))
	}
}

// RunPruner prunes the buffer every second (and keeps positions_buffer_aircraft current).
func RunPruner(ctx context.Context, b *Buffer) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			b.Prune()
		}
	}
}

// BlockLoader returns the blocked icao24 set (blocked by icao24 or by registration).
type BlockLoader func(ctx context.Context) (map[string]bool, error)

// LoadBlocked loads the block list once into b.
func LoadBlocked(ctx context.Context, b *Buffer, load BlockLoader) error {
	set, err := load(ctx)
	if err != nil {
		return err
	}
	b.SetBlocked(set)
	blocklistAge.SetToCurrentTime()
	return nil
}

// RunBlocklist reloads the block list every interval. A failed load keeps the previous list.
func RunBlocklist(ctx context.Context, b *Buffer, load BlockLoader, every time.Duration, log *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := LoadBlocked(c, b, load); err != nil && ctx.Err() == nil {
				log.Warn("block list refresh failed; keeping the previous list", "err", err)
			}
			cancel()
		}
	}
}

// LagGauge is consumer_lag_messages{group,topic}, shared by other group-less tailers of this
// process (internal/fanout) so the collector is registered once.
func LagGauge() *prometheus.GaugeVec { return consumerLag }
