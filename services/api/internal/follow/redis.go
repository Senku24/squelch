package follow

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

// Redis keys.
const (
	keyLeader = "follow:leader"
	keyActive = "follow:active" // ZSET icao24 -> last seen (unix s)
	keyState  = "follow:state:" // + icao24 -> FollowState JSON
	keyFree   = "follow:free:"  // + user:icao24 -> first follow (unix ms)
	stateTTL  = 15 * time.Minute
)

// Leader is a Redis lease: one API replica runs the AutoSwitch engine at a time.
type Leader struct {
	rdb   *redis.Client
	id    string
	ttl   time.Duration
	mu    sync.Mutex
	held  bool
	until time.Time
}

// NewLeader returns a lease contender identified by replicaID.
func NewLeader(rdb *redis.Client, replicaID string) *Leader {
	return &Leader{rdb: rdb, id: replicaID, ttl: 15 * time.Second}
}

var renewScript = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('PEXPIRE', KEYS[1], ARGV[2]) else return 0 end`)
var releaseScript = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) else return 0 end`)

// IsLeader reports whether the lease is held and not past its local expiry.
func (l *Leader) IsLeader() bool {
	if l == nil {
		return true // no Redis: single replica
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held && time.Now().Before(l.until)
}

// Run acquires and renews the lease every ttl/3 until ctx ends, then releases it.
func (l *Leader) Run(ctx context.Context) {
	t := time.NewTicker(l.ttl / 3)
	defer t.Stop()
	for {
		l.tryOnce(ctx)
		select {
		case <-ctx.Done():
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = releaseScript.Run(c, l.rdb, []string{keyLeader}, l.id).Err()
			cancel()
			return
		case <-t.C:
		}
	}
}

func (l *Leader) tryOnce(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	start := time.Now()
	ok, err := l.rdb.SetNX(c, keyLeader, l.id, l.ttl).Result()
	if err == nil && !ok {
		var n int64
		n, err = renewScript.Run(c, l.rdb, []string{keyLeader}, l.id, l.ttl.Milliseconds()).Int64()
		ok = n == 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = err == nil && ok
	if l.held {
		l.until = start.Add(l.ttl - time.Second)
		mLeader.Set(1)
	} else {
		mLeader.Set(0)
	}
}

// ActiveSet records which aircraft somebody follows (any replica) so the leader evaluates them.
type ActiveSet interface {
	Touch(ctx context.Context, icao24 ...string) error
	List(ctx context.Context, since time.Time) ([]string, error)
}

// RedisActive is the shared active set.
type RedisActive struct{ RDB *redis.Client }

// Touch marks aircraft as followed now.
func (a RedisActive) Touch(ctx context.Context, icaos ...string) error {
	if len(icaos) == 0 {
		return nil
	}
	now := float64(time.Now().Unix())
	zs := make([]redis.Z, 0, len(icaos))
	for _, i := range icaos {
		zs = append(zs, redis.Z{Score: now, Member: i})
	}
	return a.RDB.ZAdd(ctx, keyActive, zs...).Err()
}

// List returns aircraft touched since `since` and trims older ones.
func (a RedisActive) List(ctx context.Context, since time.Time) ([]string, error) {
	_ = a.RDB.ZRemRangeByScore(ctx, keyActive, "-inf", "("+strconv.FormatInt(since.Unix(), 10)).Err()
	return a.RDB.ZRangeByScore(ctx, keyActive, &redis.ZRangeBy{Min: strconv.FormatInt(since.Unix(), 10), Max: "+inf"}).Result()
}

// MemoryActive is a single-replica active set (tests, no Redis).
type MemoryActive struct {
	mu sync.Mutex
	m  map[string]time.Time
}

// Touch marks aircraft as followed now.
func (a *MemoryActive) Touch(_ context.Context, icaos ...string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.m == nil {
		a.m = map[string]time.Time{}
	}
	for _, i := range icaos {
		a.m[i] = time.Now()
	}
	return nil
}

// List returns aircraft touched since `since`.
func (a *MemoryActive) List(_ context.Context, since time.Time) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for k, t := range a.m {
		if t.Before(since) {
			delete(a.m, k)
			continue
		}
		out = append(out, k)
	}
	return out, nil
}

// States stores the latest FollowState per aircraft so any replica can answer REST and the
// initial WebSocket follow message.
type States interface {
	Put(ctx context.Context, s contracts.FollowState) error
	Get(ctx context.Context, icao24 string) (*contracts.FollowState, error)
}

// RedisStates keeps states in Redis with a TTL.
type RedisStates struct{ RDB *redis.Client }

// Put stores a state.
func (r RedisStates) Put(ctx context.Context, s contracts.FollowState) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return r.RDB.Set(ctx, keyState+s.Icao24, b, stateTTL).Err()
}

// Get loads a state (nil when unknown).
func (r RedisStates) Get(ctx context.Context, icao string) (*contracts.FollowState, error) {
	b, err := r.RDB.Get(ctx, keyState+icao).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s contracts.FollowState
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// MemoryStates is a single-replica state store.
type MemoryStates struct {
	mu sync.Mutex
	m  map[string]contracts.FollowState
}

// Put stores a state.
func (m *MemoryStates) Put(_ context.Context, s contracts.FollowState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]contracts.FollowState{}
	}
	m.m[s.Icao24] = s
	return nil
}

// Get loads a state.
func (m *MemoryStates) Get(_ context.Context, icao string) (*contracts.FollowState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.m[icao]; ok {
		return &s, nil
	}
	return nil, nil
}

// FreeGate meters the free tier's follow allowance (docs/BUSINESS_LOGIC.md §5: Follow can
// start, paywall after follow_free_seconds). The first follow of an aircraft starts the clock
// for 24 h, shared by REST and every WebSocket connection of the user.
type FreeGate struct {
	RDB *redis.Client
	For time.Duration // 120 s
	Now func() time.Time
}

// Remaining returns how much free follow time is left for (user, aircraft); zero when used up.
func (g FreeGate) Remaining(ctx context.Context, userID, icao string) (time.Duration, error) {
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}
	key := keyFree + userID + ":" + icao
	t := now()
	if err := g.RDB.SetNX(ctx, key, t.UnixMilli(), 24*time.Hour).Err(); err != nil {
		return 0, err
	}
	ms, err := g.RDB.Get(ctx, key).Int64()
	if err != nil {
		return 0, err
	}
	left := g.For - t.Sub(time.UnixMilli(ms))
	return max(0, left), nil
}
