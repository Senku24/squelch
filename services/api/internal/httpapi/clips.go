package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
	"github.com/squelch/squelch/services/api/internal/telemetry"
)

// MaxClip is the longest clip (clip table CHECK).
const MaxClip = 5 * time.Minute

var (
	idemKeyRe = regexp.MustCompile(`^[\x21-\x7e]{1,64}$`) // printable ASCII, no spaces
	slugRe    = regexp.MustCompile(`^[a-z2-7]{10,32}$`)
	slugEnc   = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// newSlug is 10 base32 characters (50 random bits): unguessable share links.
func newSlug() string {
	b := make([]byte, 7)
	_, _ = rand.Read(b)
	return strings.ToLower(slugEnc.EncodeToString(b))[:10]
}

// clipRequestHash identifies a clip request body for Idempotency-Key reuse checks.
func clipRequestHash(feedID string, from, to time.Time, withVideo bool) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%s|%t", feedID, from.UTC().Format(time.RFC3339Nano), to.UTC().Format(time.RFC3339Nano), withVideo))
	return hex.EncodeToString(h[:])
}

const upgradeClipVideo = "Premium downloads clips as audio and captioned video."

// PostClips creates a shareable clip of a live feed's recent audio (max 5 minutes) and queues
// the render. Idempotency-Key is required: the same key and body return the same clip; the
// same key with a different body is 422 conflict. Share links are for everyone; the captioned
// video (download) is premium. The window follows the caller's replay window, and free clips
// never run past the 60 s delay.
func (s *Server) PostClips(w http.ResponseWriter, r *http.Request, params contracts.PostClipsParams) {
	key := params.IdempotencyKey
	if !idemKeyRe.MatchString(key) {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "Idempotency-Key must be 1-64 printable characters")
		return
	}
	var body contracts.PostClipsJSONBody
	if err := decode(r, &body); err != nil || body.FeedId == uuid.Nil || body.From.IsZero() || body.To.IsZero() {
		problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "feed_id, from and to are required")
		return
	}
	withVideo := body.WithVideo != nil && *body.WithVideo
	from, to := body.From.UTC(), body.To.UTC()
	if !to.After(from) || to.Sub(from) > MaxClip {
		problem.Write(w, http.StatusUnprocessableEntity, problem.InvalidRequest, "a clip is 1 second to 5 minutes long")
		return
	}
	f, ok := s.liveFeed(w, r, body.FeedId.String())
	if !ok {
		return
	}
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	hash := clipRequestHash(f.ID, from, to, withVideo)

	// Same key, same body: the stored clip, whatever has changed since (tier, time).
	if c, err := s.d.Store.ClipByUserKey(ctx, userID, key); err == nil {
		s.replayClip(w, r, c, hash)
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		s.internalError(w, r, err)
		return
	}

	now := s.d.Now()
	tier, err := s.d.Store.TierFor(ctx, userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if from.Before(now.Add(-ReplayWindow(tier))) {
		telemetry.ClipsRequested.WithLabelValues("tier_window").Inc()
		problem.New(http.StatusPaymentRequired, problem.TierWindow, "this clip is older than your plan keeps").WithUpgrade(WindowUpgrade(tier)).Write(w)
		return
	}
	if withVideo && !tier.Premium {
		telemetry.ClipsRequested.WithLabelValues("upgrade_required").Inc()
		problem.New(http.StatusPaymentRequired, problem.UpgradeRequired, "captioned video is a premium download").WithUpgrade(upgradeClipVideo).Write(w)
		return
	}
	limit, ttl := s.d.Clips.DailyLimitFree, s.d.Clips.TTLFree
	if tier.Premium {
		limit, ttl = s.d.Clips.DailyLimitPremium, s.d.Clips.TTLPremium
	}
	if lim := now.Add(-FreeDelaySeconds * time.Second); !tier.Premium && to.After(lim) {
		problem.Write(w, http.StatusUnprocessableEntity, problem.InvalidRequest, "free clips end at least 60 seconds ago (the free delay)")
		return
	}
	if to.After(now) {
		problem.Write(w, http.StatusUnprocessableEntity, problem.InvalidRequest, "a clip cannot end in the future")
		return
	}
	day := now.UTC().Truncate(24 * time.Hour)
	if n, err := s.d.Store.ClipsCreatedSince(ctx, userID, day); err != nil {
		s.internalError(w, r, err)
		return
	} else if n >= limit {
		telemetry.ClipsRequested.WithLabelValues("daily_cap").Inc()
		problem.New(http.StatusTooManyRequests, problem.RateLimited, fmt.Sprintf("%d clips a day; more tomorrow", limit)).
			WithRetryAfter(day.Add(24 * time.Hour).Sub(now)).Write(w)
		return
	}

	// Idempotency-Key in Redis for 24 h (docs/BACKEND.md §6). The clip row's unique
	// (user_id, idempotency_key) is the source of truth; Redis rejects reuse with a different
	// body fast and without touching the database.
	rkey := ""
	if s.d.Redis != nil {
		kh := sha256.Sum256([]byte(key))
		rkey = "idem:clips:" + userID + ":" + hex.EncodeToString(kh[:16])
		set, err := s.d.Redis.SetNX(ctx, rkey, hash, s.d.Clips.IdempotencyTTL).Result()
		switch {
		case err != nil:
			s.d.Log.Warn("idempotency store unavailable; database only", "component", "clips", "err", err)
			rkey = ""
		case !set:
			prev, err := s.d.Redis.Get(ctx, rkey).Result()
			if err == nil && prev != hash {
				telemetry.ClipsRequested.WithLabelValues("key_reused").Inc()
				problem.Write(w, http.StatusUnprocessableEntity, problem.Conflict, "Idempotency-Key was used for a different clip")
				return
			}
			if err != nil && !errors.Is(err, redis.Nil) {
				s.d.Log.Warn("idempotency lookup failed", "component", "clips", "err", err)
			}
			rkey = "" // another request owns the key; never delete it on our failure
		}
	}
	var c store.Clip
	var created bool
	for range 3 {
		c, created, err = s.d.Store.CreateClip(ctx, store.NewClip{
			ID: uuid.Must(uuid.NewV7()).String(), UserID: userID, FeedID: f.ID, Slug: newSlug(), From: from, To: to,
			WithVideo: withVideo, IdempotencyKey: key, RequestHash: hash, ExpiresAt: now.Add(ttl),
		})
		if !errors.Is(err, store.ErrConflict) {
			break
		}
	}
	if err != nil {
		if rkey != "" {
			_ = s.d.Redis.Del(context.WithoutCancel(ctx), rkey).Err()
		}
		s.internalError(w, r, err)
		return
	}
	if !created { // a concurrent request with the same key won the insert
		s.replayClip(w, r, c, hash)
		return
	}
	telemetry.ClipsRequested.WithLabelValues("created").Inc()
	s.d.Log.Info("clip queued", "component", "clips", "clip_id", c.ID, "feed_id", f.ID, "with_video", withVideo,
		"duration_s", to.Sub(from).Seconds())
	writeJSON(w, http.StatusCreated, s.toClip(ctx, c))
}

// replayClip answers a repeated Idempotency-Key: the same clip for the same body, 422 for a
// different one.
func (s *Server) replayClip(w http.ResponseWriter, r *http.Request, c store.Clip, hash string) {
	if c.RequestHash != nil && *c.RequestHash != hash {
		telemetry.ClipsRequested.WithLabelValues("key_reused").Inc()
		problem.Write(w, http.StatusUnprocessableEntity, problem.Conflict, "Idempotency-Key was used for a different clip")
		return
	}
	telemetry.ClipsRequested.WithLabelValues("replayed").Inc()
	writeJSON(w, http.StatusCreated, s.toClip(r.Context(), c))
}

// GetClipsSlug returns a clip for its share page (public). Expired clips are not found.
func (s *Server) GetClipsSlug(w http.ResponseWriter, r *http.Request, slug string) {
	if !slugRe.MatchString(slug) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such clip")
		return
	}
	c, err := s.d.Store.ClipBySlug(r.Context(), slug)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such clip")
	case err != nil:
		s.internalError(w, r, err)
	default:
		writeJSON(w, http.StatusOK, s.toClip(r.Context(), c))
	}
}

func (s *Server) toClip(ctx context.Context, c store.Clip) contracts.Clip {
	id, fid := uuid.MustParse(c.ID), uuid.MustParse(c.FeedID)
	out := contracts.Clip{
		Id: &id, ShareSlug: ptr(c.Slug), ShareUrl: ptr(strings.TrimRight(s.d.Clips.ShareBaseURL, "/") + "/c/" + url.PathEscape(c.Slug)),
		ExpiresAt: ptr(c.ExpiresAt.UTC()), Status: ptr(contracts.ClipStatus(c.Status)), FeedId: &fid, FeedLabel: ptr(c.FeedLabel),
		From: ptr(c.From.UTC()), To: ptr(c.To.UTC()), WithVideo: ptr(c.WithVideo),
	}
	if c.Status != "ready" {
		return out
	}
	ttl := min(s.d.Clips.URLTTL, time.Until(c.ExpiresAt))
	if c.AudioURI != nil {
		if u := s.presign(ctx, *c.AudioURI, ttl); u != "" {
			out.AudioUrl = &u
			telemetry.ClipURLs.WithLabelValues("audio").Inc()
		}
	}
	if c.VideoURI != nil {
		if u := s.presign(ctx, *c.VideoURI, ttl); u != "" {
			out.VideoUrl = &u
			telemetry.ClipURLs.WithLabelValues("video").Inc()
		}
	}
	return out
}

// presign signs s3://bucket/key for GET with ttl (empty when it cannot).
func (s *Server) presign(ctx context.Context, uri string, ttl time.Duration) string {
	if s.d.S3 == nil || ttl <= 0 {
		return ""
	}
	rest, ok := strings.CutPrefix(uri, "s3://")
	if !ok {
		return ""
	}
	bucket, key, ok := strings.Cut(rest, "/")
	if !ok || bucket != s.d.S3Bucket {
		return ""
	}
	u, err := s.d.S3.PresignedGetObject(ctx, bucket, key, ttl, url.Values{})
	if err != nil {
		s.d.Log.Warn("presign failed", "err", err)
		return ""
	}
	return u.String()
}
