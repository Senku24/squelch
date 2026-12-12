import Foundation

/// Where a balloon's tail points.
public enum BalloonAnchor: Sendable, Equatable {
    case tower
    case aircraft(String)
    /// No confident attribution: float at the bottom of the map, no tail.
    case floating
}

/// "Never show a wrong highlight": anchor to an aircraft only when the server named one for
/// this exact transmission and that aircraft is on the map right now.
public enum HighlightRules {
    public static func anchor(role: SpeakerRole, highlight: WsHighlight?, transmissionID: String, visibleAircraft: Set<String>) -> BalloonAnchor {
        if role == .atc { return .tower }
        guard let h = highlight, h.transmissionId == transmissionID, h.state != "ended",
              let icao = h.icao24, !icao.isEmpty, visibleAircraft.contains(icao) else { return .floating }
        return .aircraft(icao)
    }

    /// Halo rings: only for a non-null highlight that is still live.
    public static func haloAircraft(_ h: WsHighlight?, visibleAircraft: Set<String>) -> String? {
        guard let h, h.state != "ended", let icao = h.icao24, visibleAircraft.contains(icao) else { return nil }
        return icao
    }
}

public struct Balloon: Sendable, Equatable, Identifiable {
    public var id: String { transmissionID }
    public var transmissionID: String
    public var feedID: String
    public var role: SpeakerRole
    public var speakerLabel: String
    public var startTs: Date
    public var words: [WordTiming]
    public var isFinal: Bool
    /// Free tier: dots with the speaker label, no words.
    public var isPlaceholder: Bool
    public var receivedAt: Date
    public var endedAt: Date?

    public var text: String { words.map(\.w).joined(separator: " ") }

    /// Words revealed when playback has reached `playbackDate` (program date time of the audio).
    public func visibleWordCount(playbackDate: Date?, reduceMotion: Bool) -> Int {
        if reduceMotion || isPlaceholder { return words.count }
        guard let playbackDate else { return words.count }
        let ms = Int(playbackDate.timeIntervalSince(startTs) * 1000)
        return words.filter { $0.t0Ms <= ms }.count
    }

    public func visibleText(playbackDate: Date?, reduceMotion: Bool) -> String {
        if isPlaceholder { return "· · ·" }
        return words.prefix(visibleWordCount(playbackDate: playbackDate, reduceMotion: reduceMotion)).map(\.w).joined(separator: " ")
    }

    public var lastWordEnd: Date { startTs.addingTimeInterval(Double(words.last?.t1Ms ?? 0) / 1000) }
}

/// The balloons currently on screen for one feed: at most one ATC and one pilot balloon,
/// the previous one fading when the next transmission on the same slot starts.
public struct BalloonBoard: Sendable, Equatable {
    public private(set) var atc: Balloon?
    public private(set) var pilot: Balloon?
    public private(set) var fading: [Balloon] = []
    public private(set) var highlight: WsHighlight?
    /// Transmissions announced by a highlight but with no caption yet (ASR lag detection).
    private var awaitingCaption: [String: Date] = [:]
    public var lingerSeconds: TimeInterval = 4

    public init() {}

    public var visible: [Balloon] { [atc, pilot].compactMap { $0 } }

    public mutating func apply(caption c: WsCaption, now: Date = Date()) {
        let role = SpeakerRole(raw: c.speakerRole)
        let start = ISO8601.date(c.startTs) ?? now
        awaitingCaption[c.transmissionId] = nil
        let label = c.speakerLabel ?? (role == .atc ? "ATC" : "Pilot")
        if var existing = balloon(for: c.transmissionId) {
            // final=true replaces partial words; a late partial never overwrites a final.
            if existing.isFinal && !c.final { return }
            existing.words = c.words
            existing.isFinal = c.final
            existing.speakerLabel = label
            existing.isPlaceholder = false
            put(existing)
            return
        }
        put(Balloon(transmissionID: c.transmissionId, feedID: c.feedId, role: role, speakerLabel: label, startTs: start,
                    words: c.words, isFinal: c.final, isPlaceholder: false, receivedAt: now))
    }

    /// Free tier (no captions): show a dots balloon labelled with the speaker when a transmission starts.
    public mutating func applyPlaceholder(highlight h: WsHighlight, speakerLabel: String, role: SpeakerRole, now: Date = Date()) {
        guard balloon(for: h.transmissionId) == nil, h.state == "transmitting" else { return }
        put(Balloon(transmissionID: h.transmissionId, feedID: h.feedId, role: role, speakerLabel: speakerLabel, startTs: now,
                    words: [], isFinal: true, isPlaceholder: true, receivedAt: now))
    }

    public mutating func apply(highlight h: WsHighlight, now: Date = Date()) {
        highlight = h
        if h.state == "ended" {
            for b in visible where b.transmissionID == h.transmissionId {
                var e = b; e.endedAt = now; put(e)
            }
            awaitingCaption[h.transmissionId] = nil
        } else if balloon(for: h.transmissionId) == nil {
            awaitingCaption[h.transmissionId] = awaitingCaption[h.transmissionId] ?? now
        }
    }

    /// "Words catching up": a transmission started more than `threshold` ago and no caption has arrived.
    public func captionsLagging(now: Date = Date(), threshold: TimeInterval = 2) -> Bool {
        awaitingCaption.values.contains { now.timeIntervalSince($0) > threshold }
    }

    /// True while a transmission on this feed is being heard (used to defer AutoSwitch).
    public func isTransmitting(now: Date = Date()) -> Bool {
        if let h = highlight, h.state == "transmitting" { return true }
        return visible.contains { $0.endedAt == nil && !$0.isFinal }
    }

    /// Drop faded balloons and expire balloons that ended a while ago.
    public mutating func tick(now: Date = Date()) {
        fading.removeAll { now.timeIntervalSince($0.endedAt ?? $0.receivedAt) > 0.4 }
        for b in visible {
            let end = b.endedAt ?? (b.isFinal ? max(b.lastWordEnd, b.receivedAt) : nil)
            if let end, now.timeIntervalSince(end) > lingerSeconds + (b.isPlaceholder ? 0 : 4) {
                remove(b.transmissionID, fadingAt: now)
            }
        }
    }

    public mutating func clear() { atc = nil; pilot = nil; fading = []; highlight = nil; awaitingCaption = [:] }

    public func balloon(for txID: String) -> Balloon? { visible.first { $0.transmissionID == txID } }

    private mutating func put(_ b: Balloon) {
        if b.role == .atc {
            if let old = atc, old.transmissionID != b.transmissionID { fade(old) }
            if pilot?.transmissionID == b.transmissionID { pilot = nil }
            atc = b
        } else {
            if let old = pilot, old.transmissionID != b.transmissionID { fade(old) }
            if atc?.transmissionID == b.transmissionID { atc = nil }
            pilot = b
        }
    }

    private mutating func fade(_ b: Balloon) {
        var f = b; f.endedAt = Date(); fading.append(f)
    }

    private mutating func remove(_ txID: String, fadingAt now: Date) {
        if atc?.transmissionID == txID { var f = atc!; f.endedAt = now; fading.append(f); atc = nil }
        if pilot?.transmissionID == txID { var f = pilot!; f.endedAt = now; fading.append(f); pilot = nil }
    }
}
