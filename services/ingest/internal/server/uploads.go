package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// UploadTTL is how long a backfill put_url stays valid (contract: presigned, 15 min).
const UploadTTL = 15 * time.Minute

// Upload is a requested backfill range. Any instance can receive the PUT, so the registry is
// shared (Redis).
type Upload struct {
	ID            string `json:"id"`
	ReceiverID    string `json:"receiver_id"`
	FeedID        string `json:"feed_id"`
	FromMs        int64  `json:"from_ms"`
	ToMs          int64  `json:"to_ms"`
	ClockOffsetMs int64  `json:"clock_offset_ms"`
	Uploaded      bool   `json:"uploaded"`
	Bytes         int64  `json:"bytes"`
	SHA256        string `json:"sha256"`
	Frames        int    `json:"frames"`
}

// Uploads stores Upload records.
type Uploads interface {
	Put(ctx context.Context, u Upload) error
	Get(ctx context.Context, id string) (Upload, bool, error)
}

// RedisUploads keeps uploads at ingest:upload:{id} with UploadTTL.
type RedisUploads struct{ RDB *redis.Client }

func (r RedisUploads) Put(ctx context.Context, u Upload) error {
	b, _ := json.Marshal(u)
	return r.RDB.Set(ctx, "ingest:upload:"+u.ID, b, UploadTTL+5*time.Minute).Err()
}

func (r RedisUploads) Get(ctx context.Context, id string) (Upload, bool, error) {
	b, err := r.RDB.Get(ctx, "ingest:upload:"+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return Upload{}, false, nil
	}
	if err != nil {
		return Upload{}, false, err
	}
	var u Upload
	return u, true, json.Unmarshal(b, &u)
}

// MemUploads is an in-memory registry (tests, single instance).
type MemUploads struct {
	mu sync.Mutex
	m  map[string]Upload
}

func (m *MemUploads) Put(_ context.Context, u Upload) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.m == nil {
		m.m = map[string]Upload{}
	}
	m.m[u.ID] = u
	return nil
}

func (m *MemUploads) Get(_ context.Context, id string) (Upload, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.m[id]
	return u, ok, nil
}

// uploadSig signs an upload id and expiry.
func uploadSig(secret []byte, id string, exp int64) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(id + "|" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(m.Sum(nil))[:32]
}
