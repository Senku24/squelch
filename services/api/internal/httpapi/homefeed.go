package httpapi

// GET /v1/feed/home (WP10): ranked event cards (internal/homefeed), busy airports, banter, top
// replays, pinned feeds at the home airport. UK and India editions add "live traffic" airports
// without audio (none can exist there) and still see US/CA events (MARKETS_AND_LEGAL rule 5).

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	contracts "github.com/squelch/squelch/packages/contracts/go"
	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/homefeed"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

const (
	happeningWindow = 6 * time.Hour
	banterWindow    = 24 * time.Hour
	topWindow       = 7 * 24 * time.Hour
	busyFactor      = 1.5
	sectionCards    = 20
	busyAirports    = 10
	trafficAirports = 30
	pinnedFeeds     = 10
)

// homeData is the user-independent part of the home feed, cached per edition.
type homeData struct {
	at        time.Time
	happening []contracts.Event
	banter    []contracts.Event
	top       []contracts.Event
	busy      []store.AirportCard
	traffic   []store.AirportCard // UK/IN editions
	points    map[string]homefeed.Point
}

type homeCache struct {
	mu sync.Mutex
	m  map[string]*homeData
}

func newHomeCache() *homeCache { return &homeCache{m: map[string]*homeData{}} }

// InvalidateHome drops the cached home feed (an event was published). Safe to call from the
// fan-out tailer for events.confirmed.
func (s *Server) InvalidateHome() {
	s.home.mu.Lock()
	s.home.m = map[string]*homeData{}
	s.home.mu.Unlock()
}

func (s *Server) eventPublished(contracts.Event) { s.InvalidateHome() }

func (s *Server) homeData(ctx context.Context, edition string) (*homeData, error) {
	now := s.d.Now()
	s.home.mu.Lock()
	d := s.home.m[edition]
	s.home.mu.Unlock()
	if d != nil && now.Sub(d.at) < s.d.HomeCacheTTL {
		return d, nil
	}
	st := s.d.Store
	d = &homeData{at: now}
	var err error
	if d.happening, err = st.HomeEvents(ctx, now.Add(-happeningWindow), false, 100); err != nil {
		return nil, err
	}
	if d.banter, err = st.HomeEvents(ctx, now.Add(-banterWindow), true, 50); err != nil {
		return nil, err
	}
	if d.top, err = st.TopReplays(ctx, now.Add(-topWindow), sectionCards); err != nil {
		return nil, err
	}
	if d.busy, err = st.BusyAirports(ctx, now, busyFactor, busyAirports); err != nil {
		return nil, err
	}
	if edition == "UK" || edition == "IN" {
		if d.traffic, err = st.EditionAirports(ctx, edition, trafficAirports); err != nil {
			return nil, err
		}
	}
	icaos := map[string]bool{}
	for _, list := range [][]contracts.Event{d.happening, d.banter, d.top} {
		for _, e := range list {
			if e.AirportIcao != nil {
				icaos[*e.AirportIcao] = true
			}
		}
	}
	keys := make([]string, 0, len(icaos))
	for k := range icaos {
		keys = append(keys, k)
	}
	pts, err := st.AirportPoints(ctx, keys)
	if err != nil {
		return nil, err
	}
	d.points = make(map[string]homefeed.Point, len(pts))
	for k, p := range pts {
		d.points[k] = homefeed.Point{Lat: p.Lat, Lon: p.Lon}
	}
	s.home.mu.Lock()
	s.home.m[edition] = d
	s.home.mu.Unlock()
	return d, nil
}

func toAirport(c store.AirportCard) contracts.Airport {
	m := contracts.Market(c.Market)
	lat, lon := float32(c.Lat), float32(c.Lon)
	return contracts.Airport{Icao: ptr(c.ICAO), Iata: c.IATA, Name: ptr(c.Name), City: ptr(c.City), Market: &m,
		Lat: &lat, Lon: &lon, HasAudio: ptr(c.HasAudio), AircraftInAir: c.AircraftInAir}
}

type homeSection = struct {
	Airports *[]contracts.Airport          `json:"airports,omitempty"`
	Cards    *[]contracts.Event            `json:"cards,omitempty"`
	Id       *contracts.HomeFeedSectionsId `json:"id,omitempty"`
	Title    *string                       `json:"title,omitempty"`
}

func cardSection(id contracts.HomeFeedSectionsId, title string, evs []contracts.Event) homeSection {
	if len(evs) > sectionCards {
		evs = evs[:sectionCards]
	}
	return homeSection{Id: &id, Title: &title, Cards: &evs}
}

func airportSection(id contracts.HomeFeedSectionsId, title string, cs []store.AirportCard) homeSection {
	list := make([]contracts.Airport, 0, len(cs))
	for _, c := range cs {
		list = append(list, toAirport(c))
	}
	return homeSection{Id: &id, Title: &title, Airports: &list}
}

// GetFeedHome returns the ranked home feed.
func (s *Server) GetFeedHome(w http.ResponseWriter, r *http.Request, params contracts.GetFeedHomeParams) {
	ctx := r.Context()
	userID := auth.FromContext(ctx).UserID()
	var near *homefeed.Point
	if params.Near != nil {
		lat, lon, ok := parseLatLon(*params.Near)
		if !ok {
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "near must be lat,lon")
			return
		}
		near = &homefeed.Point{Lat: lat, Lon: lon}
	}
	u, err := s.d.Store.User(ctx, userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	edition := u.Market
	if params.Edition != nil {
		switch e := strings.ToUpper(string(*params.Edition)); e {
		case "US", "CA", "UK", "IN":
			edition = e
		default:
			problem.Write(w, http.StatusBadRequest, problem.InvalidRequest, "edition must be US, CA, UK or IN")
			return
		}
	}
	d, err := s.homeData(ctx, edition)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	pinnedAirports := map[string]bool{}
	pinned := []contracts.Feed{}
	if u.HomeFeedID != nil {
		home, err := s.d.Store.HomeAirport(ctx, userID)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if home != "" {
			pinnedAirports[home] = true
		}
		fs, err := s.d.Store.ListFeeds(ctx, store.FeedQuery{AirportOf: *u.HomeFeedID, Limit: pinnedFeeds})
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		for _, f := range fs {
			pinned = append(pinned, toFeed(f))
		}
	}
	rc := homefeed.Context{Now: s.d.Now(), Pinned: pinnedAirports, Near: near, Airports: d.points}

	sections := []homeSection{}
	if edition == "UK" || edition == "IN" {
		sections = append(sections, airportSection(contracts.HomeFeedSectionsIdLiveTraffic, "Live traffic", d.traffic))
	}
	if len(d.happening) > 0 {
		sections = append(sections, cardSection(contracts.HomeFeedSectionsIdHappeningNow, "Happening now", homefeed.Rank(d.happening, rc)))
	}
	if len(d.busy) > 0 {
		sections = append(sections, airportSection(contracts.HomeFeedSectionsIdBusyNow, "Busy now", d.busy))
	}
	if len(d.banter) > 0 {
		sections = append(sections, cardSection(contracts.HomeFeedSectionsIdBanter, "Banter", homefeed.Rank(d.banter, rc)))
	}
	if len(d.top) > 0 {
		sections = append(sections, cardSection(contracts.HomeFeedSectionsIdTopReplays, "Top replays this week", d.top))
	}
	writeJSON(w, http.StatusOK, contracts.HomeFeed{Pinned: &pinned, Sections: &sections, NextCursor: nil})
}
