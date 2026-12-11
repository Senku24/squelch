import Foundation

/// Where the paywall was opened from (docs/SCREENS.md §6 entry points).
public enum PaywallTrigger: Sendable, Equatable, Hashable {
    case goLive(feedLabel: String)
    case follow(callsign: String)
    case flightLog(callsign: String)
    case download
    case replayQuota
    case tierWindow
    case lesson(title: String)
    case alerts
    case settings
    case server(context: String)

    /// Context line under the headline.
    public var contextLine: String? {
        switch self {
        case .goLive(let f): "Hear \(f) as it happens"
        case .follow(let c): "Follow \(c) all the way to the gate"
        case .flightLog(let c): "Read every word \(c) heard"
        case .download: "Download audio and captioned video"
        case .replayQuota: "You've used today's 3 free replays"
        case .tierWindow: "Annual members can rewind 30 days"
        case .lesson(let t): "Unlock \(t) and every lesson"
        case .alerts: "Mayday alerts for every airport you pin"
        case .settings: nil
        case .server(let c): c.isEmpty ? nil : c
        }
    }
}

public enum PlanKind: String, Sendable, Equatable, CaseIterable {
    case annual, monthly, flightPass = "flight_pass", studentAnnual = "student_annual", weekly, other
}

/// A store product as the purchases layer (RevenueCat) reports it.
public struct PlanProduct: Sendable, Equatable, Identifiable {
    public var id: String
    public var kind: PlanKind
    public var price: Decimal
    public var localizedPrice: String
    public var currencyCode: String
    public var trialDays: Int?

    public init(id: String, kind: PlanKind, price: Decimal, localizedPrice: String, currencyCode: String, trialDays: Int? = nil) {
        self.id = id; self.kind = kind; self.price = price; self.localizedPrice = localizedPrice
        self.currencyCode = currencyCode; self.trialDays = trialDays
    }

    public var hasTrial: Bool { (trialDays ?? 0) > 0 }
}

public struct TrialStep: Sendable, Equatable {
    public var title: String
    public var detail: String
}

/// One plan card as shown on the paywall.
public struct PlanOption: Sendable, Equatable, Identifiable {
    public var product: PlanProduct
    public var title: String
    public var subtitle: String
    public var priceText: String
    public var periodText: String
    public var badge: String?
    public var id: String { product.id }
}

/// Paywall rules from docs/BUSINESS_LOGIC.md §6, as pure functions.
public enum PaywallRules {
    /// Rule 1: never on launch, never before onboarding ends; only on a tapped premium feature or Settings.
    public static func canPresent(onboardingComplete: Bool, isLaunch: Bool = false) -> Bool {
        onboardingComplete && !isLaunch
    }

    /// Plans in display order. No weekly plan, ever; student plan is not shown at launch.
    public static func options(from products: [PlanProduct], locale: Locale = .current) -> [PlanOption] {
        let order: [PlanKind] = [.annual, .monthly, .flightPass]
        return order.compactMap { kind in products.first { $0.kind == kind } }.map { p in
            switch p.kind {
            case .annual:
                PlanOption(product: p, title: "Annual",
                           subtitle: "Works out to \(perMonth(p, locale: locale)) a month",
                           priceText: p.localizedPrice, periodText: "per year", badge: "Best value")
            case .monthly:
                PlanOption(product: p, title: "Monthly", subtitle: "Cancel any month", priceText: p.localizedPrice, periodText: "per month", badge: nil)
            default:
                PlanOption(product: p, title: "Flight pass", subtitle: "One trip. Never renews", priceText: p.localizedPrice, periodText: "for 24 hours", badge: nil)
            }
        }
    }

    /// Rule 4: annual preselected (or the config's preselected product if offered).
    public static func preselected(_ options: [PlanOption], preferred: String? = nil) -> PlanOption? {
        if let preferred, let o = options.first(where: { $0.product.id == preferred || $0.product.kind.rawValue == preferred }) { return o }
        return options.first { $0.product.kind == .annual } ?? options.first
    }

    /// Annual price / 12 in the store currency, rounded to cents: $49.99 -> $4.17.
    public static func perMonth(_ p: PlanProduct, locale: Locale = .current) -> String {
        var monthly = p.price / 12
        var rounded = Decimal()
        NSDecimalRound(&rounded, &monthly, 2, .plain)
        let f = NumberFormatter()
        f.numberStyle = .currency
        f.currencyCode = p.currencyCode
        f.locale = locale
        return f.string(from: rounded as NSDecimalNumber) ?? "\(rounded)"
    }

    /// Rule 5: Today / Day 5 / Day 7 for trial plans; nil for the flight pass and non-trial plans.
    public static func trialTimeline(for p: PlanProduct) -> [TrialStep]? {
        guard p.kind != .flightPass, p.hasTrial else { return nil }
        let days = p.trialDays ?? 7
        return [
            TrialStep(title: "Today", detail: "Everything unlocked"),
            TrialStep(title: "Day \(max(days - 2, 1))", detail: "We send a reminder"),
            TrialStep(title: "Day \(days)", detail: "\(p.localizedPrice) billed unless you cancel"),
        ]
    }

    public static let flightPassNote = "Pay once, listen for 24 hours, done. Nothing renews."

    public static func ctaTitle(for p: PlanProduct) -> String {
        switch p.kind {
        case .flightPass: "Buy flight pass for \(p.localizedPrice)"
        case .monthly where !p.hasTrial: "Subscribe for \(p.localizedPrice) a month"
        case .annual where !p.hasTrial: "Subscribe for \(p.localizedPrice) a year"
        default: "Start my free week"
        }
    }

    public static let headline = "Hear it live, not a minute late"
}

/// Day-5 trial reminder (rule 6): local notification at purchase + 5 days, cancelled if the user cancels.
public enum TrialReminder {
    public static let identifier = "trial-day5-reminder"

    public static func fireDate(purchaseDate: Date, trialDays: Int = 7, calendar: Calendar = .current) -> Date {
        calendar.date(byAdding: .day, value: max(trialDays - 2, 1), to: purchaseDate) ?? purchaseDate.addingTimeInterval(5 * 86_400)
    }

    public static func body(price: String) -> String {
        "Your free week ends in 2 days. \(price) will be billed on day 7 unless you cancel in Settings."
    }
}
