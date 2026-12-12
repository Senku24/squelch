import Foundation
import Observation

/// Live player: night map + balloons + bottom sheet with the airport's channels.
/// For UK/India editions (or `audioAvailable == false`) it is the map-only player.
@MainActor @Observable
public final class PlayerViewModel {
    public let app: AppModel
    public let feedID: String?
    public let airportICAO: String?
    public private(set) var state: LoadState = .idle
    public private(set) var feed: Feed?
    public private(set) var channels: [Feed] = []
    public private(set) var airport: Airport?
    public let map: MapSceneModel
    public var sheetExpanded = false
    public var reduceMotion = false

    public init(app: AppModel, feedID: String?, airportICAO: String? = nil) {
        self.app = app; self.feedID = feedID; self.airportICAO = airportICAO
        self.map = MapSceneModel(app: app, center: Coordinate(lat: 37.6189, lon: -122.3750))
    }

    public var audioAvailable: Bool { app.edition.isAudioEdition && feedID != nil }
    public var nowPlaying: NowPlayingModel { app.nowPlaying }
    public var isCurrentFeed: Bool { nowPlaying.feed?.id == feed?.id && feed != nil }
    public var feedState: FeedState { isCurrentFeed ? nowPlaying.feedState : (feed?.state ?? .live) }
    public var listeners: Int { isCurrentFeed ? nowPlaying.listeners : (feed?.listeners ?? 0) }
    public var showsGoLive: Bool { feed.map { !app.policy.isRealtime(feedID: $0.id) } ?? false }
    public var showsCaptionText: Bool { app.policy.showsCaptionText }
    public var title: String {
        if let a = airport { return "\(a.code) \(a.name ?? "")".trimmingCharacters(in: .whitespaces) }
        return feed.map { $0.airportCode } ?? airportICAO.map(Formatters.airportCode) ?? ""
    }

    public var offAirLine: String {
        let last = nowPlaying.lastHeardAt.map { Formatters.relative($0).replacingOccurrences(of: " ago", with: "") } ?? "a while"
        return "Back soon. Last heard \(last) ago"
    }

    public func load() async {
        state = .loading
        do {
            if let feedID {
                let f = try await app.api.feed(id: feedID)
                feed = f
                if let icao = f.airportIcao {
                    channels = try await app.api.feeds(near: nil, airport: icao, pinned: nil, limit: 20)
                    airport = try? await app.api.search(query: icao, scope: .airports).airports?.first { $0.icao == icao }
                }
                if channels.isEmpty { channels = [f] }
                if audioAvailable, nowPlaying.feed?.id != f.id { await nowPlaying.play(f) }
            } else if let icao = airportICAO {
                airport = try? await app.api.search(query: icao, scope: .airports).airports?.first
            }
            if let c = airport?.coordinate { map.setAirport(c) }
            map.start()
            state = .loaded
        } catch { state = .from(error) }
    }

    public func onDisappear() { map.stop() }

    public func select(channel: Feed) async {
        feed = channel
        app.deps.haptics.light()
        await nowPlaying.play(channel)
    }

    public func goLive() { if let f = feed { app.presentPaywall(.goLive(feedLabel: f.label)) { [weak self] in Task { await self?.nowPlaying.refreshGrant() } } } }

    public func tapAircraft(_ icao: String) { app.router.present(.aircraft(icao24: icao)) }

    public func openTranscript() { if let f = feed { app.router.present(.transcript(feedID: f.id)) } }

    /// Balloons with their anchors, applying the "never a wrong highlight" rule.
    public func anchoredBalloons() -> [(Balloon, BalloonAnchor)] {
        let board = nowPlaying.board
        let visible = map.visibleICAOs
        return board.visible.map { b in
            (b, HighlightRules.anchor(role: b.role, highlight: board.highlight, transmissionID: b.transmissionID, visibleAircraft: visible))
        }
    }

    public var haloICAO: String? { HighlightRules.haloAircraft(nowPlaying.board.highlight, visibleAircraft: map.visibleICAOs) }

    public var captionsLagging: Bool { showsCaptionText && nowPlaying.board.captionsLagging() }

    /// Per frame: keep camera on the talking aircraft (if allowed) and expire balloons.
    public func tick(sheetHeight: Double, now: Date = Date()) {
        nowPlaying.tick(now: now)
        if let h = haloICAO { map.focus(on: h, sheetHeight: sheetHeight, now: now) }
    }
}
