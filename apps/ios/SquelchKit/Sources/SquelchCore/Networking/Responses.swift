import Foundation

// Wrappers for inline response objects in contracts/openapi.yaml (the generator only names component schemas).

public struct FeedsResponse: Codable, Sendable, Equatable { public var feeds: [Feed]?; public init(feeds: [Feed]? = nil) { self.feeds = feeds } }

public struct HistoryResponse: Codable, Sendable, Equatable {
    public var transmissions: [Transmission]?
    public var replaysLeftToday: Int?
    public init(transmissions: [Transmission]? = nil, replaysLeftToday: Int? = nil) { self.transmissions = transmissions; self.replaysLeftToday = replaysLeftToday }
    enum CodingKeys: String, CodingKey { case transmissions; case replaysLeftToday = "replays_left_today" }
}

public struct PositionTrack: Codable, Sendable, Equatable {
    public var icao24: String?
    public var callsign: String?
    public var points: [Position]?
    public init(icao24: String? = nil, callsign: String? = nil, points: [Position]? = nil) { self.icao24 = icao24; self.callsign = callsign; self.points = points }
}

public struct PositionsResponse: Codable, Sendable, Equatable { public var aircraft: [PositionTrack]?; public init(aircraft: [PositionTrack]? = nil) { self.aircraft = aircraft } }

public struct TransmissionsResponse: Codable, Sendable, Equatable { public var transmissions: [Transmission]?; public init(transmissions: [Transmission]? = nil) { self.transmissions = transmissions } }

public struct SearchResponse: Codable, Sendable, Equatable {
    public var flights: [Aircraft]?
    public var airports: [Airport]?
    public var centers: [Facility]?
    public init(flights: [Aircraft]? = nil, airports: [Airport]? = nil, centers: [Facility]? = nil) { self.flights = flights; self.airports = airports; self.centers = centers }
    public var isEmpty: Bool { (flights ?? []).isEmpty && (airports ?? []).isEmpty && (centers ?? []).isEmpty }
}

public enum SearchScope: String, Sendable, CaseIterable { case all, flights, airports, centers
    public var title: String { rawValue.prefix(1).uppercased() + rawValue.dropFirst() }
}

public struct AlertsResponse: Codable, Sendable, Equatable { public var subscriptions: [AlertSubscription]?; public init(subscriptions: [AlertSubscription]? = nil) { self.subscriptions = subscriptions } }

public struct QuietHours: Codable, Sendable, Equatable {
    public var start: String
    public var end: String
    public var tz: String
    public init(start: String = "22:00", end: String = "07:00", tz: String = TimeZone.current.identifier) { self.start = start; self.end = end; self.tz = tz }
}

public struct AlertsUpdate: Codable, Sendable, Equatable {
    public var subscriptions: [AlertSubscription]
    public var dailyCap: Int?
    public var quietHours: QuietHours?
    public init(subscriptions: [AlertSubscription], dailyCap: Int? = nil, quietHours: QuietHours? = nil) { self.subscriptions = subscriptions; self.dailyCap = dailyCap; self.quietHours = quietHours }
    enum CodingKeys: String, CodingKey { case subscriptions; case dailyCap = "daily_cap"; case quietHours = "quiet_hours" }
}

public struct AirportRequest: Codable, Sendable, Equatable, Identifiable {
    public var airportIcao: String
    public var votes: Int
    public var status: String
    public var youVoted: Bool?
    public var id: String { airportIcao }
    public init(airportIcao: String, votes: Int, status: String, youVoted: Bool? = nil) { self.airportIcao = airportIcao; self.votes = votes; self.status = status; self.youVoted = youVoted }
    enum CodingKeys: String, CodingKey { case airportIcao = "airport_icao"; case votes; case status; case youVoted = "you_voted" }
    public var statusLabel: String { status.prefix(1).uppercased() + status.dropFirst() }
}

public struct AirportRequestsResponse: Codable, Sendable, Equatable { public var requests: [AirportRequest]?; public init(requests: [AirportRequest]? = nil) { self.requests = requests } }

public struct LessonsResponse: Codable, Sendable, Equatable { public var lessons: [LessonSummary]?; public init(lessons: [LessonSummary]? = nil) { self.lessons = lessons } }

public struct ListeningReport: Codable, Sendable, Equatable {
    public var id: String
    public var feedId: String?
    public var startedAt: String
    public var endedAt: String
    public init(id: String, feedId: String?, startedAt: String, endedAt: String) { self.id = id; self.feedId = feedId; self.startedAt = startedAt; self.endedAt = endedAt }
    enum CodingKeys: String, CodingKey { case id; case feedId = "feed_id"; case startedAt = "started_at"; case endedAt = "ended_at" }
}

public struct ListeningResult: Codable, Sendable, Equatable {
    public var newStamps: [Stamp]?
    public init(newStamps: [Stamp]? = nil) { self.newStamps = newStamps }
    enum CodingKeys: String, CodingKey { case newStamps = "new_stamps" }
}

public struct ClipRequest: Codable, Sendable, Equatable {
    public var feedId: String
    public var from: String
    public var to: String
    public var withVideo: Bool
    public init(feedId: String, from: String, to: String, withVideo: Bool) { self.feedId = feedId; self.from = from; self.to = to; self.withVideo = withVideo }
    enum CodingKeys: String, CodingKey { case feedId = "feed_id"; case from; case to; case withVideo = "with_video" }
}
