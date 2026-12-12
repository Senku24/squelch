import Foundation
import Observation

@MainActor @Observable
public final class OnboardingViewModel {
    public enum Step: Sendable, Equatable { case intro, notifications }
    public enum Coverage: Sendable, Equatable {
        case unknown          // before we asked for location
        case nearby           // "N airports near you are on air"
        case popular          // location denied
        case none             // nothing within 300 km: most listened + request
    }

    public let app: AppModel
    public var step: Step = .intro
    public private(set) var state: LoadState = .idle
    public private(set) var coverage: Coverage = .unknown
    public private(set) var feeds: [Feed] = []
    public private(set) var trafficAirports: [Airport] = []
    public private(set) var starting = false
    public private(set) var chosenFeed: Feed?

    public init(app: AppModel) { self.app = app }

    public var isAudioEdition: Bool { app.edition.isAudioEdition }
    public var headline: String { "Hear the tower. See the plane. Read every word." }
    public var coverageTitle: String {
        if !isAudioEdition { return "Live traffic near you" }
        switch coverage {
        case .nearby: return "\(feeds.count) airport\(feeds.count == 1 ? "" : "s") near you \(feeds.count == 1 ? "is" : "are") on air"
        case .none: return "No live airports within 300 km yet"
        default: return "Popular right now"
        }
    }
    public var primaryCTA: String { isAudioEdition ? "Start listening free" : "Open the live map" }

    /// Initial list without location (popular / edition airports).
    public func load() async {
        state = .loading
        do {
            if isAudioEdition {
                feeds = Self.onePerAirport(try await app.api.feeds(near: nil, airport: nil, pinned: nil, limit: 20)).prefix(3).map { $0 }
                coverage = coverage == .unknown ? .unknown : coverage
            } else {
                trafficAirports = await loadEditionAirports()
            }
            state = feeds.isEmpty && trafficAirports.isEmpty ? .empty : .loaded
        } catch { state = .from(error) }
    }

    /// "Find live airports near you" pre-prompt accepted.
    public func useLocation() async {
        state = .loading
        guard let here = await app.deps.location.currentLocation() else {
            coverage = .popular
            await load()
            return
        }
        do {
            let near = try await app.api.feeds(near: here, airport: nil, pinned: nil, limit: 30)
            let within = Self.onePerAirport(near).filter { ($0.distanceKm ?? 0) <= 300 }
            if within.isEmpty {
                coverage = .none
                feeds = Self.onePerAirport(try await app.api.feeds(near: nil, airport: nil, pinned: nil, limit: 20)).prefix(3).map { $0 }
            } else {
                coverage = .nearby
                feeds = Array(within.prefix(3))
            }
            state = .loaded
        } catch { state = .from(error) }
    }

    /// Prefer the Tower feed per airport for the coverage rows.
    static func onePerAirport(_ feeds: [Feed]) -> [Feed] {
        var seen: [String: Feed] = [:], order: [String] = []
        for f in feeds {
            let key = f.airportIcao ?? f.id
            if let cur = seen[key] { if cur.kind != "tower" && f.kind == "tower" { seen[key] = f } }
            else { seen[key] = f; order.append(key) }
        }
        return order.compactMap { seen[$0] }
    }

    func loadEditionAirports() async -> [Airport] {
        var out: [Airport] = []
        for icao in EditionAirports.icaos(for: app.edition.edition) {
            if let a = try? await app.api.search(query: icao, scope: .airports).airports?.first { out.append(a) }
        }
        return out
    }

    /// "Start listening free": set home airport, start audio, open the player. No paywall (B1).
    public func startListening(_ feed: Feed? = nil) async {
        guard let f = feed ?? feeds.first else { return }
        starting = true
        defer { starting = false }
        chosenFeed = f
        try? await app.setHomeFeed(f.id)
        await app.nowPlaying.play(f)
        step = .notifications
    }

    public func openMap() {
        app.completeOnboarding()
        if let a = trafficAirports.first?.icao { app.router.push(.mapOnly(airportICAO: a)) }
    }

    public func allowNotifications() async {
        app.prefs.notificationsPrompted = true
        if await app.deps.notifications.requestAuthorization() {
            await app.deps.notifications.registerForRemoteNotifications()
            if let icao = chosenFeed?.airportIcao {
                app.prefs.alertAirports = [icao]
                try? await app.api.saveAlerts(AlertsUpdate(subscriptions: [AlertSubscription(scopeKind: "airport", scopeValue: icao, minSeverity: "high")], dailyCap: app.prefs.dailyCap))
            }
        }
        finish()
    }

    public func finish() {
        app.completeOnboarding()
        if let f = chosenFeed { app.router.push(.player(feedID: f.id)) }
    }

    /// Skip: Home with the nearest covered airport pinned (or the most listened one).
    public func skip() async {
        if let f = feeds.first, app.user?.homeFeedId == nil { try? await app.setHomeFeed(f.id) }
        app.completeOnboarding()
    }

    public func pickAnother() { app.router.present(.search) }

    public var notificationsTitle: String {
        let code = chosenFeed?.airportCode ?? "your airport"
        return "Get Mayday alerts for \(code)"
    }
}
