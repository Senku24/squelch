"""Facility coverage areas for attribution candidates.

Radius by feed kind (docs/BUSINESS_LOGIC.md §1.3): Tower 15 nm, Ground 5 nm, Approach 60 nm,
Center = sector polygon from facility.geometry_geojson.
"""

from __future__ import annotations

import math
from dataclasses import dataclass
from typing import Any

EARTH_NM = 3440.065

RADIUS_BY_KIND: dict[str, float] = {
    "tower": 15.0,
    "ground": 5.0,
    "clearance": 5.0,
    "ramp": 5.0,
    "approach": 60.0,
    "departure": 60.0,
    "other": 15.0,
}
NO_ATTRIBUTION_KINDS = {"atis"}  # broadcasts address no aircraft


def haversine_nm(lat1: float, lon1: float, lat2: float, lon2: float) -> float:
    p1, p2 = math.radians(lat1), math.radians(lat2)
    dp, dl = p2 - p1, math.radians(lon2 - lon1)
    h = math.sin(dp / 2) ** 2 + math.cos(p1) * math.cos(p2) * math.sin(dl / 2) ** 2
    return 2 * EARTH_NM * math.asin(min(1.0, math.sqrt(h)))


def point_in_ring(lon: float, lat: float, ring: list[list[float]]) -> bool:
    inside = False
    n = len(ring)
    j = n - 1
    for i in range(n):
        xi, yi = ring[i][0], ring[i][1]
        xj, yj = ring[j][0], ring[j][1]
        if (yi > lat) != (yj > lat) and lon < (xj - xi) * (lat - yi) / ((yj - yi) or 1e-12) + xi:
            inside = not inside
        j = i
    return inside


def point_in_polygon(lon: float, lat: float, rings: list[list[list[float]]]) -> bool:
    if not rings or not point_in_ring(lon, lat, rings[0]):
        return False
    return not any(point_in_ring(lon, lat, hole) for hole in rings[1:])


@dataclass(frozen=True)
class Area:
    """Either a circle (center + radius) or polygons (GeoJSON lon/lat rings)."""

    center_lat: float | None = None
    center_lon: float | None = None
    radius_nm: float | None = None
    polygons: tuple[Any, ...] = ()

    def contains(self, lat: float, lon: float) -> bool:
        if self.polygons:
            return any(point_in_polygon(lon, lat, poly) for poly in self.polygons)
        if self.center_lat is None or self.center_lon is None or self.radius_nm is None:
            return False
        return haversine_nm(self.center_lat, self.center_lon, lat, lon) <= self.radius_nm

    def bbox(self) -> tuple[float, float, float, float] | None:
        """(min_lat, max_lat, min_lon, max_lon) for the SQL pre-filter."""
        if self.polygons:
            pts = [pt for poly in self.polygons for ring in poly[:1] for pt in ring]
            if not pts:
                return None
            lons = [p[0] for p in pts]
            lats = [p[1] for p in pts]
            return (min(lats), max(lats), min(lons), max(lons))
        if self.center_lat is None or self.center_lon is None or self.radius_nm is None:
            return None
        dlat = self.radius_nm / 60.0
        dlon = self.radius_nm / (60.0 * max(0.01, math.cos(math.radians(self.center_lat))))
        return (self.center_lat - dlat, self.center_lat + dlat, self.center_lon - dlon, self.center_lon + dlon)


def _center(geom: dict[str, Any] | None) -> tuple[float, float] | None:
    if not geom:
        return None
    t = geom.get("type")
    if t == "Point" and isinstance(geom.get("coordinates"), list):
        lon, lat = geom["coordinates"][:2]
        return float(lat), float(lon)
    if t == "Circle" and isinstance(geom.get("center"), list):
        lon, lat = geom["center"][:2]
        return float(lat), float(lon)
    return None


def _polygons(geom: dict[str, Any] | None) -> tuple[Any, ...]:
    if not geom:
        return ()
    t = geom.get("type")
    if t == "Polygon":
        return (geom.get("coordinates") or [],)
    if t == "MultiPolygon":
        return tuple(geom.get("coordinates") or [])
    if t == "FeatureCollection":
        out: list[Any] = []
        for f in geom.get("features") or []:
            out.extend(_polygons(f.get("geometry")))
        return tuple(out)
    if t == "Feature":
        return _polygons(geom.get("geometry"))
    return ()


def facility_area(feed_kind: str, geometry: dict[str, Any] | None, airport_lat: float | None,
                  airport_lon: float | None) -> Area | None:
    """Coverage area for a feed, or None when the feed cannot be attributed (ATIS, no geometry)."""
    if feed_kind in NO_ATTRIBUTION_KINDS:
        return None
    if feed_kind == "center":
        polys = _polygons(geometry)
        if polys:
            return Area(polygons=polys)
        return None  # a center feed without a sector polygon is never attributed by radius
    radius = RADIUS_BY_KIND.get(feed_kind, 15.0)
    c = _center(geometry)
    if c is None and airport_lat is not None and airport_lon is not None:
        c = (airport_lat, airport_lon)
    if c is None:
        polys = _polygons(geometry)
        return Area(polygons=polys) if polys else None
    return Area(center_lat=c[0], center_lon=c[1], radius_nm=radius)


def angle_diff(a: float, b: float) -> float:
    d = abs((a - b) % 360.0)
    return min(d, 360.0 - d)
