package bus

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublisherRetriesUntilSent(t *testing.T) {
	var fails atomic.Int32
	m := &Mem{Fail: func() error {
		if fails.Add(1) <= 2 {
			return errors.New("broker down")
		}
		return nil
	}}
	pub := NewPublisher(m, 10, nil)
	for i := range 3 {
		msg, _ := JSON(TopicFeedHealth, "f", "", map[string]int{"i": i})
		if !pub.Publish(msg) {
			t.Fatal("publish refused")
		}
	}
	pub.Close(5 * time.Second)
	if got := len(m.Topic(TopicFeedHealth)); got != 3 {
		t.Fatalf("sent %d, want 3", got)
	}
	if pub.Retries.Load() < 2 || pub.Sent.Load() != 3 {
		t.Fatalf("retries=%d sent=%d", pub.Retries.Load(), pub.Sent.Load())
	}
}

func TestPublisherNeverBlocks(t *testing.T) {
	block := make(chan struct{})
	m := &Mem{Fail: func() error { <-block; return nil }}
	pub := NewPublisher(m, 2, nil)
	done := make(chan struct{})
	go func() {
		for range 10 {
			pub.Publish(Message{Topic: "t"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on a stuck broker")
	}
	if pub.Dropped.Load() == 0 {
		t.Fatal("expected drops when the queue is full")
	}
	close(block)
	pub.Close(time.Second)
}
