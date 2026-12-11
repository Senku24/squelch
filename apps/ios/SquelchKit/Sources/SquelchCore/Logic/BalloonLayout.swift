import CoreGraphics

public enum TailDirection: String, Sendable, Equatable { case downLeft, downRight, upLeft, none }

/// Places a balloon next to its anchor and keeps it inside the safe map area (above the sheet).
public enum BalloonLayout {
    public static let tailSize = CGSize(width: 22, height: 16)
    public static let maxWidth: CGFloat = 270

    public struct Placement: Sendable, Equatable {
        public var origin: CGPoint
        public var tail: TailDirection
        /// Tail tip x offset from the balloon's leading edge.
        public var tailX: CGFloat
    }

    /// - anchor: screen point of the tower/aircraft, or nil for floating balloons.
    public static func place(size: CGSize, anchor: CGPoint?, in safe: CGRect, inset: CGFloat = 8) -> Placement {
        guard let a = anchor, safe.contains(a) else {
            // Floating: bottom of the map area, centred, no tail.
            let x = safe.midX - size.width / 2
            return Placement(origin: CGPoint(x: clamp(x, safe.minX + inset, safe.maxX - inset - size.width), y: safe.maxY - size.height - inset),
                             tail: .none, tailX: 0)
        }
        let gap = tailSize.height + 6
        var tail: TailDirection
        var origin: CGPoint
        if a.y - gap - size.height >= safe.minY + inset {
            // Balloon above the anchor, tail points down.
            tail = a.x < safe.midX ? .downLeft : .downRight
            let x = tail == .downLeft ? a.x - 22 : a.x - size.width + 22
            origin = CGPoint(x: x, y: a.y - gap - size.height)
        } else {
            tail = .upLeft
            origin = CGPoint(x: a.x - 22, y: a.y + gap)
        }
        origin.x = clamp(origin.x, safe.minX + inset, safe.maxX - inset - size.width)
        origin.y = clamp(origin.y, safe.minY + inset, safe.maxY - inset - size.height)
        let tailX = clamp(a.x - origin.x, 16, size.width - 16)
        return Placement(origin: origin, tail: tail, tailX: tailX)
    }

    static func clamp(_ v: CGFloat, _ lo: CGFloat, _ hi: CGFloat) -> CGFloat { hi < lo ? lo : min(max(v, lo), hi) }
}
