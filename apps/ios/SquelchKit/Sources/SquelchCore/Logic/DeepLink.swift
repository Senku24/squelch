import Foundation

/// squelch://feed/{id}, squelch://event/{id}, squelch://clip/{slug}, squelch://airport/{ICAO}, squelch://aircraft/{icao24}
/// and universal links https://<web host>/c/{slug}, /e/{id}, /a/{ICAO} (web-share serves the AASA for /c/*, /e/*, /a/*).
public enum DeepLink: Sendable, Equatable, Hashable {
    case feed(String)
    case event(String)
    case clip(String)
    case airport(String)
    case aircraft(String)
    case paywall

    public static func parse(_ url: URL, webHost: String) -> DeepLink? {
        let parts: [String]
        if url.scheme?.lowercased() == AppInfo.urlScheme {
            parts = ([url.host].compactMap { $0 } + url.pathComponents.filter { $0 != "/" })
        } else if ["https", "http"].contains(url.scheme?.lowercased() ?? ""),
                  let host = url.host?.lowercased(), host == webHost.lowercased() || host == "www.\(webHost.lowercased())" {
            parts = url.pathComponents.filter { $0 != "/" }
        } else { return nil }
        guard let kind = parts.first?.lowercased() else { return nil }
        if kind == "premium" || kind == "paywall" { return .paywall }
        guard parts.count >= 2 else { return nil }
        let value = parts[1]
        guard !value.isEmpty, value.count <= 128, value.allSatisfy({ $0.isLetter || $0.isNumber || $0 == "-" || $0 == "_" }) else { return nil }
        switch kind {
        case "feed", "f": return .feed(value)
        case "event", "e": return .event(value)
        case "clip", "c": return .clip(value)
        case "airport", "a":
            let icao = value.uppercased()
            guard icao.count == 4, icao.allSatisfy({ $0.isLetter || $0.isNumber }) else { return nil }
            return .airport(icao)
        case "aircraft":
            let icao = value.lowercased()
            guard icao.count == 6, icao.allSatisfy(\.isHexDigit) else { return nil }
            return .aircraft(icao)
        default: return nil
        }
    }

    public func url(scheme: Bool = true, webHost: String = "squelch.example") -> URL {
        let (k, short, v): (String, String, String) = switch self {
        case .feed(let id): ("feed", "f", id)
        case .event(let id): ("event", "e", id)
        case .clip(let s): ("clip", "c", s)
        case .airport(let i): ("airport", "a", i)
        case .aircraft(let i): ("aircraft", "aircraft", i)
        case .paywall: ("premium", "premium", "")
        }
        if scheme { return URL(string: "\(AppInfo.urlScheme)://\(k)\(v.isEmpty ? "" : "/\(v)")")! }
        return URL(string: "https://\(webHost)/\(short)\(v.isEmpty ? "" : "/\(v)")")!
    }
}
