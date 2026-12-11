import Foundation
import Observation

@MainActor @Observable
public final class PaywallViewModel {
    public enum Phase: Sendable, Equatable { case loading, ready, purchasing, success, failed(String), alreadySubscribed(String), unavailable }

    public let app: AppModel
    public let trigger: PaywallTrigger
    public private(set) var options: [PlanOption] = []
    public var selected: PlanOption?
    public private(set) var phase: Phase = .loading
    public private(set) var restoring = false

    public init(app: AppModel, trigger: PaywallTrigger) { self.app = app; self.trigger = trigger }

    public var headline: String { app.config?.paywall?.headline ?? PaywallRules.headline }
    public var contextLine: String? { trigger.contextLine }
    public var timeline: [TrialStep]? { selected.flatMap { PaywallRules.trialTimeline(for: $0.product) } }
    public var showsFlightPassNote: Bool { selected?.product.kind == .flightPass }
    public var ctaTitle: String { selected.map { PaywallRules.ctaTitle(for: $0.product) } ?? "Choose a plan" }
    public var canPurchase: Bool { selected != nil && phase == .ready || (selected != nil && { if case .failed = phase { return true }; return false }()) }

    public func load() async {
        if let sub = await app.deps.purchases?.activeSubscription() {
            phase = .alreadySubscribed(Self.planName(sub.kind)); return
        }
        guard let purchases = app.deps.purchases else { phase = .unavailable; return }
        do {
            let products = try await purchases.offerings(offeringID: app.config?.paywall?.offeringId)
            options = PaywallRules.options(from: products)
            selected = PaywallRules.preselected(options, preferred: app.config?.paywall?.preselectedProduct)
            phase = options.isEmpty ? .unavailable : .ready
        } catch { phase = .failed((error as? PurchaseError).map(Self.message) ?? error.localizedDescription) }
    }

    public func select(_ o: PlanOption) { selected = o; app.deps.haptics.light() }

    public func purchase() async {
        guard let purchases = app.deps.purchases, let plan = selected else { return }
        phase = .purchasing
        do {
            let outcome = try await purchases.purchase(plan.product)
            if outcome.cancelled { phase = .ready; return }
            guard outcome.isPremium else { phase = .failed("The store didn't confirm the purchase. Try Restore purchase."); return }
            if plan.product.hasTrial {
                await app.deps.notifications.scheduleTrialReminder(at: TrialReminder.fireDate(purchaseDate: Date(), trialDays: plan.product.trialDays ?? 7),
                                                                   body: TrialReminder.body(price: plan.product.localizedPrice))
            }
            phase = .success
            app.deps.haptics.success()
            app.toast = Toast(title: "You're live", style: .stamp)
            await app.entitlementChanged(isPremium: true, product: plan.product)
        } catch {
            phase = .failed((error as? PurchaseError).map(Self.message) ?? error.localizedDescription)
        }
    }

    public func restore() async {
        guard let purchases = app.deps.purchases else { return }
        restoring = true
        defer { restoring = false }
        do {
            let outcome = try await purchases.restore()
            if outcome.isPremium {
                phase = .success
                app.toast = Toast(title: "You're live", message: "Purchase restored", style: .stamp)
                await app.entitlementChanged(isPremium: true, product: outcome.product)
            } else {
                app.toast = Toast(title: "Heads up…", message: "We didn't find a purchase for this Apple ID.", style: .warning)
            }
        } catch { phase = .failed(error.localizedDescription) }
    }

    /// Close and, after a successful purchase, return to the triggering action.
    public func finish() {
        let action = app.router.afterPurchase
        app.router.afterPurchase = nil
        app.router.paywall = nil
        if phase == .success { action?() }
    }

    static func planName(_ k: PlanKind) -> String {
        switch k { case .annual: "Annual"; case .monthly: "Monthly"; case .flightPass: "Flight pass"; case .studentAnnual: "Student annual"; default: "Premium" }
    }
    static func message(_ e: PurchaseError) -> String {
        switch e { case .storeMessage(let m): m; case .notConfigured: "Purchases aren't set up in this build." }
    }
}
