import Foundation
import Observation

public enum ReplayTarget: Sendable, Hashable {
    case event(String)
    case window(feedID: String, from: Date, to: Date)
}

/// Pushed screens. Home is the root; there is no tab bar.
public enum Route: Sendable, Hashable {
    case player(feedID: String)
    case mapOnly(airportICAO: String)
    case follow(icao24: String)
    case replay(ReplayTarget)
    case logbook
    case lessons
    case lesson(id: String)
    case flightLog(icao24: String, callsign: String)
    case alertHistory
    case airportRequest(prefill: String?)
    case about
}

/// Modal sheets.
public enum Sheet: Sendable, Hashable, Identifiable {
    case search
    case settings
    case aircraft(icao24: String)
    case transcript(feedID: String)
    case stamp(Stamp.ID)
    case clip(slug: String)
    public var id: String {
        switch self {
        case .search: "search"
        case .settings: "settings"
        case .aircraft(let i): "aircraft-\(i)"
        case .transcript(let f): "transcript-\(f)"
        case .stamp(let s): "stamp-\(s)"
        case .clip(let s): "clip-\(s)"
        }
    }
}

extension Stamp: Identifiable {}

public struct PaywallRequest: Sendable, Hashable, Identifiable {
    public var trigger: PaywallTrigger
    public var id: String { "\(trigger)" }
}

public struct Toast: Sendable, Equatable, Identifiable {
    public enum Style: Sendable { case stamp, info, warning }
    public var id = UUID()
    public var title: String
    public var message: String?
    public var style: Style
    public init(title: String, message: String? = nil, style: Style = .info) { self.title = title; self.message = message; self.style = style }
}

@MainActor @Observable
public final class Router {
    public var path: [Route] = []
    public var sheet: Sheet?
    public var paywall: PaywallRequest?
    /// Action to resume after a successful purchase (return to the triggering action).
    public var afterPurchase: (@MainActor () -> Void)?

    public init() {}

    public func push(_ r: Route) {
        if path.last != r { path.append(r) }
    }
    public func pop() { _ = path.popLast() }
    public func popToRoot() { path.removeAll() }
    public func present(_ s: Sheet) { sheet = s }
    public func dismissSheet() { sheet = nil }
}
