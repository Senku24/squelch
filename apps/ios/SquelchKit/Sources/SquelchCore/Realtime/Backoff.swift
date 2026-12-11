import Foundation

/// Reconnect delays from contracts/websocket.md: 1, 2, 4, 8 … capped at 30 s.
public struct Backoff: Sendable, Equatable {
    public var attempt = 0
    public let base: TimeInterval
    public let cap: TimeInterval
    public let jitter: Double

    public init(base: TimeInterval = 1, cap: TimeInterval = 30, jitter: Double = 0) {
        self.base = base; self.cap = cap; self.jitter = jitter
    }

    public mutating func next() -> TimeInterval {
        let d = min(cap, base * pow(2, Double(min(attempt, 10))))
        attempt += 1
        guard jitter > 0 else { return d }
        return max(0, d * (1 + Double.random(in: -jitter...jitter)))
    }

    public mutating func reset() { attempt = 0 }
}
