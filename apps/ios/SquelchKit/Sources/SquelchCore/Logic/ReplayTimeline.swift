import Foundation

/// One transmission capsule on the replay timeline (ink = ATC, white = pilot).
public struct TimelineCapsule: Sendable, Equatable, Identifiable {
    public var id: String
    public var start: TimeInterval
    public var end: TimeInterval
    public var role: SpeakerRole
}

/// Replay model: window, capsules, playhead and alignment of transcript and positions to the playhead.
public struct ReplayTimeline: Sendable, Equatable {
    public let from: Date
    public let to: Date
    public let transmissions: [Transmission]
    public let tracks: [PositionTrack]
    public let capsules: [TimelineCapsule]

    public init(from: Date, to: Date, transmissions: [Transmission], tracks: [PositionTrack]) {
        self.from = from; self.to = to
        self.transmissions = transmissions.sorted { ($0.startTs) < ($1.startTs) }
        self.tracks = tracks
        self.capsules = self.transmissions.compactMap { t in
            guard let s = ISO8601.date(t.startTs) else { return nil }
            let e = ISO8601.date(t.endTs) ?? s.addingTimeInterval(2)
            return TimelineCapsule(id: t.id, start: s.timeIntervalSince(from), end: e.timeIntervalSince(from), role: SpeakerRole(raw: t.transcript?.speakerRole))
        }
    }

    public var duration: TimeInterval { max(to.timeIntervalSince(from), 1) }

    public func clamp(_ t: TimeInterval) -> TimeInterval { min(max(t, 0), duration) }

    public func date(at t: TimeInterval) -> Date { from.addingTimeInterval(clamp(t)) }

    /// Transmission under the playhead, if any.
    public func activeTransmission(at t: TimeInterval) -> Transmission? {
        guard let c = capsules.last(where: { $0.start <= t && t <= $0.end + 0.25 }) else { return nil }
        return transmissions.first { $0.id == c.id }
    }

    /// Most recent transmission per role that started at or before the playhead (for balloons).
    public func balloons(at t: TimeInterval, linger: TimeInterval = 4) -> [Transmission] {
        var out: [SpeakerRole: Transmission] = [:]
        for c in capsules where c.start <= t && t <= c.end + linger {
            let role: SpeakerRole = c.role == .atc ? .atc : .pilot
            out[role] = transmissions.first { $0.id == c.id }
        }
        return [out[.atc], out[.pilot]].compactMap { $0 }
    }

    public func nextCapsuleStart(after t: TimeInterval) -> TimeInterval? { capsules.first { $0.start > t + 0.05 }?.start }

    /// Interpolated aircraft positions at the playhead.
    public func aircraft(at t: TimeInterval) -> [WsPositionAircraft] {
        let when = date(at: t)
        return tracks.compactMap { track in
            guard let icao = track.icao24 else { return nil }
            let pts = (track.points ?? []).compactMap { p -> (Date, Position)? in ISO8601.date(p.t).map { ($0, p) } }
            guard let pos = Self.position(in: pts, at: when) else { return nil }
            return WsPositionAircraft(icao24: icao, callsign: track.callsign, lat: pos.lat ?? 0, lon: pos.lon ?? 0, altFt: pos.altFt,
                                      gsKt: pos.gsKt, trackDeg: pos.trackDeg, onGround: pos.onGround ?? false)
        }
    }

    public func trail(_ icao: String, upTo t: TimeInterval) -> [Coordinate] {
        let when = date(at: t)
        guard let track = tracks.first(where: { $0.icao24 == icao }) else { return [] }
        return (track.points ?? []).compactMap { p in
            guard let d = ISO8601.date(p.t), d <= when, let la = p.lat, let lo = p.lon else { return nil }
            return Coordinate(lat: la, lon: lo)
        }
    }

    /// Binary search + linear interpolation. Points more than 10 s from `when` are not shown.
    static func position(in pts: [(Date, Position)], at when: Date) -> Position? {
        guard !pts.isEmpty else { return nil }
        var lo = 0, hi = pts.count - 1
        if when <= pts[0].0 { return when.timeIntervalSince(pts[0].0) > -10 ? pts[0].1 : nil }
        if when >= pts[hi].0 { return when.timeIntervalSince(pts[hi].0) < 10 ? pts[hi].1 : nil }
        while hi - lo > 1 { let mid = (lo + hi) / 2; if pts[mid].0 <= when { lo = mid } else { hi = mid } }
        let (da, a) = pts[lo], (db, b) = pts[hi]
        let f = db.timeIntervalSince(da) > 0 ? when.timeIntervalSince(da) / db.timeIntervalSince(da) : 0
        func lerp(_ x: Double?, _ y: Double?) -> Double? { guard let x, let y else { return x ?? y }; return x + (y - x) * f }
        var p = b
        p.lat = lerp(a.lat, b.lat); p.lon = lerp(a.lon, b.lon)
        if let x = a.trackDeg, let y = b.trackDeg { p.trackDeg = normalizeHeading(x + angleDelta(from: x, to: y) * f) }
        if let x = a.altFt, let y = b.altFt { p.altFt = Int(Double(x) + Double(y - x) * f) }
        p.gsKt = lerp(a.gsKt, b.gsKt)
        return p
    }
}
