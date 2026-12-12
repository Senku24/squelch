import Foundation
import Observation

/// The live listening session shared by the player, follow screen and mini player:
/// current feed, stream grant, feed status, balloons, transcript history and listening time.
@MainActor @Observable
public final class NowPlayingModel {
    let api: APIClient
    let realtime: RealtimeClient
    public let player: AudioPlaying
    weak var app: AppModel?

    public private(set) var feed: Feed?
    public private(set) var grant: StreamGrant?
    public private(set) var playback: PlaybackState = .idle
    public private(set) var feedState: FeedState = .live
    public private(set) var listeners: Int = 0
    public private(set) var lastHeardAt: Date?
    public var board = BalloonBoard()
    /// Finished transmissions heard this session (transcript log), newest last.
    public private(set) var history: [Balloon] = []
    public private(set) var captionsUpgradeRequired = false
    public private(set) var error: APIError?
    public private(set) var tracker = ListeningTracker()
    private var feedLabels: [String: String] = [:]
    private var aircraftNames: [String: String] = [:]

    init(api: APIClient, realtime: RealtimeClient, player: AudioPlaying) {
        self.api = api; self.realtime = realtime; self.player = player
        player.onStateChange = { [weak self] s in self?.playerStateChanged(s) }
    }

    public var isPlaying: Bool { playback == .playing || playback == .loading }
    public var isActive: Bool { feed != nil && playback != .idle }
    public var isRealtime: Bool { grant?.rendition == "rt" }
    public var delaySeconds: Int { grant?.delaySeconds ?? (isRealtime ? 0 : 60) }

    /// Mini player second line: latest words for premium, "Listening 60 s behind" when delayed.
    public var miniPlayerLine: String {
        if !(app?.policy.showsCaptionText ?? false) {
            return isRealtime ? "Listening live" : "Listening \(delaySeconds) s behind"
        }
        let latest = board.visible.max { $0.receivedAt < $1.receivedAt } ?? history.last
        return latest?.text ?? "Listening live"
    }

    // MARK: control

    public func play(_ feed: Feed, userInitiated: Bool = true) async {
        let switching = self.feed != nil && self.feed?.id != feed.id && isPlaying
        if let old = self.feed, old.id != feed.id { await realtime.unsubscribe(.feed(old.id)); board.clear() }
        self.feed = feed
        feedLabels[feed.id] = feed.label
        feedState = feed.state
        listeners = feed.listeners ?? listeners
        error = nil
        captionsUpgradeRequired = false
        await realtime.subscribe(.feed(feed.id))
        do {
            let g = try await api.stream(feedID: feed.id)
            grant = g
            guard let url = URL(string: g.url) else { throw APIError.decoding("stream url") }
            let fb = g.fallbackUrl.flatMap(URL.init(string:))
            if switching { player.crossfade(to: url, fallbackURL: fb, title: feed.displayTitle, subtitle: APP_NAME) }
            else { player.play(url: url, fallbackURL: fb, title: feed.displayTitle, subtitle: APP_NAME, userInitiated: userInitiated) }
            app?.deps.haptics.light()
        } catch let e as APIError {
            error = e
            if e.code == .feed_offline { feedState = .offline }
            app?.handleAPIError(e)
        } catch {}
    }

    public func play(feedID: String) async {
        if feed?.id == feedID, isPlaying { return }
        do { await play(try await api.feed(id: feedID)) } catch { app?.handleAPIError(error); self.error = error as? APIError }
    }

    /// Signed URLs expire after 5 minutes; re-request (also after an entitlement change).
    public func refreshGrant() async {
        guard let f = feed, isActive else { return }
        if let g = try? await api.stream(feedID: f.id), g.rendition != grant?.rendition, let url = URL(string: g.url) {
            grant = g
            player.crossfade(to: url, fallbackURL: g.fallbackUrl.flatMap(URL.init(string:)), title: f.displayTitle, subtitle: APP_NAME)
        }
    }

    public func togglePlayPause() {
        switch playback {
        case .playing, .loading: player.pause()
        case .paused: player.resume()
        default: if let f = feed { Task { await play(f) } }
        }
    }

    public func stop() {
        player.stop()
        tracker.stop()
        flushListening()
        if let f = feed { Task { await realtime.unsubscribe(.feed(f.id)) } }
        feed = nil; grant = nil; board.clear()
    }

    /// Name lookups so free-tier placeholder balloons can show a speaker label.
    public func registerAircraftName(_ icao: String, callsign: String) { aircraftNames[icao] = callsign }

    // MARK: realtime

    func handle(_ m: WsServerMessage) {
        switch m {
        case .caption(let c) where c.feedId == feed?.id:
            let prior = board.visible
            board.apply(caption: c)
            archiveReplaced(prior)
        case .highlight(let h) where h.feedId == feed?.id:
            board.apply(highlight: h)
            if !(app?.policy.showsCaptionText ?? false), h.state == "transmitting" {
                let name = h.icao24.flatMap { aircraftNames[$0] }
                let label = name ?? feed?.label ?? "On frequency"
                board.applyPlaceholder(highlight: h, speakerLabel: label, role: h.icao24 == nil ? .unknown : .pilot)
            }
        case .feedStatus(let s):
            if s.feedId == feed?.id {
                feedState = FeedState(raw: s.state)
                listeners = s.listeners ?? listeners
                lastHeardAt = ISO8601.date(s.lastHeardAt) ?? lastHeardAt
            }
        case .upgradeRequired(let u) where u.feature == "captions":
            captionsUpgradeRequired = true
        default: break
        }
    }

    public func tick(now: Date = Date()) {
        let prior = board.visible
        board.tick(now: now)
        archiveReplaced(prior)
    }

    private func archiveReplaced(_ prior: [Balloon]) {
        for b in prior where board.balloon(for: b.transmissionID) == nil && !b.isPlaceholder && !history.contains(where: { $0.id == b.id }) {
            history.append(b)
        }
        if history.count > 300 { history.removeFirst(history.count - 300) }
    }

    /// All transcript lines this session plus what is on screen now.
    public var transcript: [Balloon] {
        (history + board.visible.filter { !$0.isPlaceholder }).sorted { $0.startTs < $1.startTs }
    }

    // MARK: player + logbook

    private func playerStateChanged(_ s: PlaybackState) {
        playback = s
        if s == .playing { tracker.start(feedID: feed?.id) } else if s != .loading { tracker.stop(); flushListening() }
    }

    public func flushListening() {
        let reports = tracker.pending
        guard !reports.isEmpty else { return }
        Task {
            for r in reports {
                if let res = try? await api.reportListening(r) {
                    tracker.markSent(r.id)
                    if let stamp = res.newStamps?.first {
                        app?.deps.haptics.success()
                        app?.toast = Toast(title: stamp.title ?? "New stamp", message: stamp.description, style: .stamp)
                    }
                }
            }
        }
    }
}
