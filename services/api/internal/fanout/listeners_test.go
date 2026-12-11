package fanout

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRedisListeners(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()
	a := RedisListeners{RDB: rdb, Replica: "a"}
	b := RedisListeners{RDB: rdb, Replica: "b"}
	if err := a.Report(ctx, map[string]int{"f1": 2, "f2": 1}); err != nil {
		t.Fatal(err)
	}
	if err := b.Report(ctx, map[string]int{"f1": 3}); err != nil {
		t.Fatal(err)
	}
	got, err := a.Totals(ctx, []string{"f1", "f2", "f3"})
	if err != nil {
		t.Fatal(err)
	}
	if got["f1"] != 5 || got["f2"] != 1 || got["f3"] != 0 {
		t.Fatalf("totals %v", got)
	}
	_ = b.Report(ctx, map[string]int{})
	got, _ = a.Totals(ctx, []string{"f1"})
	if got["f1"] != 2 {
		t.Fatalf("after b dropped: %v", got)
	}
}
