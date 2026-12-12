import Foundation

/// An aircraft as drawn on the map at one render instant.
public struct RenderedAircraft: Sendable, Equatable, Identifiable {
    public var id: String { icao24 }
    public var icao24: String
    public var callsign: String
    public var coordinate: Coordinate
    public var heading: Double
    public var altitudeFt: Int?
    public var groundSpeedKt: Double?
    public var onGround: Bool
    public var category: String?
    public var typeCode: String?

    /// Silhouette scale by category: light 0.85, narrowbody 1.0–1.25, heavy 1.45.
    public var scale: Double {
        switch category?.uppercased() {
        case "A1", "B1", "B4": 0.85
        case "A2": 1.0
        case "A3": 1.15
        case "A4": 1.25
        case "A5": 1.45
        default: 1.0
        }
    }
}

/// Fixes per aircraft with 60 fps interpolation between 1 Hz updates and heading smoothing.
/// Rendering runs `renderDelay` behind the latest fix so there is always a segment to interpolate on.
public struct TrackStore: Sendable {
    struct Fix: Sendable { var at: Date; var a: WsPositionAircraft }

    private var fixes: [String: [Fix]] = [:]
    private var trails: [String: [Coordinate]] = [:]
    public var renderDelay: TimeInterval = 1.0
    public var staleAfter: TimeInterval = 30
    public var maxExtrapolation: TimeInterval = 2
    public var trailLength = 120
    public private(set) var lastUpdate: Date?

    public init() {}

    public var icaos: Set<String> { Set(fixes.keys) }
    public var isEmpty: Bool { fixes.isEmpty }

    public mutating func ingest(_ msg: WsPositions, receivedAt now: Date = Date()) {
        lastUpdate = now
        for a in msg.aircraft {
            var list = fixes[a.icao24, default: []]
            list.append(Fix(at: now, a: a))
            if list.count > 3 { list.removeFirst(list.count - 3) }
            fixes[a.icao24] = list
            var t = trails[a.icao24, default: []]
            t.append(Coordinate(lat: a.lat, lon: a.lon))
            if t.count > trailLength { t.removeFirst(t.count - trailLength) }
            trails[a.icao24] = t
        }
        fixes = fixes.filter { now.timeIntervalSince($0.value.last!.at) < staleAfter }
        trails = trails.filter { fixes[$0.key] != nil }
    }

    /// Replace everything with a snapshot (replay).
    public mutating func setSnapshot(_ aircraft: [WsPositionAircraft], at now: Date = Date()) {
        fixes = Dictionary(uniqueKeysWithValues: aircraft.map { ($0.icao24, [Fix(at: now, a: $0)]) })
    }

    public mutating func setTrail(_ icao: String, _ coords: [Coordinate]) { trails[icao] = coords }

    public func trail(for icao: String) -> [Coordinate] { trails[icao] ?? [] }

    public func latest(_ icao: String) -> WsPositionAircraft? { fixes[icao]?.last?.a }

    public func render(at now: Date = Date()) -> [RenderedAircraft] {
        fixes.values.compactMap { Self.interpolate($0, at: now.addingTimeInterval(-renderDelay), maxExtrapolation: maxExtrapolation) }
            .sorted { $0.icao24 < $1.icao24 }
    }

    public func render(_ icao: String, at now: Date = Date()) -> RenderedAircraft? {
        fixes[icao].flatMap { Self.interpolate($0, at: now.addingTimeInterval(-renderDelay), maxExtrapolation: maxExtrapolation) }
    }

    static func interpolate(_ list: [Fix], at t: Date, maxExtrapolation: TimeInterval) -> RenderedAircraft? {
        guard let last = list.last else { return nil }
        if list.count >= 2 {
            for i in stride(from: list.count - 1, through: 1, by: -1) {
                let a = list[i - 1], b = list[i]
                if t >= a.at && t <= b.at {
                    let span = b.at.timeIntervalSince(a.at)
                    let f = span > 0 ? t.timeIntervalSince(a.at) / span : 1
                    return blend(a.a, b.a, f)
                }
            }
            if t < list[0].at { return make(list[0].a, coordinate: Coordinate(lat: list[0].a.lat, lon: list[0].a.lon)) }
        }
        // Past the newest fix: dead-reckon along track for a short time, then hold.
        let dt = min(max(t.timeIntervalSince(last.at), 0), maxExtrapolation)
        return make(last.a, coordinate: deadReckon(last.a, seconds: dt))
    }

    static func blend(_ a: WsPositionAircraft, _ b: WsPositionAircraft, _ f: Double) -> RenderedAircraft {
        let c = Coordinate(lat: a.lat + (b.lat - a.lat) * f, lon: a.lon + (b.lon - a.lon) * f)
        let ha = a.trackDeg ?? b.trackDeg ?? 0, hb = b.trackDeg ?? ha
        var r = make(b, coordinate: c)
        r.heading = normalizeHeading(ha + angleDelta(from: ha, to: hb) * f)
        if let x = a.altFt, let y = b.altFt { r.altitudeFt = Int(Double(x) + Double(y - x) * f) }
        if let x = a.gsKt, let y = b.gsKt { r.groundSpeedKt = x + (y - x) * f }
        return r
    }

    static func deadReckon(_ a: WsPositionAircraft, seconds: Double) -> Coordinate {
        guard seconds > 0, let gs = a.gsKt, gs > 1, let trk = a.trackDeg else { return Coordinate(lat: a.lat, lon: a.lon) }
        let distNm = gs * seconds / 3600
        let dLat = distNm / 60 * cos(trk * .pi / 180)
        let dLon = distNm / 60 * sin(trk * .pi / 180) / max(cos(a.lat * .pi / 180), 0.01)
        return Coordinate(lat: a.lat + dLat, lon: a.lon + dLon)
    }

    static func make(_ a: WsPositionAircraft, coordinate: Coordinate) -> RenderedAircraft {
        RenderedAircraft(icao24: a.icao24, callsign: Formatters.callsign(a.callsign ?? a.icao24), coordinate: coordinate,
                         heading: a.trackDeg ?? 0, altitudeFt: a.altFt, groundSpeedKt: a.gsKt, onGround: a.onGround,
                         category: a.category, typeCode: a.typeCode)
    }
}
