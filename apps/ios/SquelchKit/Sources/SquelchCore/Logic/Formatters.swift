import Foundation

public enum Formatters {
    /// "120.500" -> "120.5"; "119.100" -> "119.1"; "121.775" stays.
    public static func frequency(_ mhz: String) -> String {
        guard let v = Double(mhz) else { return mhz }
        var s = String(format: "%.3f", v)
        while s.hasSuffix("0") && !s.hasSuffix(".0") { s.removeLast() }
        if s.hasSuffix(".0") { s.removeLast(2); s += ".0" }
        return s
    }

    /// KSFO -> SFO for US K-codes, CYYZ -> YYZ for Canadian C-codes; other ICAO codes unchanged.
    public static func airportCode(_ icao: String) -> String {
        let u = icao.uppercased()
        if u.count == 4, u.hasPrefix("K") || u.hasPrefix("C") { return String(u.dropFirst()) }
        return u
    }

    /// "UAL574" -> "UAL 574"; tails unchanged.
    public static func callsign(_ raw: String) -> String {
        let s = raw.trimmingCharacters(in: .whitespaces).uppercased()
        guard let firstDigit = s.firstIndex(where: \.isNumber), s.distance(from: s.startIndex, to: firstDigit) == 3,
              s[s.startIndex..<firstDigit].allSatisfy(\.isLetter) else { return s }
        return "\(s[s.startIndex..<firstDigit]) \(s[firstDigit...])"
    }

    public static func count(_ n: Int) -> String {
        let f = NumberFormatter(); f.numberStyle = .decimal; f.locale = Locale(identifier: "en_US")
        return f.string(from: NSNumber(value: n)) ?? "\(n)"
    }

    /// "now", "8 min ago", "1 h", "Yesterday", "Dec 9".
    public static func relative(_ d: Date, now: Date = Date()) -> String {
        let s = Int(now.timeIntervalSince(d))
        if s < 60 { return "now" }
        if s < 3600 { return "\(s / 60) min ago" }
        if s < 86_400 { return "\(s / 3600) h ago" }
        if s < 172_800 { return "Yesterday" }
        let f = DateFormatter(); f.dateFormat = "MMM d"; f.locale = Locale(identifier: "en_US")
        return f.string(from: d)
    }

    /// "32 s ago", "3 min ago"
    public static func age(_ d: Date, now: Date = Date()) -> String {
        let s = max(0, Int(now.timeIntervalSince(d)))
        return s < 60 ? "\(s) s ago" : "\(s / 60) min ago"
    }

    /// Timeline clock "1:05" or "12:03:44" with tabular digits.
    public static func clock(_ seconds: TimeInterval) -> String {
        let t = max(0, Int(seconds.rounded()))
        let h = t / 3600, m = (t % 3600) / 60, s = t % 60
        return h > 0 ? String(format: "%d:%02d:%02d", h, m, s) : String(format: "%d:%02d", m, s)
    }

    public static func timeOfDay(_ d: Date, timeZone: TimeZone = .current) -> String {
        let f = DateFormatter(); f.dateFormat = "h:mm"; f.timeZone = timeZone; f.locale = Locale(identifier: "en_US")
        return f.string(from: d)
    }

    public static func minutes(fromSeconds s: Int) -> Int { max(1, Int((Double(s) / 60).rounded())) }

    public static func distance(km: Double) -> String {
        km < 10 ? String(format: "%.1f km", km) : "\(Int(km.rounded())) km"
    }
}
