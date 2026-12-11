import Foundation

/// Splits a formatted number into columns so each digit can roll independently.
public enum RollingDigits {
    public enum Column: Sendable, Equatable, Hashable {
        case digit(Int)
        case literal(Character)
    }

    public static func columns(_ text: String) -> [Column] {
        text.map { ch in ch.wholeNumberValue.map(Column.digit) ?? .literal(ch) }
    }

    /// Columns aligned from the right so a 999 -> 1,000 change rolls the right digits.
    public static func aligned(old: String, new: String) -> (old: [Column?], new: [Column]) {
        let o = columns(old), n = columns(new)
        let pad = max(0, n.count - o.count)
        return (Array(repeating: nil, count: pad) + o.suffix(n.count).map(Optional.some), n)
    }
}
