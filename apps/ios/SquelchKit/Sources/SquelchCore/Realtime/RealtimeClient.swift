import Foundation

/// What the app wants to receive. The client keeps these and resubscribes after every reconnect.
public enum Subscription: Sendable, Hashable {
    case feed(String)
    case bbox(BoundingBox)
    case aircraft(String)

    var channel: String {
        switch self { case .feed: "feed"; case .bbox: "bbox"; case .aircraft: "aircraft" }
    }

    func message(since: String?) -> WsClientSubscribe {
        switch self {
        case .feed(let id): WsClientSubscribe(channel: "feed", feedId: id, since: since)
        case .bbox(let b): WsClientSubscribe(channel: "bbox", bbox: b.array, since: since)
        case .aircraft(let icao): WsClientSubscribe(channel: "aircraft", icao24: icao, since: since)
        }
    }
}

public enum ConnectionState: Sendable, Equatable { case idle, connecting, connected, waiting(retryIn: TimeInterval) }

/// WebSocket client for contracts/websocket.md: one connection, multicast message stream,
/// resubscribe with `since`, ping every 20 s, reconnect if no pong within 10 s, exponential backoff.
/// Audio never depends on this client: the player only uses REST stream grants.
public actor RealtimeClient {
    public typealias TokenProvider = @Sendable (_ forceRefresh: Bool) async throws -> String

    private let url: URL
    private let connector: any WebSocketConnector
    private let token: TokenProvider
    private let pingInterval: TimeInterval
    private let pongTimeout: TimeInterval
    private let sleeper: @Sendable (TimeInterval) async throws -> Void

    private var desired: [Subscription] = []
    private var follows: Set<String> = []
    private var subIDs: [Subscription: String] = [:]
    private var pending: [String: [Subscription]] = [:]  // channel -> FIFO awaiting `subscribed`
    private var lastMessageAt: String?
    private var connection: (any WebSocketConnection)?
    private var runTask: Task<Void, Never>?
    private var backoff = Backoff(jitter: 0.1)
    private var continuations: [UUID: AsyncStream<WsServerMessage>.Continuation] = [:]
    private var stateContinuations: [UUID: AsyncStream<ConnectionState>.Continuation] = [:]
    private var lastPongAt = Date()
    private var awaitingPongSince: Date?
    public private(set) var state: ConnectionState = .idle

    public init(url: URL, connector: any WebSocketConnector = URLSessionWebSocketConnector(), token: @escaping TokenProvider,
                pingInterval: TimeInterval = 20, pongTimeout: TimeInterval = 10,
                sleeper: @escaping @Sendable (TimeInterval) async throws -> Void = { try await Task.sleep(nanoseconds: UInt64($0 * 1_000_000_000)) }) {
        self.url = url; self.connector = connector; self.token = token
        self.pingInterval = pingInterval; self.pongTimeout = pongTimeout; self.sleeper = sleeper
    }

    // MARK: public API

    /// A new stream of every server message. Each caller gets its own stream.
    public func messages() -> AsyncStream<WsServerMessage> {
        let id = UUID()
        let (stream, cont) = AsyncStream<WsServerMessage>.makeStream(bufferingPolicy: .bufferingNewest(256))
        continuations[id] = cont
        cont.onTermination = { [weak self] _ in Task { await self?.removeContinuation(id) } }
        return stream
    }

    public func states() -> AsyncStream<ConnectionState> {
        let id = UUID()
        let (stream, cont) = AsyncStream<ConnectionState>.makeStream(bufferingPolicy: .bufferingNewest(8))
        stateContinuations[id] = cont
        cont.yield(state)
        cont.onTermination = { [weak self] _ in Task { await self?.removeStateContinuation(id) } }
        return stream
    }

    public func start() {
        guard runTask == nil else { return }
        runTask = Task { await self.runLoop() }
    }

    public func stop() {
        runTask?.cancel(); runTask = nil
        connection?.close(); connection = nil
        setState(.idle)
    }

    public func subscribe(_ s: Subscription) async {
        guard !desired.contains(s) else { return }
        // Server limits: 3 feed, 1 bbox, 1 aircraft per connection. Drop the oldest of the same kind.
        let limit = s.channel == "feed" ? 3 : 1
        let same = desired.filter { $0.channel == s.channel }
        if same.count >= limit, let oldest = same.first { await unsubscribe(oldest) }
        desired.append(s)
        await sendSubscribe(s)
    }

    public func unsubscribe(_ s: Subscription) async {
        desired.removeAll { $0 == s }
        if let id = subIDs.removeValue(forKey: s) { await send(.unsubscribe(WsClientUnsubscribe(subId: id))) }
    }

    public func replaceBBox(_ box: BoundingBox) async {
        if desired.contains(.bbox(box)) { return }
        for s in desired where s.channel == "bbox" { await unsubscribe(s) }
        await subscribe(.bbox(box))
    }

    public func follow(_ icao24: String) async {
        follows.insert(icao24)
        await send(.follow(WsClientFollow(icao24: icao24)))
    }

    public func unfollow(_ icao24: String) async {
        follows.remove(icao24)
        await send(.unfollow(WsClientUnfollow(icao24: icao24)))
    }

    public func reportLatency(feedID: String, latencyMs: Int, rendition: String) async {
        await send(.playerReport(WsClientPlayerReport(feedId: feedID, latencyMs: latencyMs, rendition: rendition)))
    }

    public var activeSubscriptions: [Subscription] { desired }
    public func subscriptionID(for s: Subscription) -> String? { subIDs[s] }

    // MARK: internals

    private func removeContinuation(_ id: UUID) { continuations[id] = nil }
    private func removeStateContinuation(_ id: UUID) { stateContinuations[id] = nil }

    private func setState(_ s: ConnectionState) {
        guard s != state else { return }
        state = s
        stateContinuations.values.forEach { $0.yield(s) }
    }

    private func runLoop() async {
        var forceRefresh = false
        while !Task.isCancelled {
            setState(.connecting)
            do {
                let tok = try await token(forceRefresh)
                forceRefresh = false
                let conn = try await connector.connect(url: url, token: tok)
                connection = conn
                subIDs.removeAll(); pending.removeAll()
                lastPongAt = Date(); awaitingPongSince = nil
                for s in desired { await sendSubscribe(s) }
                for f in follows { await send(.follow(WsClientFollow(icao24: f))) }
                let heartbeat = Task { await self.heartbeatLoop(conn) }
                defer { heartbeat.cancel() }
                try await receiveLoop(conn)
            } catch is CancellationError {
                break
            } catch {
                if case APIError.problem(401, _, _, _, _) = error { forceRefresh = true }
            }
            connection?.close(); connection = nil
            if Task.isCancelled { break }
            let delay = backoff.next()
            setState(.waiting(retryIn: delay))
            do { try await sleeper(delay) } catch { break }
        }
    }

    private func receiveLoop(_ conn: any WebSocketConnection) async throws {
        while !Task.isCancelled {
            let text = try await conn.receive()
            guard let data = text.data(using: .utf8), let msg = try? JSONDecoder().decode(WsServerMessage.self, from: data) else { continue }
            if state != .connected { setState(.connected); backoff.reset() }
            handle(msg)
        }
    }

    private func heartbeatLoop(_ conn: any WebSocketConnection) async {
        while !Task.isCancelled {
            do { try await sleeper(pingInterval) } catch { return }
            if let since = awaitingPongSince, Date().timeIntervalSince(since) > pongTimeout {
                conn.close(); return
            }
            awaitingPongSince = awaitingPongSince ?? Date()
            try? await conn.send(Self.encode(.ping(WsClientPing(t: Int(Date().timeIntervalSince1970 * 1000)))))
            // Give the server pongTimeout to answer before the next check.
            do { try await sleeper(pongTimeout) } catch { return }
            if awaitingPongSince != nil { conn.close(); return }
        }
    }

    func handle(_ msg: WsServerMessage) {
        switch msg {
        case .subscribed(let s):
            if var q = pending[s.channel], !q.isEmpty {
                let sub = q.removeFirst(); pending[s.channel] = q
                subIDs[sub] = s.subId
            }
        case .pong:
            awaitingPongSince = nil; lastPongAt = Date()
        case .positions(let p): lastMessageAt = p.t
        case .caption(let c): lastMessageAt = c.startTs
        case .error(let e) where e.code == "unauthorized":
            connection?.close()
        default: break
        }
        continuations.values.forEach { $0.yield(msg) }
    }

    private func sendSubscribe(_ s: Subscription) async {
        guard connection != nil else { return }
        pending[s.channel, default: []].append(s)
        await send(.subscribe(s.message(since: lastMessageAt)))
    }

    private func send(_ m: WsClientMessage) async {
        guard let c = connection else { return }
        try? await c.send(Self.encode(m))
    }

    static func encode(_ m: WsClientMessage) -> String {
        let enc = JSONEncoder(); enc.outputFormatting = [.sortedKeys]
        return (try? String(decoding: enc.encode(m), as: UTF8.self)) ?? "{}"
    }
}
