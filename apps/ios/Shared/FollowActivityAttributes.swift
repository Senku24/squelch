#if canImport(ActivityKit)
import ActivityKit
import Foundation

/// Live Activity for a followed flight. Compiled into both the app and the widget extension.
/// Shows only the public callsign, route and controller; never an owner's identity.
struct FollowActivityAttributes: ActivityAttributes {
    struct ContentState: Codable, Hashable {
        var altitudeFt: Int?
        var controller: String
        var lastLine: String?
        var updatedAt: Date
    }

    var callsign: String
    var route: String
}
#endif
