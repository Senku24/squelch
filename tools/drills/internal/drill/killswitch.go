package drill

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// KillswitchConfig drives the kill-switch drill.
type KillswitchConfig struct {
	Feed          string
	Storefront    string
	PollEvery     time.Duration // player poll interval
	Grace         time.Duration // how long a new-URL refusal may take ("immediately")
	StopDeadline  time.Duration // playback must end within this (60 s)
	RestoreWithin time.Duration // after re-enable, playback must work again within this
	NoRestore     bool
	Reason        string
	Audit         func(ctx context.Context, feed string, since time.Time) (int, error) // optional audit_log check
}

var reSegLine = regexp.MustCompile(`^[a-z]+/(\d+)\.m4s$`)

// latestMSN returns the newest complete segment in a media playlist (-1 if none).
func latestMSN(body []byte) int {
	last := -1
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		if m := reSegLine.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > last {
				last = n
			}
		}
	}
	return last
}

// player keeps an existing session alive the way a real client does: continuing requests
// (playlist reload with _HLS_msn, the newest segment), which the origin allows until
// exp + 3600 s, so only the kill switch can stop it.
type player struct {
	api      *API
	url      string // media playlist from the grant
	every    time.Duration
	mu       sync.Mutex
	okPolls  int
	stopped  time.Time
	stopCode int
	lastMSN  int
	errs     []string
}

func (p *player) segURL(msn int) string {
	i := strings.LastIndexByte(p.url, '/')
	codec := strings.TrimSuffix(p.url[i+1:], ".m3u8")
	if q := strings.IndexByte(codec, '?'); q >= 0 {
		codec = codec[:q]
	}
	return fmt.Sprintf("%s/%s/%d.m4s", p.url[:i], codec, msn)
}

func (p *player) poll(ctx context.Context) {
	t := time.NewTicker(p.every)
	defer t.Stop()
	for {
		p.mu.Lock()
		msn := p.lastMSN
		p.mu.Unlock()
		u := p.url
		if msn >= 0 {
			sep := "?"
			if strings.Contains(u, "?") {
				sep = "&"
			}
			u = fmt.Sprintf("%s%s_HLS_msn=%d", u, sep, msn)
		}
		r, err := p.api.Get(ctx, u)
		if ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		switch {
		case err != nil:
			p.errs = append(p.errs, err.Error())
		case r.Status == http.StatusOK:
			if n := latestMSN(r.Body); n >= 0 {
				p.lastMSN = n
				// Fetch the newest segment too; a refused segment also means playback stopped.
				if sr, err := p.api.Get(ctx, p.segURL(n)); err == nil && isRefusal(sr.Status) {
					p.markStopped(sr.Status)
				}
			}
			if p.stopped.IsZero() {
				p.okPolls++
			}
		case isRefusal(r.Status):
			p.markStopped(r.Status)
		default: // 503 blocking timeout and the like: transient
			p.errs = append(p.errs, fmt.Sprintf("HTTP %d", r.Status))
		}
		done := !p.stopped.IsZero()
		p.mu.Unlock()
		if done {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *player) markStopped(code int) {
	if p.stopped.IsZero() {
		p.stopped, p.stopCode = time.Now(), code
	}
}

func isRefusal(code int) bool {
	return code == http.StatusForbidden || code == http.StatusNotFound || code == http.StatusGone
}

func (p *player) errors() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.errs...)
}

func (p *player) state() (ok int, stopped time.Time, code int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.okPolls, p.stopped, p.stopCode
}

// Killswitch runs the drill. It always tries to restore the feed to live (unless NoRestore),
// even when an earlier step failed, because the feed was live when the drill started.
func Killswitch(ctx context.Context, api *API, cfg KillswitchConfig) *Result {
	res := newResult("killswitch")
	if api.AdminToken == "" {
		res.step("admin token", false, "set SQUELCH_ADMIN_TOKEN (admin role) to call /v1/admin/feeds/{id}/legal-status")
		return res
	}
	token, err := api.Session(ctx, cfg.Storefront)
	if !res.step("session", err == nil, "%v", errOr(err, "anonymous session minted")) {
		return res
	}
	r, url, err := api.Stream(ctx, token, cfg.Feed)
	if err != nil || r.Status != http.StatusOK || url == "" {
		res.step("preflight stream grant", false, "feed must be live before the drill: %v HTTP %d %s", err, r.Status, r.Body)
		return res
	}
	res.step("preflight stream grant", true, "got %s", redact(url))

	pctx, stopPlayer := context.WithCancel(ctx)
	defer stopPlayer()
	pl := &player{api: api, url: url, every: cfg.PollEvery, lastMSN: -1}
	go pl.poll(pctx)
	warm := time.Now().Add(30 * time.Second)
	for {
		ok, stopped, code := pl.state()
		if ok >= 2 {
			res.step("player playing", true, "%d successful polls", ok)
			break
		}
		if !stopped.IsZero() || time.Now().After(warm) {
			res.step("player playing", false, "playback never started (refusal HTTP %d, errors %v)", code, pl.errors())
			return res
		}
		time.Sleep(200 * time.Millisecond)
	}

	restored := false
	restore := func() {
		if cfg.NoRestore || restored {
			return
		}
		restored = true
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.RestoreWithin+30*time.Second)
		defer cancel()
		rr, err := api.SetLegalStatus(rctx, cfg.Feed, "live", "kill-switch drill: restore")
		if !res.step("re-enable feed (live)", err == nil && (rr.Status == http.StatusNoContent || rr.Status == http.StatusOK), "HTTP %d %v %s", rr.Status, err, rr.Body) {
			return
		}
		t0 := time.Now()
		deadline := t0.Add(cfg.RestoreWithin)
		for time.Now().Before(deadline) {
			sr, u, err := api.Stream(rctx, token, cfg.Feed)
			if err == nil && sr.Status == http.StatusOK && u != "" {
				if pr, err := api.Get(rctx, u); err == nil && pr.Status == http.StatusOK {
					res.Timings["restore_to_playable"] = time.Since(t0).Round(time.Millisecond).String()
					res.step("playback restored", true, "new grant plays after %s", time.Since(t0).Round(time.Millisecond))
					return
				}
			}
			time.Sleep(time.Second)
		}
		res.step("playback restored", false, "feed did not become playable within %s after re-enable", cfg.RestoreWithin)
	}
	defer restore()

	t0 := time.Now()
	kr, err := api.SetLegalStatus(ctx, cfg.Feed, "disabled", cfg.Reason)
	if !res.step("disable feed (kill switch)", err == nil && (kr.Status == http.StatusNoContent || kr.Status == http.StatusOK), "HTTP %d %v %s", kr.Status, err, kr.Body) {
		return res
	}

	// New stream URLs must be refused immediately.
	var first Response
	refusedAt := time.Time{}
	for attempt := 0; ; attempt++ {
		sr, _, err := api.Stream(ctx, token, cfg.Feed)
		if attempt == 0 {
			first = sr
		}
		if err == nil && sr.Status != http.StatusOK {
			refusedAt = time.Now()
			break
		}
		if time.Since(t0) > cfg.Grace {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if refusedAt.IsZero() {
		res.step("new stream URLs refused", false, "still issuing URLs %s after disable", cfg.Grace)
	} else {
		res.Timings["disable_to_refusal"] = refusedAt.Sub(t0).Round(time.Millisecond).String()
		res.step("new stream URLs refused", true, "first request after disable: HTTP %d %s; refused after %s",
			first.Status, first.Problem(), refusedAt.Sub(t0).Round(time.Millisecond))
	}
	fr, err := api.Feed(ctx, token, cfg.Feed)
	res.step("feed hidden from /v1/feeds/{id}", err == nil && fr.Status == http.StatusNotFound, "HTTP %d %v", fr.Status, err)

	// Existing playback must end within StopDeadline.
	deadline := t0.Add(cfg.StopDeadline)
	for {
		_, stopped, code := pl.state()
		if !stopped.IsZero() {
			el := stopped.Sub(t0)
			res.Timings["disable_to_playback_stop"] = el.Round(time.Millisecond).String()
			res.step("existing playback stopped", el <= cfg.StopDeadline, "origin refused with HTTP %d after %s (limit %s)", code, el.Round(time.Millisecond), cfg.StopDeadline)
			break
		}
		if time.Now().After(deadline) {
			res.step("existing playback stopped", false, "still playing %s after disable", cfg.StopDeadline)
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	stopPlayer()

	if cfg.Audit != nil {
		n, err := cfg.Audit(ctx, cfg.Feed, t0.Add(-5*time.Second))
		res.step("audit_log entry written", err == nil && n > 0, "%d rows since disable %v", n, errOr(err, ""))
	}
	restore()
	return res
}

func errOr(err error, ok string) any {
	if err != nil {
		return err
	}
	return ok
}

// redact hides the signature in a stream URL before it is logged.
func redact(u string) string {
	i := strings.Index(u, "/v1/live/")
	if i < 0 {
		return u
	}
	parts := strings.Split(u[i:], "/")
	if len(parts) > 5 {
		parts[5] = "<token>"
	}
	return u[:i] + strings.Join(parts, "/")
}
