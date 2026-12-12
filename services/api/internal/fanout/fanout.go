// Package fanout tails the event topics the WebSocket gateway and the AutoSwitch engine need
// (contracts/events.md) WITHOUT a consumer group: every API replica reads every partition from
// the end, because each replica serves its own connections. Nothing here is on the audio path.
package fanout

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kgo"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/positions"
)

// Topics are the topics tailed, in contract names.
var Topics = []string{
	contracts.TopicNameTransmissionsClosed,
	contracts.TopicNameTranscriptsPartial,
	contracts.TopicNameTranscripts,
	contracts.TopicNameAttributions,
	contracts.TopicNameFeedHealth,
	contracts.TopicNameEventsConfirmed,
	contracts.TopicNameFollowChanges,
}

var mRecords = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "fanout_records_total",
	Help: "Topic records read by the gateway fan-out by topic and result."}, []string{"topic", "result"})

// Metrics returns the package's collectors (consumer_lag_messages is shared with positions).
func Metrics() []prometheus.Collector { return []prometheus.Collector{mRecords} }

// Router receives decoded messages. Nil fields are skipped. Handlers must not block for long:
// the WebSocket hub queues without blocking and the follow engine only updates memory.
type Router struct {
	TxClosed       []func(contracts.TopicTransmissionClosed)
	CaptionPartial func(contracts.TopicTranscriptPartial)
	Transcript     []func(contracts.TopicTranscript)
	Attribution    func(contracts.TopicAttribution)
	FeedHealth     func(contracts.TopicFeedHealth)
	EventConfirmed []func(contracts.TopicEventConfirmed)
	FollowChange   func(contracts.TopicFollowChange)
}

// Route decodes one record and calls its handlers. It returns false for undecodable or
// invalid records (counted, never fatal).
func (r *Router) Route(topic string, value []byte) bool {
	ok := r.route(topic, value)
	res := "ok"
	if !ok {
		res = "invalid"
	}
	mRecords.WithLabelValues(topic, res).Inc()
	return ok
}

func decode[T any](b []byte) (T, bool) {
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return v, false
	}
	return v, true
}

func (r *Router) route(topic string, b []byte) bool {
	switch topic {
	case contracts.TopicNameTransmissionsClosed:
		m, ok := decode[contracts.TopicTransmissionClosed](b)
		if !ok || m.TransmissionID == "" || m.FeedID == "" {
			return false
		}
		for _, f := range r.TxClosed {
			f(m)
		}
	case contracts.TopicNameTranscriptsPartial:
		m, ok := decode[contracts.TopicTranscriptPartial](b)
		if !ok || m.TransmissionID == "" || m.FeedID == "" {
			return false
		}
		if r.CaptionPartial != nil {
			r.CaptionPartial(m)
		}
	case contracts.TopicNameTranscripts:
		m, ok := decode[contracts.TopicTranscript](b)
		if !ok || m.TransmissionID == "" || m.FeedID == "" {
			return false
		}
		for _, f := range r.Transcript {
			f(m)
		}
	case contracts.TopicNameAttributions:
		m, ok := decode[contracts.TopicAttribution](b)
		if !ok || m.TransmissionID == "" || m.FeedID == "" {
			return false
		}
		if r.Attribution != nil {
			r.Attribution(m)
		}
	case contracts.TopicNameFeedHealth:
		m, ok := decode[contracts.TopicFeedHealth](b)
		if !ok || m.FeedID == "" {
			return false
		}
		if r.FeedHealth != nil {
			r.FeedHealth(m)
		}
	case contracts.TopicNameEventsConfirmed:
		m, ok := decode[contracts.TopicEventConfirmed](b)
		if !ok || m.Id == nil {
			return false
		}
		for _, f := range r.EventConfirmed {
			f(m)
		}
	case contracts.TopicNameFollowChanges:
		m, ok := decode[contracts.TopicFollowChange](b)
		if !ok || m.Icao24 == "" {
			return false
		}
		if r.FollowChange != nil {
			r.FollowChange(m)
		}
	default:
		return false
	}
	return true
}

// Tailer reads Topics from the end until ctx ends.
type Tailer struct {
	Brokers []string
	Topics  []string // default Topics
	Router  *Router
	Log     *slog.Logger
}

// Run consumes until ctx ends.
func (t Tailer) Run(ctx context.Context) error {
	log := t.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	topics := t.Topics
	if len(topics) == 0 {
		topics = Topics
	}
	cl, err := kgo.NewClient(kgo.SeedBrokers(t.Brokers...), kgo.ClientID("squelch-api-fanout"),
		kgo.ConsumeTopics(topics...), kgo.ConsumeResetOffset(kgo.NewOffset().AtEnd()),
		kgo.FetchMaxWait(250*time.Millisecond), kgo.AllowAutoTopicCreation())
	if err != nil {
		return err
	}
	defer cl.Close()
	gauge := positions.LagGauge()
	lags := map[string]map[int32]int64{}
	bad := 0
	for {
		fs := cl.PollFetches(ctx)
		if ctx.Err() != nil {
			return nil
		}
		fs.EachError(func(tp string, p int32, err error) {
			log.Warn("fan-out fetch failed", "topic", tp, "partition", p, "err", err)
		})
		fs.EachPartition(func(p kgo.FetchTopicPartition) {
			for _, r := range p.Records {
				if !t.Router.Route(p.Topic, r.Value) {
					if bad++; bad%1000 == 1 {
						log.Warn("undecodable fan-out record", "topic", p.Topic, "partition", p.Partition, "offset", r.Offset)
					}
				}
			}
			if n := len(p.Records); n > 0 {
				m := lags[p.Topic]
				if m == nil {
					m = map[int32]int64{}
					lags[p.Topic] = m
				}
				m[p.Partition] = max(0, p.HighWatermark-(p.Records[n-1].Offset+1))
			}
		})
		for tp, m := range lags {
			var total int64
			for _, v := range m {
				total += v
			}
			gauge.WithLabelValues(positions.LagGroup, tp).Set(float64(total))
		}
	}
}
