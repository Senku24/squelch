import Foundation
import Observation

@MainActor @Observable
public final class FollowViewModel {
    public let app: AppModel
    public let icao24: String
    public private(set) var state: LoadState = .idle
    public private(set) var aircraft: Aircraft?
    public private(set) var display: FollowDisplay = .tuned(feedID: nil)
    public private(set) var handoffCaption: String?
    public private(set) var isFollowing = true
    public private(set) var groundSpeeds: [Double] = []
    public private(set) var altitudes: [Double] = []
    public private(set) var currentFeedLabel: String?
    public let map: MapSceneModel
    private var gate = AutoSwitchGate()
    private var freeTimer: FreeFollowTimer?
    private var handler: UUID?
    private var captionTask: Task<Void, Never>?
    private var lastLabels: (from: String?, to: String?) = (nil, nil)

    public init(app: AppModel, icao24: String) {
        self.app = app; self.icao24 = icao24
        self.map = MapSceneModel(app: app, center: Coordinate(lat: 37.6189, lon: -122.3750), zoom: 11)
        map.followedICAO = icao24
    }

    public var callsign: String { aircraft?.displayCallsign ?? Formatters.callsign(icao24) }
    public var live: RenderedAircraft? { map.tracks.render(icao24) }
    public var groundSpeed: Int { Int((live?.groundSpeedKt ?? aircraft?.position?.gsKt ?? 0).rounded()) }
    public var altitude: Int { live?.altitudeFt ?? aircraft?.position?.altFt ?? 0 }
    public var summaryLine: String? { aircraft?.summary }
    public var summaryAge: String? { ISO8601.date(aircraft?.summaryAt).map { Formatters.age($0) } }
    public var airlineCode: String { String((aircraft?.operatorIcao ?? aircraft?.callsign ?? "").prefix(2)).uppercased() }

    public func start() async {
        state = .loading
        handler = app.addRealtimeHandler { [weak self] m in self?.handle(m) }
        do {
            let a = try await app.api.aircraft(icao24: icao24)
            aircraft = a
            if let c = a.coordinate { map.setAirport(c) }
            await app.realtime.subscribe(.aircraft(icao24))
            await app.realtime.follow(icao24)
            map.start()
            freeTimer = FreeFollowTimer(limitSeconds: app.policy.followLimitSeconds)
            if let fs = try? await app.api.follow(icao24: icao24) { apply(state: fs) }
            else if let feedID = a.controllingFeedId { await tune(feedID, immediately: true) }
            app.deps.followActivity.start(callsign: callsign, route: a.routeLine, altitudeFt: a.position?.altFt,
                                          controller: currentFeedLabel ?? "", lastLine: a.summary)
            state = .loaded
        } catch {
            state = .from(error)
            app.handleAPIError(error, trigger: .follow(callsign: callsign))
        }
    }

    public func stop() {
        app.removeRealtimeHandler(handler); handler = nil
        map.stop()
    }

    /// Following toggle off: stop AutoSwitch; the map stays.
    public func setFollowing(_ on: Bool) async {
        isFollowing = on
        if on {
            await app.realtime.follow(icao24)
            freeTimer = FreeFollowTimer(limitSeconds: app.policy.followLimitSeconds)
        } else {
            await app.realtime.unfollow(icao24)
            gate.cancel()
            app.deps.followActivity.end()
        }
    }

    public func openFlightLog() {
        let cs = callsign
        app.requirePremium(.flightLog(callsign: cs)) { [app, icao24] in app.router.push(.flightLog(icao24: icao24, callsign: cs)) }
    }

    func apply(state fs: FollowState) {
        display = FollowPresenter.display(state: fs.state, feedID: fs.feedId, nextFeedID: fs.nextFeedId, etaSeconds: fs.etaSeconds,
                                          toLabel: fs.toLabel, callsign: callsign)
        if fs.state == "tuned", let f = fs.feedId { Task { await tune(f, immediately: app.nowPlaying.feed == nil) } }
    }

    func handle(_ m: WsServerMessage) {
        switch m {
        case .follow(let f) where f.icao24 == icao24 && isFollowing:
            display = FollowPresenter.display(f, callsign: callsign)
            if f.state == "tuned", let feedID = f.feedId, feedID != app.nowPlaying.feed?.id {
                lastLabels = (f.fromLabel, f.toLabel)
                gate.request(feedID)
            }
        case .positions(let p):
            if let a = p.aircraft.first(where: { $0.icao24 == icao24 }) {
                if let gs = a.gsKt { groundSpeeds = Array((groundSpeeds + [gs]).suffix(60)) }
                if let alt = a.altFt { altitudes = Array((altitudes + [Double(alt)]).suffix(60)) }
                app.deps.followActivity.update(altitudeFt: a.altFt, controller: currentFeedLabel ?? "", lastLine: app.nowPlaying.transcript.last?.text)
            }
        default: break
        }
    }

    /// Per frame: AutoSwitch gate (never mid-transmission), free follow limit, camera.
    public func tick(sheetHeight: Double, now: Date = Date()) {
        app.nowPlaying.tick(now: now)
        if let target = gate.poll(currentFeedID: app.nowPlaying.feed?.id, transmitting: app.nowPlaying.board.isTransmitting(now: now), now: now) {
            Task { await tune(target, immediately: false) }
        }
        if var t = freeTimer, isFollowing, t.shouldShowPaywall(now: now) {
            freeTimer = t
            app.presentPaywall(.follow(callsign: callsign))
        }
        map.focus(on: icao24, sheetHeight: sheetHeight, now: now)
    }

    private func tune(_ feedID: String, immediately: Bool) async {
        guard app.edition.isAudioEdition else { return }
        let wasPlaying = app.nowPlaying.feed != nil
        await app.nowPlaying.play(feedID: feedID)
        currentFeedLabel = app.nowPlaying.feed?.displayTitle
        if wasPlaying && !immediately {
            showHandoff(FollowPresenter.handoffCaption(from: lastLabels.from, to: lastLabels.to ?? currentFeedLabel, callsign: callsign))
        }
        app.deps.followActivity.update(altitudeFt: altitude, controller: currentFeedLabel ?? "", lastLine: nil)
    }

    private func showHandoff(_ text: String?) {
        handoffCaption = text
        captionTask?.cancel()
        captionTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 4_000_000_000)
            if !Task.isCancelled { self?.handoffCaption = nil }
        }
    }

    /// Chip at the top: bring the camera back to the followed aircraft.
    public func returnToAircraft(sheetHeight: Double) { map.recenter(on: icao24, sheetHeight: sheetHeight) }

    public func keepFollowingOnGround() async {
        if case .landed = display, let ground = try? await app.api.follow(icao24: icao24) { apply(state: ground) }
    }
}
