import XCTest
@testable import SquelchCore

final class APIClientTests: XCTestCase {
    final class Recorder: @unchecked Sendable {
        var requests: [URLRequest] = []
        var feedCalls = 0
        let lock = NSLock()
    }

    func testRefreshesOnceOn401AndUsesProblemCodes() async throws {
        let rec = Recorder()
        let base = URL(string: "http://api.test/v1")!
        let fetch: SessionManager.Fetch = { req in
            rec.lock.withLock { rec.requests.append(req) }
            let path = req.url!.path
            func resp(_ s: Int) -> HTTPURLResponse { HTTPURLResponse(url: req.url!, statusCode: s, httpVersion: nil, headerFields: nil)! }
            if path.hasSuffix("/session") {
                return (Data(#"{"access_token":"tok\#(rec.requests.count)","refresh_token":"r","expires_in":900,"user":{"tier":"free"}}"#.utf8), resp(200))
            }
            if path.hasSuffix("/feeds/f1") {
                let n = rec.lock.withLock { rec.feedCalls += 1; return rec.feedCalls }
                if n == 1 { return (Data(), resp(401)) }
                return (Data(#"{"id":"f1","label":"SFO Tower","kind":"tower","frequency_mhz":"120.500","status":"live"}"#.utf8), resp(200))
            }
            if path.hasSuffix("/history") {
                return (Data(#"{"type":"about:blank","title":"Window","status":402,"code":"tier_window"}"#.utf8), resp(402))
            }
            return (Data(), resp(404))
        }
        let store = InMemoryTokenStore()
        let session = SessionManager(baseURL: base, store: store, storefront: { "US" }, fetch: fetch)
        let api = HTTPAPIClient(baseURL: base, session: session, fetch: fetch)
        let feed = try await api.feed(id: "f1")
        XCTAssertEqual(feed.label, "SFO Tower")
        XCTAssertEqual(rec.feedCalls, 2)
        XCTAssertEqual(rec.requests.filter { $0.url!.path.hasSuffix("/session") }.count, 2)
        do {
            _ = try await api.history(feedID: "f1", from: Date(), to: Date())
            XCTFail("expected 402")
        } catch let e as APIError {
            XCTAssertEqual(e.code, .tier_window)
            XCTAssertTrue(e.isPaywall)
        }
    }
}

final class RealtimeClientTests: XCTestCase {
    actor FakeConnection: WebSocketConnection {
        var sent: [String] = []
        var inbox: [String] = []
        var waiters: [CheckedContinuation<String, Error>] = []
        var closed = false
        func send(_ text: String) async throws { sent.append(text) }
        func receive() async throws -> String {
            if closed { throw URLError(.networkConnectionLost) }
            if !inbox.isEmpty { return inbox.removeFirst() }
            return try await withCheckedThrowingContinuation { waiters.append($0) }
        }
        func push(_ s: String) { if !waiters.isEmpty { waiters.removeFirst().resume(returning: s) } else { inbox.append(s) } }
        func drop() { closed = true; waiters.forEach { $0.resume(throwing: URLError(.networkConnectionLost)) }; waiters = [] }
        nonisolated func close() { Task { await drop() } }
    }

    final class FakeConnector: WebSocketConnector, @unchecked Sendable {
        let lock = NSLock()
        var connections: [FakeConnection] = []
        func connect(url: URL, token: String) async throws -> any WebSocketConnection {
            let c = FakeConnection(); lock.withLock { connections.append(c) }; return c
        }
        var count: Int { lock.withLock { connections.count } }
        var last: FakeConnection? { lock.withLock { connections.last } }
    }

    func waitUntil(_ cond: @escaping () async -> Bool) async {
        for _ in 0..<200 { if await cond() { return }; try? await Task.sleep(nanoseconds: 10_000_000) }
    }

    func testResubscribesAfterReconnect() async throws {
        let connector = FakeConnector()
        let rt = RealtimeClient(url: URL(string: "ws://x")!, connector: connector, token: { _ in "t" }, pingInterval: 3600, pongTimeout: 3600,
                                sleeper: { s in try await Task.sleep(nanoseconds: UInt64(min(s, 0.01) * 1_000_000_000)) })
        await rt.subscribe(.feed("f1"))
        await rt.follow("a0b1c2")
        await rt.start()
        await waitUntil { connector.count == 1 }
        let first = connector.last!
        await waitUntil { await first.sent.count >= 2 }
        let sent1 = await first.sent
        XCTAssertTrue(sent1.contains { $0.contains(#""feed_id":"f1""#) })
        XCTAssertTrue(sent1.contains { $0.contains(#""type":"follow""#) })
        await first.push(#"{"type":"subscribed","sub_id":"s1","channel":"feed","delay_seconds":0}"#)
        await waitUntil { await rt.subscriptionID(for: .feed("f1")) == "s1" }
        await first.drop()
        await waitUntil { connector.count == 2 }
        let second = connector.last!
        await waitUntil { await second.sent.count >= 2 }
        let sent2 = await second.sent
        XCTAssertTrue(sent2.contains { $0.contains(#""feed_id":"f1""#) })
        await rt.stop()
    }
}
