import Foundation
@preconcurrency import RevenueCat
import SquelchCore

/// RevenueCat-backed store. The server is the source of truth for tier (webhook → token); this only
/// sells, restores and reports the local entitlement so the UI can unlock immediately after purchase.
final class RevenueCatPurchases: PurchasesService, @unchecked Sendable {
    private let entitlement: String
    private let lock = NSLock()
    private var packages: [String: Package] = [:]

    init(apiKey: String, entitlement: String) {
        self.entitlement = entitlement
        Purchases.logLevel = .warn
        Purchases.configure(withAPIKey: apiKey)
    }

    var appUserID: String? { get async { Purchases.shared.appUserID } }

    func offerings(offeringID: String?) async throws -> [PlanProduct] {
        let all = try await Purchases.shared.offerings()
        guard let offering = offeringID.flatMap({ all.offering(identifier: $0) }) ?? all.current else { return [] }
        var out: [PlanProduct] = []
        var map: [String: Package] = [:]
        for pkg in offering.availablePackages {
            let kind = Self.kind(of: pkg)
            if kind == .weekly { continue } // No weekly plan, ever.
            let product = pkg.storeProduct
            let plan = PlanProduct(id: product.productIdentifier, kind: kind, price: product.price,
                                   localizedPrice: product.localizedPriceString, currencyCode: product.currencyCode ?? "USD",
                                   trialDays: Self.trialDays(product))
            out.append(plan)
            map[plan.id] = pkg
        }
        lock.withLock { packages = map }
        return out
    }

    func purchase(_ product: PlanProduct) async throws -> PurchaseOutcome {
        guard let pkg = lock.withLock({ packages[product.id] }) else { throw PurchaseError.notConfigured }
        do {
            let result = try await Purchases.shared.purchase(package: pkg)
            if result.userCancelled { return PurchaseOutcome(isPremium: false, product: product, cancelled: true) }
            return PurchaseOutcome(isPremium: isActive(result.customerInfo), product: product)
        } catch let e as ErrorCode where e == .purchaseCancelledError {
            return PurchaseOutcome(isPremium: false, product: product, cancelled: true)
        } catch {
            throw PurchaseError.storeMessage(error.localizedDescription)
        }
    }

    func restore() async throws -> PurchaseOutcome {
        do {
            let info = try await Purchases.shared.restorePurchases()
            return PurchaseOutcome(isPremium: isActive(info), product: nil)
        } catch {
            throw PurchaseError.storeMessage(error.localizedDescription)
        }
    }

    func activeSubscription() async -> ActiveSubscription? {
        guard let info = try? await Purchases.shared.customerInfo(), let e = info.entitlements[entitlement], e.isActive else { return nil }
        let kind: PlanKind = e.productIdentifier.contains("flight") ? .flightPass
            : e.productIdentifier.contains("student") ? .studentAnnual
            : e.productIdentifier.contains("month") ? .monthly : .annual
        return ActiveSubscription(productID: e.productIdentifier, kind: kind, expiresAt: e.expirationDate, willRenew: e.willRenew)
    }

    private func isActive(_ info: CustomerInfo) -> Bool { info.entitlements[entitlement]?.isActive == true }

    static func kind(of pkg: Package) -> PlanKind {
        let id = pkg.identifier.lowercased() + " " + pkg.storeProduct.productIdentifier.lowercased()
        if id.contains("flight") { return .flightPass }
        if id.contains("student") { return .studentAnnual }
        switch pkg.packageType {
        case .annual: return .annual
        case .monthly: return .monthly
        case .weekly: return .weekly
        default: return id.contains("week") ? .weekly : .other
        }
    }

    static func trialDays(_ product: StoreProduct) -> Int? {
        guard let intro = product.introductoryDiscount, intro.paymentMode == .freeTrial else { return nil }
        let p = intro.subscriptionPeriod
        switch p.unit {
        case .day: return p.value
        case .week: return p.value * 7
        case .month: return p.value * 30
        case .year: return p.value * 365
        @unknown default: return nil
        }
    }
}
