// Package blocklist holds the in-memory block list (FAA LADD and owner/privacy requests) that
// fusion applies before anything is stored or published, and parses the nightly LADD file.
package blocklist

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/squelch/squelch/services/fusion/internal/store"
)

type set struct {
	icao map[string]bool
	reg  map[string]bool
}

// List is safe for concurrent use. The zero value blocks nothing until the first Replace;
// fusion loads it before consuming.
type List struct{ p atomic.Pointer[set] }

// Blocked reports whether an aircraft is blocked by icao24 or registration.
func (l *List) Blocked(icao string, registration *string) bool {
	s := l.p.Load()
	if s == nil {
		return false
	}
	if s.icao[strings.ToLower(icao)] {
		return true
	}
	return registration != nil && s.reg[store.NormalizeRegistration(*registration)]
}

// Replace installs a new list and returns the icao24 addresses that were not blocked before.
func (l *List) Replace(icao, reg map[string]bool) (added []string) {
	old := l.p.Swap(&set{icao: icao, reg: reg})
	for i := range icao {
		if old == nil || !old.icao[i] {
			added = append(added, i)
		}
	}
	return added
}

// Len is the number of blocked icao24 addresses.
func (l *List) Len() int {
	if s := l.p.Load(); s != nil {
		return len(s.icao)
	}
	return 0
}

// Loaded reports whether a list has been installed.
func (l *List) Loaded() bool { return l.p.Load() != nil }

var (
	icaoRe = regexp.MustCompile(`^[0-9a-f]{6}$`)
	regRe  = regexp.MustCompile(`^[A-Z0-9-]{2,10}$`)
)

// ParseLADD reads a CSV with a header row containing an icao24 column (aliases: icao, hex,
// mode_s_code_hex) and/or a registration column (aliases: tail, tail_number, n_number). Values
// in an n_number column get the "N" prefix if missing. Invalid lines are counted, not fatal.
func ParseLADD(r io.Reader) (entries []store.LADDEntry, invalid int, err error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	head, err := cr.Read()
	if err != nil {
		return nil, 0, fmt.Errorf("ladd: header: %w", err)
	}
	icaoCol, regCol, nNumber := -1, -1, false
	for i, h := range head {
		switch strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\xef\xbb\xbf"))) {
		case "icao24", "icao", "hex", "mode_s_code_hex":
			icaoCol = i
		case "registration", "tail", "tail_number":
			regCol = i
		case "n_number":
			regCol, nNumber = i, true
		}
	}
	if icaoCol < 0 && regCol < 0 {
		return nil, 0, errors.New("ladd: no icao24 or registration column")
	}
	seen := map[store.LADDEntry]bool{}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, invalid, fmt.Errorf("ladd: %w", err)
		}
		var e store.LADDEntry
		if icaoCol >= 0 && icaoCol < len(rec) {
			if v := strings.ToLower(strings.TrimSpace(rec[icaoCol])); icaoRe.MatchString(v) {
				e.Icao24 = v
			}
		}
		if regCol >= 0 && regCol < len(rec) {
			v := store.NormalizeRegistration(rec[regCol])
			if nNumber && v != "" && !strings.HasPrefix(v, "N") {
				v = "N" + v
			}
			if regRe.MatchString(v) {
				e.Registration = v
			}
		}
		if e == (store.LADDEntry{}) {
			invalid++
			continue
		}
		if !seen[e] {
			seen[e] = true
			entries = append(entries, e)
		}
	}
	return entries, invalid, nil
}

// Fetch opens a LADD source: an https:// (or http:// for local tests) URL or a file path.
func Fetch(ctx context.Context, src string) (io.ReadCloser, error) {
	if strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "http://") {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			cancel()
			return nil, fmt.Errorf("ladd: HTTP %d", resp.StatusCode)
		}
		return readCloser{io.LimitReader(resp.Body, 64<<20), func() error { cancel(); return resp.Body.Close() }}, nil
	}
	return os.Open(src)
}

type readCloser struct {
	io.Reader
	close func() error
}

func (r readCloser) Close() error { return r.close() }

// NextRun returns the next daily run time at hh:mm UTC strictly after now.
func NextRun(now time.Time, hh, mm int) time.Time {
	now = now.UTC()
	t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, time.UTC)
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}
