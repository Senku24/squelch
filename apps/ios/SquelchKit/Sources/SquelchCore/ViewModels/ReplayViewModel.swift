import Foundation
import Observation

@MainActor @Observable
public final class ReplayViewModel {
    public enum Problem: Sendable, Equatable { case none, quotaUsed, outsideWindow, audioExpired }

    public let app: AppModel
    public let target: ReplayTarget
    public private(set) var state: LoadState = .idle
    public private(set) var event: Event?
    public private(set) var feed: Feed?
    public private(set) var timeline: ReplayTimeline?
    public private(set) var replaysLeft: Int?
    public private(set) var problem: Problem = .none
    public var playhead: TimeInterval = 0
    public private(set) var isPlaying = false
    public private(set) var isScrubbing = false
    public private(set) var sharing = false
    public var shareURL: URL?
    public let map: MapSceneModel
    private var lastTick: Date?

    public init(app: AppModel, target: ReplayTarget) {
        self.app = app; self.target = target
        self.map = MapSceneModel(app: app, center: Coordinate(lat: 37.6189, lon: -122.3750), zoom: 12)
    }

    public var isEmergency: Bool { event?.isEmergency ?? false }
    public var headerLine: String {
        var parts = ["Replay"]
        if let e = event { parts.append(e.airportCode); if let v = e.viewCount { parts.append("\(Formatters.count(v)) views") } }
        else if let f = feed { parts.append(f.airportCode) }
        return parts.joined(separator: " · ")
    }
    public var quotaChip: String? {
        guard !app.policy.isPremium, let left = replaysLeft else { return nil }
        return "\(left) of \(app.policy.freeReplaysPerDay) free replays left today"
    }

    public func load() async {
        state = .loading
        do {
            let (feedID, from, to): (String, Date, Date)
            switch target {
            case .event(let id):
                let e = try await app.api.event(id: id)
                event = e
                guard let f = e.feedId else { throw APIError.problem(status: 404, code: .not_found, title: "Not found", detail: nil, upgradeContext: nil) }
                let center = e.replayFromDate ?? e.detectedDate ?? Date()
                feedID = f; from = e.replayFromDate ?? center.addingTimeInterval(-120); to = e.replayToDate ?? center.addingTimeInterval(180)
                map.emergencyICAO = e.isEmergency ? e.icao24 : nil
            case .window(let f, let a, let b): feedID = f; from = a; to = b
            }
            if Date().timeIntervalSince(from) > 30 * 86_400 { problem = .audioExpired; state = .loaded; return }
            feed = try? await app.api.feed(id: feedID)
            let hist = try await app.api.history(feedID: feedID, from: from, to: to)
            replaysLeft = hist.replaysLeftToday
            var airportCoord: Coordinate?
            if let icao = feed?.airportIcao ?? event?.airportIcao {
                airportCoord = try? await app.api.search(query: icao, scope: .airports).airports?.first?.coordinate
            }
            var tracks: [PositionTrack] = []
            if let c = airportCoord {
                map.setAirport(c)
                tracks = (try? await app.api.positions(bbox: .around(c, radiusKm: 40), from: from, to: to)) ?? []
            }
            let tl = ReplayTimeline(from: from, to: to, transmissions: hist.transmissions ?? [], tracks: tracks)
            timeline = tl
            if let d = event?.detectedDate { playhead = tl.clamp(d.timeIntervalSince(from) - 10) }
            if (hist.transmissions ?? []).allSatisfy({ $0.audioUrl == nil }) && !(hist.transmissions ?? []).isEmpty { problem = .audioExpired }
            applyPlayhead()
            state = .loaded
        } catch let e as APIError {
            switch e.code {
            case .replay_quota: problem = .quotaUsed; app.presentPaywall(.replayQuota)
            case .tier_window: problem = .outsideWindow
            default: break
            }
            state = problem == .none ? .from(e) : .loaded
        } catch { state = .from(error) }
    }

    // MARK: transport

    public func togglePlay() {
        guard let tl = timeline else { return }
        if isPlaying { app.nowPlaying.player.pause(); isPlaying = false; return }
        let urls = tl.transmissions.compactMap { $0.audioUrl.flatMap(URL.init(string:)) }
        guard !urls.isEmpty else { return }
        if app.nowPlaying.isActive { app.nowPlaying.player.pause() }
        startQueue(at: playhead)
        isPlaying = true
        lastTick = Date()
    }

    private func startQueue(at t: TimeInterval) {
        guard let tl = timeline else { return }
        let playable = tl.capsules.filter { c in tl.transmissions.first { $0.id == c.id }?.audioUrl != nil && c.end >= t }
        let urls = playable.compactMap { c in tl.transmissions.first { $0.id == c.id }?.audioUrl.flatMap(URL.init(string:)) }
        let offsets = playable.enumerated().map { i, c in i == 0 ? max(0, t - c.start) : 0 }
        app.nowPlaying.player.playQueue(urls, startOffsets: offsets, title: headerLine)
    }

    public func skip(_ seconds: TimeInterval) { seek(to: playhead + seconds) }

    public func beginScrub() { isScrubbing = true }

    public func seek(to t: TimeInterval) {
        guard let tl = timeline else { return }
        playhead = tl.clamp(t)
        applyPlayhead()
        if isPlaying { startQueue(at: playhead) }
    }

    public func endScrub(at t: TimeInterval) { isScrubbing = false; seek(to: t) }

    public func jump(to capsule: TimelineCapsule) { seek(to: capsule.start) }

    /// Wall clock advance while playing; silence between transmissions is skipped to the next capsule.
    public func tick(now: Date = Date()) {
        guard isPlaying, !isScrubbing, let tl = timeline else { lastTick = now; return }
        let dt = now.timeIntervalSince(lastTick ?? now)
        lastTick = now
        var next = playhead + dt
        if tl.activeTransmission(at: next) == nil, let n = tl.nextCapsuleStart(after: next), n - next > 1.5 { next = n }
        if next >= tl.duration { next = tl.duration; isPlaying = false; app.nowPlaying.player.pause() }
        playhead = next
        applyPlayhead()
    }

    private func applyPlayhead() {
        guard let tl = timeline else { return }
        map.tracks.setSnapshot(tl.aircraft(at: playhead))
        if let e = map.emergencyICAO ?? event?.icao24 { map.tracks.setTrail(e, tl.trail(e, upTo: playhead)) }
    }

    /// Balloons at the playhead, with the transmission's own attribution deciding the anchor.
    public func balloons() -> [(Balloon, BalloonAnchor)] {
        guard let tl = timeline else { return [] }
        let visible = map.visibleICAOs
        return tl.balloons(at: playhead).compactMap { t in
            guard let start = ISO8601.date(t.startTs) else { return nil }
            let role = SpeakerRole(raw: t.transcript?.speakerRole)
            let words: [WordTiming] = (t.transcript?.words ?? []).compactMap { w in
                guard let s = w.w else { return nil }
                return WordTiming(w: s, t0Ms: w.t0Ms ?? 0, t1Ms: w.t1Ms ?? 0)
            }
            let label = role == .atc ? (feed?.label ?? "ATC") : (t.transcript?.callsigns?.first.map(Formatters.callsign) ?? "Pilot")
            let b = Balloon(transmissionID: t.id, feedID: t.feedId, role: role, speakerLabel: label, startTs: start, words: words,
                            isFinal: true, isPlaceholder: false, receivedAt: start)
            let anchor: BalloonAnchor
            if role == .atc { anchor = .tower }
            else if let icao = t.attribution?.icao24, visible.contains(icao) { anchor = .aircraft(icao) }
            else { anchor = .floating }
            return (b, anchor)
        }
    }

    public var playbackDate: Date? { timeline?.date(at: playhead) }

    public var haloICAO: String? {
        guard let t = timeline?.activeTransmission(at: playhead), let icao = t.attribution?.icao24, map.visibleICAOs.contains(icao) else { return nil }
        return icao
    }

    // MARK: share & download

    /// Share creates a link at the playhead (for everyone).
    public func share() async { await makeClip(withVideo: false) }

    /// Download (audio + captioned video) is premium.
    public func download() {
        app.requirePremium(.download) { [weak self] in Task { await self?.makeClip(withVideo: true) } }
    }

    private func makeClip(withVideo: Bool) async {
        guard let tl = timeline, let feedID = feed?.id ?? event?.feedId else { return }
        sharing = true
        defer { sharing = false }
        let from = tl.date(at: max(0, playhead - 30)), to = tl.date(at: min(tl.duration, playhead + 30))
        let key = "\(feedID)-\(Int(from.timeIntervalSince1970))-\(withVideo)"
        do {
            let clip = try await app.api.createClip(ClipRequest(feedId: feedID, from: ISO8601.string(from), to: ISO8601.string(to), withVideo: withVideo), idempotencyKey: key)
            shareURL = (withVideo ? clip.videoUrl ?? clip.audioUrl : nil).flatMap(URL.init(string:)) ?? clip.shareUrl.flatMap(URL.init(string:))
        } catch { app.handleAPIError(error, trigger: .download) }
    }

    public func backToLive() {
        if isPlaying { app.nowPlaying.player.pause(); isPlaying = false }
        if let f = feed?.id ?? event?.feedId { app.router.push(.player(feedID: f)) }
    }

    public func onDisappear() {
        if isPlaying { app.nowPlaying.player.stop(); isPlaying = false }
    }
}
