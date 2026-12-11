import Foundation

/// Machine codes from `Problem.code` in contracts/openapi.yaml.
public enum ProblemCode: String, Sendable {
    case invalid_request, unauthorized, upgrade_required, tier_window, replay_quota, market_restricted,
         feed_disabled, feed_offline, not_found, conflict, home_feed_locked, rate_limited, unavailable
}

public enum APIError: Error, Sendable, Equatable {
    case problem(status: Int, code: ProblemCode?, title: String, detail: String?, upgradeContext: String?)
    case http(status: Int)
    case offline
    case decoding(String)
    case transport(String)

    public init(problem p: Problem) {
        self = .problem(status: p.status, code: ProblemCode(rawValue: p.code), title: p.title, detail: p.detail, upgradeContext: p.upgradeContext)
    }

    public var code: ProblemCode? { if case .problem(_, let c, _, _, _) = self { return c } else { return nil } }
    public var status: Int? {
        switch self {
        case .problem(let s, _, _, _, _), .http(let s): s
        default: nil
        }
    }

    /// Codes that mean "show the paywall" when the user tapped something premium.
    public var isPaywall: Bool { status == 402 || [.upgrade_required, .tier_window, .replay_quota].contains(code) }
    public var upgradeContext: String? { if case .problem(_, _, _, _, let u) = self { return u } else { return nil } }
    public var isOffline: Bool { self == .offline }

    public var userMessage: String {
        switch self {
        case .offline: "You're offline. We'll reconnect when you're back."
        case .problem(_, .tier_window, _, _, _): "Annual members can rewind 30 days."
        case .problem(_, .replay_quota, _, _, _): "You've used today's free replays."
        case .problem(_, .feed_offline, _, _, _): "This channel is off air right now."
        case .problem(_, .feed_disabled, _, _, _), .problem(_, .not_found, _, _, _): "This channel isn't available."
        case .problem(_, .home_feed_locked, _, let d, _): d ?? "You can change your home airport once every 7 days."
        case .problem(_, .rate_limited, _, _, _): "Too many requests. Try again in a moment."
        case .problem(_, _, let t, let d, _): d ?? t
        case .http(let s): "Something went wrong (\(s)). Try again."
        case .decoding: "We got an answer we couldn't read. Try again."
        case .transport(let m): m
        }
    }
}
