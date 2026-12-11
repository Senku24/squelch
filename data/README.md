# Data sources

| Data | Source | Licence / terms | Used for |
| --- | --- | --- | --- |
| US airports, frequencies, facilities, airspace | FAA NASR 28-day subscription (APT, FRQ, TWR, ARTCC, airspace shapefiles) | US government public domain | Airports, feed frequencies, AutoSwitch geometry |
| Canadian airports and frequencies | Nav Canada Canada Flight Supplement / Designated Airspace Handbook (check licence before bundling) | Nav Canada terms | Canadian feeds, ACC geometry |
| UK and Indian airports (maps only) | OurAirports (public domain) + OpenStreetMap | Public domain / ODbL | Airport list and maps for UK and India editions |
| Airport geometry (runways, taxiways, aprons, buildings) | OpenStreetMap aeroway features | ODbL, attribute "© OpenStreetMap contributors" | Night map vector tiles |
| ADS-B positions | Own receivers; adsb.lol API | Own data; ODbL (attribute "Aircraft data © adsb.lol contributors, ODbL") | Live map, attribution, follow |
| Aircraft registry (type, registration) | FAA Releasable Aircraft Database; Transport Canada CCARCS | Public | Aircraft type and category |
| Block list | FAA LADD (licensed access), owner requests, privacy requests | FAA terms | Privacy filtering |
| TFRs | FAA TFR feed | Public | TFR events |
| Airline telephony | `data/telephony.csv` (seed; extend from ICAO Doc 8585 references you are licensed to use) | Internal | Callsign parsing |

Do not use LiveATC, Broadcastify, FlightAware, Flightradar24 or ADS-B Exchange community data in production.

Load scripts live in `tools/loaders/` (create them): `nasr_load`, `ourairports_load`, `osm_aeroway_tiles`, `faa_registry_load`, `ladd_load`, `telephony_load`.

## `telephony.csv`

Columns `telephony,icao,iata,country` (IATA may be empty). One row per spoken designator; an airline may have several rows (e.g. Republic: `REPUBLIC` and its radio telephony `BRICKYARD`). The ASR normaliser (`services/asr/squelch_asr/normalize/telephony.py`) matches telephony ignoring spaces, so `SKYWEST`, `Sky West` and `SkyWest` are the same. Covers the simulator scenario airlines (UAL, ASA, SWA, SKW, DAL, AAL) plus major US/Canadian carriers, cargo operators and the international airlines most heard at covered airports.

## Facility geometry (AutoSwitch)

`data/facilities/<ident>.json` holds the geometry and frequencies the AutoSwitch engine
(`services/api/internal/follow`) uses to decide which facility controls an aircraft. Each file is
`{"kind", "ident", "geometry"}`; `geometry` is stored in `facility.geometry_geojson` and is one of:

- `Point` + `radius_nm` (airport: tower radius, default 5 nm), optional `tower_ceiling_agl_ft`
  (default 2500), `surface` (ring of `[lon, lat]`) or `surface_radius_nm` (default 2), and
  `frequencies` (`[{kind, label, frequency_khz}]`).
- `Circle` (`center`, `radius_nm`) or `Polygon`, with `min_alt_ft` / `max_alt_ft`.
- `FeatureCollection` whose features carry `properties`: `role` (`surface` | `tower` | `sector`,
  default sector), `name`, `min_alt_ft`, `max_alt_ft`, `frequency_khz`, `feed_kind`.

A sector whose frequency has no live feed is a **gap**: followers see the next covered facility
and an ETA instead of a wrong feed. Dev data is simplified (rectangles); production geometry comes
from FAA NASR / Nav Canada (see the table above). Load with:

```
go run ./services/api/cmd/facilities -dir data/facilities   # DATABASE_URL must be set
```

`db/seed/dev.sql` carries the same geometry for the seed airports.
