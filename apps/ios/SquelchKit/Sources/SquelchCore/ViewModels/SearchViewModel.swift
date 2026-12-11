import Foundation
import Observation

@MainActor @Observable
public final class SearchViewModel {
    public let app: AppModel
    public var query = "" { didSet { if query != oldValue { schedule() } } }
    public var scope: SearchScope = .all { didSet { if scope != oldValue { schedule(delay: 0) } } }
    public private(set) var results = SearchResponse()
    public private(set) var state: LoadState = .idle
    public private(set) var popularVotes: AirportRequest?
    private var task: Task<Void, Never>?
    public var debounce: TimeInterval = 0.2

    public init(app: AppModel) { self.app = app }

    public var recent: [String] { app.prefs.recentSearches }
    public var trimmed: String { query.trimmingCharacters(in: .whitespacesAndNewlines) }
    public var showsRecent: Bool { trimmed.count < 2 }
    public var noResultsText: String { "Nothing for \u{201C}\(trimmed)\u{201D}. Request it as an airport?" }
    public var footerText: String {
        if let p = popularVotes { return "Airport missing? Request it. \(Formatters.airportCode(p.airportIcao)) has \(Formatters.count(p.votes)) votes." }
        return "Airport missing? Request it."
    }

    public func onAppear() async {
        popularVotes = (try? await app.api.airportRequests(airport: nil))?.filter { $0.status != "live" }.max { $0.votes < $1.votes }
    }

    private func schedule(delay: TimeInterval? = nil) {
        task?.cancel()
        let q = trimmed
        guard q.count >= 2 else { results = SearchResponse(); state = .idle; return }
        let d = delay ?? debounce
        task = Task { [weak self] in
            if d > 0 { try? await Task.sleep(nanoseconds: UInt64(d * 1_000_000_000)) }
            guard !Task.isCancelled else { return }
            await self?.run(q)
        }
    }

    public func run(_ q: String) async {
        state = .loading
        do {
            let r = try await app.api.search(query: q, scope: scope)
            guard q == trimmed else { return }
            results = r
            state = r.isEmpty ? .empty : .loaded
        } catch { state = .from(error) }
    }

    public func useRecent(_ q: String) { query = q }

    public func listen(_ a: Airport) async {
        app.recordSearch(trimmed)
        guard let icao = a.icao else { return }
        if !app.edition.isAudioEdition || a.hasAudio == false { app.router.dismissSheet(); app.router.push(.mapOnly(airportICAO: icao)); return }
        if let f = (try? await app.api.feeds(near: nil, airport: icao, pinned: nil, limit: 10))?.sorted(by: { ($0.kind == "tower" ? 0 : 1) < ($1.kind == "tower" ? 0 : 1) }).first {
            app.router.dismissSheet(); app.router.push(.player(feedID: f.id))
        } else {
            app.router.dismissSheet(); app.router.push(.mapOnly(airportICAO: icao))
        }
    }

    public func follow(_ a: Aircraft) {
        app.recordSearch(trimmed)
        guard let icao = a.icao24 else { return }
        app.router.dismissSheet(); app.router.push(.follow(icao24: icao))
    }

    public func requestAirport() { app.router.dismissSheet(); app.router.push(.airportRequest(prefill: trimmed.isEmpty ? nil : trimmed)) }
}
