package lease

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRedisLease(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	ctx := context.Background()
	a := NewRedis(rdb, "ingest-a", "http://a:8090")
	b := NewRedis(rdb, "ingest-b", "http://b:8090")

	if ok, err := a.Acquire(ctx, "f1"); !ok || err != nil {
		t.Fatalf("a acquire: %v %v", ok, err)
	}
	if ok, _ := a.Acquire(ctx, "f1"); !ok {
		t.Fatal("re-acquire by the owner must succeed")
	}
	if ok, _ := b.Acquire(ctx, "f1"); ok {
		t.Fatal("b acquired a held lease")
	}
	if ok, _ := b.Renew(ctx, "f1"); ok {
		t.Fatal("b renewed a lease it does not hold")
	}
	if err := b.Release(ctx, "f1"); err != nil || !mr.Exists(Key("f1")) {
		t.Fatal("b released a lease it does not hold")
	}
	v, ok, err := b.Owner(ctx, "f1")
	if err != nil || !ok || v != (Value{Instance: "ingest-a", LiveURL: "http://a:8090"}) {
		t.Fatalf("owner = %+v %v %v", v, ok, err)
	}
	raw, _ := mr.Get(Key("f1"))
	var decoded Value
	if json.Unmarshal([]byte(raw), &decoded) != nil || decoded.Instance != "ingest-a" {
		t.Fatalf("stored value %q is not the contract JSON", raw)
	}
	if ttl := mr.TTL(Key("f1")); ttl <= 0 || ttl > TTL {
		t.Fatalf("ttl = %v", ttl)
	}

	// Expiry hands the feed over.
	mr.FastForward(TTL + time.Second)
	if ok, _ := a.Renew(ctx, "f1"); ok {
		t.Fatal("renewed an expired lease")
	}
	if ok, _ := b.Acquire(ctx, "f1"); !ok {
		t.Fatal("b could not take an expired lease")
	}
	if err := b.Release(ctx, "f1"); err != nil || mr.Exists(Key("f1")) {
		t.Fatal("owner release failed")
	}
	if _, ok, _ := a.Owner(ctx, "f1"); ok {
		t.Fatal("owner after release")
	}
}

func TestMemLease(t *testing.T) {
	m := NewMem()
	now := time.Unix(1000, 0)
	m.now = func() time.Time { return now }
	ctx := context.Background()
	a, b := m.For("a", "u"), m.For("b", "u")
	if ok, _ := a.Acquire(ctx, "f"); !ok {
		t.Fatal("acquire")
	}
	if ok, _ := b.Acquire(ctx, "f"); ok {
		t.Fatal("double acquire")
	}
	now = now.Add(TTL + time.Second)
	if ok, _ := b.Acquire(ctx, "f"); !ok {
		t.Fatal("expired lease not taken over")
	}
}
