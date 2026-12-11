import Foundation
import Observation

@MainActor @Observable
public final class LogbookViewModel {
    public let app: AppModel
    public private(set) var state: LoadState = .idle
    public private(set) var logbook = Logbook()
    public init(app: AppModel) { self.app = app }

    public var stamps: [Stamp] { logbook.stamps ?? [] }
    public var collected: Int { stamps.filter { !($0.locked ?? true) }.count }
    public var isNewUser: Bool { (logbook.hoursListened ?? 0) == 0 && collected == 0 }
    public var stampsHeader: String { "\(collected) of \(stamps.count) collected" }

    public func load() async {
        state = .loading
        do { logbook = try await app.api.logbook(); state = .loaded } catch { state = .from(error) }
    }
}

@MainActor @Observable
public final class SettingsViewModel {
    public let app: AppModel
    public private(set) var homeFeed: Feed?
    public private(set) var subscription: ActiveSubscription?
    public private(set) var saving = false
    public private(set) var exportRequested = false
    public var confirmDelete = false
    public private(set) var deleted = false
    public private(set) var error: String?

    public init(app: AppModel) { self.app = app }

    public var prefs: UserPreferences { app.prefs }
    public var isPremium: Bool { app.policy.isPremium }
    public var editionText: String { app.edition.editionLabel }
    public var editionExplanation: String {
        app.edition.isAudioEdition ? "Your edition comes from your App Store country."
            : "Your edition comes from your App Store country. \(app.edition.lawNotice)"
    }
    public var canChangeHome: Bool { HomeAirportRule.canChange(lastChange: app.prefs.homeAirportChangedAt) }
    public var homeChangeNote: String? {
        guard let next = HomeAirportRule.nextChangeAllowed(lastChange: app.prefs.homeAirportChangedAt), !canChangeHome else { return nil }
        let f = DateFormatter(); f.dateFormat = "MMM d"
        return "You can change it again on \(f.string(from: next))."
    }
    public var planName: String {
        if let s = subscription { return PaywallViewModel.planName(s.kind) }
        return isPremium ? "Premium" : "Free"
    }
    public var maxAlertAirports: Int { app.policy.maxAlertAirports }
    public var allowedSeverities: [Severity] { app.policy.allowedSeverities }

    public func load() async {
        if let id = app.policy.homeFeedID { homeFeed = try? await app.api.feed(id: id) }
        subscription = await app.deps.purchases?.activeSubscription()
    }

    public func update(_ change: (inout UserPreferences) -> Void) { change(&app.prefs) }

    public func toggleAlertType(_ t: EventType) {
        update { p in
            if p.alertTypes.contains(t.rawValue) { p.alertTypes.removeAll { $0 == t.rawValue } } else { p.alertTypes.append(t.rawValue) }
        }
    }

    public func addAlertAirport(_ icao: String) {
        guard app.prefs.alertAirports.count < maxAlertAirports else {
            app.presentPaywall(.alerts); return
        }
        update { if !$0.alertAirports.contains(icao) { $0.alertAirports.append(icao) } }
    }

    public func removeAlertAirport(_ icao: String) { update { $0.alertAirports.removeAll { $0 == icao } } }

    /// PUT /alerts: one subscription per airport, plus event types as min severity filter.
    public func saveAlerts() async {
        saving = true
        defer { saving = false }
        let minSev = app.policy.isPremium ? "low" : "high"
        var subs = app.prefs.alertAirports.map { AlertSubscription(scopeKind: "airport", scopeValue: $0, minSeverity: minSev, includeBanter: app.prefs.includeBanter) }
        subs += app.prefs.alertTypes.map { AlertSubscription(scopeKind: "event_type", scopeValue: $0, minSeverity: minSev) }
        let quiet = app.prefs.quietHoursEnabled ? QuietHours(start: app.prefs.quietStart, end: app.prefs.quietEnd) : nil
        do { try await app.api.saveAlerts(AlertsUpdate(subscriptions: subs, dailyCap: app.prefs.dailyCap, quietHours: quiet)); error = nil }
        catch { app.handleAPIError(error, trigger: .alerts); self.error = (error as? APIError)?.userMessage }
    }

    public func changeHome(to feed: Feed) async {
        do { try await app.setHomeFeed(feed.id); homeFeed = feed; error = nil }
        catch { self.error = (error as? APIError)?.userMessage ?? error.localizedDescription }
    }

    public func restore() async {
        guard let p = app.deps.purchases, let o = try? await p.restore() else { return }
        if o.isPremium { await app.entitlementChanged(isPremium: true, product: o.product) }
        subscription = await p.activeSubscription()
    }

    public func exportData() async {
        do { try await app.api.exportData(); exportRequested = true } catch { app.handleAPIError(error) }
    }

    public func deleteAccount() async {
        do { try await app.deleteAccount(); deleted = true; app.router.dismissSheet(); app.router.popToRoot() }
        catch { self.error = (error as? APIError)?.userMessage ?? error.localizedDescription }
    }

    public func openPremium() { app.presentPaywall(.settings) }
}

@MainActor @Observable
public final class AirportRequestViewModel {
    public let app: AppModel
    public var query: String
    public private(set) var requests: [AirportRequest] = []
    public private(set) var state: LoadState = .idle
    public private(set) var voting: String?

    public init(app: AppModel, prefill: String? = nil) { self.app = app; self.query = prefill ?? "" }

    public var filtered: [AirportRequest] {
        let q = query.trimmingCharacters(in: .whitespaces).uppercased()
        let base = requests.sorted { $0.votes > $1.votes }
        return q.isEmpty ? base : base.filter { $0.airportIcao.contains(q) || Formatters.airportCode($0.airportIcao).contains(q) }
    }

    /// Lets the user request an ICAO that nobody has asked for yet.
    public var canRequestNew: Bool {
        let q = query.trimmingCharacters(in: .whitespaces).uppercased()
        return q.count == 4 && q.allSatisfy(\.isLetter) && !requests.contains { $0.airportIcao == q }
    }

    public func load() async {
        state = .loading
        do { requests = try await app.api.airportRequests(airport: nil); state = requests.isEmpty ? .empty : .loaded } catch { state = .from(error) }
    }

    public func vote(_ icao: String) async {
        voting = icao
        defer { voting = nil }
        do {
            try await app.api.voteAirport(icao: icao)
            if let i = requests.firstIndex(where: { $0.airportIcao == icao }) {
                if requests[i].youVoted != true { requests[i].votes += 1; requests[i].youVoted = true }
            } else {
                requests.append(AirportRequest(airportIcao: icao, votes: 1, status: "requested", youVoted: true))
            }
        } catch { app.handleAPIError(error) }
    }
}
