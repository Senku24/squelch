import Foundation

/// What the follow screen shows for a `follow` message or `GET /aircraft/{id}/follow`.
public enum FollowDisplay: Sendable, Equatable {
    case tuned(feedID: String?)
    case gap(message: String, nextFeedID: String?)
    case landed(message: String)
    case lost(message: String)
}

public enum FollowPresenter {
    public static func display(state: String, feedID: String?, nextFeedID: String?, etaSeconds: Int?, toLabel: String?,
                               callsign: String, lastSeen: Date? = nil, near: String? = nil, runway: String? = nil, now: Date = Date()) -> FollowDisplay {
        switch state {
        case "gap":
            let facility = toLabel ?? "the next covered facility"
            let tail = etaSeconds.map { " in about \(Formatters.minutes(fromSeconds: $0)) min" } ?? " soon"
            return .gap(message: "No coverage on this leg. We'll pick it up at \(facility)\(tail).", nextFeedID: nextFeedID)
        case "landed":
            let rwy = runway.map { " on \($0)" } ?? ""
            return .landed(message: "Landed\(rwy) at \(Formatters.timeOfDay(now)). Keep following on Ground?")
        case "lost":
            let ago = lastSeen.map { Formatters.age($0, now: now) } ?? "a moment ago"
            let place = near.map { " near \($0)" } ?? ""
            return .lost(message: "Last seen \(ago)\(place).")
        default:
            return .tuned(feedID: feedID)
        }
    }

    public static func display(_ m: WsFollow, callsign: String, now: Date = Date()) -> FollowDisplay {
        display(state: m.state, feedID: m.feedId, nextFeedID: m.nextFeedId, etaSeconds: m.etaSeconds, toLabel: m.toLabel, callsign: callsign, now: now)
    }

    /// "Meanwhile… NorCal Approach handed UAL 574 to SFO Tower 120.5. We switched with it."
    public static func handoffCaption(from: String?, to: String?, callsign: String) -> String? {
        guard let to else { return nil }
        if let from { return "\(from) handed \(callsign) to \(to). We switched with it." }
        return "\(callsign) is now talking to \(to). We switched with it."
    }
}

/// Client-side guard for AutoSwitch rule 1: never switch mid-transmission; wait 2 s after it ends.
public struct AutoSwitchGate: Sendable, Equatable {
    public private(set) var pendingFeedID: String?
    public private(set) var quietSince: Date?
    public var settle: TimeInterval = 2

    public init() {}

    public mutating func request(_ feedID: String) { pendingFeedID = feedID }
    public mutating func cancel() { pendingFeedID = nil }

    /// Call on every tick with whether the current feed is transmitting. Returns the feed to switch to, once.
    public mutating func poll(currentFeedID: String?, transmitting: Bool, now: Date = Date()) -> String? {
        guard let target = pendingFeedID else { return nil }
        if target == currentFeedID { pendingFeedID = nil; return nil }
        if transmitting { quietSince = nil; return nil }
        if quietSince == nil { quietSince = now }
        guard now.timeIntervalSince(quietSince!) >= settle else { return nil }
        pendingFeedID = nil; quietSince = nil
        return target
    }
}

/// Free follow limit: paywall after `limit` seconds of following, offered once per follow.
public struct FreeFollowTimer: Sendable, Equatable {
    public let limit: TimeInterval?
    public let startedAt: Date
    public private(set) var fired = false

    public init(limitSeconds: Int?, startedAt: Date = Date()) {
        self.limit = limitSeconds.map(TimeInterval.init); self.startedAt = startedAt
    }

    public mutating func shouldShowPaywall(now: Date = Date()) -> Bool {
        guard let limit, !fired, now.timeIntervalSince(startedAt) >= limit else { return false }
        fired = true
        return true
    }
}
