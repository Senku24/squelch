import Foundation

public enum SpeakerRole: String, Sendable, Equatable, Codable {
    case atc, pilot, unknown
    public init(raw: String?) { self = SpeakerRole(rawValue: raw ?? "") ?? .unknown }
}

public enum FeedState: String, Sendable, Equatable {
    case live, degraded, offline
    public init(raw: String?) { self = FeedState(rawValue: raw ?? "") ?? .offline }

    /// Pill text in the player header: ON AIR / STATIC / OFF AIR.
    public var pillText: String {
        switch self {
        case .live: "ON AIR"
        case .degraded: "STATIC"
        case .offline: "OFF AIR"
        }
    }
}

public enum EventType: String, Sendable, CaseIterable {
    case emergency, hijack, radio_failure, go_around, bird_strike, runway_incursion, medical, diversion, tfr, laser, banter

    public var displayName: String {
        switch self {
        case .emergency: "Emergency"
        case .hijack: "Security"
        case .radio_failure: "Radio failure"
        case .go_around: "Go-around"
        case .bird_strike: "Bird strike"
        case .runway_incursion: "Runway incursion"
        case .medical: "Medical"
        case .diversion: "Diversion"
        case .tfr: "Airspace closed"
        case .laser: "Laser"
        case .banter: "Banter"
        }
    }

    /// Emergency-class events get the MAYDAY burst and a red trail.
    public var isEmergency: Bool { [.emergency, .bird_strike, .hijack, .runway_incursion, .medical].contains(self) }
}

public enum Severity: String, Sendable, Comparable, CaseIterable {
    case low, medium, high
    var rank: Int { switch self { case .low: 0; case .medium: 1; case .high: 2 } }
    public static func < (a: Severity, b: Severity) -> Bool { a.rank < b.rank }
}

public extension Feed {
    var state: FeedState { FeedState(raw: status) }
    /// "SFO Tower 120.5" style short frequency.
    var shortFrequency: String { Formatters.frequency(frequencyMhz) }
    var displayTitle: String { "\(label) \(shortFrequency)" }
    var kindLabel: String { kind.prefix(1).uppercased() + kind.dropFirst() }
    var airportCode: String {
        if let icao = airportIcao { return Formatters.airportCode(icao) }
        return label.split(separator: " ").first.map(String.init) ?? label
    }
}

public extension Event {
    var eventType: EventType? { type.flatMap(EventType.init(rawValue:)) }
    var severityLevel: Severity { severity.flatMap(Severity.init(rawValue:)) ?? .low }
    var detectedDate: Date? { ISO8601.date(detectedAt) }
    var replayFromDate: Date? { ISO8601.date(replayFrom) }
    var replayToDate: Date? { ISO8601.date(replayTo) }
    var isEmergency: Bool { eventType?.isEmergency ?? false }
    var airportCode: String { Formatters.airportCode(airportIcao ?? "") }
    /// "SFO · 8 min ago · 12,408 views"
    func metadataLine(now: Date = Date()) -> String {
        var parts = [airportCode]
        if let d = detectedDate { parts.append(Formatters.relative(d, now: now)) }
        if let v = viewCount { parts.append("\(Formatters.count(v)) views") }
        return parts.filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

public extension Aircraft {
    var displayCallsign: String { Formatters.callsign(callsign ?? icao24 ?? "") }
    /// "B738 · Las Vegas → San Francisco"
    var routeLine: String {
        var parts: [String] = []
        if let t = typeCode, !t.isEmpty { parts.append(t) }
        if let o = origin, let d = destination { parts.append("\(o) → \(d)") }
        return parts.joined(separator: " · ")
    }
    var coordinate: Coordinate? {
        guard let lat = position?.lat, let lon = position?.lon else { return nil }
        return Coordinate(lat: lat, lon: lon)
    }
}

public extension Airport {
    var code: String { iata ?? Formatters.airportCode(icao ?? "") }
    var coordinate: Coordinate? { lat.flatMap { la in lon.map { Coordinate(lat: la, lon: $0) } } }
}

public enum ISO8601 {
    nonisolated(unsafe) private static let frac: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter(); f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]; return f
    }()
    nonisolated(unsafe) private static let plain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter(); f.formatOptions = [.withInternetDateTime]; return f
    }()
    private static let lock = NSLock()

    public static func date(_ s: String?) -> Date? {
        guard let s, !s.isEmpty else { return nil }
        lock.lock(); defer { lock.unlock() }
        return frac.date(from: s) ?? plain.date(from: s)
    }

    public static func string(_ d: Date) -> String {
        lock.lock(); defer { lock.unlock() }
        return frac.string(from: d)
    }
}

/// Maps the StoreKit storefront (alpha-3) to the ISO alpha-2 country the API expects.
public enum StorefrontMapper {
    public static func alpha2(_ code: String?) -> String {
        guard let c = code?.uppercased() else { return "US" }
        switch c {
        case "USA", "US": return "US"
        case "CAN", "CA": return "CA"
        case "GBR", "GB", "UK": return "GB"
        case "IND", "IN": return "IN"
        default: return c.count == 2 ? c : String(c.prefix(2))
        }
    }
}
