package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	contracts "github.com/squelch/squelch/packages/contracts/go"
)

// ---- events (WP10)

// ErrConflict means a conditional transition lost (the event already moved on).
var ErrConflict = errors.New("store: conflict")

// ErrInvalid means the request cannot be applied as asked (e.g. publishing without a title).
var ErrInvalid = errors.New("store: invalid")

// eventSelect builds contracts.Event columns. The aircraft is hidden when it is on the block
// list (never show a private identity), the airport falls back to the feed's facility, and the
// replay window and quote come from the linked transmissions.
const eventSelect = `
	SELECT e.id::text, e.type, e.severity::text, e.status::text, e.title, e.summary,
	       CASE WHEN e.icao24 IS NULL OR ` + blockedEventSQL + ` THEN NULL ELSE e.icao24 END,
	       e.feed_id::text, coalesce(e.airport_icao, fa.airport_icao), e.detected_at, e.published_at, e.view_count,
	       w.from_ts, w.to_ts, q.text
	FROM event e
	LEFT JOIN feed f ON f.id = e.feed_id
	LEFT JOIN facility fa ON fa.id = f.facility_id
	LEFT JOIN LATERAL (
		SELECT min(t.start_ts) AS from_ts, max(coalesce(t.end_ts, t.start_ts)) AS to_ts
		FROM event_transmission et JOIN transmission t ON t.id = et.transmission_id
		WHERE et.event_id = e.id) w ON true
	LEFT JOIN LATERAL (
		SELECT x.text FROM event_transmission et
		JOIN transmission t ON t.id = et.transmission_id
		JOIN transcript x ON x.transmission_id = t.id
		WHERE et.event_id = e.id
		ORDER BY t.start_ts, x.model_rank DESC LIMIT 1) q ON true`

const blockedEventSQL = `(EXISTS (SELECT 1 FROM blocked_aircraft b WHERE lower(b.icao24) = lower(e.icao24))
	OR EXISTS (SELECT 1 FROM aircraft ac JOIN blocked_aircraft b ON upper(b.registration) = upper(ac.registration) WHERE ac.icao24 = lower(e.icao24)))`

// replayPad widens an event without linked transmissions into a replay window.
const replayPad = 90 * time.Second

func scanEvent(row pgx.Row) (contracts.Event, error) {
	var (
		id, typ, sev, status string
		title, summary, icao *string
		feedID, airport      *string
		detected             time.Time
		published            *time.Time
		views                int64
		from, to             *time.Time
		quote                *string
	)
	err := row.Scan(&id, &typ, &sev, &status, &title, &summary, &icao, &feedID, &airport, &detected, &published, &views, &from, &to, &quote)
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.Event{}, ErrNotFound
	}
	if err != nil {
		return contracts.Event{}, err
	}
	uid := uuid.MustParse(id)
	e := contracts.Event{
		Id: &uid, Type: ptrTo(contracts.EventType(typ)), Severity: ptrTo(contracts.EventSeverity(sev)),
		Status: ptrTo(contracts.EventStatus(status)), Title: title, Summary: summary, Icao24: icao, AirportIcao: airport,
		DetectedAt: ptrTo(detected.UTC()), ViewCount: ptrTo(int(views)),
	}
	if published != nil {
		e.PublishedAt = ptrTo(published.UTC())
	}
	if feedID != nil {
		f := uuid.MustParse(*feedID)
		e.FeedId = &f
	}
	if from == nil || to == nil {
		a, b := detected.Add(-replayPad), detected.Add(replayPad)
		from, to = &a, &b
	}
	e.ReplayFrom, e.ReplayTo = ptrTo(from.UTC()), ptrTo(to.UTC())
	if quote != nil && *quote != "" {
		q := truncateRunes(*quote, 120)
		e.Quote = &q
	}
	return e, nil
}

func ptrTo[T any](v T) *T { return &v }

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func collectEvents(rows pgx.Rows, err error) ([]contracts.Event, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.Event{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PublishedEvent returns a published event (other states are not found for app users).
func (p *PG) PublishedEvent(ctx context.Context, id string) (contracts.Event, error) {
	return scanEvent(p.Pool.QueryRow(ctx, eventSelect+` WHERE e.id = $1 AND e.status = 'published'`, id))
}

// IncrementEventViews adds one view to a published event and returns the new count.
func (p *PG) IncrementEventViews(ctx context.Context, id string) (int64, error) {
	var n int64
	err := p.Pool.QueryRow(ctx, `UPDATE event SET view_count = view_count + 1 WHERE id = $1 AND status = 'published' RETURNING view_count`, id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	return n, err
}

// ReviewQueue lists high-severity events waiting for a reviewer, oldest first: candidates the
// classifier titled (status candidate with a title), plus any confirmed high event not yet
// published. (High severity cannot be confirmed without reviewed_by; see db/schema.sql.)
func (p *PG) ReviewQueue(ctx context.Context, limit int) ([]contracts.Event, error) {
	caps, err := reviewCaps(ctx, p.Pool)
	if err != nil {
		return nil, err
	}
	if caps.requestedAt {
		// Migration 0008 (event worker): high-severity events wait at candidate with
		// review_requested_at set; medium events held by events_autopublish_max_severity wait
		// at confirmed, unpublished.
		return collectEvents(p.Pool.Query(ctx, eventSelect+`
			WHERE (e.status = 'candidate' AND e.review_requested_at IS NOT NULL)
			   OR (e.status = 'confirmed' AND e.published_at IS NULL)
			ORDER BY coalesce(e.review_requested_at, e.detected_at)
			LIMIT $1`, limit))
	}
	// Before 0008: a titled high-severity candidate is the worker's review request.
	return collectEvents(p.Pool.Query(ctx, eventSelect+`
		WHERE (e.severity = 'high' AND e.status = 'candidate' AND e.title IS NOT NULL)
		   OR (e.status = 'confirmed' AND e.published_at IS NULL)
		ORDER BY e.detected_at
		LIMIT $1`, limit))
}

// reviewSchema reports optional schema from later migrations (0008: event.review_requested_at
// and event_payload(uuid)). Migration 0006 must not depend on them, so the Go side adapts.
type reviewSchema struct{ requestedAt, payloadFn bool }

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func reviewCaps(ctx context.Context, q queryRower) (reviewSchema, error) {
	var c reviewSchema
	err := q.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM information_schema.columns
		        WHERE table_schema = current_schema() AND table_name = 'event' AND column_name = 'review_requested_at'),
		to_regprocedure('event_payload(uuid)') IS NOT NULL`).Scan(&c.requestedAt, &c.payloadFn)
	return c, err
}

// ReviewDecision is a reviewer's verdict.
type ReviewDecision struct {
	EventID    string
	ReviewerID string
	Confirm    bool
	Title      *string // optional override (<= 70 chars)
	Note       *string
	Topic      string // outbox topic for the published event (events.confirmed)
}

// DecideReview records the decision and moves the event forward in one transaction
// (candidate -> confirmed -> published are separate updates for the forward-only trigger):
// confirm: candidate -> confirmed (reviewed_by) -> published (published_at once) and queue the
// event on the outbox; reject: -> rejected. Transitions are conditional (WHERE status = ...),
// so a concurrent decision gets ErrConflict. Returns the event as published (for confirm).
func (p *PG) DecideReview(ctx context.Context, d ReviewDecision) (contracts.Event, error) {
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return contracts.Event{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var status, sev string
	var title *string
	err = tx.QueryRow(ctx, `SELECT status::text, severity::text, title FROM event WHERE id = $1 FOR UPDATE`, d.EventID).Scan(&status, &sev, &title)
	if errors.Is(err, pgx.ErrNoRows) {
		return contracts.Event{}, ErrNotFound
	}
	if err != nil {
		return contracts.Event{}, err
	}
	if status != "candidate" && status != "confirmed" {
		return contracts.Event{}, ErrConflict
	}
	decision := "reject"
	if d.Confirm {
		decision = "confirm"
	}
	if _, err := tx.Exec(ctx, `INSERT INTO review_decision (id, event_id, reviewer_id, decision, note) VALUES ($1, $2, $3, $4, $5)`,
		uuid.Must(uuid.NewV7()).String(), d.EventID, d.ReviewerID, decision, d.Note); err != nil {
		return contracts.Event{}, err
	}
	if !d.Confirm {
		tag, err := tx.Exec(ctx, `UPDATE event SET status = 'rejected', reviewed_by = $2 WHERE id = $1 AND status IN ('candidate', 'confirmed')`, d.EventID, d.ReviewerID)
		if err != nil {
			return contracts.Event{}, err
		}
		if tag.RowsAffected() == 0 {
			return contracts.Event{}, ErrConflict
		}
		if err := auditTx(ctx, tx, d.ReviewerID, "event.review", "event:"+d.EventID, map[string]any{"status": status}, map[string]any{"status": "rejected", "note": d.Note}); err != nil {
			return contracts.Event{}, err
		}
		return contracts.Event{}, tx.Commit(ctx)
	}
	if d.Title != nil {
		title = d.Title
	}
	if title == nil || *title == "" {
		return contracts.Event{}, fmt.Errorf("%w: a title is required to publish", ErrInvalid)
	}
	if status == "candidate" {
		tag, err := tx.Exec(ctx, `UPDATE event SET status = 'confirmed', reviewed_by = $2, title = $3 WHERE id = $1 AND status = 'candidate'`, d.EventID, d.ReviewerID, *title)
		if err != nil {
			return contracts.Event{}, err
		}
		if tag.RowsAffected() == 0 {
			return contracts.Event{}, ErrConflict
		}
	} else if _, err := tx.Exec(ctx, `UPDATE event SET reviewed_by = $2, title = $3 WHERE id = $1`, d.EventID, d.ReviewerID, *title); err != nil {
		return contracts.Event{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE event SET status = 'published', published_at = coalesce(published_at, now())
		WHERE id = $1 AND status = 'confirmed'`, d.EventID)
	if err != nil {
		return contracts.Event{}, err
	}
	if tag.RowsAffected() == 0 {
		return contracts.Event{}, ErrConflict
	}
	ev, err := scanEvent(tx.QueryRow(ctx, eventSelect+` WHERE e.id = $1`, d.EventID))
	if err != nil {
		return contracts.Event{}, err
	}
	// The outbox payload is the contract Event: event_payload(id) when 0008 provides it (one
	// definition shared with the event worker), otherwise the API's own rendering.
	var payload []byte
	caps, err := reviewCaps(ctx, tx)
	if err != nil {
		return contracts.Event{}, err
	}
	if caps.payloadFn {
		if err := tx.QueryRow(ctx, `SELECT event_payload($1::uuid)`, d.EventID).Scan(&payload); err != nil {
			return contracts.Event{}, err
		}
	} else if payload, err = json.Marshal(ev); err != nil {
		return contracts.Event{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox (topic, key, payload) VALUES ($1, $2, $3)`, d.Topic, d.EventID, payload); err != nil {
		return contracts.Event{}, err
	}
	if err := auditTx(ctx, tx, d.ReviewerID, "event.review", "event:"+d.EventID, map[string]any{"status": status, "title": derefStr(title)},
		map[string]any{"status": "published", "title": *title, "note": d.Note}); err != nil {
		return contracts.Event{}, err
	}
	return ev, tx.Commit(ctx)
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---- home feed (WP10, docs/BUSINESS_LOGIC.md §4)

// HomeEvents returns published events detected since `since` (newest first, capped).
// banter selects only banter (true) or everything but banter (false).
func (p *PG) HomeEvents(ctx context.Context, since time.Time, banter bool, limit int) ([]contracts.Event, error) {
	cond := `e.type <> 'banter'`
	if banter {
		cond = `e.type = 'banter'`
	}
	return collectEvents(p.Pool.Query(ctx, eventSelect+`
		WHERE e.status = 'published' AND e.published_at >= $1 AND `+cond+`
		ORDER BY e.published_at DESC LIMIT $2`, since, limit))
}

// TopReplays returns the most viewed published events since `since`.
func (p *PG) TopReplays(ctx context.Context, since time.Time, limit int) ([]contracts.Event, error) {
	return collectEvents(p.Pool.Query(ctx, eventSelect+`
		WHERE e.status = 'published' AND e.published_at >= $1 AND e.view_count > 0
		ORDER BY e.view_count DESC, e.published_at DESC LIMIT $2`, since, limit))
}

// AirportPoint is an airport's position for proximity ranking.
type AirportPoint struct {
	ICAO     string
	Lat, Lon float64
}

// AirportPoints returns airports by ICAO.
func (p *PG) AirportPoints(ctx context.Context, icaos []string) (map[string]AirportPoint, error) {
	out := map[string]AirportPoint{}
	if len(icaos) == 0 {
		return out, nil
	}
	rows, err := p.Pool.Query(ctx, `SELECT icao, lat, lon FROM airport WHERE icao = ANY($1)`, icaos)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a AirportPoint
		if err := rows.Scan(&a.ICAO, &a.Lat, &a.Lon); err != nil {
			return nil, err
		}
		out[a.ICAO] = a
	}
	return out, rows.Err()
}

// HomeAirport returns the ICAO of the user's home feed airport ("" when none).
func (p *PG) HomeAirport(ctx context.Context, userID string) (string, error) {
	var icao *string
	err := p.Pool.QueryRow(ctx, `
		SELECT fa.airport_icao FROM app_user u
		LEFT JOIN feed f ON f.id = u.home_feed_id
		LEFT JOIN facility fa ON fa.id = f.facility_id
		WHERE u.id = $1 AND u.deleted_at IS NULL`, userID).Scan(&icao)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil || icao == nil {
		return "", err
	}
	return *icao, nil
}

// AirportCard is an airport for the busy_now and live_traffic sections.
type AirportCard struct {
	ICAO, Name, City, Market string
	IATA                     *string
	Lat, Lon                 float64
	HasAudio                 bool
	AircraftInAir            *int
	Recent, Baseline         float64 // transmissions in the last 15 min; 4-week median for this time of day
}

// BusyAirports returns airports whose transmissions in the last 15 minutes exceed factor x the
// median of the same 15-minute window on each of the previous 28 days (§4 "Busy now").
func (p *PG) BusyAirports(ctx context.Context, now time.Time, factor float64, limit int) ([]AirportCard, error) {
	rows, err := p.Pool.Query(ctx, `
		WITH live AS (
			SELECT f.id, fa.airport_icao FROM feed f JOIN facility fa ON fa.id = f.facility_id
			WHERE f.legal_status = 'live' AND fa.airport_icao IS NOT NULL
		), recent AS (
			SELECT l.airport_icao, count(t.id)::float8 AS n FROM live l
			JOIN transmission t ON t.feed_id = l.id AND t.source = 'live' AND t.start_ts >= $1::timestamptz - interval '15 minutes' AND t.start_ts < $1
			GROUP BY l.airport_icao
		), daily AS (
			SELECT l.airport_icao, d.k, count(t.id)::float8 AS n
			FROM live l CROSS JOIN generate_series(1, 28) AS d(k)
			LEFT JOIN transmission t ON t.feed_id = l.id AND t.source = 'live'
			     AND t.start_ts >= $1::timestamptz - make_interval(days => d.k) - interval '15 minutes'
			     AND t.start_ts <  $1::timestamptz - make_interval(days => d.k)
			GROUP BY l.airport_icao, d.k
		), base AS (
			SELECT airport_icao, percentile_cont(0.5) WITHIN GROUP (ORDER BY n) AS median FROM daily GROUP BY airport_icao
		)
		SELECT a.icao, a.iata, a.name, a.city, a.market::text, a.lat, a.lon, r.n, coalesce(b.median, 0)
		FROM recent r JOIN airport a ON a.icao = r.airport_icao LEFT JOIN base b ON b.airport_icao = r.airport_icao
		WHERE r.n > $2 * greatest(coalesce(b.median, 0), 1)
		ORDER BY r.n / greatest(coalesce(b.median, 0), 1) DESC
		LIMIT $3`, now, factor, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AirportCard
	for rows.Next() {
		var c AirportCard
		if err := rows.Scan(&c.ICAO, &c.IATA, &c.Name, &c.City, &c.Market, &c.Lat, &c.Lon, &c.Recent, &c.Baseline); err != nil {
			return nil, err
		}
		c.HasAudio = true
		out = append(out, c)
	}
	return out, rows.Err()
}

// EditionAirports returns airports of one market (UK/IN edition "Live traffic"), with whether
// any live feed exists (always false for UK/IN: no feeds can exist there).
func (p *PG) EditionAirports(ctx context.Context, market string, limit int) ([]AirportCard, error) {
	rows, err := p.Pool.Query(ctx, `
		SELECT a.icao, a.iata, a.name, a.city, a.market::text, a.lat, a.lon,
		       EXISTS (SELECT 1 FROM feed f JOIN facility fa ON fa.id = f.facility_id WHERE fa.airport_icao = a.icao AND f.legal_status = 'live')
		FROM airport a WHERE a.market = $1::market
		ORDER BY a.has_detailed_map DESC, a.icao LIMIT $2`, market, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AirportCard
	for rows.Next() {
		var c AirportCard
		if err := rows.Scan(&c.ICAO, &c.IATA, &c.Name, &c.City, &c.Market, &c.Lat, &c.Lon, &c.HasAudio); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
