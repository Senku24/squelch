import Foundation

/// Sample data for previews, snapshot tests and unit tests. Never used in release networking.
public enum Fixtures {
    public static let sfo = Coordinate(lat: 37.6189, lon: -122.3750)
    public static let now = ISO8601.date("2026-12-11T09:41:00.000Z")!

    public static func iso(_ offset: TimeInterval) -> String { ISO8601.string(now.addingTimeInterval(offset)) }

    public static let sfoTower = Feed(id: "0193a1f0-0000-7000-8000-000000000001", label: "SFO Tower", kind: "tower", frequencyMhz: "120.500",
                                      airportIcao: "KSFO", facility: Facility(id: nil, kind: "airport", ident: "KSFO", name: "San Francisco Intl"),
                                      status: "live", listeners: 862, distanceKm: 12)
    public static let sfoGround = Feed(id: "0193a1f0-0000-7000-8000-000000000002", label: "SFO Ground", kind: "ground", frequencyMhz: "121.800",
                                       airportIcao: "KSFO", status: "live", listeners: 211, distanceKm: 12)
    public static let norcal = Feed(id: "0193a1f0-0000-7000-8000-000000000003", label: "NorCal Approach", kind: "approach", frequencyMhz: "135.650",
                                    airportIcao: "KSFO", status: "live", listeners: 140, distanceKm: 12)
    public static let jfkTower = Feed(id: "0193a1f0-0000-7000-8000-000000000004", label: "JFK Tower", kind: "tower", frequencyMhz: "119.100",
                                      airportIcao: "KJFK", status: "live", listeners: 1204)
    public static let yyzTower = Feed(id: "0193a1f0-0000-7000-8000-000000000005", label: "YYZ Tower", kind: "tower", frequencyMhz: "118.350",
                                      airportIcao: "CYYZ", status: "live", listeners: 538)
    public static let ordTower = Feed(id: "0193a1f0-0000-7000-8000-000000000006", label: "ORD Tower", kind: "tower", frequencyMhz: "126.900",
                                      airportIcao: "KORD", status: "degraded", listeners: 411)

    public static let birdStrike = Event(id: "0193a1f0-0000-7000-8000-0000000000e1", type: "bird_strike", severity: "high", status: "published",
                                         title: "Bird strike on departure, returning to land on 28L", summary: "SKW 5512 reported birds in the left engine.",
                                         quote: "We took a couple of birds in the left engine.", airportIcao: "KSFO", feedId: sfoTower.id, icao24: "a1b2c3",
                                         detectedAt: iso(-480), publishedAt: iso(-420), viewCount: 12_408, replayFrom: iso(-600), replayTo: iso(-300))
    public static let goAround = Event(id: "0193a1f0-0000-7000-8000-0000000000e2", type: "go_around", severity: "medium", title: "Go-around at DCA",
                                       quote: "Going around, vehicle on the runway.", airportIcao: "KDCA", detectedAt: iso(-1320), viewCount: 3_120)
    public static let banter = Event(id: "0193a1f0-0000-7000-8000-0000000000e3", type: "banter", severity: "low", title: "Retirement flight",
                                     quote: "Happy retirement, captain. Thirty-one years.", airportIcao: "KATL", detectedAt: iso(-3600), viewCount: 8_812)

    public static let home = HomeFeed(pinned: [jfkTower, sfoTower, yyzTower, ordTower],
                                      sections: [HomeFeedSection(id: "happening_now", title: "Happening now", cards: [birdStrike, goAround, banter]),
                                                 HomeFeedSection(id: "top_replays", title: "Top replays", cards: [birdStrike])])

    public static let ual574 = Aircraft(icao24: "a0b1c2", callsign: "UAL574", flightNumber: "UA 574", registration: nil, typeCode: "B738",
                                        operatorIcao: "UAL", origin: "Las Vegas", destination: "San Francisco", phase: "approach",
                                        position: Position(t: iso(0), lat: 37.58, lon: -122.27, altFt: 1850, gsKt: 139, trackDeg: 284, onGround: false),
                                        summary: "On a 4-mile final for 28L, winds calm.", summaryAt: iso(-32), controllingFeedId: sfoTower.id)

    public static let positions = WsPositions(subId: "s1", t: iso(0), aircraft: [
        WsPositionAircraft(icao24: "a0b1c2", callsign: "UAL574", lat: 37.58, lon: -122.27, altFt: 1850, gsKt: 139, trackDeg: 284, onGround: false, category: "A3", typeCode: "B738"),
        WsPositionAircraft(icao24: "a1b2c3", callsign: "SKW5512", lat: 37.64, lon: -122.42, altFt: 3200, gsKt: 180, trackDeg: 110, onGround: false, category: "A2", typeCode: "E75L"),
        WsPositionAircraft(icao24: "a2b3c4", callsign: "DAL402", lat: 37.615, lon: -122.39, altFt: 0, gsKt: 12, trackDeg: 280, onGround: true, category: "A3", typeCode: "A321"),
    ])

    public static func words(_ text: String, step: Int = 280) -> [WordTiming] {
        text.split(separator: " ").enumerated().map { i, w in WordTiming(w: String(w), t0Ms: i * step, t1Ms: i * step + step - 40) }
    }

    public static let atcCaption = WsCaption(subId: "s0", transmissionId: "tx-atc-1", feedId: sfoTower.id, startTs: iso(-2),
                                             words: words("United 574, runway 28L, cleared to land."), final: true, speakerRole: "atc", speakerLabel: "SFO Tower")
    public static let pilotCaption = WsCaption(subId: "s0", transmissionId: "tx-pilot-1", feedId: sfoTower.id, startTs: iso(-1),
                                               words: words("Runway 28L, cleared to land, United 574."), final: false, speakerRole: "pilot", speakerLabel: "UAL 574")
    public static let pilotHighlight = WsHighlight(transmissionId: "tx-pilot-1", feedId: sfoTower.id, icao24: "a0b1c2", score: 0.92, state: "transmitting")

    public static let logbook = Logbook(hoursListened: 41, streakDays: 6, airportsHeard: 23, stamps: [
        Stamp(id: "first_mayday", title: "First Mayday", description: "SFO, Dec 9", awardedAt: iso(-172_800), locked: false),
        Stamp(id: "go_around_10", title: "Go-around x10", description: "Across 4 airports", awardedAt: iso(-90_000), locked: false),
        Stamp(id: "night_owl", title: "Night owl", description: "JFK at 2:14 AM", awardedAt: iso(-50_000), locked: false),
        Stamp(id: "gate_to_gate", title: "Gate to gate", description: "Followed LAS to SFO", awardedAt: iso(-20_000), locked: false),
        Stamp(id: "heavy_spotter", title: "Heavy spotter", description: "50 heavies heard", locked: true),
        Stamp(id: "canuck", title: "Canuck", description: "Listen to 3 Canadian towers", locked: true),
    ], recent: [birdStrike])

    public static let lessons = [
        LessonSummary(id: "in-1", title: "Pushback to takeoff at Mumbai", track: "Ground", ordinal: 1, free: true, progressStep: 3, steps: 8),
        LessonSummary(id: "in-2", title: "Line up and wait", track: "Ground", ordinal: 2, free: true, progressStep: 0, steps: 6),
        LessonSummary(id: "in-3", title: "Handoff to approach", track: "Airborne", ordinal: 3, free: false, progressStep: 0, steps: 7),
    ]

    public static let lesson = Lesson(id: "in-1", title: "Pushback to takeoff at Mumbai", track: "Ground", ordinal: 1, free: true, progressStep: 0, steps: 3, lines: [
        LessonLine(speaker: "Air India 101", role: "pilot", text: "Mumbai Ground, Air India 101, stand 42, request pushback."),
        LessonLine(speaker: "Mumbai Ground", role: "atc", text: "Air India 101, pushback approved, face west."),
        LessonLine(speaker: "Your turn", role: "pilot", text: "Read back the pushback clearance.",
                   quiz: LessonLineQuiz(prompt: "What do you say?", choices: ["Pushback approved, face west, Air India 101.", "Roger.", "Cleared for takeoff, Air India 101."], answerIndex: 0)),
    ])

    public static let products = [
        PlanProduct(id: "squelch_annual", kind: .annual, price: Decimal(string: "49.99")!, localizedPrice: "$49.99", currencyCode: "USD", trialDays: 7),
        PlanProduct(id: "squelch_monthly", kind: .monthly, price: Decimal(string: "6.99")!, localizedPrice: "$6.99", currencyCode: "USD", trialDays: 7),
        PlanProduct(id: "squelch_flight_pass", kind: .flightPass, price: Decimal(string: "1.99")!, localizedPrice: "$1.99", currencyCode: "USD"),
        PlanProduct(id: "squelch_weekly", kind: .weekly, price: Decimal(string: "2.99")!, localizedPrice: "$2.99", currencyCode: "USD"),
    ]

    public static let sfoAirport = Airport(icao: "KSFO", iata: "SFO", name: "San Francisco Intl", city: "San Francisco", market: .US, lat: sfo.lat, lon: sfo.lon, hasAudio: true, aircraftInAir: 61)

    public static func history() -> HistoryResponse {
        func tx(_ id: String, _ off: TimeInterval, _ dur: TimeInterval, _ role: String, _ text: String, icao: String? = nil) -> Transmission {
            Transmission(id: id, feedId: sfoTower.id, startTs: iso(-600 + off), endTs: iso(-600 + off + dur), audioUrl: "https://cdn.squelch.example/a/\(id).ogg",
                         transcript: TransmissionTranscript(text: text, words: text.split(separator: " ").enumerated().map { Word(w: String($1), t0Ms: $0 * 300, t1Ms: $0 * 300 + 260) },
                                                            speakerRole: role, callsigns: icao == nil ? [] : ["SKW5512"]),
                         attribution: TransmissionAttribution(icao24: icao, score: icao == nil ? 0.4 : 0.93))
        }
        return HistoryResponse(transmissions: [
            tx("r1", 20, 4, "pilot", "Mayday mayday mayday, SkyWest 5512, we took a couple of birds in the left engine.", icao: "a1b2c3"),
            tx("r2", 30, 3, "atc", "SkyWest 5512, roger, turn left heading 180, runway 28L available."),
            tx("r3", 40, 3, "pilot", "Left 180, SkyWest 5512.", icao: "a1b2c3"),
        ], replaysLeftToday: 2)
    }
}

/// Mock API backed by fixtures (previews, snapshot tests, unit tests).
public final class MockAPIClient: APIClient, @unchecked Sendable {
    public var tier: Tier
    public var edition: Market
    public var failWith: APIError?
    public var searchResult = SearchResponse(flights: [Fixtures.ual574], airports: [Fixtures.sfoAirport], centers: [Facility(id: "c1", kind: "artcc", ident: "ZOA", name: "Oakland Center")])
    private let lock = NSLock()
    private var _calls: [String] = []
    public var calls: [String] { lock.lock(); defer { lock.unlock() }; return _calls }

    public init(tier: Tier = .free, edition: Market = .US, failWith: APIError? = nil) { self.tier = tier; self.edition = edition; self.failWith = failWith }

    private func record(_ s: String) throws {
        lock.lock(); _calls.append(s); lock.unlock()
        if let failWith { throw failWith }
    }

    public func createSession(revenueCatAppUserID: String?) async throws -> Session {
        try record("session")
        return Session(accessToken: "a", refreshToken: "r", expiresIn: 900,
                       user: SessionUser(id: "u1", tier: tier, product: tier == .premium ? "annual" : nil, market: edition, edition: edition, homeFeedId: Fixtures.sfoTower.id))
    }
    public func config() async throws -> Config {
        try record("config")
        let audio = edition == .US || edition == .CA
        return Config(edition: edition, localAudioAvailable: audio, freeDelaySeconds: 60, freeReplaysPerDay: 3, followFreeSeconds: 120,
                      paywall: ConfigPaywall(headline: PaywallRules.headline, offeringId: "default", preselectedProduct: "annual"))
    }
    public func feeds(near: Coordinate?, airport: String?, pinned: Bool?, limit: Int?) async throws -> [Feed] {
        try record("feeds")
        if airport == "KSFO" { return [Fixtures.sfoTower, Fixtures.sfoGround, Fixtures.norcal] }
        return [Fixtures.sfoTower, Fixtures.jfkTower, Fixtures.yyzTower]
    }
    public func feed(id: String) async throws -> Feed {
        try record("feed:\(id)")
        return [Fixtures.sfoTower, Fixtures.sfoGround, Fixtures.norcal, Fixtures.jfkTower, Fixtures.yyzTower].first { $0.id == id } ?? Fixtures.sfoTower
    }
    public func stream(feedID: String) async throws -> StreamGrant {
        try record("stream:\(feedID)")
        let rt = tier == .premium || feedID == Fixtures.sfoTower.id
        return StreamGrant(url: "https://cdn.squelch.example/live/\(feedID)/\(rt ? "rt" : "d60")/index.m3u8", rendition: rt ? "rt" : "d60",
                           delaySeconds: rt ? 0 : 60, expiresAt: Fixtures.iso(300))
    }
    public func history(feedID: String, from: Date, to: Date) async throws -> HistoryResponse { try record("history"); return Fixtures.history() }
    public func positions(bbox: BoundingBox, from: Date, to: Date) async throws -> [PositionTrack] {
        try record("positions")
        let pts = (0..<60).map { i in Position(t: Fixtures.iso(-600 + Double(i * 10)), lat: 37.60 + Double(i) * 0.002, lon: -122.45 + Double(i) * 0.004, altFt: 3000 - i * 40, gsKt: 170, trackDeg: 110, onGround: false) }
        return [PositionTrack(icao24: "a1b2c3", callsign: "SKW5512", points: pts)]
    }
    public func aircraft(icao24: String) async throws -> Aircraft { try record("aircraft"); return Fixtures.ual574 }
    public func follow(icao24: String) async throws -> FollowState {
        try record("follow")
        guard tier == .premium else { throw APIError.problem(status: 402, code: .upgrade_required, title: "Upgrade", detail: nil, upgradeContext: nil) }
        return FollowState(icao24: icao24, state: "tuned", feedId: Fixtures.sfoTower.id, reason: "predicted", confidence: 0.9)
    }
    public func flightLog(icao24: String, since: Date?) async throws -> [Transmission] { try record("log"); return Fixtures.history().transmissions ?? [] }
    public func homeFeed(near: Coordinate?, edition: Market?, cursor: String?) async throws -> HomeFeed { try record("home"); return Fixtures.home }
    public func event(id: String) async throws -> Event { try record("event"); return Fixtures.birdStrike }
    public func search(query: String, scope: SearchScope) async throws -> SearchResponse { try record("search:\(query)"); return searchResult }
    public func createClip(_ req: ClipRequest, idempotencyKey: String) async throws -> Clip {
        try record("clip")
        return Clip(id: "c1", shareSlug: "abc123", shareUrl: "https://squelch.example/c/abc123", audioUrl: nil, videoUrl: nil, expiresAt: Fixtures.iso(86_400))
    }
    public func clip(slug: String) async throws -> Clip { try record("clip:\(slug)"); return Clip(id: "c1", shareSlug: slug, shareUrl: "https://squelch.example/c/\(slug)", audioUrl: "https://cdn.squelch.example/c/\(slug).m4a", expiresAt: Fixtures.iso(86_400)) }
    public func alerts() async throws -> [AlertSubscription] { try record("alerts"); return [] }
    public func saveAlerts(_ update: AlertsUpdate) async throws { try record("saveAlerts") }
    public func registerPushToken(_ token: String) async throws { try record("push") }
    public func setHomeFeed(id: String) async throws { try record("home-feed:\(id)") }
    public func logbook() async throws -> Logbook { try record("logbook"); return Fixtures.logbook }
    public func reportListening(_ report: ListeningReport) async throws -> ListeningResult { try record("listening"); return ListeningResult(newStamps: []) }
    public func deleteAccount() async throws { try record("delete") }
    public func exportData() async throws { try record("export") }
    public func airportRequests(airport: String?) async throws -> [AirportRequest] {
        try record("requests")
        return [AirportRequest(airportIcao: "KPDX", votes: 1284, status: "planned"), AirportRequest(airportIcao: "KSEA", votes: 902, status: "requested")]
    }
    public func voteAirport(icao: String) async throws { try record("vote:\(icao)") }
    public func lessons(edition: Market?) async throws -> [LessonSummary] { try record("lessons"); return Fixtures.lessons }
    public func lesson(id: String) async throws -> Lesson { try record("lesson:\(id)"); return Fixtures.lesson }
    public func saveLessonProgress(id: String, step: Int, completed: Bool) async throws { try record("progress") }
}

public final class MockPurchases: PurchasesService, @unchecked Sendable {
    public var products = Fixtures.products
    public var outcome = PurchaseOutcome(isPremium: true, product: Fixtures.products[0])
    public var active: ActiveSubscription?
    public var error: PurchaseError?
    public init(active: ActiveSubscription? = nil) { self.active = active }
    public var appUserID: String? { get async { "rc-test" } }
    public func offerings(offeringID: String?) async throws -> [PlanProduct] { products }
    public func purchase(_ product: PlanProduct) async throws -> PurchaseOutcome {
        if let error { throw error }
        return PurchaseOutcome(isPremium: outcome.isPremium, product: product, cancelled: outcome.cancelled)
    }
    public func restore() async throws -> PurchaseOutcome { outcome }
    public func activeSubscription() async -> ActiveSubscription? { active }
}

public final class RecordingNotifications: NotificationScheduling, @unchecked Sendable {
    public private(set) var scheduled: [Date] = []
    public init() {}
    public func requestAuthorization() async -> Bool { true }
    public func scheduleTrialReminder(at date: Date, body: String) async { scheduled.append(date) }
    public func cancelTrialReminder() async { scheduled.removeAll() }
    public func registerForRemoteNotifications() async {}
}

/// Never-connecting transport for previews and tests that don't exercise the socket.
public struct OfflineConnector: WebSocketConnector {
    public init() {}
    public func connect(url: URL, token: String) async throws -> any WebSocketConnection { throw APIError.offline }
}

public extension Dependencies {
    @MainActor
    static func preview(tier: Tier = .free, edition: Market = .US, api: APIClient? = nil, purchases: PurchasesService? = MockPurchases(),
                        notifications: NotificationScheduling = NoopNotifications(), location: LocationProviding = NoopLocation(fixed: Fixtures.sfo),
                        prefs: UserPreferences = { var p = UserPreferences(); p.onboardingComplete = true; return p }()) -> Dependencies {
        Dependencies(environment: .local, api: api ?? MockAPIClient(tier: tier, edition: edition),
                     realtime: RealtimeClient(url: AppEnvironment.local.webSocketURL, connector: OfflineConnector(), token: { _ in "t" },
                                              sleeper: { _ in try await Task.sleep(nanoseconds: 3_600_000_000_000) }),
                     player: SilentAudioPlayer(), purchases: purchases, notifications: notifications, location: location,
                     followActivity: NoopFollowActivity(), widgets: NoopWidgetBridge(), haptics: NoopHaptics(), preferences: InMemoryPreferencesStore(prefs))
    }
}
