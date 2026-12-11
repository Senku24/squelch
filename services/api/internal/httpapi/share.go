package httpapi

// Public, privacy-safe share views for apps/web-share (GET /v1/share/clips/{slug},
// GET /v1/share/events/{event_id}). They never carry icao24, registration, operator, owner or
// position data, and drop transmissions attributed to blocked aircraft.

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

const shareMaxLines = 12

// GetShareClipsSlug serves the public clip share view. Expired clips are 410.
func (s *Server) GetShareClipsSlug(w http.ResponseWriter, r *http.Request, slug string) {
	if !slugRe.MatchString(slug) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such clip")
		return
	}
	ctx := r.Context()
	c, err := s.d.Store.ShareClip(ctx, slug)
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such clip")
		return
	case errors.Is(err, store.ErrGone):
		problem.Write(w, http.StatusGone, problem.NotFound, "this clip has expired")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	out := contracts.ShareClip{
		Slug: c.Slug, Status: contracts.ShareClipStatusRendering, From: c.From.UTC(), To: c.To.UTC(), ExpiresAt: c.ExpiresAt.UTC(),
	}
	out.Feed, out.Airport = shareFeed(c.Feed)
	if c.Status == "ready" {
		out.Status = contracts.ShareClipStatusReady
		ttl := min(s.d.Clips.URLTTL, time.Until(c.ExpiresAt))
		if c.AudioURI != nil {
			if u := s.presign(ctx, *c.AudioURI, ttl); u != "" {
				out.AudioUrl = &u
			}
		}
		if c.VideoURI != nil {
			if u := s.presign(ctx, *c.VideoURI, ttl); u != "" {
				out.VideoUrl = &u
			}
		}
	}
	lines, err := s.d.Store.ShareLines(ctx, c.FeedID, c.From, c.To, shareMaxLines)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	tx := shareLines(lines, c.From, c.Feed.FacilityName)
	out.Transmissions = &tx
	w.Header().Set("Cache-Control", "public, max-age=30")
	writeJSON(w, http.StatusOK, out)
}

// GetShareEventsEventId serves the public event share view (published events only).
func (s *Server) GetShareEventsEventId(w http.ResponseWriter, r *http.Request, eventID openapi_types.UUID) {
	ctx := r.Context()
	e, err := s.d.Store.ShareEvent(ctx, eventID.String())
	switch {
	case errors.Is(err, store.ErrNotFound):
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such event")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	id, err := uuid.Parse(e.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	vc := int(e.ViewCount)
	out := contracts.ShareEvent{
		Id: id, Type: contracts.ShareEventType(e.Type), Severity: contracts.ShareEventSeverity(e.Severity), Title: e.Title,
		Summary: e.Summary, Quote: e.Quote, DetectedAt: e.DetectedAt.UTC(), PublishedAt: e.PublishedAt, ViewCount: &vc,
	}
	facility := ""
	if e.Feed != nil {
		out.Feed, out.Airport = shareFeed(*e.Feed)
		facility = e.Feed.FacilityName
	}
	lines, err := s.d.Store.ShareEventLines(ctx, e.ID, 6)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	start := e.DetectedAt
	if e.ReplayFrom != nil {
		start = *e.ReplayFrom
	} else if len(lines) > 0 {
		start = lines[0].Start
	}
	tx := shareLines(lines, start, facility)
	out.Transcript = &tx
	w.Header().Set("Cache-Control", "public, max-age=30")
	writeJSON(w, http.StatusOK, out)
}

func shareFeed(f store.ShareFeedRow) (*contracts.ShareFeed, *contracts.ShareAirport) {
	var feed *contracts.ShareFeed
	if f.Label != "" {
		feed = &contracts.ShareFeed{Label: f.Label, Kind: ptr(f.Kind), FrequencyMhz: ptr(fmt.Sprintf("%.3f", float64(f.FrequencyKHz)/1000))}
	}
	var ap *contracts.ShareAirport
	if f.AirportICAO != nil && f.AirportName != nil {
		ap = &contracts.ShareAirport{Icao: *f.AirportICAO, Iata: f.AirportIATA, Name: *f.AirportName, City: f.AirportCity}
		if f.Market != nil {
			m := contracts.Market(*f.Market)
			ap.Market = &m
		}
	}
	return feed, ap
}

// shareLines labels ATC with the facility name and pilots with the spoken callsign only when the
// attribution was confident and not blocked (store.ShareLine.Callsign); otherwise no label.
func shareLines(lines []store.ShareLine, start time.Time, facility string) []contracts.ShareTransmission {
	out := make([]contracts.ShareTransmission, 0, len(lines))
	for _, l := range lines {
		t := contracts.ShareTransmission{OffsetMs: max(0, int(l.Start.Sub(start).Milliseconds())), Text: l.Text}
		if l.End != nil {
			d := int(l.End.Sub(l.Start).Milliseconds())
			t.DurationMs = &d
		}
		switch l.Role {
		case "atc":
			t.SpeakerRole = contracts.ShareTransmissionSpeakerRoleAtc
			if facility != "" {
				t.SpeakerLabel = ptr(facility)
			}
		case "pilot":
			t.SpeakerRole = contracts.ShareTransmissionSpeakerRolePilot
			t.SpeakerLabel = l.Callsign
		default:
			t.SpeakerRole = contracts.ShareTransmissionSpeakerRoleUnknown
		}
		out = append(out, t)
	}
	return out
}
