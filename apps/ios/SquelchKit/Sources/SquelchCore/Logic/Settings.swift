import Foundation

/// Quiet hours window ("22:00"–"07:00"), possibly crossing midnight.
public struct QuietWindow: Sendable, Equatable {
    public var startMinutes: Int
    public var endMinutes: Int

    public init?(start: String, end: String) {
        guard let s = Self.minutes(start), let e = Self.minutes(end) else { return nil }
        startMinutes = s; endMinutes = e
    }

    static func minutes(_ hhmm: String) -> Int? {
        let p = hhmm.split(separator: ":").compactMap { Int($0) }
        guard p.count == 2, (0..<24).contains(p[0]), (0..<60).contains(p[1]) else { return nil }
        return p[0] * 60 + p[1]
    }

    public func contains(_ date: Date, calendar: Calendar = .current) -> Bool {
        let c = calendar.dateComponents([.hour, .minute], from: date)
        let m = (c.hour ?? 0) * 60 + (c.minute ?? 0)
        if startMinutes == endMinutes { return false }
        return startMinutes < endMinutes ? (m >= startMinutes && m < endMinutes) : (m >= startMinutes || m < endMinutes)
    }
}

/// Car rule (B14): never auto-start or auto-resume audio on CarPlay / car Bluetooth unless playback was started there.
public enum CarPlaybackPolicy {
    public static func mayAutoResume(routeIsCar: Bool, startedInCar: Bool, userInitiated: Bool) -> Bool {
        if userInitiated { return true }
        return !routeIsCar || startedInCar
    }
}

/// Home airport changes are limited to once per 7 days (BUSINESS_LOGIC §5).
public enum HomeAirportRule {
    public static func nextChangeAllowed(lastChange: Date?, calendar: Calendar = .current) -> Date? {
        guard let lastChange else { return nil }
        return calendar.date(byAdding: .day, value: 7, to: lastChange)
    }
    public static func canChange(lastChange: Date?, now: Date = Date()) -> Bool {
        guard let next = nextChangeAllowed(lastChange: lastChange) else { return true }
        return now >= next
    }
}

public enum CaptionTextSize: String, Sendable, CaseIterable, Codable {
    case standard, large, extraLarge
    public var title: String { switch self { case .standard: "Standard"; case .large: "Large"; case .extraLarge: "Extra large" } }
    public var scale: Double { switch self { case .standard: 1; case .large: 1.15; case .extraLarge: 1.3 } }
}

public struct UserPreferences: Codable, Sendable, Equatable {
    public var onboardingComplete = false
    public var stopAudioWhenLeaving = false
    public var autoCamera = true
    public var readTransmissionsAloud = false
    public var captionTextSize: CaptionTextSize = .standard
    public var highContrast = false
    public var homeAirportChangedAt: Date?
    public var alertAirports: [String] = []
    public var alertTypes: [String] = EventType.allCases.filter { $0 != .banter && $0 != .hijack }.map(\.rawValue)
    public var includeBanter = false
    public var quietHoursEnabled = false
    public var quietStart = "22:00"
    public var quietEnd = "07:00"
    public var dailyCap = 5
    public var recentSearches: [String] = []
    public var pinnedFeedIDs: [String] = []
    public var notificationsPrompted = false

    public init() {}
}

/// Local persistence for preferences and pending listening reports.
public protocol PreferencesStore: Sendable {
    func load() -> UserPreferences
    func save(_ p: UserPreferences)
}

public final class UserDefaultsPreferencesStore: PreferencesStore, @unchecked Sendable {
    private let defaults: UserDefaults
    private let key = "squelch.preferences.v1"
    public init(defaults: UserDefaults = .standard) { self.defaults = defaults }
    public func load() -> UserPreferences {
        guard let d = defaults.data(forKey: key), let p = try? JSONDecoder().decode(UserPreferences.self, from: d) else { return UserPreferences() }
        return p
    }
    public func save(_ p: UserPreferences) { if let d = try? JSONEncoder().encode(p) { defaults.set(d, forKey: key) } }
}

public final class InMemoryPreferencesStore: PreferencesStore, @unchecked Sendable {
    private let lock = NSLock()
    private var p: UserPreferences
    public init(_ p: UserPreferences = UserPreferences()) { self.p = p }
    public func load() -> UserPreferences { lock.lock(); defer { lock.unlock() }; return p }
    public func save(_ n: UserPreferences) { lock.lock(); p = n; lock.unlock() }
}

/// Recent searches: newest first, deduped case-insensitively, max 8.
public enum RecentSearches {
    public static func adding(_ q: String, to list: [String], max: Int = 8) -> [String] {
        let t = q.trimmingCharacters(in: .whitespacesAndNewlines)
        guard t.count >= 2 else { return list }
        return Array(([t] + list.filter { $0.caseInsensitiveCompare(t) != .orderedSame }).prefix(max))
    }
}
