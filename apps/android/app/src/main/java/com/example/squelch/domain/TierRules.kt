package com.example.squelch.domain

import com.squelch.contracts.Market
import com.squelch.contracts.Tier

/** Paywall entry points (docs/SCREENS.md §6). Each maps to a context line under the headline. */
enum class PaywallTrigger { GO_LIVE, FOLLOW_LIMIT, FLIGHT_LOG, DOWNLOAD, REPLAY_QUOTA, TIER_WINDOW, ALERTS, LESSON, SETTINGS }

/**
 * What the current user may do (docs/BUSINESS_LOGIC.md §5). The server enforces every rule; the client
 * uses these to decide what to show and when to open the paywall before a request is refused.
 */
data class Access(
    val tier: Tier,
    val product: String? = null,
    val homeFeedId: String? = null,
    val edition: Market = Market.US,
    val followFreeSeconds: Int = 120,
    val freeDelaySeconds: Int = 60,
) {
    val isPremium: Boolean get() = tier == Tier.PREMIUM

    /** UK and India editions never have local audio; they may still play US and live Canadian feeds. */
    val localAudioEdition: Boolean get() = edition == Market.US || edition == Market.CA

    fun isRealtime(feedId: String?): Boolean = isPremium || (feedId != null && feedId == homeFeedId)

    /** Live balloon text: premium only. Free users (home airport included, OPEN_QUESTIONS #3/#4) see "· · ·". */
    fun showsCaptionText(): Boolean = isPremium

    fun delaySeconds(feedId: String?): Int = if (isRealtime(feedId)) 0 else freeDelaySeconds

    fun canDownloadClips(): Boolean = isPremium

    fun canOpenFlightLog(): Boolean = isPremium

    /** Free follow shows the paywall after [followFreeSeconds]; premium never. */
    fun followLimitReached(followedForSeconds: Long): Boolean = !isPremium && followedForSeconds >= followFreeSeconds

    /** How far back replay may go, in hours. */
    fun replayWindowHours(): Int = when {
        !isPremium -> 24
        product == "annual" || product == "student_annual" -> 30 * 24
        else -> 24
    }

    /** Free users: first 2 lessons per track. */
    fun canOpenLesson(free: Boolean?, ordinal: Int?): Boolean = isPremium || free == true || (ordinal ?: Int.MAX_VALUE) <= 2

    /** Free alerts: one airport, high severity only. */
    fun maxAlertAirports(): Int = if (isPremium) Int.MAX_VALUE else 1

    fun allowedSeverities(): List<String> = if (isPremium) listOf("low", "medium", "high") else listOf("high")
}
