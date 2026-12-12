// Package lease gives one ingest instance ownership of a feed (contracts/relay.md §1):
// key lease:ingest:feed:{feed_id}, value {"instance","live_url"}, TTL 10 s renewed every 3 s.
package lease

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	TTL   = 10 * time.Second
	Renew = 3 * time.Second
)

// Key is the Redis key of a feed's lease.
func Key(feedID string) string { return "lease:ingest:feed:" + feedID }

// Value is the lease payload.
type Value struct {
	Instance string `json:"instance"`
	LiveURL  string `json:"live_url"`
}

// Leaser acquires, renews and releases feed leases.
type Leaser interface {
	Acquire(ctx context.Context, feedID string) (bool, error)
	Renew(ctx context.Context, feedID string) (bool, error)
	Release(ctx context.Context, feedID string) error
	Owner(ctx context.Context, feedID string) (Value, bool, error)
}

// value is compared byte-for-byte by the scripts, so it is marshalled once.
func encode(v Value) string { b, _ := json.Marshal(v); return string(b) }

var (
	renewScript   = redis.NewScript(`if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("PEXPIRE", KEYS[1], ARGV[2]) else return 0 end`)
	releaseScript = redis.NewScript(`if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) else return 0 end`)
)

// Redis implements Leaser.
type Redis struct {
	rdb *redis.Client
	val string
}

// NewRedis returns a leaser for this instance.
func NewRedis(rdb *redis.Client, instance, liveURL string) *Redis {
	return &Redis{rdb: rdb, val: encode(Value{Instance: instance, LiveURL: liveURL})}
}

// Acquire takes the lease if free or already ours.
func (l *Redis) Acquire(ctx context.Context, feedID string) (bool, error) {
	ok, err := l.rdb.SetNX(ctx, Key(feedID), l.val, TTL).Result()
	if err != nil || ok {
		return ok, err
	}
	return l.Renew(ctx, feedID)
}

// Renew extends the lease if ours.
func (l *Redis) Renew(ctx context.Context, feedID string) (bool, error) {
	n, err := renewScript.Run(ctx, l.rdb, []string{Key(feedID)}, l.val, TTL.Milliseconds()).Int()
	return n == 1, err
}

// Release deletes the lease if ours.
func (l *Redis) Release(ctx context.Context, feedID string) error {
	return releaseScript.Run(ctx, l.rdb, []string{Key(feedID)}, l.val).Err()
}

// Owner returns the current owner.
func (l *Redis) Owner(ctx context.Context, feedID string) (Value, bool, error) {
	s, err := l.rdb.Get(ctx, Key(feedID)).Result()
	if errors.Is(err, redis.Nil) {
		return Value{}, false, nil
	}
	if err != nil {
		return Value{}, false, err
	}
	var v Value
	return v, true, json.Unmarshal([]byte(s), &v)
}

// Mem is an in-process Leaser shared by instances in tests.
type Mem struct {
	mu     sync.Mutex
	owners map[string]memEntry
	now    func() time.Time
}

type memEntry struct {
	v   Value
	exp time.Time
}

// NewMem returns an empty lease table.
func NewMem() *Mem { return &Mem{owners: map[string]memEntry{}, now: time.Now} }

// For returns a Leaser for one instance.
func (m *Mem) For(instance, liveURL string) Leaser {
	return &memLeaser{m: m, v: Value{Instance: instance, LiveURL: liveURL}}
}

type memLeaser struct {
	m *Mem
	v Value
}

func (l *memLeaser) Acquire(_ context.Context, feedID string) (bool, error) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	e, ok := l.m.owners[feedID]
	if ok && e.exp.After(l.m.now()) && e.v != l.v {
		return false, nil
	}
	l.m.owners[feedID] = memEntry{v: l.v, exp: l.m.now().Add(TTL)}
	return true, nil
}

func (l *memLeaser) Renew(_ context.Context, feedID string) (bool, error) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	e, ok := l.m.owners[feedID]
	if !ok || e.v != l.v || !e.exp.After(l.m.now()) {
		return false, nil
	}
	l.m.owners[feedID] = memEntry{v: l.v, exp: l.m.now().Add(TTL)}
	return true, nil
}

func (l *memLeaser) Release(_ context.Context, feedID string) error {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	if e, ok := l.m.owners[feedID]; ok && e.v == l.v {
		delete(l.m.owners, feedID)
	}
	return nil
}

func (l *memLeaser) Owner(_ context.Context, feedID string) (Value, bool, error) {
	l.m.mu.Lock()
	defer l.m.mu.Unlock()
	e, ok := l.m.owners[feedID]
	if !ok || !e.exp.After(l.m.now()) {
		return Value{}, false, nil
	}
	return e.v, true, nil
}
