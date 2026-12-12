import Foundation

public enum PlaybackState: Sendable, Equatable { case idle, loading, playing, paused, failed(String) }

/// The live/replay audio player. Implemented with AVPlayer in the app target.
/// It is fed only by REST stream grants: captions, highlights and the WebSocket never gate audio.
@MainActor
public protocol AudioPlaying: AnyObject {
    var state: PlaybackState { get }
    /// Program date time of what is being heard right now (aligns caption words to audio).
    var playbackDate: Date? { get }
    var onStateChange: ((PlaybackState) -> Void)? { get set }
    func play(url: URL, fallbackURL: URL?, title: String, subtitle: String, userInitiated: Bool)
    /// Plays a queue of clips (replay), starting at `offset` seconds into the first.
    func playQueue(_ urls: [URL], startOffsets: [TimeInterval], title: String)
    func seek(toQueueIndex index: Int, offset: TimeInterval)
    func pause()
    func resume()
    func stop()
    /// 150 ms crossfade to a new live URL (channel switch / AutoSwitch).
    func crossfade(to url: URL, fallbackURL: URL?, title: String, subtitle: String)
}

public struct PurchaseOutcome: Sendable, Equatable {
    public var isPremium: Bool
    public var product: PlanProduct?
    public var cancelled: Bool
    public init(isPremium: Bool, product: PlanProduct?, cancelled: Bool = false) { self.isPremium = isPremium; self.product = product; self.cancelled = cancelled }
}

public struct ActiveSubscription: Sendable, Equatable {
    public var productID: String
    public var kind: PlanKind
    public var expiresAt: Date?
    public var willRenew: Bool
    public init(productID: String, kind: PlanKind, expiresAt: Date?, willRenew: Bool) { self.productID = productID; self.kind = kind; self.expiresAt = expiresAt; self.willRenew = willRenew }
}

/// Store purchases (RevenueCat in the app target).
public protocol PurchasesService: Sendable {
    var appUserID: String? { get async }
    func offerings(offeringID: String?) async throws -> [PlanProduct]
    func purchase(_ product: PlanProduct) async throws -> PurchaseOutcome
    func restore() async throws -> PurchaseOutcome
    func activeSubscription() async -> ActiveSubscription?
}

public enum PurchaseError: Error, Sendable, Equatable { case storeMessage(String), notConfigured }

public protocol NotificationScheduling: Sendable {
    func requestAuthorization() async -> Bool
    func scheduleTrialReminder(at date: Date, body: String) async
    func cancelTrialReminder() async
    func registerForRemoteNotifications() async
}

public protocol LocationProviding: Sendable {
    /// Asks permission (after our pre-prompt) and returns one fix, or nil if denied/unavailable.
    func currentLocation() async -> Coordinate?
    var isDenied: Bool { get async }
}

/// Live Activity / lock-screen widget for the followed flight (ActivityKit in the app target).
@MainActor
public protocol FollowActivityPublishing: AnyObject {
    func start(callsign: String, route: String, altitudeFt: Int?, controller: String, lastLine: String?)
    func update(altitudeFt: Int?, controller: String, lastLine: String?)
    func end()
}

/// Writes data the home-screen widget reads (App Group).
public protocol WidgetBridging: Sendable {
    func writePinned(_ feeds: [Feed])
}

public protocol Haptics: Sendable {
    func light()
    func success()
    func warning()
}

// MARK: no-op defaults (previews, tests, platforms without the framework)

@MainActor
public final class SilentAudioPlayer: AudioPlaying {
    public private(set) var state: PlaybackState = .idle { didSet { onStateChange?(state) } }
    public var playbackDate: Date?
    public var onStateChange: ((PlaybackState) -> Void)?
    public private(set) var lastURL: URL?
    public private(set) var crossfades = 0
    public init() {}
    public func play(url: URL, fallbackURL: URL?, title: String, subtitle: String, userInitiated: Bool) { lastURL = url; state = .playing }
    public func playQueue(_ urls: [URL], startOffsets: [TimeInterval], title: String) { lastURL = urls.first; state = .playing }
    public func seek(toQueueIndex index: Int, offset: TimeInterval) {}
    public func pause() { state = .paused }
    public func resume() { state = .playing }
    public func stop() { state = .idle; lastURL = nil }
    public func crossfade(to url: URL, fallbackURL: URL?, title: String, subtitle: String) { lastURL = url; crossfades += 1; state = .playing }
}

public struct NoopNotifications: NotificationScheduling {
    public init() {}
    public func requestAuthorization() async -> Bool { false }
    public func scheduleTrialReminder(at date: Date, body: String) async {}
    public func cancelTrialReminder() async {}
    public func registerForRemoteNotifications() async {}
}

public struct NoopLocation: LocationProviding {
    public var fixed: Coordinate?
    public init(fixed: Coordinate? = nil) { self.fixed = fixed }
    public func currentLocation() async -> Coordinate? { fixed }
    public var isDenied: Bool { get async { fixed == nil } }
}

@MainActor
public final class NoopFollowActivity: FollowActivityPublishing {
    public init() {}
    public func start(callsign: String, route: String, altitudeFt: Int?, controller: String, lastLine: String?) {}
    public func update(altitudeFt: Int?, controller: String, lastLine: String?) {}
    public func end() {}
}

public struct NoopWidgetBridge: WidgetBridging { public init() {}; public func writePinned(_ feeds: [Feed]) {} }
public struct NoopHaptics: Haptics { public init() {}; public func light() {}; public func success() {}; public func warning() {} }

/// Shared App Group format for the pinned-airports widget.
public struct WidgetAirport: Codable, Sendable, Equatable {
    public var code: String
    public var feedID: String
    public var label: String
    public var listeners: Int
    public var live: Bool
    public init(code: String, feedID: String, label: String, listeners: Int, live: Bool) { self.code = code; self.feedID = feedID; self.label = label; self.listeners = listeners; self.live = live }
    public static let defaultsKey = "squelch.widget.pinned"
}

public final class AppGroupWidgetBridge: WidgetBridging, @unchecked Sendable {
    private let defaults: UserDefaults?
    public init(appGroup: String) { defaults = UserDefaults(suiteName: appGroup) }
    public func writePinned(_ feeds: [Feed]) {
        let items = feeds.prefix(4).map { WidgetAirport(code: $0.airportCode, feedID: $0.id, label: $0.label, listeners: $0.listeners ?? 0, live: $0.state == .live) }
        if let d = try? JSONEncoder().encode(Array(items)) { defaults?.set(d, forKey: WidgetAirport.defaultsKey) }
    }
}
