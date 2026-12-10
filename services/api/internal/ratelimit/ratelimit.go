// Package ratelimit is a Redis fixed-window limiter shared by all API replicas.
package ratelimit

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Limiter counts requests per key per window.
type Limiter struct {
	rdb    *redis.Client
	window time.Duration
	now    func() time.Time
}

// New returns a limiter with the given window (one minute in production).
func New(rdb *redis.Client, window time.Duration) *Limiter {
	return &Limiter{rdb: rdb, window: window, now: time.Now}
}

var incr = redis.NewScript(`
local n = redis.call("INCR", KEYS[1])
if n == 1 then redis.call("PEXPIRE", KEYS[1], ARGV[1]) end
return n`)

// Allow counts one request for key and reports whether it is within limit. When Redis fails
// the request is allowed (rate limiting must not take the API down) and err is returned.
func (l *Limiter) Allow(ctx context.Context, key string, limit int) (ok bool, retryAfter time.Duration, err error) {
	now := l.now()
	slot := now.UnixMilli() / l.window.Milliseconds()
	k := "rl:" + key + ":" + strconv.FormatInt(slot, 10)
	n, err := incr.Run(ctx, l.rdb, []string{k}, l.window.Milliseconds()).Int()
	if err != nil {
		return true, 0, err
	}
	if n > limit {
		next := time.UnixMilli((slot + 1) * l.window.Milliseconds())
		return false, next.Sub(now), nil
	}
	return true, 0, nil
}
