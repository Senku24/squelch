package follow

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/squelch/squelch/services/api/internal/store"
)

// Defaults for geometry fields a facility leaves out.
const (
	DefaultTowerRadiusNM   = 5.0
	DefaultTowerCeilingAGL = 2500
	DefaultSurfaceRadiusNM = 2.0
	freqToleranceKHz       = 5
)

// Freq is a published frequency of a facility (carried by one of our feeds or not).
type Freq struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	KHz   int    `json:"frequency_khz"`
}

// Sector is one controlled volume: a polygon or circle with an altitude band (ft MSL).
type Sector struct {
	Name           string
	Ring           []LonLat
	CircleLat      float64
	CircleLon      float64
	CircleNM       float64
	MinAlt, MaxAlt int
	FreqKHz        int    // 0: use the facility's feed of FeedKind
	FeedKind       string // approach | departure | center | ...
	area           float64
}

func (s *Sector) contains(lat, lon float64, alt int) bool {
	if alt < s.MinAlt || alt > s.MaxAlt {
		return false
	}
	if s.CircleNM > 0 {
		return DistanceNM(lat, lon, s.CircleLat, s.CircleLon) <= s.CircleNM
	}
	return InRing(s.Ring, lat, lon)
}

// Facility is an airport, TRACON or ARTCC/ACC with its AutoSwitch geometry.
type Facility struct {
	ID, Kind, Ident, Name, Market, AirportICAO string
	Lat, Lon                                   float64
	HasPoint                                   bool
	ElevationFt                                int
	TowerRadiusNM                              float64
	TowerCeilingAGL                            int
	Surface                                    []LonLat
	SurfaceRadiusNM                            float64
	Sectors                                    []Sector
	Freqs                                      []Freq
}

// Feed is a live feed AutoSwitch may tune to.
type Feed struct {
	ID, FacilityID, Kind, Label string
	KHz                         int
}

// Index holds facilities and live feeds for decisions. Immutable once built.
type Index struct {
	Facilities []*Facility
	byID       map[string]*Facility
	feeds      map[string]*Feed   // by id
	byFac      map[string][]*Feed // by facility id
}

// geometry is facility.geometry_geojson (see data/README.md "Facility geometry").
type geometry struct {
	Type            string          `json:"type"`
	Coordinates     json.RawMessage `json:"coordinates"`
	Center          []float64       `json:"center"`
	RadiusNM        float64         `json:"radius_nm"`
	MinAlt          *int            `json:"min_alt_ft"`
	MaxAlt          *int            `json:"max_alt_ft"`
	FreqKHz         int             `json:"frequency_khz"`
	FeedKind        string          `json:"feed_kind"`
	Name            string          `json:"name"`
	TowerCeilingAGL int             `json:"tower_ceiling_agl_ft"`
	Surface         []LonLat        `json:"surface"`
	SurfaceRadiusNM float64         `json:"surface_radius_nm"`
	Frequencies     []Freq          `json:"frequencies"`
	Features        []geoFeature    `json:"features"`
}

type geoFeature struct {
	Geometry   geometry `json:"geometry"`
	Properties struct {
		Role            string  `json:"role"` // surface | tower | sector (default)
		Name            string  `json:"name"`
		MinAlt          *int    `json:"min_alt_ft"`
		MaxAlt          *int    `json:"max_alt_ft"`
		FreqKHz         int     `json:"frequency_khz"`
		FeedKind        string  `json:"feed_kind"`
		RadiusNM        float64 `json:"radius_nm"`
		TowerCeilingAGL int     `json:"tower_ceiling_agl_ft"`
	} `json:"properties"`
}

func band(min, max *int) (int, int) {
	lo, hi := -2000, 99999
	if min != nil {
		lo = *min
	}
	if max != nil && *max > 0 {
		hi = *max
	}
	return lo, hi
}

func ring(raw json.RawMessage) ([]LonLat, error) {
	var rings [][]LonLat
	if err := json.Unmarshal(raw, &rings); err != nil || len(rings) == 0 || len(rings[0]) < 3 {
		return nil, fmt.Errorf("polygon needs an outer ring")
	}
	return rings[0], nil
}

func point(raw json.RawMessage) (lat, lon float64, ok bool) {
	var c []float64
	if json.Unmarshal(raw, &c) != nil || len(c) < 2 {
		return 0, 0, false
	}
	return c[1], c[0], true
}

func defaultFeedKind(facilityKind string) string {
	switch facilityKind {
	case "tracon":
		return "approach"
	case "artcc", "acc":
		return "center"
	}
	return "tower"
}

// parseFacility builds a Facility from a facility row.
func parseFacility(r store.FacilityRow) (*Facility, error) {
	f := &Facility{ID: r.ID, Kind: r.Kind, Ident: r.Ident, Name: r.Name, Market: r.Market,
		TowerRadiusNM: DefaultTowerRadiusNM, TowerCeilingAGL: DefaultTowerCeilingAGL, SurfaceRadiusNM: DefaultSurfaceRadiusNM}
	if r.AirportICAO != nil {
		f.AirportICAO = *r.AirportICAO
	}
	if r.AirportLat != nil && r.AirportLon != nil {
		f.Lat, f.Lon, f.HasPoint = *r.AirportLat, *r.AirportLon, true
	}
	if r.ElevationFt != nil {
		f.ElevationFt = *r.ElevationFt
	}
	if len(r.Geometry) == 0 {
		return f, nil
	}
	var g geometry
	if err := json.Unmarshal(r.Geometry, &g); err != nil {
		return f, fmt.Errorf("facility %s: geometry: %w", r.Ident, err)
	}
	f.Freqs = g.Frequencies
	if g.TowerCeilingAGL > 0 {
		f.TowerCeilingAGL = g.TowerCeilingAGL
	}
	if g.SurfaceRadiusNM > 0 {
		f.SurfaceRadiusNM = g.SurfaceRadiusNM
	}
	if len(g.Surface) >= 3 {
		f.Surface = g.Surface
	}
	kind := g.FeedKind
	if kind == "" {
		kind = defaultFeedKind(r.Kind)
	}
	name := g.Name
	if name == "" {
		name = r.Name
	}
	lo, hi := band(g.MinAlt, g.MaxAlt)
	switch g.Type {
	case "Point":
		if lat, lon, ok := point(g.Coordinates); ok && !f.HasPoint {
			f.Lat, f.Lon, f.HasPoint = lat, lon, true
		}
		if g.RadiusNM > 0 {
			if r.Kind == "airport" {
				f.TowerRadiusNM = g.RadiusNM
			} else if f.HasPoint {
				f.Sectors = append(f.Sectors, Sector{Name: name, CircleLat: f.Lat, CircleLon: f.Lon, CircleNM: g.RadiusNM, MinAlt: lo, MaxAlt: hi, FreqKHz: g.FreqKHz, FeedKind: kind})
			}
		}
	case "Circle":
		if len(g.Center) >= 2 && g.RadiusNM > 0 {
			if !f.HasPoint {
				f.Lat, f.Lon, f.HasPoint = g.Center[1], g.Center[0], true
			}
			f.Sectors = append(f.Sectors, Sector{Name: name, CircleLat: g.Center[1], CircleLon: g.Center[0], CircleNM: g.RadiusNM, MinAlt: lo, MaxAlt: hi, FreqKHz: g.FreqKHz, FeedKind: kind})
		}
	case "Polygon":
		rg, err := ring(g.Coordinates)
		if err != nil {
			return f, fmt.Errorf("facility %s: %w", r.Ident, err)
		}
		f.Sectors = append(f.Sectors, Sector{Name: name, Ring: rg, MinAlt: lo, MaxAlt: hi, FreqKHz: g.FreqKHz, FeedKind: kind, area: ringArea(rg)})
	case "FeatureCollection":
		for i, ft := range g.Features {
			p := ft.Properties
			fk := p.FeedKind
			if fk == "" {
				fk = kind
			}
			nm := p.Name
			if nm == "" {
				nm = fmt.Sprintf("%s sector %d", r.Ident, i+1)
			}
			flo, fhi := band(p.MinAlt, p.MaxAlt)
			switch strings.ToLower(p.Role) {
			case "surface":
				if rg, err := ring(ft.Geometry.Coordinates); err == nil {
					f.Surface = rg
				}
			case "tower":
				if lat, lon, ok := point(ft.Geometry.Coordinates); ok && !f.HasPoint {
					f.Lat, f.Lon, f.HasPoint = lat, lon, true
				}
				if p.RadiusNM > 0 {
					f.TowerRadiusNM = p.RadiusNM
				}
				if p.TowerCeilingAGL > 0 {
					f.TowerCeilingAGL = p.TowerCeilingAGL
				}
			default:
				s := Sector{Name: nm, MinAlt: flo, MaxAlt: fhi, FreqKHz: p.FreqKHz, FeedKind: fk}
				switch ft.Geometry.Type {
				case "Polygon":
					rg, err := ring(ft.Geometry.Coordinates)
					if err != nil {
						return f, fmt.Errorf("facility %s %s: %w", r.Ident, nm, err)
					}
					s.Ring, s.area = rg, ringArea(rg)
				case "Point":
					lat, lon, ok := point(ft.Geometry.Coordinates)
					if !ok || p.RadiusNM <= 0 {
						continue
					}
					s.CircleLat, s.CircleLon, s.CircleNM = lat, lon, p.RadiusNM
				default:
					continue
				}
				f.Sectors = append(f.Sectors, s)
			}
		}
		if !f.HasPoint && len(f.Sectors) > 0 && len(f.Sectors[0].Ring) > 0 {
			var sl, so float64
			for _, c := range f.Sectors[0].Ring {
				so, sl = so+c[0], sl+c[1]
			}
			n := float64(len(f.Sectors[0].Ring))
			f.Lat, f.Lon, f.HasPoint = sl/n, so/n, true
		}
	}
	for i := range f.Sectors {
		s := &f.Sectors[i]
		if s.area == 0 && s.CircleNM > 0 {
			s.area = math.Pi * s.CircleNM * s.CircleNM / 3600 // ~deg²
		}
	}
	return f, nil
}

// BuildIndex parses facilities and feeds. Facilities with broken geometry are kept without
// sectors and reported in errs (AutoSwitch degrades to the facilities it understands).
func BuildIndex(facs []store.FacilityRow, feeds []store.FollowFeedRow) (*Index, []error) {
	idx := &Index{byID: map[string]*Facility{}, feeds: map[string]*Feed{}, byFac: map[string][]*Feed{}}
	var errs []error
	for _, r := range facs {
		f, err := parseFacility(r)
		if err != nil {
			errs = append(errs, err)
		}
		idx.Facilities = append(idx.Facilities, f)
		idx.byID[f.ID] = f
	}
	// Airports first, then TRACONs, then centers: the decision order of §2.1.
	order := map[string]int{"airport": 0, "tracon": 1, "artcc": 2, "acc": 2}
	sort.SliceStable(idx.Facilities, func(i, j int) bool { return order[idx.Facilities[i].Kind] < order[idx.Facilities[j].Kind] })
	for _, r := range feeds {
		fd := &Feed{ID: r.ID, FacilityID: r.FacilityID, Kind: r.Kind, Label: r.Label, KHz: r.FrequencyKHz}
		idx.feeds[fd.ID] = fd
		idx.byFac[fd.FacilityID] = append(idx.byFac[fd.FacilityID], fd)
	}
	return idx, errs
}

// Feed returns a live feed by id.
func (x *Index) Feed(id string) *Feed { return x.feeds[id] }

// Facility returns a facility by id.
func (x *Index) Facility(id string) *Facility { return x.byID[id] }

func (x *Index) feedOfKind(facID string, kinds ...string) *Feed {
	for _, k := range kinds {
		for _, f := range x.byFac[facID] {
			if f.Kind == k {
				return f
			}
		}
	}
	return nil
}

func (x *Index) feedOnFreq(facID string, khz int) *Feed {
	for _, f := range x.byFac[facID] {
		if abs(f.KHz-khz) <= freqToleranceKHz {
			return f
		}
	}
	return nil
}

func (f *Facility) freqOfKind(kind string) *Freq {
	for i := range f.Freqs {
		if f.Freqs[i].Kind == kind {
			return &f.Freqs[i]
		}
	}
	return nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// FormatMHz renders kHz as "120.5" style (trailing zeros dropped, at least one decimal).
func FormatMHz(khz int) string {
	s := fmt.Sprintf("%d.%03d", khz/1000, khz%1000)
	s = strings.TrimRight(s, "0")
	if strings.HasSuffix(s, ".") {
		s += "0"
	}
	return s
}
