import Foundation

/// What the current user may do (docs/BUSINESS_LOGIC.md §5). The server enforces the same rules;
/// the client uses this only to decide what to show and when to offer the paywall.
public struct TierPolicy: Sendable, Equatable {
    public var tier: Tier
    public var product: String?
    public var homeFeedID: String?
    public var freeDelaySeconds: Int
    public var freeReplaysPerDay: Int
    public var followFreeSeconds: Int

    public init(tier: Tier = .free, product: String? = nil, homeFeedID: String? = nil,
                freeDelaySeconds: Int = 60, freeReplaysPerDay: Int = 3, followFreeSeconds: Int = 120) {
        self.tier = tier; self.product = product; self.homeFeedID = homeFeedID
        self.freeDelaySeconds = freeDelaySeconds; self.freeReplaysPerDay = freeReplaysPerDay; self.followFreeSeconds = followFreeSeconds
    }

    public var isPremium: Bool { tier == .premium }

    public func isHomeFeed(_ feedID: String) -> Bool { feedID == homeFeedID }

    /// Real-time audio: premium everywhere, free only on the home feed.
    public func isRealtime(feedID: String) -> Bool { isPremium || isHomeFeed(feedID) }

    /// Live captions/balloon words: premium only (free home airport gets audio + map, no captions).
    public var showsCaptionText: Bool { isPremium }

    public func delaySeconds(feedID: String) -> Int { isRealtime(feedID: feedID) ? 0 : freeDelaySeconds }

    /// "Go live" chip shows on delayed feeds.
    public func showsGoLiveChip(feedID: String) -> Bool { !isRealtime(feedID: feedID) }

    public var canOpenFlightLog: Bool { isPremium }
    public var canDownloadClips: Bool { isPremium }
    public var rewindDays: Int { product == "annual" || product == "student_annual" ? 30 : 1 }

    /// Learn ATC: first 2 lessons per track are free.
    public func canOpenLesson(_ l: LessonSummary) -> Bool { isPremium || (l.free ?? false) || (l.ordinal ?? 99) <= 2 }

    /// Free alerts: one airport, high severity only.
    public var maxAlertAirports: Int { isPremium ? .max : 1 }
    public var allowedSeverities: [Severity] { isPremium ? Severity.allCases : [.high] }

    /// Seconds a free user may follow before the paywall appears; nil = unlimited.
    public var followLimitSeconds: Int? { isPremium ? nil : followFreeSeconds }
}

/// Edition rules (docs/MARKETS_AND_LEGAL.md): UK and India never get local audio.
public struct EditionPolicy: Sendable, Equatable {
    public var edition: Market
    public var localAudioAvailable: Bool
    public var notice: String?

    public init(edition: Market = .US, localAudioAvailable: Bool? = nil, notice: String? = nil) {
        self.edition = edition
        // The client never trusts a flag to unlock audio in UK/IN.
        self.localAudioAvailable = (edition == .UK || edition == .IN) ? false : (localAudioAvailable ?? true)
        self.notice = notice
    }

    public var isAudioEdition: Bool { localAudioAvailable }
    public var countryName: String {
        switch edition { case .US: "US"; case .CA: "Canadian"; case .UK: "UK"; case .IN: "Indian" }
    }
    public var editionLabel: String {
        switch edition { case .US: "USA"; case .CA: "Canada"; case .UK: "UK"; case .IN: "India" }
    }
    public var lawNotice: String {
        if let notice { return notice }
        let law = edition == .IN ? "Indian law" : "UK law"
        return "\(law) restricts receiving ATC radio, so there is no live \(countryName) audio. You still get live traffic, airport maps and lessons."
    }
}
