import Foundation
@_exported import SquelchContracts

/// The working product name. Rename the product by changing this one constant
/// (plus `PRODUCT_NAME` in `apps/ios/Config/Shared.xcconfig` for the home-screen label).
public let APP_NAME = "Squelch"

public enum AppInfo {
    public static let name = APP_NAME
    /// Custom URL scheme for deep links: squelch://feed/{id}, squelch://event/{id}, squelch://clip/{slug}.
    public static let urlScheme = "squelch"
    /// Attribution shown in every map corner and on the About screen (ODbL requirement).
    public static let adsbAttribution = "Aircraft data © adsb.lol contributors, ODbL"
    public static let osmAttribution = "© OpenStreetMap contributors"
    public static let mapAttribution = "\(osmAttribution) · \(adsbAttribution)"
    public static let fontAttribution = "Bangers and Inter fonts, SIL Open Font License 1.1"
    public static let manageSubscriptionsURL = URL(string: "https://apps.apple.com/account/subscriptions")!
    public static let termsURL = URL(string: "https://squelch.example/terms")!
    public static let privacyURL = URL(string: "https://squelch.example/privacy")!
}

/// Runtime configuration read from Info.plist keys that xcconfig fills in.
public struct AppEnvironment: Sendable, Equatable {
    public var apiBaseURL: URL
    public var webSocketURL: URL
    public var webHost: String
    public var tilesURL: String?
    public var revenueCatAPIKey: String?
    public var appGroup: String

    public init(apiBaseURL: URL, webSocketURL: URL, webHost: String, tilesURL: String? = nil, revenueCatAPIKey: String? = nil, appGroup: String = "group.com.example.squelch") {
        self.apiBaseURL = apiBaseURL
        self.webSocketURL = webSocketURL
        self.webHost = webHost
        self.tilesURL = tilesURL
        self.revenueCatAPIKey = revenueCatAPIKey
        self.appGroup = appGroup
    }

    public static let local = AppEnvironment(
        apiBaseURL: URL(string: "http://localhost:8080/v1")!,
        webSocketURL: URL(string: "ws://localhost:8080/v1/ws")!,
        webHost: "squelch.example"
    )

    /// Reads `SquelchAPIBaseURL`, `SquelchWebSocketURL`, `SquelchWebHost`, `SquelchTilesURL`,
    /// `RevenueCatAPIKey`, `SquelchAppGroup` from the bundle; anything missing falls back to `.local`.
    public static func fromBundle(_ bundle: Bundle = .main) -> AppEnvironment {
        func string(_ key: String) -> String? {
            guard let v = bundle.object(forInfoDictionaryKey: key) as? String else { return nil }
            let t = v.trimmingCharacters(in: .whitespaces)
            return t.isEmpty || t.hasPrefix("$(") ? nil : t
        }
        var env = AppEnvironment.local
        if let s = string("SquelchAPIBaseURL"), let u = URL(string: s) { env.apiBaseURL = u }
        if let s = string("SquelchWebSocketURL"), let u = URL(string: s) { env.webSocketURL = u }
        if let s = string("SquelchWebHost") { env.webHost = s }
        env.tilesURL = string("SquelchTilesURL")
        env.revenueCatAPIKey = string("RevenueCatAPIKey")
        if let s = string("SquelchAppGroup") { env.appGroup = s }
        return env
    }
}
