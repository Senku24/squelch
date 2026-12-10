package positions

// Gated by API_TEST_KAFKA_BROKERS (e.g. localhost:19092 from make dev): tails a throwaway topic
// with no consumer group, including records produced before the start (prefill).

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

func TestKafkaSourceTailsWithoutGroup(t *testing.T) {
	brokers := os.Getenv("API_TEST_KAFKA_BROKERS")
	if brokers == "" {
		t.Skip("API_TEST_KAFKA_BROKERS not set")
	}
	seeds := strings.Split(brokers, ",")
	topic := "test.positions." + uuid.NewString()[:8]
	prod, err := kgo.NewClient(kgo.SeedBrokers(seeds...), kgo.AllowAutoTopicCreation(), kgo.DefaultProduceTopic(topic))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		req := kmsg.NewPtrDeleteTopicsRequest()
		rt := kmsg.NewDeleteTopicsRequestTopic()
		rt.Topic = kmsg.StringPtr(topic)
		req.Topics = append(req.Topics, rt)
		req.TopicNames = []string{topic}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = req.RequestWith(ctx, prod)
		prod.Close()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	produce := func(icao string) {
		b, _ := json.Marshal(contracts.TopicPositionFused{SchemaVersion: 1, Icao24: icao, Ts: time.Now(), Lat: 37, Lon: -122, Phase: "cruise"})
		if err := prod.ProduceSync(ctx, &kgo.Record{Key: []byte(icao), Value: b}).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	produce("a4c2f1") // before the consumer starts: reached through Prefill

	got := make(chan string, 8)
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- KafkaSource{Brokers: seeds, Topic: topic, Prefill: time.Minute}.Run(runCtx, func(m contracts.TopicPositionFused) { got <- m.Icao24 })
	}()
	want := map[string]bool{"a4c2f1": true, "a9e3b2": true}
	time.AfterFunc(2*time.Second, func() { produce("a9e3b2") })
	for len(want) > 0 {
		select {
		case icao := <-got:
			delete(want, icao)
		case <-ctx.Done():
			t.Fatalf("still waiting for %v", want)
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
