package com.example.squelch.domain

import java.math.BigDecimal
import java.math.RoundingMode
import java.text.NumberFormat
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.Currency
import java.util.Locale

enum class PlanKind { ANNUAL, MONTHLY, FLIGHT_PASS, WEEKLY, OTHER }

/** A purchasable plan as the paywall shows it. Prices always come from the store (RevenueCat offerings). */
data class Plan(
    val id: String,
    val kind: PlanKind,
    val priceFormatted: String,
    val priceMicros: Long,
    val currencyCode: String,
    /** Free trial length offered to this user for this plan; 0 when none or already used. */
    val trialDays: Int = 0,
)

data class TimelineStep(val label: String, val text: String)

/** docs/BUSINESS_LOGIC.md §6 and docs/SCREENS.md §6, as pure functions. */
object PaywallRules {
    const val HEADLINE = "Hear it live, not a minute late"
    const val PASS_NOTE = "Pay once, listen for 24 hours, done. Nothing renews."
    const val REMINDER_HOURS_BEFORE_BILLING = 48L

    /** Annual, monthly, flight pass in that order. Weekly plans are never offered (CLAUDE.md). */
    fun visiblePlans(all: List<Plan>): List<Plan> =
        all.filter { it.kind == PlanKind.ANNUAL || it.kind == PlanKind.MONTHLY || it.kind == PlanKind.FLIGHT_PASS }
            .sortedBy { it.kind.ordinal }
            .distinctBy { it.kind }

    /** Annual is preselected (rule 4); falls back to the first visible plan. */
    fun preselected(plans: List<Plan>): Plan? = plans.firstOrNull { it.kind == PlanKind.ANNUAL } ?: plans.firstOrNull()

    /** "Works out to $4.17 a month" for annual (rule 3). */
    fun perMonthLine(plan: Plan, locale: Locale = Locale.getDefault()): String? {
        if (plan.kind != PlanKind.ANNUAL || plan.priceMicros <= 0) return null
        val monthly = BigDecimal(plan.priceMicros).divide(BigDecimal(12_000_000), 2, RoundingMode.HALF_UP)
        return "Works out to ${formatMoney(monthly, plan.currencyCode, locale)} a month"
    }

    fun subLine(plan: Plan, locale: Locale = Locale.getDefault()): String = when (plan.kind) {
        PlanKind.ANNUAL -> perMonthLine(plan, locale) ?: "Billed once a year"
        PlanKind.MONTHLY -> "Cancel any month"
        PlanKind.FLIGHT_PASS -> "One trip. Never renews"
        else -> ""
    }

    fun periodLabel(plan: Plan): String = when (plan.kind) {
        PlanKind.ANNUAL -> "per year"
        PlanKind.MONTHLY -> "per month"
        PlanKind.FLIGHT_PASS -> "for 24 hours"
        else -> ""
    }

    fun name(plan: Plan): String = when (plan.kind) {
        PlanKind.ANNUAL -> "Annual"
        PlanKind.MONTHLY -> "Monthly"
        PlanKind.FLIGHT_PASS -> "Flight pass"
        else -> plan.id
    }

    /** Trial timeline for trial plans (rule 5); null for the flight pass or when no trial is offered. */
    fun timeline(plan: Plan): List<TimelineStep>? {
        if (plan.kind == PlanKind.FLIGHT_PASS || plan.trialDays <= 0) return null
        return listOf(
            TimelineStep("Today", "Everything unlocked"),
            TimelineStep("Day 5", "We send a reminder"),
            TimelineStep("Day 7", "${plan.priceFormatted} billed unless you cancel"),
        )
    }

    fun cta(plan: Plan): String = when {
        plan.kind == PlanKind.FLIGHT_PASS -> "Buy flight pass for ${plan.priceFormatted}"
        plan.trialDays > 0 -> "Start my free week"
        plan.kind == PlanKind.ANNUAL -> "Subscribe for ${plan.priceFormatted} a year"
        else -> "Subscribe for ${plan.priceFormatted} a month"
    }

    /** Context line under the headline naming what the user was trying to do. */
    fun contextLine(trigger: PaywallTrigger, subject: String? = null): String? = when (trigger) {
        PaywallTrigger.GO_LIVE -> subject?.let { "Hear $it as it happens, with every word" } ?: "Hear every airport as it happens, with every word"
        PaywallTrigger.FOLLOW_LIMIT -> subject?.let { "Follow $it all the way to the gate" } ?: "Follow any flight all the way to the gate"
        PaywallTrigger.FLIGHT_LOG -> "Read every call this flight made, on every channel"
        PaywallTrigger.DOWNLOAD -> "Download audio and captioned video to share"
        PaywallTrigger.REPLAY_QUOTA -> "You used today's 3 free replays"
        PaywallTrigger.TIER_WINDOW -> subject ?: "Annual members can rewind 30 days"
        PaywallTrigger.ALERTS -> "Get alerts for every airport and every event type"
        PaywallTrigger.LESSON -> "Unlock every Learn ATC lesson"
        PaywallTrigger.SETTINGS -> null
    }

    /**
     * When to fire the day-5 local reminder (rule 6): 48 h before billing. Uses the store's trial end when
     * known, else purchase time + trial length. Null for plans without a trial or when it is already past.
     */
    fun reminderAt(purchasedAt: Instant, trialDays: Int, trialEndsAt: Instant?, now: Instant = purchasedAt): Instant? {
        if (trialDays <= 0 && trialEndsAt == null) return null
        val end = trialEndsAt ?: purchasedAt.plus(trialDays.toLong(), ChronoUnit.DAYS)
        val at = end.minus(REMINDER_HOURS_BEFORE_BILLING, ChronoUnit.HOURS)
        return at.takeIf { it.isAfter(now) }
    }

    fun formatMoney(amount: BigDecimal, currencyCode: String, locale: Locale = Locale.getDefault()): String {
        val f = NumberFormat.getCurrencyInstance(locale)
        runCatching { f.currency = Currency.getInstance(currencyCode) }
        return f.format(amount)
    }
}
