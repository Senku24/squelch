package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- Learn ATC (WP12)

// FreeLessonsPerTrack is how many lessons of each track free users get (docs/BUSINESS_LOGIC.md §5),
// on top of lessons the content marks free.
const FreeLessonsPerTrack = 2

// LessonRow is a lesson with the caller's progress.
type LessonRow struct {
	ID, Edition, Track, Title string
	Ordinal                   int
	Free                      bool // open to free users: marked free, or among the first lessons of its track
	Steps                     int  // lines, quizzes included
	Content                   json.RawMessage
	ProgressStep              int
	Completed                 bool
}

const lessonSelect = `
	SELECT l.id, l.edition::text, l.track, l.title, l.ordinal, l.free_open, jsonb_array_length(coalesce(l.content->'lines', '[]'::jsonb)),
	       l.content, coalesce(lp.step, 0), lp.completed_at IS NOT NULL
	FROM (SELECT x.*, x.free OR row_number() OVER (PARTITION BY x.edition, x.track ORDER BY x.ordinal, x.id) <= $3 AS free_open
	      FROM lesson x WHERE %s) l
	LEFT JOIN lesson_progress lp ON lp.lesson_id = l.id AND lp.user_id = $1`

func scanLesson(row pgx.Row) (LessonRow, error) {
	var l LessonRow
	err := row.Scan(&l.ID, &l.Edition, &l.Track, &l.Title, &l.Ordinal, &l.Free, &l.Steps, &l.Content, &l.ProgressStep, &l.Completed)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// Lessons lists an edition's lessons by track and ordinal with the user's progress.
func (p *PG) Lessons(ctx context.Context, userID, edition string) ([]LessonRow, error) {
	rows, err := p.Pool.Query(ctx, fmt.Sprintf(lessonSelect, `x.edition = $2::market`)+` ORDER BY l.track, l.ordinal, l.id`,
		userID, edition, FreeLessonsPerTrack)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LessonRow, error) { return scanLesson(r) })
}

// Lesson loads one lesson with the user's progress.
func (p *PG) Lesson(ctx context.Context, userID, id string) (LessonRow, error) {
	return scanLesson(p.Pool.QueryRow(ctx, fmt.Sprintf(lessonSelect,
		`(x.edition, x.track) = (SELECT edition, track FROM lesson WHERE id = $2)`)+` WHERE l.id = $2`,
		userID, id, FreeLessonsPerTrack))
}

// SaveProgress records the furthest step reached and, once, the completion time. It reports
// whether this call completed the lesson.
func (p *PG) SaveProgress(ctx context.Context, userID, lessonID string, step int, completed bool) (bool, error) {
	var newly bool
	err := p.Pool.QueryRow(ctx, `
		WITH prev AS (SELECT completed_at FROM lesson_progress WHERE user_id = $1 AND lesson_id = $2)
		INSERT INTO lesson_progress (user_id, lesson_id, step, completed_at)
		VALUES ($1, $2, $3, CASE WHEN $4 THEN now() END)
		ON CONFLICT (user_id, lesson_id) DO UPDATE SET
		  step = greatest(lesson_progress.step, EXCLUDED.step),
		  completed_at = coalesce(lesson_progress.completed_at, EXCLUDED.completed_at)
		RETURNING completed_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM prev WHERE completed_at IS NOT NULL)`,
		userID, lessonID, step, completed).Scan(&newly)
	return newly, err
}

// LessonsCompleted counts the user's completed lessons.
func (p *PG) LessonsCompleted(ctx context.Context, userID string) (int, error) {
	var n int
	err := p.Pool.QueryRow(ctx, `SELECT count(*) FROM lesson_progress WHERE user_id = $1 AND completed_at IS NOT NULL`, userID).Scan(&n)
	return n, err
}

// ---- logbook (WP12, docs/BUSINESS_LOGIC.md §8)

// Listening is a reported listening session.
type Listening struct {
	ID, UserID string
	FeedID     *string
	Start, End time.Time
	TZ         *string
}

// InsertListening stores a session once (idempotent on its client-generated id). inserted is
// false for a repeat; a repeat of another user's id is ErrConflict.
func (p *PG) InsertListening(ctx context.Context, l Listening) (bool, error) {
	tag, err := p.Pool.Exec(ctx, `
		INSERT INTO listening_session (id, user_id, feed_id, started_at, ended_at, tz) VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO NOTHING`, l.ID, l.UserID, l.FeedID, l.Start, l.End, l.TZ)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	var owner string
	if err := p.Pool.QueryRow(ctx, `SELECT user_id::text FROM listening_session WHERE id = $1`, l.ID).Scan(&owner); err != nil {
		return false, err
	}
	if owner != l.UserID {
		return false, ErrConflict
	}
	return false, nil
}

// FeedExists reports whether a feed id exists (any legal status).
func (p *PG) FeedExists(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := p.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM feed WHERE id = $1)`, id).Scan(&ok)
	return ok, err
}

// Listenings returns the user's sessions that ended after since, newest first (capped).
func (p *PG) Listenings(ctx context.Context, userID string, since time.Time, limit int) ([]Listening, error) {
	rows, err := p.Pool.Query(ctx, `SELECT id::text, user_id::text, feed_id::text, started_at, ended_at, tz FROM listening_session
		WHERE user_id = $1 AND ended_at > $2 ORDER BY started_at DESC LIMIT $3`, userID, since, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Listening, error) {
		var l Listening
		err := r.Scan(&l.ID, &l.UserID, &l.FeedID, &l.Start, &l.End, &l.TZ)
		return l, err
	})
}

// ListeningTotals returns hours listened (overlapping sessions counted once) and distinct
// airports heard.
func (p *PG) ListeningTotals(ctx context.Context, userID string) (hours float64, airports int, err error) {
	err = p.Pool.QueryRow(ctx, `
		SELECT coalesce((SELECT sum(extract(epoch FROM upper(r) - lower(r)))
		                 FROM unnest((SELECT range_agg(tstzrange(started_at, ended_at)) FROM listening_session WHERE user_id = $1)) r), 0) / 3600.0,
		       (SELECT count(DISTINCT fa.airport_icao) FROM listening_session s
		        JOIN feed f ON f.id = s.feed_id JOIN facility fa ON fa.id = f.facility_id
		        WHERE s.user_id = $1 AND fa.airport_icao IS NOT NULL)::int`, userID).Scan(&hours, &airports)
	return hours, airports, err
}

// StampState is a stamp definition with the user's award.
type StampState struct {
	ID, Title, Description string
	AwardedAt              *time.Time
}

// Stamps lists every stamp definition with the user's awards.
func (p *PG) Stamps(ctx context.Context, userID string) ([]StampState, error) {
	rows, err := p.Pool.Query(ctx, `SELECT d.id, d.title, d.description, a.awarded_at FROM stamp_def d
		LEFT JOIN stamp_award a ON a.stamp_id = d.id AND a.user_id = $1 ORDER BY d.ordinal, d.id`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (StampState, error) {
		var s StampState
		err := r.Scan(&s.ID, &s.Title, &s.Description, &s.AwardedAt)
		return s, err
	})
}

// AwardStamp awards a defined stamp once; awarded is false when the user already has it (or
// the stamp is not defined).
func (p *PG) AwardStamp(ctx context.Context, userID, stampID string, detail map[string]any) (StampState, bool, error) {
	var ctxJSON []byte
	if detail != nil {
		ctxJSON, _ = json.Marshal(detail)
	}
	var s StampState
	err := p.Pool.QueryRow(ctx, `
		WITH ins AS (
			INSERT INTO stamp_award (user_id, stamp_id, context)
			SELECT $1, d.id, $3 FROM stamp_def d WHERE d.id = $2
			ON CONFLICT DO NOTHING
			RETURNING stamp_id, awarded_at)
		SELECT d.id, d.title, d.description, ins.awarded_at FROM ins JOIN stamp_def d ON d.id = ins.stamp_id`,
		userID, stampID, ctxJSON).Scan(&s.ID, &s.Title, &s.Description, &s.AwardedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	return s, err == nil, err
}

// heardEvents is the published events of a type on feeds the user listened to, heard live or
// within 10 minutes of detection (the session overlaps [detected_at, detected_at + 10 min]).
const heardEvents = `
	SELECT DISTINCT e.id FROM event e
	JOIN listening_session s ON s.feed_id = e.feed_id AND s.user_id = $1
	WHERE e.status = 'published' AND e.type = $2
	  AND tstzrange(s.started_at, s.ended_at) && tstzrange(e.detected_at, e.detected_at + interval '10 minutes')`

// EventsHeard counts distinct published events of type the user heard.
func (p *PG) EventsHeard(ctx context.Context, userID, eventType string) (int, error) {
	var n int
	err := p.Pool.QueryRow(ctx, `SELECT count(*) FROM (`+heardEvents+`) h`, userID, eventType).Scan(&n)
	return n, err
}

// CanadianTowersHeard counts distinct Canadian tower feeds the user listened to.
func (p *PG) CanadianTowersHeard(ctx context.Context, userID string) (int, error) {
	var n int
	err := p.Pool.QueryRow(ctx, `SELECT count(DISTINCT f.id) FROM listening_session s JOIN feed f ON f.id = s.feed_id
		WHERE s.user_id = $1 AND f.market = 'CA' AND f.kind = 'tower'`, userID).Scan(&n)
	return n, err
}

// HeavyTransmissionsHeard counts transmissions attributed to heavy aircraft (ADS-B emitter
// category A5, or registry category heavy/widebody) on feeds while the user listened.
func (p *PG) HeavyTransmissionsHeard(ctx context.Context, userID string, since time.Time) (int, error) {
	var n int
	err := p.Pool.QueryRow(ctx, `
		SELECT count(DISTINCT t.id) FROM listening_session s
		JOIN transmission t ON t.feed_id = s.feed_id AND t.start_ts >= s.started_at AND t.start_ts < s.ended_at
		JOIN LATERAL (SELECT icao24 FROM attribution y WHERE y.transmission_id = t.id ORDER BY y.created_at DESC LIMIT 1) a ON a.icao24 IS NOT NULL
		JOIN aircraft ac ON ac.icao24 = a.icao24
		WHERE s.user_id = $1 AND s.ended_at > $2 AND (ac.category IN ('A5', 'heavy', 'widebody'))
		  AND NOT `+blockedSQL("ac.icao24", "ac.registration"), userID, since).Scan(&n)
	return n, err
}

// EventRow is a published event for the logbook.
type EventRow struct {
	ID, Type, Severity, Status string
	Title, Summary             *string
	AirportICAO, FeedID        *string
	Icao24                     *string
	DetectedAt                 time.Time
	PublishedAt                *time.Time
	ViewCount                  int64
}

// RecentEventsHeard lists published events the user heard (any type), newest first.
// Aircraft of blocked events are hidden.
func (p *PG) RecentEventsHeard(ctx context.Context, userID string, limit int) ([]EventRow, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT e.id::text, e.type, e.severity::text, e.status::text, e.title, e.summary, e.airport_icao, e.feed_id::text,
		       CASE WHEN e.icao24 IS NULL OR `+blockedSQL("lower(e.icao24)", "ac.registration")+` THEN NULL ELSE e.icao24 END,
		       e.detected_at, e.published_at, e.view_count
		FROM event e
		LEFT JOIN aircraft ac ON ac.icao24 = lower(e.icao24)
		WHERE e.status = 'published' AND EXISTS (
			SELECT 1 FROM listening_session s WHERE s.user_id = $1 AND s.feed_id = e.feed_id
			  AND tstzrange(s.started_at, s.ended_at) && tstzrange(e.detected_at, e.detected_at + interval '10 minutes'))
		ORDER BY e.detected_at DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (EventRow, error) {
		var e EventRow
		err := r.Scan(&e.ID, &e.Type, &e.Severity, &e.Status, &e.Title, &e.Summary, &e.AirportICAO, &e.FeedID, &e.Icao24,
			&e.DetectedAt, &e.PublishedAt, &e.ViewCount)
		return e, err
	})
}
