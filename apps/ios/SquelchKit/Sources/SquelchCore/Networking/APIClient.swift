import Foundation

/// Every REST call the app makes, one method per operation in contracts/openapi.yaml.
public protocol APIClient: Sendable {
    func createSession(revenueCatAppUserID: String?) async throws -> Session
    func config() async throws -> Config
    func feeds(near: Coordinate?, airport: String?, pinned: Bool?, limit: Int?) async throws -> [Feed]
    func feed(id: String) async throws -> Feed
    func stream(feedID: String) async throws -> StreamGrant
    func history(feedID: String, from: Date, to: Date) async throws -> HistoryResponse
    func positions(bbox: BoundingBox, from: Date, to: Date) async throws -> [PositionTrack]
    func aircraft(icao24: String) async throws -> Aircraft
    func follow(icao24: String) async throws -> FollowState
    func flightLog(icao24: String, since: Date?) async throws -> [Transmission]
    func homeFeed(near: Coordinate?, edition: Market?, cursor: String?) async throws -> HomeFeed
    func event(id: String) async throws -> Event
    func search(query: String, scope: SearchScope) async throws -> SearchResponse
    func createClip(_ req: ClipRequest, idempotencyKey: String) async throws -> Clip
    func clip(slug: String) async throws -> Clip
    func alerts() async throws -> [AlertSubscription]
    func saveAlerts(_ update: AlertsUpdate) async throws
    func registerPushToken(_ token: String) async throws
    func setHomeFeed(id: String) async throws
    func logbook() async throws -> Logbook
    func reportListening(_ report: ListeningReport) async throws -> ListeningResult
    func deleteAccount() async throws
    func exportData() async throws
    func airportRequests(airport: String?) async throws -> [AirportRequest]
    func voteAirport(icao: String) async throws
    func lessons(edition: Market?) async throws -> [LessonSummary]
    func lesson(id: String) async throws -> Lesson
    func saveLessonProgress(id: String, step: Int, completed: Bool) async throws
}

/// Holds the session tokens, refreshes them once when they expire (single flight), and stores them in the Keychain.
public actor SessionManager {
    public typealias Fetch = @Sendable (URLRequest) async throws -> (Data, URLResponse)

    private let baseURL: URL
    private let store: TokenStore
    private let storefront: @Sendable () async -> String
    private let fetch: Fetch
    private var refreshTask: Task<Session, Error>?
    public private(set) var lastSession: Session?
    public var revenueCatAppUserID: String?

    public init(baseURL: URL, store: TokenStore, storefront: @escaping @Sendable () async -> String, fetch: @escaping Fetch) {
        self.baseURL = baseURL; self.store = store; self.storefront = storefront; self.fetch = fetch
    }

    public func setRevenueCatAppUserID(_ id: String?) { revenueCatAppUserID = id }

    /// A valid access token, creating or refreshing the session if needed.
    public func accessToken(forceRefresh: Bool = false) async throws -> String {
        if !forceRefresh, let t = store.load(), t.expiresAt.timeIntervalSinceNow > 30 { return t.accessToken }
        return try await refresh().accessToken
    }

    /// POST /session with the refresh token if we have one, else a fresh device session.
    @discardableResult
    public func refresh() async throws -> Session {
        if let task = refreshTask { return try await task.value }
        let task = Task { try await self.performSessionRequest() }
        refreshTask = task
        defer { refreshTask = nil }
        return try await task.value
    }

    public func signOut() { store.clear(); lastSession = nil }

    private func performSessionRequest() async throws -> Session {
        var body: [String: String] = ["device_id": store.deviceID(), "storefront": await storefront()]
        if let r = store.load()?.refreshToken { body["refresh_token"] = r }
        if let rc = revenueCatAppUserID { body["revenuecat_app_user_id"] = rc }
        var req = URLRequest(url: baseURL.appendingPathComponent("session"))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try JSONEncoder().encode(body)
        let (data, resp) = try await fetchMapped(req)
        let status = (resp as? HTTPURLResponse)?.statusCode ?? 0
        if status == 401 || status == 400, body["refresh_token"] != nil {
            // Refresh token rejected: start a new device session.
            store.clear()
            return try await performSessionRequest()
        }
        guard (200..<300).contains(status) else { throw HTTPAPIClient.error(status: status, data: data) }
        let s = try JSONDecoder().decode(Session.self, from: data)
        store.save(StoredTokens(accessToken: s.accessToken, refreshToken: s.refreshToken, expiresAt: Date().addingTimeInterval(TimeInterval(s.expiresIn))))
        lastSession = s
        return s
    }

    private func fetchMapped(_ req: URLRequest) async throws -> (Data, URLResponse) {
        do { return try await fetch(req) } catch let e as URLError where e.code == .notConnectedToInternet || e.code == .networkConnectionLost {
            throw APIError.offline
        }
    }
}

public final class HTTPAPIClient: APIClient {
    private let baseURL: URL
    private let session: SessionManager
    private let fetch: SessionManager.Fetch

    public init(baseURL: URL, session: SessionManager, fetch: @escaping SessionManager.Fetch) {
        self.baseURL = baseURL; self.session = session; self.fetch = fetch
    }

    public static func urlSessionFetch(_ s: URLSession = .shared) -> SessionManager.Fetch {
        { req in try await s.data(for: req) }
    }

    static func error(status: Int, data: Data) -> APIError {
        if let p = try? JSONDecoder().decode(Problem.self, from: data) { return APIError(problem: p) }
        return .http(status: status)
    }

    // MARK: transport

    private func request(_ method: String, _ path: String, query: [String: String?] = [:], body: (any Encodable)? = nil,
                         headers: [String: String] = [:], auth: Bool = true) async throws -> Data {
        var comps = URLComponents(url: baseURL.appendingPathComponent(path), resolvingAgainstBaseURL: false)!
        let items = query.compactMap { k, v in v.map { URLQueryItem(name: k, value: $0) } }.sorted { $0.name < $1.name }
        if !items.isEmpty { comps.queryItems = items }
        var req = URLRequest(url: comps.url!)
        req.httpMethod = method
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        headers.forEach { req.setValue($1, forHTTPHeaderField: $0) }
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONEncoder().encode(body)
        }
        for attempt in 0..<2 {
            if auth { req.setValue("Bearer \(try await session.accessToken(forceRefresh: attempt > 0))", forHTTPHeaderField: "Authorization") }
            let data: Data, resp: URLResponse
            do { (data, resp) = try await fetch(req) } catch let e as URLError {
                if [.notConnectedToInternet, .networkConnectionLost, .dataNotAllowed].contains(e.code) { throw APIError.offline }
                throw APIError.transport(e.localizedDescription)
            }
            let status = (resp as? HTTPURLResponse)?.statusCode ?? 0
            if status == 401 && auth && attempt == 0 { continue }
            guard (200..<300).contains(status) else { throw Self.error(status: status, data: data) }
            return data
        }
        throw APIError.problem(status: 401, code: .unauthorized, title: "Unauthorized", detail: nil, upgradeContext: nil)
    }

    private func get<T: Decodable>(_ path: String, _ query: [String: String?] = [:], auth: Bool = true) async throws -> T {
        try decode(try await request("GET", path, query: query, auth: auth))
    }

    private func decode<T: Decodable>(_ data: Data) throws -> T {
        do { return try JSONDecoder().decode(T.self, from: data) } catch { throw APIError.decoding(String(describing: error)) }
    }

    private func iso(_ d: Date) -> String { ISO8601.string(d) }

    // MARK: operations

    public func createSession(revenueCatAppUserID: String?) async throws -> Session {
        await session.setRevenueCatAppUserID(revenueCatAppUserID)
        return try await session.refresh()
    }
    public func config() async throws -> Config { try await get("config") }
    public func feeds(near: Coordinate?, airport: String?, pinned: Bool?, limit: Int?) async throws -> [Feed] {
        let r: FeedsResponse = try await get("feeds", ["near": near?.queryString, "airport": airport, "pinned": pinned.map { $0 ? "true" : "false" }, "limit": limit.map(String.init)])
        return r.feeds ?? []
    }
    public func feed(id: String) async throws -> Feed { try await get("feeds/\(id)") }
    public func stream(feedID: String) async throws -> StreamGrant { try await get("feeds/\(feedID)/stream") }
    public func history(feedID: String, from: Date, to: Date) async throws -> HistoryResponse {
        try await get("feeds/\(feedID)/history", ["from": iso(from), "to": iso(to)])
    }
    public func positions(bbox: BoundingBox, from: Date, to: Date) async throws -> [PositionTrack] {
        let r: PositionsResponse = try await get("positions", ["bbox": bbox.queryString, "from": iso(from), "to": iso(to)])
        return r.aircraft ?? []
    }
    public func aircraft(icao24: String) async throws -> Aircraft { try await get("aircraft/\(icao24)") }
    public func follow(icao24: String) async throws -> FollowState { try await get("aircraft/\(icao24)/follow") }
    public func flightLog(icao24: String, since: Date?) async throws -> [Transmission] {
        let r: TransmissionsResponse = try await get("aircraft/\(icao24)/log", ["since": since.map(iso)])
        return r.transmissions ?? []
    }
    public func homeFeed(near: Coordinate?, edition: Market?, cursor: String?) async throws -> HomeFeed {
        try await get("feed/home", ["near": near?.queryString, "edition": edition?.rawValue, "cursor": cursor])
    }
    public func event(id: String) async throws -> Event { try await get("events/\(id)") }
    public func search(query: String, scope: SearchScope) async throws -> SearchResponse {
        try await get("search", ["q": query, "type": scope.rawValue])
    }
    public func createClip(_ req: ClipRequest, idempotencyKey: String) async throws -> Clip {
        try decode(try await request("POST", "clips", body: req, headers: ["Idempotency-Key": idempotencyKey]))
    }
    public func clip(slug: String) async throws -> Clip { try await get("clips/\(slug)", auth: false) }
    public func alerts() async throws -> [AlertSubscription] { let r: AlertsResponse = try await get("alerts"); return r.subscriptions ?? [] }
    public func saveAlerts(_ update: AlertsUpdate) async throws { _ = try await request("PUT", "alerts", body: update) }
    public func registerPushToken(_ token: String) async throws {
        _ = try await request("POST", "devices/push-token", body: ["token": token, "platform": "ios"])
    }
    public func setHomeFeed(id: String) async throws { _ = try await request("PUT", "me/home-feed", body: ["feed_id": id]) }
    public func logbook() async throws -> Logbook { try await get("me/logbook") }
    public func reportListening(_ report: ListeningReport) async throws -> ListeningResult {
        try decode(try await request("POST", "sessions/listening", body: report))
    }
    public func deleteAccount() async throws { _ = try await request("DELETE", "me") }
    public func exportData() async throws { _ = try await request("POST", "me/export") }
    public func airportRequests(airport: String?) async throws -> [AirportRequest] {
        let r: AirportRequestsResponse = try await get("airport-requests", ["airport": airport]); return r.requests ?? []
    }
    public func voteAirport(icao: String) async throws { _ = try await request("POST", "airport-requests", body: ["airport_icao": icao]) }
    public func lessons(edition: Market?) async throws -> [LessonSummary] {
        let r: LessonsResponse = try await get("lessons", ["edition": edition?.rawValue]); return r.lessons ?? []
    }
    public func lesson(id: String) async throws -> Lesson { try await get("lessons/\(id)") }
    public func saveLessonProgress(id: String, step: Int, completed: Bool) async throws {
        struct P: Encodable { let step: Int; let completed: Bool }
        _ = try await request("PUT", "lessons/\(id)/progress", body: P(step: step, completed: completed))
    }
}
