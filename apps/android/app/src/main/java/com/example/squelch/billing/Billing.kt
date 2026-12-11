package com.example.squelch.billing

import android.app.Activity
import android.content.Context
import com.example.squelch.PREMIUM_ENTITLEMENT
import com.example.squelch.domain.Plan
import com.example.squelch.domain.PlanKind
import com.revenuecat.purchases.CustomerInfo
import com.revenuecat.purchases.LogLevel
import com.revenuecat.purchases.Package
import com.revenuecat.purchases.PackageType
import com.revenuecat.purchases.PeriodType
import com.revenuecat.purchases.PurchaseParams
import com.revenuecat.purchases.Purchases
import com.revenuecat.purchases.PurchasesConfiguration
import com.revenuecat.purchases.PurchasesException
import com.revenuecat.purchases.PurchasesTransactionException
import com.revenuecat.purchases.awaitCustomerInfo
import com.revenuecat.purchases.awaitLogIn
import com.revenuecat.purchases.awaitOfferings
import com.revenuecat.purchases.awaitPurchase
import com.revenuecat.purchases.awaitRestore
import com.revenuecat.purchases.interfaces.UpdatedCustomerInfoListener
import com.revenuecat.purchases.models.Period
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import java.time.Instant

/** Store-side entitlement as RevenueCat sees it on this device. */
data class BillingState(
    val active: Boolean = false,
    val productId: String? = null,
    val inTrial: Boolean = false,
    val willRenew: Boolean = false,
    val expiresAt: Instant? = null,
    val managementUrl: String? = null,
)

sealed interface PurchaseOutcome {
    data object Success : PurchaseOutcome

    data object Cancelled : PurchaseOutcome

    data class Failed(val message: String) : PurchaseOutcome
}

/** Purchases behind an interface so screens work (free) without a RevenueCat key and are unit-testable. */
interface Billing {
    val available: Boolean
    val state: StateFlow<BillingState>

    suspend fun plans(offeringId: String?): List<Plan>

    suspend fun purchase(activity: Activity, planId: String): PurchaseOutcome

    suspend fun restore(): PurchaseOutcome

    suspend fun logIn(appUserId: String)

    suspend fun refresh()
}

/** No RevenueCat key configured: plans are empty, the paywall explains purchases are unavailable. */
class NoopBilling : Billing {
    override val available = false
    override val state: StateFlow<BillingState> = MutableStateFlow(BillingState())

    override suspend fun plans(offeringId: String?) = emptyList<Plan>()

    override suspend fun purchase(activity: Activity, planId: String) = PurchaseOutcome.Failed("Purchases are not available in this build.")

    override suspend fun restore() = PurchaseOutcome.Failed("Purchases are not available in this build.")

    override suspend fun logIn(appUserId: String) = Unit

    override suspend fun refresh() = Unit
}

class RevenueCatBilling(context: Context, apiKey: String, debug: Boolean) : Billing {
    override val available = true
    private val _state = MutableStateFlow(BillingState())
    override val state: StateFlow<BillingState> = _state.asStateFlow()
    private val packages = HashMap<String, Package>()

    init {
        if (debug) Purchases.logLevel = LogLevel.DEBUG
        Purchases.configure(PurchasesConfiguration.Builder(context.applicationContext, apiKey).build())
        Purchases.sharedInstance.updatedCustomerInfoListener = UpdatedCustomerInfoListener { publish(it) }
    }

    override suspend fun plans(offeringId: String?): List<Plan> {
        val offerings = Purchases.sharedInstance.awaitOfferings()
        val offering = offeringId?.let { offerings.all[it] } ?: offerings.current ?: return emptyList()
        packages.clear()
        return offering.availablePackages.map { pkg ->
            packages[pkg.identifier] = pkg
            val price = pkg.product.price
            Plan(
                id = pkg.identifier,
                kind = kindOf(pkg),
                priceFormatted = price.formatted,
                priceMicros = price.amountMicros,
                currencyCode = price.currencyCode,
                trialDays = pkg.product.defaultOption?.freePhase?.billingPeriod?.let(::days) ?: 0,
            )
        }
    }

    override suspend fun purchase(activity: Activity, planId: String): PurchaseOutcome {
        val pkg = packages[planId] ?: return PurchaseOutcome.Failed("That plan is no longer offered. Close and try again.")
        return try {
            val result = Purchases.sharedInstance.awaitPurchase(PurchaseParams.Builder(activity, pkg).build())
            publish(result.customerInfo)
            PurchaseOutcome.Success
        } catch (e: PurchasesTransactionException) {
            if (e.userCancelled) PurchaseOutcome.Cancelled else PurchaseOutcome.Failed(e.error.message)
        } catch (e: PurchasesException) {
            PurchaseOutcome.Failed(e.error.message)
        }
    }

    override suspend fun restore(): PurchaseOutcome = try {
        publish(Purchases.sharedInstance.awaitRestore())
        if (_state.value.active) PurchaseOutcome.Success else PurchaseOutcome.Failed("No purchases found for this Google account.")
    } catch (e: PurchasesException) {
        PurchaseOutcome.Failed(e.error.message)
    }

    override suspend fun logIn(appUserId: String) {
        runCatching { publish(Purchases.sharedInstance.awaitLogIn(appUserId).customerInfo) }
    }

    override suspend fun refresh() {
        runCatching { publish(Purchases.sharedInstance.awaitCustomerInfo()) }
    }

    private fun publish(info: CustomerInfo) {
        val e = info.entitlements.active[PREMIUM_ENTITLEMENT]
        _state.value = BillingState(
            active = e != null,
            productId = e?.productIdentifier,
            inTrial = e?.periodType == PeriodType.TRIAL,
            willRenew = e?.willRenew ?: false,
            expiresAt = e?.expirationDate?.toInstant(),
            managementUrl = info.managementURL?.toString(),
        )
    }

    private fun kindOf(pkg: Package): PlanKind = when {
        pkg.identifier.contains("flight_pass") || pkg.product.id.contains("flight_pass") -> PlanKind.FLIGHT_PASS
        pkg.packageType == PackageType.ANNUAL -> PlanKind.ANNUAL
        pkg.packageType == PackageType.MONTHLY -> PlanKind.MONTHLY
        pkg.packageType == PackageType.WEEKLY -> PlanKind.WEEKLY
        else -> PlanKind.OTHER
    }

    private fun days(p: Period): Int = when (p.unit) {
        Period.Unit.DAY -> p.value
        Period.Unit.WEEK -> p.value * 7
        Period.Unit.MONTH -> p.value * 30
        Period.Unit.YEAR -> p.value * 365
        else -> 0
    }
}
