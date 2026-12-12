package track

import (
	"context"
	"testing"
	"time"
)

func part(i int64) Part { return Part{Index: i, Start: i * 10, Dur: 10, Data: []byte{byte(i)}} }

func TestRingEvictsAndSegments(t *testing.T) {
	tr := New(48000, nil, 10)
	for i := int64(100); i < 117; i++ {
		tr.Publish(part(i))
	}
	first, last, ok := tr.Range()
	if !ok || first != 107 || last != 116 {
		t.Fatalf("range %d..%d", first, last)
	}
	if _, ok := tr.Part(106); ok {
		t.Fatal("evicted part still served")
	}
	if b, ok := tr.Segment(22); !ok || string(b) != string([]byte{110, 111, 112, 113, 114}) {
		t.Fatalf("segment 22: %v %v", b, ok)
	}
	if _, ok := tr.Segment(23); ok {
		t.Fatal("incomplete segment served")
	}
}

func TestDiscontinuityStartsNewRun(t *testing.T) {
	tr := New(48000, nil, 10)
	tr.Publish(part(5))
	tr.Publish(part(6))
	tr.Publish(part(20))
	if first, last, _ := tr.Range(); first != 20 || last != 20 {
		t.Fatalf("range %d..%d", first, last)
	}
	tr.Reset()
	if _, _, ok := tr.Range(); ok {
		t.Fatal("reset track not empty")
	}
}

func TestWait(t *testing.T) {
	tr := New(48000, nil, 10)
	go func() {
		time.Sleep(20 * time.Millisecond)
		tr.Publish(part(1))
		tr.Publish(part(2))
	}()
	if !tr.Wait(context.Background(), time.Second, func(_, l int64, ok bool) bool { return ok && l >= 2 }) {
		t.Fatal("wait did not see part 2")
	}
	if tr.Wait(context.Background(), 20*time.Millisecond, func(_, l int64, ok bool) bool { return l >= 3 }) {
		t.Fatal("wait returned true on timeout")
	}
	go func() { time.Sleep(10 * time.Millisecond); tr.Close() }()
	if tr.Wait(context.Background(), time.Second, func(_, l int64, ok bool) bool { return l >= 3 }) {
		t.Fatal("wait returned true on close")
	}
	tr.Publish(part(3))
	if _, _, ok := tr.Range(); ok {
		t.Fatal("closed track accepted a part")
	}
}
