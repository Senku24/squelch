import Foundation
import Observation

/// Transcript log (this session on one feed) and Flight log (one aircraft across feeds, premium).
@MainActor @Observable
public final class TranscriptViewModel {
    public enum Source: Sendable, Equatable { case feed(String), aircraft(String) }

    public let app: AppModel
    public let source: Source
    public private(set) var state: LoadState = .idle
    public private(set) var remote: [Transmission] = []
    public var aircraftFilter: String?

    public init(app: AppModel, source: Source) { self.app = app; self.source = source }

    public struct Line: Sendable, Equatable, Identifiable {
        public var id: String
        public var role: SpeakerRole
        public var speaker: String
        public var text: String
        public var at: Date
        public var feedID: String
        public var icao24: String?
        public var handoffDivider: String?
    }

    public var lines: [Line] {
        switch source {
        case .feed:
            let hl = app.nowPlaying.board.highlight
            return app.nowPlaying.transcript.map { b in
                Line(id: b.id, role: b.role, speaker: b.speakerLabel, text: b.text, at: b.startTs, feedID: b.feedID,
                     icao24: hl?.transmissionId == b.id ? hl?.icao24 : nil)
            }.filter { aircraftFilter == nil || $0.icao24 == aircraftFilter }
        case .aircraft:
            var out: [Line] = []
            var lastFeed: String?
            for t in remote.sorted(by: { $0.startTs < $1.startTs }) {
                let role = SpeakerRole(raw: t.transcript?.speakerRole)
                var divider: String?
                if let lf = lastFeed, lf != t.feedId { divider = "Handed to a new frequency" }
                lastFeed = t.feedId
                out.append(Line(id: t.id, role: role, speaker: role == .atc ? "ATC" : (t.transcript?.callsigns?.first.map(Formatters.callsign) ?? "Pilot"),
                                text: t.transcript?.text ?? "", at: ISO8601.date(t.startTs) ?? Date(), feedID: t.feedId,
                                icao24: t.attribution?.icao24, handoffDivider: divider))
            }
            return out
        }
    }

    public func load() async {
        guard case .aircraft(let icao) = source else { state = .loaded; return }
        state = .loading
        do { remote = try await app.api.flightLog(icao24: icao, since: nil); state = remote.isEmpty ? .empty : .loaded }
        catch { state = .from(error); app.handleAPIError(error, trigger: .flightLog(callsign: icao)) }
    }

    /// Tap a line to replay it.
    public func replay(_ l: Line) {
        app.router.dismissSheet()
        app.router.push(.replay(.window(feedID: l.feedID, from: l.at.addingTimeInterval(-15), to: l.at.addingTimeInterval(45))))
    }
}

/// UK/India edition home: notice, live traffic cards, lessons, North American airports on air.
@MainActor @Observable
public final class EditionHomeViewModel {
    public let app: AppModel
    public private(set) var airports: [Airport] = []
    public private(set) var lessons: [LessonSummary] = []
    public private(set) var onAir: [Feed] = []
    public private(set) var state: LoadState = .idle

    public init(app: AppModel) { self.app = app }

    public var notice: String { app.edition.lawNotice }
    public var editionLabel: String { app.edition.editionLabel }
    public var featuredLesson: LessonSummary? { lessons.first { ($0.progressStep ?? 0) < ($0.steps ?? 1) } ?? lessons.first }

    public func load() async {
        state = .loading
        var out: [Airport] = []
        for icao in EditionAirports.icaos(for: app.edition.edition) {
            if let a = try? await app.api.search(query: icao, scope: .airports).airports?.first { out.append(a) }
        }
        airports = out
        lessons = (try? await app.api.lessons(edition: app.edition.edition)) ?? []
        var feeds: [Feed] = []
        for icao in EditionAirports.northAmerica {
            if let f = (try? await app.api.feeds(near: nil, airport: icao, pinned: nil, limit: 5))?.first(where: { $0.kind == "tower" }) ?? nil { feeds.append(f) }
        }
        onAir = feeds
        state = airports.isEmpty && lessons.isEmpty ? (app.isOffline ? .offline : .empty) : .loaded
    }

    public func open(_ a: Airport) { if let i = a.icao { app.router.push(.mapOnly(airportICAO: i)) } }
    public func open(_ f: Feed) { app.router.push(.player(feedID: f.id)) }
    public func openLesson(_ l: LessonSummary) { LessonsViewModel(app: app).open(l) }
}

@MainActor @Observable
public final class AircraftSheetViewModel {
    public let app: AppModel
    public let icao24: String
    public private(set) var aircraft: Aircraft?
    public private(set) var state: LoadState = .idle
    public init(app: AppModel, icao24: String) { self.app = app; self.icao24 = icao24 }

    public var isPremium: Bool { app.policy.isPremium }

    public func load() async {
        state = .loading
        do { aircraft = try await app.api.aircraft(icao24: icao24); state = .loaded } catch { state = .from(error) }
    }

    public func follow() { app.router.dismissSheet(); app.router.push(.follow(icao24: icao24)) }

    public func flightLog() {
        let cs = aircraft?.displayCallsign ?? icao24
        app.router.dismissSheet()
        app.requirePremium(.flightLog(callsign: cs)) { [app, icao24] in app.router.push(.flightLog(icao24: icao24, callsign: cs)) }
    }
}

@MainActor @Observable
public final class ClipViewModel {
    public let app: AppModel
    public let slug: String
    public private(set) var clip: Clip?
    public private(set) var state: LoadState = .idle
    public private(set) var playing = false
    public init(app: AppModel, slug: String) { self.app = app; self.slug = slug }

    public var expired: Bool { (ISO8601.date(clip?.expiresAt) ?? .distantFuture) < Date() }

    public func load() async {
        state = .loading
        do { clip = try await app.api.clip(slug: slug); state = .loaded } catch { state = .from(error) }
    }

    public func togglePlay() {
        if playing { app.nowPlaying.player.pause(); playing = false; return }
        guard let s = clip?.audioUrl, let url = URL(string: s) else { return }
        app.nowPlaying.player.playQueue([url], startOffsets: [0], title: "Clip")
        playing = true
    }
}
