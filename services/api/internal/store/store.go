// Package store holds the API's Postgres queries.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound     = errors.New("store: not found")
	ErrLocked       = errors.New("store: home feed changed too recently")
	ErrTokenReused  = errors.New("store: refresh token reused")
	ErrTokenInvalid = errors.New("store: refresh token invalid or expired")
)

// PG is the Postgres store.
type PG struct{ Pool *pgxpool.Pool }

// Open connects and pings.
func Open(ctx context.Context, url string) (*PG, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &PG{Pool: pool}, nil
}

func (p *PG) Close()                         { p.Pool.Close() }
func (p *PG) Ping(ctx context.Context) error { return p.Pool.Ping(ctx) }

// ---- users

// User is an app_user row.
type User struct {
	ID                string
	Market            string
	HomeFeedID        *string
	HomeFeedChangedAt *time.Time
}

const userCols = `id::text, market::text, home_feed_id::text, home_feed_changed_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Market, &u.HomeFeedID, &u.HomeFeedChangedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// DeviceUser returns the user for a device, creating it on first contact, and records the
// market resolved for this session.
func (p *PG) DeviceUser(ctx context.Context, deviceID, market string) (User, error) {
	return scanUser(p.Pool.QueryRow(ctx, `
		INSERT INTO app_user (id, device_id, market) VALUES ($1, $2, $3)
		ON CONFLICT (device_id) DO UPDATE SET market = EXCLUDED.market
		RETURNING `+userCols, uuid.Must(uuid.NewV7()).String(), deviceID, market))
}

// AccountUser signs a device in: the user that already owns the account wins (sign-in on a
// new device); otherwise the device's user takes the account.
func (p *PG) AccountUser(ctx context.Context, deviceUser User, subject, email string) (User, error) {
	u, err := scanUser(p.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM app_user WHERE account_sub = $1 AND deleted_at IS NULL`, subject))
	if err == nil || !errors.Is(err, ErrNotFound) {
		return u, err
	}
	var em *string
	if email != "" {
		em = &email
	}
	u, err = scanUser(p.Pool.QueryRow(ctx, `
		UPDATE app_user SET account_sub = $2, email = coalesce($3, email)
		WHERE id = $1 AND account_sub IS NULL
		RETURNING `+userCols, deviceUser.ID, subject, em))
	if errors.Is(err, ErrNotFound) {
		// The device user is linked to another account: keep it (one account per device user).
		return deviceUser, nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // linked concurrently
		return p.AccountUser(ctx, deviceUser, subject, email)
	}
	return u, err
}

// User loads a user.
func (p *PG) User(ctx context.Context, id string) (User, error) {
	return scanUser(p.Pool.QueryRow(ctx, `SELECT `+userCols+` FROM app_user WHERE id = $1 AND deleted_at IS NULL`, id))
}

// SetRevenueCatID records the RevenueCat app user id when it is not the user id.
func (p *PG) SetRevenueCatID(ctx context.Context, userID, rcID string) error {
	if rcID == "" || rcID == userID {
		return nil
	}
	_, err := p.Pool.Exec(ctx, `UPDATE app_user SET revenuecat_app_user_id = $2 WHERE id = $1
		AND revenuecat_app_user_id IS DISTINCT FROM $2
		AND NOT EXISTS (SELECT 1 FROM app_user WHERE revenuecat_app_user_id = $2)`, userID, rcID)
	return err
}

// SetHomeFeed changes the home feed at most once per minInterval (the first choice is free).
func (p *PG) SetHomeFeed(ctx context.Context, userID, feedID string, minInterval time.Duration) error {
	var live bool
	err := p.Pool.QueryRow(ctx, `SELECT legal_status = 'live' FROM feed WHERE id = $1`, feedID).Scan(&live)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	tag, err := p.Pool.Exec(ctx, `
		UPDATE app_user SET home_feed_id = $2, home_feed_changed_at = now()
		WHERE id = $1 AND deleted_at IS NULL
		  AND (home_feed_id IS NULL OR home_feed_id = $2 OR home_feed_changed_at IS NULL
		       OR home_feed_changed_at <= now() - make_interval(secs => $3))`, userID, feedID, minInterval.Seconds())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrLocked
	}
	return nil
}

// ---- tier

// Tier is the caller's entitlement state.
type Tier struct {
	Premium     bool
	Product     string // monthly | annual | flight_pass | student_annual | ""
	ExpiresAt   *time.Time
	TrialEndsAt *time.Time
}

// ActiveEntitlement is the rule for premium (shared with internal/entitlements).
const ActiveEntitlement = `status IN ('trial', 'active', 'grace') AND (expires_at IS NULL OR expires_at > now())`

// TierFor reads the user's best active entitlement (longest replay window first, then expiry).
func (p *PG) TierFor(ctx context.Context, userID string) (Tier, error) {
	var t Tier
	err := p.Pool.QueryRow(ctx, `
		SELECT product, expires_at, trial_ends_at FROM entitlement
		WHERE user_id = $1 AND `+ActiveEntitlement+`
		ORDER BY product IN ('annual', 'student_annual') DESC, expires_at DESC NULLS FIRST
		LIMIT 1`, userID).Scan(&t.Product, &t.ExpiresAt, &t.TrialEndsAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tier{}, nil
	}
	if err != nil {
		return t, err
	}
	t.Premium = true
	if t.TrialEndsAt != nil && !t.TrialEndsAt.After(time.Now()) {
		t.TrialEndsAt = nil
	}
	return t, nil
}

// ---- refresh tokens

func hashToken(raw string) []byte { h := sha256.Sum256([]byte(raw)); return h[:] }

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewRefresh starts a refresh-token family for the user.
func (p *PG) NewRefresh(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	return p.insertRefresh(ctx, p.Pool, userID, uuid.Must(uuid.NewV7()).String(), ttl)
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func (p *PG) insertRefresh(ctx context.Context, q execer, userID, family string, ttl time.Duration) (string, error) {
	raw := newToken()
	_, err := q.Exec(ctx, `INSERT INTO refresh_token (token_hash, user_id, family, expires_at) VALUES ($1, $2, $3, now() + make_interval(secs => $4))`,
		hashToken(raw), userID, family, ttl.Seconds())
	return raw, err
}

// RotateRefresh exchanges a refresh token for a new one in the same family. Presenting a token
// that was already used revokes the family (the token leaked).
func (p *PG) RotateRefresh(ctx context.Context, raw string, ttl time.Duration) (userID, next string, err error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var family string
	var used, revoked, expired bool
	err = tx.QueryRow(ctx, `
		SELECT user_id::text, family::text, used_at IS NOT NULL, revoked_at IS NOT NULL, expires_at <= now()
		FROM refresh_token WHERE token_hash = $1 FOR UPDATE`, hashToken(raw)).Scan(&userID, &family, &used, &revoked, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrTokenInvalid
	}
	if err != nil {
		return "", "", err
	}
	switch {
	case used && !revoked:
		if _, err := tx.Exec(ctx, `UPDATE refresh_token SET revoked_at = now() WHERE family = $1 AND revoked_at IS NULL`, family); err != nil {
			return "", "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", "", err
		}
		return "", "", ErrTokenReused
	case used, revoked, expired:
		return "", "", ErrTokenInvalid
	}
	if _, err := tx.Exec(ctx, `UPDATE refresh_token SET used_at = now() WHERE token_hash = $1`, hashToken(raw)); err != nil {
		return "", "", err
	}
	if next, err = p.insertRefresh(ctx, tx, userID, family, ttl); err != nil {
		return "", "", err
	}
	return userID, next, tx.Commit(ctx)
}

// ---- feeds

// Feed is a feed with its facility, airport and live state.
type Feed struct {
	ID, Label, Kind string
	FrequencyKHz    int
	AirportICAO     *string
	FacilityID      string
	FacilityKind    string
	FacilityIdent   string
	FacilityName    string
	LegalStatus     string
	State           string // live | degraded | offline
	DistanceKm      *float64
}

const feedSelect = `
	SELECT f.id::text, f.label, f.kind::text, f.frequency_khz, fa.airport_icao, fa.id::text, fa.kind::text, fa.ident, fa.name,
	       f.legal_status::text, coalesce(fs.state, 'offline')`

const feedFrom = `
	FROM feed f JOIN facility fa ON fa.id = f.facility_id
	LEFT JOIN feed_status fs ON fs.feed_id = f.id
	LEFT JOIN airport a ON a.icao = fa.airport_icao`

func scanFeed(row pgx.Row, withDistance bool) (Feed, error) {
	var f Feed
	dest := []any{&f.ID, &f.Label, &f.Kind, &f.FrequencyKHz, &f.AirportICAO, &f.FacilityID, &f.FacilityKind, &f.FacilityIdent, &f.FacilityName, &f.LegalStatus, &f.State}
	if withDistance {
		dest = append(dest, &f.DistanceKm)
	}
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

// Feed returns one feed whatever its legal status (callers decide visibility).
func (p *PG) Feed(ctx context.Context, id string) (Feed, error) {
	return scanFeed(p.Pool.QueryRow(ctx, feedSelect+feedFrom+` WHERE f.id = $1`, id), false)
}

// FeedQuery filters ListFeeds. Only legal_status = 'live' feeds are ever listed.
type FeedQuery struct {
	Near      *[2]float64 // lat, lon: order by distance
	Airport   string      // ICAO or IATA
	AirportOf string      // feeds at the same airport as this feed (pinned = home airport)
	Limit     int
}

// ListFeeds lists live feeds.
func (p *PG) ListFeeds(ctx context.Context, q FeedQuery) ([]Feed, error) {
	args := []any{q.Limit}
	where := ` WHERE f.legal_status = 'live'`
	dist := `, NULL::double precision`
	order := ` ORDER BY a.icao NULLS LAST, f.kind, f.frequency_khz`
	if q.Airport != "" {
		args = append(args, q.Airport)
		where += ` AND (a.icao = upper($2) OR a.iata = upper($2))`
	}
	if q.AirportOf != "" {
		args = append(args, q.AirportOf)
		where += ` AND fa.airport_icao = (SELECT fa2.airport_icao FROM feed f2 JOIN facility fa2 ON fa2.id = f2.facility_id WHERE f2.id = $` + itoa(len(args)) + `)`
	}
	if q.Near != nil {
		args = append(args, q.Near[0], q.Near[1])
		la, lo := `$`+itoa(len(args)-1), `$`+itoa(len(args))
		// Haversine on the airport position (feeds without an airport, e.g. centers, sort last).
		dist = `, 6371 * 2 * asin(sqrt(power(sin(radians(a.lat - ` + la + `) / 2), 2) + cos(radians(` + la + `)) * cos(radians(a.lat)) * power(sin(radians(a.lon - ` + lo + `) / 2), 2)))`
		order = ` ORDER BY 12 NULLS LAST, f.kind, f.frequency_khz`
	}
	rows, err := p.Pool.Query(ctx, feedSelect+dist+feedFrom+where+order+` LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Feed
	for rows.Next() {
		f, err := scanFeed(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func itoa(n int) string { return strconv.Itoa(n) }

// ---- replay quota

// UseReplay counts one replay against the user's daily limit atomically (docs/BACKEND.md §6).
// ok is false when the quota is used up; left is what remains after this one.
func (p *PG) UseReplay(ctx context.Context, userID string, day time.Time, limit int) (left int, ok bool, err error) {
	var used int
	err = p.Pool.QueryRow(ctx, `
		INSERT INTO usage_counter (user_id, day, replays_used) VALUES ($1, $2, 1)
		ON CONFLICT (user_id, day) DO UPDATE SET replays_used = usage_counter.replays_used + 1
		WHERE usage_counter.replays_used < $3
		RETURNING replays_used`, userID, day.Format("2006-01-02"), limit).Scan(&used)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return limit - used, true, nil
}

// ---- history

// Word is one transcript word.
type Word struct {
	W    string  `json:"w"`
	T0Ms int     `json:"t0_ms"`
	T1Ms int     `json:"t1_ms"`
	Conf float32 `json:"conf"`
}

// Transmission is a history row with its best transcript and latest attribution.
type Transmission struct {
	ID, FeedID     string
	StartTs        time.Time
	EndTs          *time.Time
	AudioURI       *string
	HasTranscript  bool
	Text           string
	Words          []Word
	SpeakerRole    string
	Callsigns      []string
	ModelVersion   string
	HasAttribution bool
	Icao24         *string
	Score          float32
}

// History returns the feed's transmissions starting in [from, to), oldest first. Attributions
// to blocked aircraft are returned without the aircraft (never show a blocked identity).
func (p *PG) History(ctx context.Context, feedID string, from, to time.Time, limit int) ([]Transmission, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT t.id, t.feed_id::text, t.start_ts, t.end_ts, t.audio_uri,
		       tr.transmission_id IS NOT NULL, coalesce(tr.text, ''), coalesce(tr.words, '[]'::jsonb), coalesce(tr.speaker_role::text, 'unknown'),
		       coalesce(tr.callsigns, '{}'), coalesce(tr.model_version, ''),
		       at.transmission_id IS NOT NULL,
		       CASE WHEN at.icao24 IS NULL OR EXISTS (SELECT 1 FROM blocked_aircraft b WHERE lower(b.icao24) = lower(at.icao24))
		                 OR EXISTS (SELECT 1 FROM aircraft ac JOIN blocked_aircraft b ON b.registration = ac.registration WHERE ac.icao24 = at.icao24)
		            THEN NULL ELSE at.icao24 END,
		       coalesce(at.score, 0)
		FROM transmission t
		LEFT JOIN LATERAL (SELECT * FROM transcript x WHERE x.transmission_id = t.id ORDER BY x.model_rank DESC, x.created_at DESC LIMIT 1) tr ON true
		LEFT JOIN LATERAL (SELECT * FROM attribution y WHERE y.transmission_id = t.id ORDER BY y.created_at DESC LIMIT 1) at ON true
		WHERE t.feed_id = $1 AND t.start_ts >= $2 AND t.start_ts < $3
		ORDER BY t.start_ts
		LIMIT $4`, feedID, from, to, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transmission
	for rows.Next() {
		var t Transmission
		var words []byte
		if err := rows.Scan(&t.ID, &t.FeedID, &t.StartTs, &t.EndTs, &t.AudioURI, &t.HasTranscript, &t.Text, &words, &t.SpeakerRole,
			&t.Callsigns, &t.ModelVersion, &t.HasAttribution, &t.Icao24, &t.Score); err != nil {
			return nil, err
		}
		if t.HasTranscript {
			_ = json.Unmarshal(words, &t.Words)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---- flags

// Flags returns every feature flag.
func (p *PG) Flags(ctx context.Context) (map[string]any, error) {
	rows, err := p.Pool.Query(ctx, `SELECT key, value FROM flag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		var val any
		if json.Unmarshal(v, &val) == nil {
			out[k] = val
		}
	}
	return out, rows.Err()
}
