import Foundation
import CoreGraphics

public struct Coordinate: Sendable, Equatable, Hashable, Codable {
    public var lat: Double
    public var lon: Double
    public init(lat: Double, lon: Double) { self.lat = lat; self.lon = lon }

    /// Great-circle distance in kilometres.
    public func distanceKm(to o: Coordinate) -> Double {
        let r = 6371.0
        let dLat = (o.lat - lat) * .pi / 180, dLon = (o.lon - lon) * .pi / 180
        let a = sin(dLat / 2) * sin(dLat / 2) + cos(lat * .pi / 180) * cos(o.lat * .pi / 180) * sin(dLon / 2) * sin(dLon / 2)
        return 2 * r * atan2(sqrt(a), sqrt(1 - a))
    }

    public var queryString: String { String(format: "%.4f,%.4f", lat, lon) }
}

/// [west, south, east, north] as the WebSocket and /positions expect.
public struct BoundingBox: Sendable, Equatable, Hashable {
    public var west: Double, south: Double, east: Double, north: Double
    public init(west: Double, south: Double, east: Double, north: Double) {
        self.west = west; self.south = south; self.east = east; self.north = north
    }

    /// A box around a centre, clamped to the server's 5° maximum span.
    public static func around(_ c: Coordinate, radiusKm: Double) -> BoundingBox {
        let dLat = min(radiusKm / 111.0, 2.5)
        let dLon = min(radiusKm / max(111.0 * cos(c.lat * .pi / 180), 1), 2.5)
        return BoundingBox(west: max(c.lon - dLon, -180), south: max(c.lat - dLat, -90),
                           east: min(c.lon + dLon, 180), north: min(c.lat + dLat, 90))
    }

    public var array: [Double] { [west, south, east, north] }
    public var queryString: String { array.map { String(format: "%.4f", $0) }.joined(separator: ",") }
    public var center: Coordinate { Coordinate(lat: (south + north) / 2, lon: (west + east) / 2) }
    public var isValidForServer: Bool {
        west < east && south < north && abs(south) <= 90 && abs(north) <= 90 && abs(west) <= 180 && abs(east) <= 180
            && (east - west) <= 5 && (north - south) <= 5
    }
}

/// Smallest signed difference from `a` to `b` in degrees, in (-180, 180].
public func angleDelta(from a: Double, to b: Double) -> Double {
    var d = (b - a).truncatingRemainder(dividingBy: 360)
    if d > 180 { d -= 360 }
    if d <= -180 { d += 360 }
    return d
}

public func normalizeHeading(_ h: Double) -> Double {
    let r = h.truncatingRemainder(dividingBy: 360)
    return r < 0 ? r + 360 : r
}

/// A Web Mercator camera used by the canvas map fallback, snapshot tests and balloon layout tests.
public struct MercatorCamera: Sendable, Equatable {
    public var center: Coordinate
    public var zoom: Double
    public var bearing: Double
    public var size: CGSize

    public init(center: Coordinate, zoom: Double, bearing: Double = 0, size: CGSize) {
        self.center = center; self.zoom = zoom; self.bearing = bearing; self.size = size
    }

    static func world(_ c: Coordinate, scale: Double) -> CGPoint {
        let x = (c.lon + 180) / 360 * scale
        let s = sin(max(min(c.lat, 85.0511), -85.0511) * .pi / 180)
        let y = (0.5 - log((1 + s) / (1 - s)) / (4 * .pi)) * scale
        return CGPoint(x: x, y: y)
    }

    public func point(for c: Coordinate) -> CGPoint {
        let scale = 256 * pow(2, zoom)
        let p = Self.world(c, scale: scale), o = Self.world(center, scale: scale)
        var dx = p.x - o.x, dy = p.y - o.y
        if bearing != 0 {
            let r = -bearing * .pi / 180
            (dx, dy) = (dx * cos(r) - dy * sin(r), dx * sin(r) + dy * cos(r))
        }
        return CGPoint(x: size.width / 2 + dx, y: size.height / 2 + dy)
    }

    public func coordinate(for p: CGPoint) -> Coordinate {
        let scale = 256 * pow(2, zoom)
        var dx = p.x - size.width / 2, dy = p.y - size.height / 2
        if bearing != 0 {
            let r = bearing * .pi / 180
            (dx, dy) = (dx * cos(r) - dy * sin(r), dx * sin(r) + dy * cos(r))
        }
        let o = Self.world(center, scale: scale)
        let x = o.x + dx, y = o.y + dy
        let lon = x / scale * 360 - 180
        let n = Double.pi - 2 * Double.pi * y / scale
        let lat = 180 / Double.pi * atan(0.5 * (exp(n) - exp(-n)))
        return Coordinate(lat: lat, lon: lon)
    }

    public var visibleBox: BoundingBox {
        let a = coordinate(for: .zero), b = coordinate(for: CGPoint(x: size.width, y: size.height))
        return BoundingBox(west: min(a.lon, b.lon), south: min(a.lat, b.lat), east: max(a.lon, b.lon), north: max(a.lat, b.lat))
    }
}
