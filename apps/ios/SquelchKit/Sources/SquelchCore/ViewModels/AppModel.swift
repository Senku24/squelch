import Foundation
import Observation

/// Everything the app needs, built once at launch (the app target passes real implementations).
public struct Dependencies {
    public var environment: AppEnvironment
    public var api: APIClient
    public var realtime: RealtimeClient
    public var player: AudioPlaying
    public var purchases: PurchasesService?
    public var notifications: NotificationScheduling
    public var location: LocationProviding
    public var followActivity: FollowActivityPublishing
    public var widgets: WidgetBridging
    public var haptics: Haptics
    public var preferences: PreferencesStore
    /// Clears Keychain tokens (account deletion). The app wires this to `SessionManager.signOut()`.
    public var resetSession: @Sendable () async -> Void = {}

    public init(environment: AppEnvironment, api: APIClient, realtime: RealtimeClient, player: AudioPlaying, purchases: PurchasesService?,
                notifications: NotificationScheduling, location: LocationProviding, followActivity: FollowActivityPublishing,
                widgets: WidgetBridging, haptics: Haptics, preferences: PreferencesStore) {
        self.environment = environment; self.api = api; self.realtime = realtime; self.player = player; self.purchases = purchases
        self.notifications = notifications; self.location = location; self.followActivity = followActivity
        self.widgets = widgets; self.haptics = haptics; self.preferences = preferences
    }
}

@MainActor @Observable
public final class AppModel {
    public let deps: Dependencies
    public let router = Router()
    public let nowPlaying: NowPlayingModel

    public private(set) var user: SessionUser?
    public private(set) var config: Config?
    public private(set) var policy = TierPolicy()
    public private(set) var edition = EditionPolicy()
    public var prefs: UserPreferences { didSet { deps.preferences.save(prefs) } }
    public private(set) var isBootstrapped = false
    public private(set) var bootError: APIError?
    public var isOffline = false
    public var connection: ConnectionState = .idle
    public var toast: Toast?
    /// Premium granted by the store before the server webhook lands (B9: unlock immediately).
    private var storePremium = false
    private var handlers: [UUID: @MainActor (WsServerMessage) -> Void] = [:]
    private var listenTask: Task<Void, Never>?

    public var api: APIClient { deps.api }
    public var realtime: RealtimeClient { deps.realtime }

    public init(deps: Dependencies) {
        self.deps = deps
        self.prefs = deps.preferences.load()
        self.nowPlaying = NowPlayingModel(api: deps.api, realtime: deps.realtime, player: deps.player)
        nowPlaying.app = self
    }

    // MARK: lifecycle

    public func bootstrap() async {
        do {
            let s = try await api.createSession(revenueCatAppUserID: await deps.purchases?.appUserID)
            apply(user: s.user)
            isOffline = false
            bootError = nil
        } catch let e as APIError {
            bootError = e
            isOffline = e.isOffline
        } catch { bootError = .transport(error.localizedDescription) }
        if let c = try? await api.config() { apply(config: c) }
        if let sub = await deps.purchases?.activeSubscription() { storePremium = true; recomputePolicy(product: sub.kind.rawValue) }
        startRealtime()
        isBootstrapped = true
    }

    public func retryBootstrap() async { await bootstrap() }

    func apply(user u: SessionUser) {
        user = u
        recomputePolicy(product: u.product)
    }

    func apply(config c: Config) {
        config = c
        edition = EditionPolicy(edition: c.edition ?? user?.edition ?? .US, localAudioAvailable: c.localAudioAvailable, notice: c.notice)
        recomputePolicy(product: user?.product)
    }

    private func recomputePolicy(product: String?) {
        let tier: Tier = storePremium ? .premium : (user?.tier ?? .free)
        policy = TierPolicy(tier: tier, product: product ?? user?.product, homeFeedID: user?.homeFeedId,
                            freeDelaySeconds: config?.freeDelaySeconds ?? 60,
                            freeReplaysPerDay: config?.freeReplaysPerDay ?? 3,
                            followFreeSeconds: config?.followFreeSeconds ?? 120)
    }

    /// After purchase/restore: unlock now, then refresh the session so the server token carries the tier.
    public func entitlementChanged(isPremium: Bool, product: PlanProduct?) async {
        storePremium = isPremium
        recomputePolicy(product: product?.kind.rawValue)
        for attempt in 0..<3 {
            if let s = try? await api.createSession(revenueCatAppUserID: await deps.purchases?.appUserID) {
                apply(user: s.user)
                if s.user.tier == .premium || !isPremium { break }
            }
            try? await Task.sleep(nanoseconds: UInt64(1_000_000_000 * (attempt + 1)))
        }
        // Re-request the stream so a delayed feed becomes real time.
        await nowPlaying.refreshGrant()
    }

    public func setHomeFeed(_ feedID: String) async throws {
        try await api.setHomeFeed(id: feedID)
        prefs.homeAirportChangedAt = Date()
        if var u = user { u.homeFeedId = feedID; apply(user: u) }
    }

    // MARK: realtime fan-out

    private func startRealtime() {
        guard listenTask == nil else { return }
        let rt = realtime
        listenTask = Task { [weak self] in
            await rt.start()
            let stream = await rt.messages()
            let states = await rt.states()
            Task { [weak self] in for await s in states { self?.connection = s } }
            for await m in stream { self?.dispatch(m) }
        }
    }

    func dispatch(_ m: WsServerMessage) {
        nowPlaying.handle(m)
        handlers.values.forEach { $0(m) }
    }

    @discardableResult
    public func addRealtimeHandler(_ h: @escaping @MainActor (WsServerMessage) -> Void) -> UUID {
        let id = UUID(); handlers[id] = h; return id
    }

    public func removeRealtimeHandler(_ id: UUID?) { if let id { handlers[id] = nil } }

    // MARK: paywall

    /// The only way to open the paywall. Respects rule 1 (never before onboarding ends).
    public func presentPaywall(_ trigger: PaywallTrigger, then action: (@MainActor () -> Void)? = nil) {
        guard PaywallRules.canPresent(onboardingComplete: prefs.onboardingComplete) else { return }
        router.afterPurchase = action
        router.paywall = PaywallRequest(trigger: trigger)
    }

    /// Runs `action` if premium, else opens the paywall and runs it after purchase.
    public func requirePremium(_ trigger: PaywallTrigger, _ action: @escaping @MainActor () -> Void) {
        if policy.isPremium { action() } else { presentPaywall(trigger, then: action) }
    }

    public func handleAPIError(_ e: Error, trigger: PaywallTrigger? = nil) {
        guard let e = e as? APIError else { return }
        if e.isOffline { isOffline = true; return }
        if e.isPaywall, let trigger {
            presentPaywall(e.upgradeContext.map { .server(context: $0) } ?? trigger)
        } else {
            toast = Toast(title: "Heads up…", message: e.userMessage, style: .warning)
        }
    }

    // MARK: deep links

    public func open(_ link: DeepLink) {
        switch link {
        case .feed(let id): router.dismissSheet(); router.push(.player(feedID: id))
        case .event(let id): router.dismissSheet(); router.push(.replay(.event(id)))
        case .clip(let slug): router.present(.clip(slug: slug))
        case .airport(let icao): router.dismissSheet(); Task { await openAirport(icao) }
        case .aircraft(let icao): router.dismissSheet(); router.push(.follow(icao24: icao))
        case .paywall: presentPaywall(.settings)
        }
    }

    /// Airport link: the Tower feed (or first carried feed) in audio editions, else the map-only player.
    public func openAirport(_ icao: String) async {
        if edition.isAudioEdition, let feeds = try? await api.feeds(near: nil, airport: icao, pinned: nil, limit: 20), !feeds.isEmpty {
            let f = feeds.first { $0.kind == "tower" } ?? feeds[0]
            router.push(.player(feedID: f.id))
        } else {
            router.push(.mapOnly(airportICAO: icao))
        }
    }

    public func open(url: URL) {
        if let link = DeepLink.parse(url, webHost: deps.environment.webHost) { open(link) }
    }

    // MARK: privacy

    public func deleteAccount() async throws {
        try await api.deleteAccount()
        nowPlaying.stop()
        await deps.resetSession()
        prefs = UserPreferences()
        user = nil
        recomputePolicy(product: nil)
    }

    public func completeOnboarding() { prefs.onboardingComplete = true }

    public func recordSearch(_ q: String) { prefs.recentSearches = RecentSearches.adding(q, to: prefs.recentSearches) }
}
