# Night airport map style (MapLibre)

Render with MapLibre Native (iOS/Android). Data: OpenStreetMap `aeroway=*` features (runway, taxiway, apron, hangar, terminal, holding_position, aerodrome) extracted per covered airport into vector tiles (`tools/tiles/` with tilemaker or planetiler), plus a low-detail world basemap (OSM-derived, e.g. Protomaps). Attribute "© OpenStreetMap contributors" and "Aircraft data © adsb.lol contributors, ODbL" in the map corner.

| Layer (bottom to top) | Source filter | Paint |
| --- | --- | --- |
| background | — | `#0E1524` (water) |
| land | landcover/landuse | `#161F31` |
| aerodrome area | `aeroway=aerodrome` | fill `#1B2638` |
| grass / infield | landuse=grass inside aerodrome | fill `#2E5546` |
| apron | `aeroway=apron` | fill `#1B2638` |
| taxiway surface | `aeroway=taxiway` (width tag) | line `#2A3142`, width by zoom |
| runway surface | `aeroway=runway` | line `#2A3142`, width from `width` tag (default 45 m), round caps off |
| runway centreline | runway | dashed `#E9EEF7`, 1.5 px, dash 14/12 |
| threshold markings | generated piano keys at runway ends | `#E9EEF7` |
| taxiway centreline | `aeroway=taxiway` | line `#D9A441`, 1.4 px |
| hold-short bars | `aeroway=holding_position` | line `#D9A441`, 2.5 px across the taxiway |
| buildings | `aeroway=terminal|hangar`, building | fill `#252E40`; 3D extrusion `#323C52` in 3D mode |
| tower | `man_made=tower` + `tower:type=aircraft_control` | custom symbol: tower glyph with cyan cab |
| runway labels | runway `ref` split per end | Inter 700 10, `#AEB8C8`, along line at each end |
| taxiway labels | taxiway `ref` | Inter 700 9, `#D9A441` |
| aircraft (runtime layer) | fused positions | white silhouette, 1.6 px `#11131B` outline, rotated by track |
| trails (runtime) | followed/emergency/talking | violet / red 2.5–4 px; dashed cyan for talking aircraft path |
| halos (runtime) | talking or followed aircraft | animated stroke rings (see DESIGN_SYSTEM motion) |
| tags (runtime) | all aircraft at zoom ≥ 13; talking/followed always | paper tag with ink outline |
| balloons (native views) | current transmissions | anchored to screen point of tower or aircraft, clamped inside the safe map area above the bottom sheet |

3D mode: pitch 55°, buildings extruded, camera transition 700 ms critically damped. Weather overlay (later): METAR-driven rain/snow particle layer and visibility haze tint at 20% opacity, off by default.
