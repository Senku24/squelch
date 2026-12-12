// Package blockaudit checks that blocked aircraft (FAA LADD, owner and privacy requests; by
// icao24 or registration) appear nowhere the product can show them (WP15, acceptance L5):
// stored positions, the 1-minute downsample, attributions, events, search results, Redis keys
// and, optionally, a running API. cmd/blockaudit exits non-zero on any finding.
package blockaudit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/squelch/squelch/services/api/internal/callsign"
	"github.com/squelch/squelch/services/api/internal/store"
)

// Finding is one place a blocked aircraft was found.
type Finding struct {
	Where  string `json:"where"`
	Icao24 string `json:"icao24,omitempty"`
	Detail string `json:"detail"`
}

// Options select the optional checks.
type Options struct {
	Redis    redis.UniversalClient // scan keys for blocked icao24s (nil: skip)
	APIURL   string                // running API base, e.g. http://localhost:8080 (empty: skip)
	APIToken string                // bearer token for the API checks
	HTTP     *http.Client
	Now      time.Time
}

// Report is the audit result.
type Report struct {
	Blocked  int       `json:"blocked_aircraft"`
	Findings []Finding `json:"findings"`
}

// Run audits. err is an operational failure (the audit could not complete), not a finding.
func Run(ctx context.Context, st *store.PG, o Options) (Report, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	blockedSet, err := st.BlockedICAO(ctx)
	if err != nil {
		return Report{}, err
	}
	icaos := make([]string, 0, len(blockedSet))
	for k := range blockedSet {
		icaos = append(icaos, k)
	}
	sort.Strings(icaos)
	regs, err := blockedRegistrations(ctx, st)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Blocked: len(icaos) + len(regs), Findings: []Finding{}}
	add := func(f Finding) { rep.Findings = append(rep.Findings, f) }

	count := func(where, sql string) error {
		rows, err := st.Pool.Query(ctx, sql, icaos)
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		type row struct {
			Icao string
			N    int64
		}
		got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		for _, r := range got {
			add(Finding{Where: where, Icao24: r.Icao, Detail: fmt.Sprintf("%d rows", r.N)})
		}
		return nil
	}
	checks := []struct{ where, sql string }{
		{"aircraft_position", `SELECT icao24, count(*) FROM aircraft_position WHERE icao24 = ANY($1) GROUP BY 1 ORDER BY 1`},
		{"attribution", `SELECT lower(icao24), count(*) FROM attribution WHERE lower(icao24) = ANY($1) GROUP BY 1 ORDER BY 1`},
		{"event", `SELECT lower(icao24), count(*) FROM event WHERE lower(icao24) = ANY($1) GROUP BY 1 ORDER BY 1`},
	}
	var hasDownsample bool
	if err := st.Pool.QueryRow(ctx, `SELECT to_regclass('public.aircraft_position_1m') IS NOT NULL`).Scan(&hasDownsample); err != nil {
		return rep, err
	}
	if hasDownsample {
		checks = append(checks, struct{ where, sql string }{"aircraft_position_1m",
			`SELECT icao24, count(*) FROM aircraft_position_1m WHERE icao24 = ANY($1) GROUP BY 1 ORDER BY 1`})
	}
	if len(icaos) > 0 {
		for _, c := range checks {
			if err := count(c.where, c.sql); err != nil {
				return rep, err
			}
		}
	}

	// Search, the way GET /v1/search queries (premium view: nothing delayed).
	queries := append(append([]string{}, icaos...), regs...)
	for _, q := range queries {
		found, err := st.SearchAircraft(ctx, store.FlightQuery{Q: strings.ToUpper(q), Registrations: callsign.Registrations(q),
			Since: o.Now.Add(-15 * time.Minute), Until: o.Now, Limit: 50})
		if err != nil {
			return rep, fmt.Errorf("search: %w", err)
		}
		for _, a := range found {
			if blockedSet[a.Icao24] || (a.Registration != nil && contains(regs, strings.ToUpper(*a.Registration))) {
				add(Finding{Where: "search", Icao24: a.Icao24, Detail: fmt.Sprintf("query %q returned it", q)})
			}
		}
	}

	if o.Redis != nil {
		for _, ic := range icaos {
			iter := o.Redis.Scan(ctx, 0, "*"+ic+"*", 500).Iterator()
			for iter.Next(ctx) {
				add(Finding{Where: "redis", Icao24: ic, Detail: "key " + iter.Val()})
			}
			if err := iter.Err(); err != nil {
				return rep, fmt.Errorf("redis: %w", err)
			}
		}
	}

	if o.APIURL != "" {
		fs, err := apiChecks(ctx, o, icaos, regs, blockedSet)
		if err != nil {
			return rep, err
		}
		rep.Findings = append(rep.Findings, fs...)
	}
	return rep, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func blockedRegistrations(ctx context.Context, st *store.PG) ([]string, error) {
	rows, err := st.Pool.Query(ctx, `SELECT DISTINCT upper(registration) FROM blocked_aircraft WHERE registration IS NOT NULL ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// apiChecks asks a running API (its in-memory positions buffer and caches included) for each
// blocked aircraft: /v1/aircraft/{icao24} must be 404 and /v1/search must not return it.
func apiChecks(ctx context.Context, o Options, icaos, regs []string, blocked map[string]bool) ([]Finding, error) {
	hc := o.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	base := strings.TrimRight(o.APIURL, "/")
	get := func(path string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return 0, nil, err
		}
		if o.APIToken != "" {
			req.Header.Set("Authorization", "Bearer "+o.APIToken)
		}
		res, err := hc.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer res.Body.Close()
		b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		return res.StatusCode, b, err
	}
	var out []Finding
	for _, ic := range icaos {
		code, _, err := get("/v1/aircraft/" + ic)
		if err != nil {
			return out, fmt.Errorf("api: %w", err)
		}
		if code != http.StatusNotFound {
			out = append(out, Finding{Where: "api:/v1/aircraft", Icao24: ic, Detail: fmt.Sprintf("status %d, want 404", code)})
		}
	}
	for _, q := range append(append([]string{}, icaos...), regs...) {
		code, b, err := get("/v1/search?q=" + url.QueryEscape(q))
		if err != nil {
			return out, fmt.Errorf("api: %w", err)
		}
		if code != http.StatusOK {
			return out, fmt.Errorf("api: search %q: status %d", q, code)
		}
		var res struct {
			Flights []struct {
				Icao24       string  `json:"icao24"`
				Registration *string `json:"registration"`
			} `json:"flights"`
		}
		if err := json.Unmarshal(b, &res); err != nil {
			return out, fmt.Errorf("api: search %q: %w", q, err)
		}
		for _, f := range res.Flights {
			if blocked[f.Icao24] || (f.Registration != nil && contains(regs, strings.ToUpper(*f.Registration))) {
				out = append(out, Finding{Where: "api:/v1/search", Icao24: f.Icao24, Detail: fmt.Sprintf("query %q returned it", q)})
			}
		}
	}
	return out, nil
}

// Fix removes what the database still holds: raw positions are deleted (and the downsample
// re-materialised over their time range), attributions lose the aircraft, events lose the
// aircraft. Downsampled minutes whose raw rows were already dropped are reported, not fixed.
func Fix(ctx context.Context, st *store.PG) (map[string]int64, error) {
	blocked, err := st.BlockedICAO(ctx)
	if err != nil {
		return nil, err
	}
	icaos := make([]string, 0, len(blocked))
	for k := range blocked {
		icaos = append(icaos, k)
	}
	out := map[string]int64{}
	if len(icaos) == 0 {
		return out, nil
	}
	var lo, hi *time.Time
	if err := st.Pool.QueryRow(ctx, `SELECT min(ts), max(ts) FROM aircraft_position WHERE icao24 = ANY($1)`, icaos).Scan(&lo, &hi); err != nil {
		return out, err
	}
	for _, q := range []struct{ name, sql string }{
		{"aircraft_position", `DELETE FROM aircraft_position WHERE icao24 = ANY($1)`},
		{"attribution", `UPDATE attribution SET icao24 = NULL WHERE lower(icao24) = ANY($1)`},
		{"event", `UPDATE event SET icao24 = NULL WHERE lower(icao24) = ANY($1)`},
	} {
		tag, err := st.Pool.Exec(ctx, q.sql, icaos)
		if err != nil {
			return out, fmt.Errorf("%s: %w", q.name, err)
		}
		out[q.name] = tag.RowsAffected()
	}
	if lo != nil && hi != nil {
		if _, err := st.Pool.Exec(ctx, `CALL refresh_continuous_aggregate('aircraft_position_1m', $1::timestamptz, $2::timestamptz)`,
			lo.Truncate(time.Minute), hi.Truncate(time.Minute).Add(2*time.Minute)); err != nil {
			return out, fmt.Errorf("downsample refresh: %w", err)
		}
	}
	return out, nil
}
