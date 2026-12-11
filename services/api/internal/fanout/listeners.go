package fanout

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisListeners aggregates per-replica feed listener counts (WebSocket feed subscriptions)
// so feed_status.listeners is the fleet total. Each replica writes its own hash with a TTL;
// a dead replica's counts expire on their own.
type RedisListeners struct {
	RDB     *redis.Client
	Replica string
	TTL     time.Duration // 30 s
}

const listenersReplicas = "listeners:replicas"

func (l RedisListeners) ttl() time.Duration {
	if l.TTL <= 0 {
		return 30 * time.Second
	}
	return l.TTL
}

// Report replaces this replica's counts.
func (l RedisListeners) Report(ctx context.Context, counts map[string]int) error {
	key := "listeners:" + l.Replica
	now := time.Now()
	p := l.RDB.TxPipeline()
	p.Del(ctx, key)
	if len(counts) > 0 {
		vals := make([]any, 0, 2*len(counts))
		for f, n := range counts {
			vals = append(vals, f, n)
		}
		p.HSet(ctx, key, vals...)
		p.Expire(ctx, key, l.ttl())
	}
	p.ZAdd(ctx, listenersReplicas, redis.Z{Score: float64(now.UnixMilli()), Member: l.Replica})
	p.ZRemRangeByScore(ctx, listenersReplicas, "-inf", strconv.FormatInt(now.Add(-l.ttl()).UnixMilli(), 10))
	_, err := p.Exec(ctx)
	return err
}

// Totals sums the counts of live replicas for feeds.
func (l RedisListeners) Totals(ctx context.Context, feeds []string) (map[string]int, error) {
	out := make(map[string]int, len(feeds))
	if len(feeds) == 0 {
		return out, nil
	}
	min := strconv.FormatInt(time.Now().Add(-l.ttl()).UnixMilli(), 10)
	reps, err := l.RDB.ZRangeByScore(ctx, listenersReplicas, &redis.ZRangeBy{Min: min, Max: "+inf"}).Result()
	if err != nil {
		return nil, err
	}
	p := l.RDB.Pipeline()
	cmds := make([]*redis.SliceCmd, 0, len(reps))
	for _, r := range reps {
		cmds = append(cmds, p.HMGet(ctx, "listeners:"+r, feeds...))
	}
	if _, err := p.Exec(ctx); err != nil && err != redis.Nil {
		return nil, err
	}
	for _, c := range cmds {
		vals, _ := c.Result()
		for i, v := range vals {
			if s, ok := v.(string); ok {
				if n, err := strconv.Atoi(s); err == nil && i < len(feeds) {
					out[feeds[i]] += n
				}
			}
		}
	}
	return out, nil
}
