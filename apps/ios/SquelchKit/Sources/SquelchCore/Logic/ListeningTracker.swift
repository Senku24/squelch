import Foundation

/// Accumulates listening time per feed and reports finished sessions (POST /sessions/listening,
/// idempotent on id). Sessions shorter than 5 s are not reported.
public struct ListeningTracker: Sendable, Equatable {
    public struct Open: Sendable, Equatable { public var id: String; public var feedID: String?; public var startedAt: Date }
    public private(set) var open: Open?
    public private(set) var pending: [ListeningReport] = []

    public init() {}

    public mutating func start(feedID: String?, at now: Date = Date()) {
        if open?.feedID == feedID, open != nil { return }
        stop(at: now)
        open = Open(id: UUID().uuidString.lowercased(), feedID: feedID, startedAt: now)
    }

    public mutating func stop(at now: Date = Date()) {
        guard let o = open else { return }
        open = nil
        guard now.timeIntervalSince(o.startedAt) >= 5 else { return }
        pending.append(ListeningReport(id: o.id, feedId: o.feedID, startedAt: ISO8601.string(o.startedAt), endedAt: ISO8601.string(now)))
    }

    public mutating func markSent(_ id: String) { pending.removeAll { $0.id == id } }
}
