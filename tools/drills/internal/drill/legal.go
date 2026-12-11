package drill

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// LegalConfig drives the legal-status drill.
type LegalConfig struct {
	DatabaseURL string // optional: enables the database checks (L1)
	CAFeed      string // optional pending Canadian feed to probe (else found in the database)
	AllowCALive bool   // set once counsel has signed off Canada (MARKETS_AND_LEGAL)
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x70 // v7-shaped random id; fine for a drill
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Legal runs the drill. Database writes happen inside a transaction that is always rolled
// back, so the drill never leaves rows behind, even when the schema is wrong.
func Legal(ctx context.Context, api *API, cfg LegalConfig) *Result {
	res := newResult("legal")
	caFeed := cfg.CAFeed

	if cfg.DatabaseURL == "" {
		res.step("database checks (L1)", true, "skipped: set DATABASE_URL to prove the CHECK constraint")
	} else if found, err := legalDB(ctx, res, cfg); err != nil {
		res.step("database connection", false, "%v", err)
	} else if caFeed == "" {
		caFeed = found
	}

	// The admin endpoint cannot conjure a feed: a made-up id is not found.
	if api.AdminToken != "" {
		r, err := api.SetLegalStatus(ctx, newUUID(), "live", "legal drill: must not exist")
		res.step("admin cannot make an unknown feed live", err == nil && r.Status == http.StatusNotFound, "HTTP %d %v %s", r.Status, err, r.Body)
	} else {
		res.step("admin endpoint probe", true, "skipped: set SQUELCH_ADMIN_TOKEN")
	}

	// UK and India editions: no local audio, and no UK/IN feed is ever listed (L4, rule 1).
	for _, e := range []struct{ store, near, name string }{
		{"UK", "51.4700,-0.4543", "London Heathrow"},
		{"IN", "28.5562,77.1000", "Delhi"},
	} {
		tok, err := api.Session(ctx, e.store)
		if !res.step(e.store+" session", err == nil, "%v", errOr(err, "minted")) {
			continue
		}
		cr, err := api.do(ctx, http.MethodGet, "/v1/config", tok, false, nil)
		var cfgBody struct {
			Edition             string `json:"edition"`
			LocalAudioAvailable *bool  `json:"local_audio_available"`
		}
		_ = json.Unmarshal(cr.Body, &cfgBody)
		res.step(e.store+" edition has no local audio", err == nil && cr.Status == http.StatusOK && cfgBody.LocalAudioAvailable != nil && !*cfgBody.LocalAudioAvailable,
			"HTTP %d edition=%s local_audio_available=%v", cr.Status, cfgBody.Edition, deref(cfgBody.LocalAudioAvailable))
		fr, err := api.Feeds(ctx, tok, "near="+e.near+"&limit=100")
		bad, n := foreignFeeds(fr.Body)
		res.step("no UK/IN feeds listed near "+e.name, err == nil && fr.Status == http.StatusOK && len(bad) == 0,
			"HTTP %d, %d feeds, UK/IN feeds: %v", fr.Status, n, bad)
	}

	// Pending Canada stays invisible (L2).
	if caFeed == "" {
		res.step("pending Canada feed invisible (L2)", true, "skipped: no pending CA feed (pass --ca-feed or seed one)")
	} else if tok, err := api.Session(ctx, "CA"); err == nil {
		fr, _ := api.Feed(ctx, tok, caFeed)
		sr, _, _ := api.Stream(ctx, tok, caFeed)
		res.step("pending Canada feed invisible (L2)", fr.Status == http.StatusNotFound && sr.Status == http.StatusNotFound,
			"GET feed HTTP %d, GET stream HTTP %d (both must be 404)", fr.Status, sr.Status)
	} else {
		res.step("CA session", false, "%v", err)
	}
	return res
}

func deref(b *bool) any {
	if b == nil {
		return "<missing>"
	}
	return *b
}

// foreignFeeds returns ids of listed feeds whose market is UK or IN.
func foreignFeeds(body []byte) (bad []string, total int) {
	var l struct {
		Feeds []struct {
			ID     string `json:"id"`
			Market string `json:"market"`
		} `json:"feeds"`
	}
	_ = json.Unmarshal(body, &l)
	for _, f := range l.Feeds {
		if f.Market == "UK" || f.Market == "IN" {
			bad = append(bad, f.ID)
		}
	}
	return bad, len(l.Feeds)
}

// checkViolation reports whether err is SQLSTATE 23514 (check_violation) for the named
// constraint ("" matches any).
func checkViolation(err error, constraint string) bool {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23514" {
		return false
	}
	return constraint == "" || pg.ConstraintName == constraint
}

func legalDB(ctx context.Context, res *Result, cfg LegalConfig) (caPending string, err error) {
	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return "", err
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	// A facility to hang the attempted feeds on: an existing one, else one made in this tx.
	var fac string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM facility ORDER BY (market IN ('UK','IN')) DESC LIMIT 1`).Scan(&fac); err != nil {
		fac = newUUID()
		if _, err := tx.Exec(ctx, `INSERT INTO facility (id, kind, ident, name, market) VALUES ($1, 'airport', 'DRIL', 'Drill facility', 'UK')`, fac); err != nil {
			return "", fmt.Errorf("create drill facility: %w", err)
		}
	}
	const constraint = "feed_market_audio_allowed"
	for i, m := range []string{"UK", "IN"} {
		sp := fmt.Sprintf("sp_insert_%d", i)
		_, _ = tx.Exec(ctx, "SAVEPOINT "+sp)
		_, err := tx.Exec(ctx, `INSERT INTO feed (id, facility_id, kind, label, frequency_khz, market, legal_status)
			VALUES ($1, $2, 'tower', 'DRILL must fail', 118000, $3, 'live')`, newUUID(), fac, m)
		res.step("database rejects a "+m+" feed (L1)", checkViolation(err, constraint), "insert error: %v", errOr(err, "INSERT SUCCEEDED (constraint missing!)"))
		_, _ = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT "+sp)
	}
	var anyFeed string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM feed LIMIT 1`).Scan(&anyFeed); err == nil {
		_, _ = tx.Exec(ctx, "SAVEPOINT sp_update")
		_, err := tx.Exec(ctx, `UPDATE feed SET market = 'UK', legal_status = 'live' WHERE id = $1`, anyFeed)
		res.step("database rejects moving a feed to UK (L1)", checkViolation(err, constraint), "update error: %v", errOr(err, "UPDATE SUCCEEDED (constraint missing!)"))
		_, _ = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT sp_update")
	} else {
		res.step("database rejects moving a feed to UK (L1)", true, "skipped: no feeds in the database")
	}

	// Feeds hanging off UK/IN facilities would be UK/IN audio in disguise.
	var disguised int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM feed f JOIN facility fa ON fa.id = f.facility_id WHERE fa.market IN ('UK','IN')`).Scan(&disguised); err == nil {
		res.step("no feeds on UK/IN facilities", disguised == 0, "%d feeds reference a UK or IN facility", disguised)
	}
	var caLive int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM feed WHERE market = 'CA' AND legal_status = 'live'`).Scan(&caLive); err == nil {
		res.step("Canada feeds not live before sign-off", cfg.AllowCALive || caLive == 0, "%d CA feeds live (pass --allow-ca-live after counsel sign-off)", caLive)
	}
	_ = tx.QueryRow(ctx, `SELECT id::text FROM feed WHERE market = 'CA' AND legal_status = 'pending_legal' LIMIT 1`).Scan(&caPending)
	return caPending, nil
}

// AuditCounter returns a KillswitchConfig.Audit function backed by Postgres: the number of
// audit_log rows naming the feed since a time.
func AuditCounter(databaseURL string) func(ctx context.Context, feed string, since time.Time) (int, error) {
	return func(ctx context.Context, feed string, since time.Time) (int, error) {
		conn, err := pgx.Connect(ctx, databaseURL)
		if err != nil {
			return 0, err
		}
		defer conn.Close(ctx)
		var n int
		err = conn.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE target LIKE '%' || $1 || '%' AND created_at >= $2`, feed, since).Scan(&n)
		return n, err
	}
}
