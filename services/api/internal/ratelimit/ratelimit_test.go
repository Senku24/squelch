package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestFixedWindow(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	now := time.Unix(1_800_000_010, 0)
	l := New(rdb, time.Minute)
	l.now = func() time.Time { return now }
	ctx := context.Background()
	for i := range 3 {
		if ok, _, err := l.Allow(ctx, "u:1", 3); !ok || err != nil {
			t.Fatalf("request %d refused: %v", i+1, err)
		}
	}
	ok, retry, _ := l.Allow(ctx, "u:1", 3)
	if ok || retry <= 0 || retry > time.Minute {
		t.Fatalf("4th: ok=%v retry=%v", ok, retry)
	}
	if ok, _, _ := l.Allow(ctx, "u:2", 3); !ok {
		t.Fatal("keys must be independent")
	}
	now = now.Add(time.Minute)
	if ok, _, _ := l.Allow(ctx, "u:1", 3); !ok {
		t.Fatal("next window must reset")
	}
	mr.Close()
	if ok, _, err := l.Allow(ctx, "u:1", 3); !ok || err == nil {
		t.Fatal("redis down: allow and report the error")
	}
}
