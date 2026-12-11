package follow

import (
	"testing"

	"github.com/squelch/squelch/services/api/internal/store"
)

// The checked-in dev geometry parses and covers the WP11 acceptance scenarios: SFO tower on
// short final, NorCal on approach, and the uncarried ZOA sector north (gap).
func TestDataFacilities(t *testing.T) {
	files, err := ReadFacilityFiles("../../../../data/facilities")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 4 {
		t.Fatalf("expected the seed facilities, got %d files", len(files))
	}
	ids := map[string]string{}
	var facs []store.FacilityRow
	lat, lon, elev := 37.6213, -122.3790, 13
	for _, f := range files {
		id := "fac-" + f.Ident
		ids[f.Ident] = id
		row := store.FacilityRow{ID: id, Kind: f.Kind, Ident: f.Ident, Name: f.Ident, Geometry: f.Geometry}
		if f.Ident == "KSFO" {
			row.AirportICAO, row.AirportLat, row.AirportLon, row.ElevationFt = sp("KSFO"), &lat, &lon, &elev
		}
		facs = append(facs, row)
	}
	feeds := []store.FollowFeedRow{
		{ID: "tower", FacilityID: ids["KSFO"], Kind: "tower", Label: "SFO Tower", FrequencyKHz: 120500},
		{ID: "app", FacilityID: ids["NCT"], Kind: "approach", Label: "NorCal Approach", FrequencyKHz: 135650},
		{ID: "ctr", FacilityID: ids["ZOA"], Kind: "center", Label: "Oakland Center", FrequencyKHz: 132800},
	}
	idx, errs := BuildIndex(facs, feeds)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	cases := []struct {
		p    Position
		want string
	}{
		{Position{Lat: 37.6117, Lon: -122.3573, AltFt: 400, HasAlt: true, Phase: "landing"}, "feed:tower"},
		{Position{Lat: 37.5476, Lon: -122.2025, AltFt: 2700, HasAlt: true, Phase: "approach"}, "feed:app"},
		{Position{Lat: 36.5, Lon: -120.5, AltFt: 35000, HasAlt: true, Phase: "cruise"}, "feed:ctr"},
	}
	for _, c := range cases {
		if got := idx.Controlling(c.p).Key(); got != c.want {
			t.Errorf("%+v: %s want %s", c.p, got, c.want)
		}
	}
	if d := idx.Controlling(Position{Lat: 40, Lon: -122, AltFt: 35000, HasAlt: true, Phase: "cruise"}); d.Feed != nil || d.Facility == nil {
		t.Errorf("north of 38.5 must be a gap, got %s", d.Key())
	}
}
