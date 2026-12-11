package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ---- clips (WP9)

// ErrConflict means a unique value (e.g. a share slug) is taken, or a conditional transition lost.
var ErrConflict = errors.New("store: unique conflict")

// Clip is a clip row with its feed label.
type Clip struct {
	ID, UserID, FeedID, FeedLabel, Slug string
	From, To                            time.Time
	AudioURI, VideoURI                  *string
	Status                              string // pending | rendering | ready | failed
	WithVideo                           bool
	IdempotencyKey, RequestHash         *string
	Attempts                            int
	Error                               *string
	ExpiresAt, CreatedAt                time.Time
}

const clipCols = `c.id::text, c.user_id::text, c.feed_id::text, f.label, c.share_slug, c.from_ts, c.to_ts, c.audio_uri, c.video_uri,
	c.status, c.with_video, c.idempotency_key, c.request_hash, c.attempts, c.error, c.expires_at, c.created_at`

func scanClip(row pgx.Row) (Clip, error) {
	var c Clip
	err := row.Scan(&c.ID, &c.UserID, &c.FeedID, &c.FeedLabel, &c.Slug, &c.From, &c.To, &c.AudioURI, &c.VideoURI,
		&c.Status, &c.WithVideo, &c.IdempotencyKey, &c.RequestHash, &c.Attempts, &c.Error, &c.ExpiresAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// NewClip is a clip to create.
type NewClip struct {
	ID, UserID, FeedID, Slug string
	From, To                 time.Time
	WithVideo                bool
	IdempotencyKey           string
	RequestHash              string
	ExpiresAt                time.Time
}

// CreateClip inserts a pending clip. When the user already has a clip with this
// Idempotency-Key it returns that clip and created=false (the caller compares RequestHash).
// ErrConflict when the slug is taken (retry with another).
func (p *PG) CreateClip(ctx context.Context, n NewClip) (Clip, bool, error) {
	var id string
	err := p.Pool.QueryRow(ctx, `
		INSERT INTO clip (id, user_id, feed_id, from_ts, to_ts, share_slug, idempotency_key, request_hash, with_video, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (user_id, idempotency_key) DO NOTHING
		RETURNING id::text`, n.ID, n.UserID, n.FeedID, n.From, n.To, n.Slug, n.IdempotencyKey, n.RequestHash, n.WithVideo, n.ExpiresAt).Scan(&id)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		c, err := p.ClipByUserKey(ctx, n.UserID, n.IdempotencyKey)
		return c, false, err
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return Clip{}, false, ErrConflict
	case err != nil:
		return Clip{}, false, err
	}
	c, err := p.ClipByID(ctx, id)
	return c, true, err
}

// ClipByID loads a clip.
func (p *PG) ClipByID(ctx context.Context, id string) (Clip, error) {
	return scanClip(p.Pool.QueryRow(ctx, `SELECT `+clipCols+` FROM clip c JOIN feed f ON f.id = c.feed_id WHERE c.id = $1`, id))
}

// ClipByUserKey loads the user's clip created with an Idempotency-Key.
func (p *PG) ClipByUserKey(ctx context.Context, userID, key string) (Clip, error) {
	return scanClip(p.Pool.QueryRow(ctx, `SELECT `+clipCols+` FROM clip c JOIN feed f ON f.id = c.feed_id
		WHERE c.user_id = $1 AND c.idempotency_key = $2`, userID, key))
}

// ClipBySlug loads a clip by its public share slug (expired clips are not found).
func (p *PG) ClipBySlug(ctx context.Context, slug string) (Clip, error) {
	return scanClip(p.Pool.QueryRow(ctx, `SELECT `+clipCols+` FROM clip c JOIN feed f ON f.id = c.feed_id
		WHERE c.share_slug = $1 AND c.expires_at > now()`, slug))
}

// ClipsCreatedSince counts the user's clips created since t (daily cap).
func (p *PG) ClipsCreatedSince(ctx context.Context, userID string, t time.Time) (int, error) {
	var n int
	err := p.Pool.QueryRow(ctx, `SELECT count(*) FROM clip WHERE user_id = $1 AND created_at >= $2`, userID, t).Scan(&n)
	return n, err
}

// ClaimClip leases the oldest renderable clip for lease (pending and not backing off, or a
// rendering lease that expired because a worker died). Replicas never claim the same clip
// (SKIP LOCKED). ErrNotFound when the queue is empty.
func (p *PG) ClaimClip(ctx context.Context, lease time.Duration) (Clip, error) {
	var id string
	err := p.Pool.QueryRow(ctx, `
		UPDATE clip SET status = 'rendering', attempts = attempts + 1, locked_until = now() + make_interval(secs => $1)
		WHERE id = (
			SELECT id FROM clip
			WHERE ((status = 'pending' AND (locked_until IS NULL OR locked_until <= now()))
			    OR (status = 'rendering' AND locked_until < now()))
			  AND expires_at > now()
			ORDER BY created_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1)
		RETURNING id::text`, lease.Seconds()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Clip{}, ErrNotFound
	}
	if err != nil {
		return Clip{}, err
	}
	return p.ClipByID(ctx, id)
}

// FinishClip marks a rendered clip ready.
func (p *PG) FinishClip(ctx context.Context, id, audioURI string, videoURI *string) error {
	_, err := p.Pool.Exec(ctx, `UPDATE clip SET status = 'ready', audio_uri = $2, video_uri = $3, rendered_at = now(),
		locked_until = NULL, error = NULL WHERE id = $1`, id, audioURI, videoURI)
	return err
}

// FailClip records a render failure: final marks the clip failed, otherwise it returns to the
// queue after retryAfter.
func (p *PG) FailClip(ctx context.Context, id, msg string, final bool, retryAfter time.Duration) error {
	status := "pending"
	if final {
		status = "failed"
	}
	if len(msg) > 500 {
		msg = msg[:500]
	}
	_, err := p.Pool.Exec(ctx, `UPDATE clip SET status = $2, error = $3, locked_until = now() + make_interval(secs => $4) WHERE id = $1`,
		id, status, msg, retryAfter.Seconds())
	return err
}
