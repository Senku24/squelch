import Foundation
import Observation

@MainActor @Observable
public final class HomeViewModel {
    public enum Tab: String, Sendable, CaseIterable { case live = "Live now", near = "Near me", alerts = "Alerts" }

    public let app: AppModel
    public var tab: Tab = .live { didSet { if tab != oldValue { Task { await load() } }; if tab == .alerts { unreadAlerts = 0 } } }
    public private(set) var state: LoadState = .idle
    public private(set) var pinned: [Feed] = []
    public private(set) var sections: [HomeFeedSection] = []
    public private(set) var alerts: [Event] = []
    public private(set) var unreadAlerts = 0
    public private(set) var nextCursor: String?
    private var handler: UUID?

    public init(app: AppModel) { self.app = app }

    public var happeningNow: Event? { sections.first { $0.id == "happening_now" }?.cards?.first }
    public var secondaryPanels: [Event] {
        let rest = (sections.first { $0.id == "happening_now" }?.cards ?? []).dropFirst()
        return Array(rest.prefix(2))
    }
    public var moreSections: [HomeFeedSection] { sections.filter { $0.id != "happening_now" && !($0.cards ?? []).isEmpty } }
    public var homeAirportCode: String {
        pinned.first { $0.id == app.policy.homeFeedID }?.airportCode ?? pinned.first?.airportCode ?? "your home airport"
    }
    public var emptyAlertsText: String { "No alerts yet. We'll tell you when something happens at \(homeAirportCode)." }

    public func onAppear() {
        guard handler == nil else { return }
        handler = app.addRealtimeHandler { [weak self] m in self?.handle(m) }
    }

    public func onDisappear() { app.removeRealtimeHandler(handler); handler = nil }

    public func load() async {
        if sections.isEmpty && pinned.isEmpty { state = .loading }
        do {
            let near = tab == .near ? await app.deps.location.currentLocation() : nil
            let feed = try await app.api.homeFeed(near: near, edition: app.edition.edition, cursor: nil)
            var pins = feed.pinned ?? []
            if pins.isEmpty { pins = (try? await app.api.feeds(near: nil, airport: nil, pinned: true, limit: 10)) ?? [] }
            if pins.isEmpty { pins = (try? await app.api.feeds(near: near, airport: nil, pinned: nil, limit: 6)) ?? [] }
            pinned = OnboardingViewModel.onePerAirport(pins).filter { !app.prefs.pinnedFeedIDs.contains("-" + $0.id) }
            sections = feed.sections ?? []
            nextCursor = feed.nextCursor
            alerts = sections.flatMap { $0.cards ?? [] }.filter { $0.severityLevel >= .medium }
                .sorted { ($0.detectedAt ?? "") > ($1.detectedAt ?? "") }
            app.deps.widgets.writePinned(pinned)
            app.isOffline = false
            state = sections.isEmpty && pinned.isEmpty ? .empty : .loaded
        } catch {
            state = .from(error)
            if state == .offline { app.isOffline = true }
        }
    }

    public func loadMore() async {
        guard let c = nextCursor, let more = try? await app.api.homeFeed(near: nil, edition: app.edition.edition, cursor: c) else { return }
        sections += more.sections ?? []
        nextCursor = more.nextCursor
    }

    /// Long-press "Unpin": hidden locally (the server pins only the home airport).
    public func unpin(_ f: Feed) {
        pinned.removeAll { $0.id == f.id }
        app.prefs.pinnedFeedIDs.append("-" + f.id)
    }

    public func open(_ e: Event) { if let id = e.id { app.router.push(.replay(.event(id))) } }
    public func open(_ f: Feed) { app.router.push(.player(feedID: f.id)) }

    func handle(_ m: WsServerMessage) {
        switch m {
        case .feedStatus(let s):
            if let i = pinned.firstIndex(where: { $0.id == s.feedId }) {
                pinned[i].status = s.state
                if let l = s.listeners { pinned[i].listeners = l }
            }
        case .event(let e):
            alerts.insert(e.event, at: 0)
            if tab != .alerts { unreadAlerts += 1 }
        default: break
        }
    }
}
