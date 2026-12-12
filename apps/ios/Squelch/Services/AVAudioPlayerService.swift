import AVFoundation
import MediaPlayer
import UIKit
import SquelchCore

/// LL-HLS live player and replay queue player.
/// Fed only by REST stream grants: nothing here waits on captions, highlights or the WebSocket.
@MainActor
final class AVAudioPlayerService: NSObject, AudioPlaying {
    private(set) var state: PlaybackState = .idle { didSet { if state != oldValue { onStateChange?(state); updateNowPlaying() } } }
    var onStateChange: ((PlaybackState) -> Void)?

    private var player: AVPlayer?
    private var queue: AVQueuePlayer?
    private var queueItems: [AVPlayerItem] = []
    private var observations: [NSKeyValueObservation] = []
    private var fallbackURL: URL?
    private var title = ""
    private var subtitle = ""
    private var startedInCar = false
    private var fadeTask: Task<Void, Never>?

    override init() {
        super.init()
        configureSession()
        configureRemoteCommands()
        observeSession()
    }

    var playbackDate: Date? { (player ?? queue)?.currentItem?.currentDate() }

    // MARK: AudioPlaying

    func play(url: URL, fallbackURL: URL?, title: String, subtitle: String, userInitiated: Bool) {
        let inCar = Self.routeIsCar
        if !userInitiated && !CarPlaybackPolicy.mayAutoResume(routeIsCar: inCar, startedInCar: startedInCar, userInitiated: false) {
            state = .paused
            return
        }
        startedInCar = inCar
        stopQueue()
        self.fallbackURL = fallbackURL
        self.title = title; self.subtitle = subtitle
        activateSession()
        let p = makeLivePlayer(url: url)
        player?.pause()
        player = p
        state = .loading
        p.play()
    }

    func crossfade(to url: URL, fallbackURL: URL?, title: String, subtitle: String) {
        guard let old = player else { return play(url: url, fallbackURL: fallbackURL, title: title, subtitle: subtitle, userInitiated: true) }
        self.fallbackURL = fallbackURL
        self.title = title; self.subtitle = subtitle
        let new = makeLivePlayer(url: url)
        new.volume = 0
        new.play()
        player = new
        fadeTask?.cancel()
        fadeTask = Task { @MainActor in
            let steps = 6
            for i in 1...steps {
                try? await Task.sleep(nanoseconds: 25_000_000) // 6 x 25 ms = 150 ms
                let f = Float(i) / Float(steps)
                new.volume = f
                old.volume = 1 - f
            }
            old.pause()
        }
    }

    func playQueue(_ urls: [URL], startOffsets: [TimeInterval], title: String) {
        player?.pause(); player = nil
        observations.removeAll()
        self.title = title; self.subtitle = "Replay"
        activateSession()
        queueItems = urls.map { AVPlayerItem(url: $0) }
        let q = AVQueuePlayer(items: queueItems)
        queue = q
        observe(q)
        if let first = startOffsets.first, first > 0 { q.seek(to: CMTime(seconds: first, preferredTimescale: 600)) }
        state = .loading
        q.play()
    }

    func seek(toQueueIndex index: Int, offset: TimeInterval) {
        guard let q = queue, queueItems.indices.contains(index) else { return }
        q.removeAllItems()
        for item in queueItems[index...] {
            item.seek(to: .zero, completionHandler: nil)
            if q.canInsert(item, after: nil) { q.insert(item, after: nil) }
        }
        q.seek(to: CMTime(seconds: max(0, offset), preferredTimescale: 600))
        q.play()
    }

    func pause() { (player ?? queue)?.pause(); state = .paused }

    func resume() {
        activateSession()
        if let p = player, p.currentItem?.status == .readyToPlay {
            // Live: jump back to the live edge rather than resuming stale audio.
            p.currentItem?.seek(to: .positiveInfinity, completionHandler: nil)
        }
        (player ?? queue)?.play()
    }

    func stop() {
        fadeTask?.cancel()
        player?.pause(); player = nil
        stopQueue()
        observations.removeAll()
        state = .idle
        MPNowPlayingInfoCenter.default().nowPlayingInfo = nil
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    // MARK: players

    private func makeLivePlayer(url: URL) -> AVPlayer {
        let item = AVPlayerItem(url: url)
        item.preferredForwardBufferDuration = 1
        item.automaticallyPreservesTimeOffsetFromLive = true
        let p = AVPlayer(playerItem: item)
        p.automaticallyWaitsToMinimizeStalling = true
        observations.removeAll()
        observe(p)
        let failed = item.observe(\.status, options: [.new]) { [weak self] item, _ in
            guard item.status == .failed else { return }
            let message = item.error?.localizedDescription ?? "Playback failed"
            Task { @MainActor in self?.handleFailure(message) }
        }
        observations.append(failed)
        return p
    }

    private func observe(_ p: AVPlayer) {
        let o = p.observe(\.timeControlStatus, options: [.new]) { [weak self] p, _ in
            let status = p.timeControlStatus
            Task { @MainActor in
                guard let self, self.player === p || self.queue === p else { return }
                switch status {
                case .playing: self.state = .playing
                case .waitingToPlayAtSpecifiedRate: if self.state != .paused { self.state = .loading }
                case .paused: if case .loading = self.state {} else if self.state == .playing { self.state = .paused }
                @unknown default: break
                }
            }
        }
        observations.append(o)
    }

    private func handleFailure(_ message: String) {
        if let fb = fallbackURL {
            fallbackURL = nil
            let p = makeLivePlayer(url: fb)
            player = p
            p.play()
        } else {
            state = .failed(message)
        }
    }

    private func stopQueue() { queue?.pause(); queue?.removeAllItems(); queue = nil; queueItems = [] }

    // MARK: session

    private func configureSession() {
        try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .spokenAudio, policy: .longFormAudio)
    }

    private func activateSession() { try? AVAudioSession.sharedInstance().setActive(true) }

    static var routeIsCar: Bool {
        AVAudioSession.sharedInstance().currentRoute.outputs.contains { $0.portType == .carAudio }
    }

    private func observeSession() {
        let nc = NotificationCenter.default
        nc.addObserver(forName: AVAudioSession.interruptionNotification, object: nil, queue: .main) { [weak self] note in
            let info = note.userInfo ?? [:]
            let type = (info[AVAudioSessionInterruptionTypeKey] as? UInt).flatMap(AVAudioSession.InterruptionType.init(rawValue:))
            let options = AVAudioSession.InterruptionOptions(rawValue: info[AVAudioSessionInterruptionOptionKey] as? UInt ?? 0)
            MainActor.assumeIsolated {
                guard let self else { return }
                switch type {
                case .began: if self.state == .playing { self.state = .paused }
                case .ended:
                    if options.contains(.shouldResume),
                       CarPlaybackPolicy.mayAutoResume(routeIsCar: Self.routeIsCar, startedInCar: self.startedInCar, userInitiated: false) {
                        self.resume()
                    }
                default: break
                }
            }
        }
        nc.addObserver(forName: AVAudioSession.routeChangeNotification, object: nil, queue: .main) { [weak self] note in
            let reason = (note.userInfo?[AVAudioSessionRouteChangeReasonKey] as? UInt).flatMap(AVAudioSession.RouteChangeReason.init(rawValue:))
            MainActor.assumeIsolated {
                // Headphones unplugged: pause, never blast audio from the speaker.
                if reason == .oldDeviceUnavailable { self?.pause() }
            }
        }
    }

    // MARK: lock screen / Control Center

    private func configureRemoteCommands() {
        let c = MPRemoteCommandCenter.shared()
        c.playCommand.addTarget { [weak self] _ in MainActor.assumeIsolated { self?.resume() }; return .success }
        c.pauseCommand.addTarget { [weak self] _ in MainActor.assumeIsolated { self?.pause() }; return .success }
        c.togglePlayPauseCommand.addTarget { [weak self] _ in
            MainActor.assumeIsolated { guard let self else { return }; self.state == .playing ? self.pause() : self.resume() }
            return .success
        }
        c.skipForwardCommand.isEnabled = false
        c.skipBackwardCommand.isEnabled = false
    }

    private func updateNowPlaying() {
        guard state != .idle else { return }
        var info: [String: Any] = [
            MPMediaItemPropertyTitle: title,
            MPMediaItemPropertyArtist: subtitle,
            MPMediaItemPropertyAlbumTitle: APP_NAME,
            MPNowPlayingInfoPropertyIsLiveStream: queue == nil,
            MPNowPlayingInfoPropertyPlaybackRate: state == .playing ? 1.0 : 0.0,
        ]
        if let image = UIImage(named: "NowPlayingArt") {
            info[MPMediaItemPropertyArtwork] = MPMediaItemArtwork(boundsSize: image.size) { _ in image }
        }
        MPNowPlayingInfoCenter.default().nowPlayingInfo = info
        MPNowPlayingInfoCenter.default().playbackState = state == .playing ? .playing : .paused
    }
}
