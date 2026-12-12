package com.example.squelch.domain

import com.google.common.truth.Truth.assertThat
import com.squelch.contracts.Market
import com.squelch.contracts.Tier
import com.squelch.contracts.WsPositionAircraft
import org.junit.Test
import java.time.Duration
import java.time.Instant

class PaywallRulesTest {
    private val annual = Plan("a", PlanKind.ANNUAL, "$49.99", 49_990_000, "USD", trialDays = 7)
    private val monthly = Plan("m", PlanKind.MONTHLY, "$7.99", 7_990_000, "USD")
    private val pass = Plan("p", PlanKind.FLIGHT_PASS, "$1.99", 1_990_000, "USD")
    private val weekly = Plan("w", PlanKind.WEEKLY, "$2.99", 2_990_000, "USD")

    @Test fun neverOffersWeeklyAndOrdersPlans() {
        assertThat(PaywallRules.visiblePlans(listOf(weekly, pass, monthly, annual)).map { it.kind })
            .containsExactly(PlanKind.ANNUAL, PlanKind.MONTHLY, PlanKind.FLIGHT_PASS).inOrder()
    }

    @Test fun annualPreselected() = assertThat(PaywallRules.preselected(listOf(monthly, annual))).isEqualTo(annual)

    @Test fun trialTimelineShowsPriceOnDay7() {
        val t = PaywallRules.timeline(annual)!!
        assertThat(t.map { it.label }).containsExactly("Today", "Day 5", "Day 7").inOrder()
        assertThat(t.last().text).contains("$49.99")
        assertThat(PaywallRules.timeline(pass)).isNull()
        assertThat(PaywallRules.cta(annual)).isEqualTo("Start my free week")
        assertThat(PaywallRules.cta(pass)).contains("$1.99")
    }

    @Test fun reminderIs48hBeforeBilling() {
        val now = Instant.parse("2026-12-12T10:00:00Z")
        assertThat(PaywallRules.reminderAt(now, 7, null)).isEqualTo(now.plus(Duration.ofDays(5)))
        assertThat(PaywallRules.reminderAt(now, 0, null)).isNull()
    }
}

class TierRulesTest {
    @Test fun freeIsDelayedExceptHome() {
        val a = Access(Tier.FREE, homeFeedId = "home")
        assertThat(a.isRealtime("home")).isTrue()
        assertThat(a.isRealtime("other")).isFalse()
        assertThat(a.delaySeconds("other")).isEqualTo(60)
        assertThat(a.showsCaptionText()).isFalse()
        assertThat(a.followLimitReached(119)).isFalse()
        assertThat(a.followLimitReached(120)).isTrue()
    }

    @Test fun premiumUnlocksEverything() {
        val a = Access(Tier.PREMIUM)
        assertThat(a.isRealtime("any")).isTrue()
        assertThat(a.followLimitReached(10_000)).isFalse()
        assertThat(a.canOpenLesson(false, 9)).isTrue()
    }

    @Test fun ukAndIndiaHaveNoLocalAudio() {
        assertThat(Access(Tier.FREE, edition = Market.UK).localAudioEdition).isFalse()
        assertThat(Access(Tier.FREE, edition = Market.IN).localAudioEdition).isFalse()
        assertThat(Access(Tier.FREE, edition = Market.CA).localAudioEdition).isTrue()
    }
}

class FollowRulesTest {
    @Test fun neverSwitchesMidTransmission() {
        assertThat(FollowRules.switchDelayMs(talking = true, lastEndedAtMs = 0, nowMs = 0)).isNull()
        assertThat(FollowRules.switchDelayMs(false, lastEndedAtMs = 1_000, nowMs = 1_500)).isEqualTo(1_500)
        assertThat(FollowRules.switchDelayMs(false, lastEndedAtMs = 1_000, nowMs = 5_000)).isEqualTo(0)
        assertThat(FollowRules.switchDelayMs(false, 0, 5_000)).isEqualTo(0)
    }

    @Test fun gapCaption() {
        val (label, text) = FollowRules.stateCaption("gap", "UAL 574", "Oakland Center", 330, null)!!
        assertThat(label).isEqualTo("No coverage on this leg.")
        assertThat(text).isEqualTo("We'll pick it up at Oakland Center in about 6 min.")
        assertThat(FollowRules.stateCaption("tuned", "UAL 574", null, null, null)).isNull()
    }
}

class AircraftInterpolatorTest {
    private fun ac(lat: Double, lon: Double, id: String = "abc123") = WsPositionAircraft(icao24 = id, lat = lat, lon = lon, trackDeg = 90.0, onGround = false)

    @Test fun easesBetweenFixes() {
        val i = AircraftInterpolator(durationMs = 1_000)
        i.update(listOf(ac(37.0, -122.0)), 0)
        i.update(listOf(ac(37.01, -122.0)), 1_000)
        val mid = i.frames(1_500).single().lat
        assertThat(mid).isGreaterThan(37.0)
        assertThat(mid).isLessThan(37.01)
        assertThat(i.frames(2_000).single().lat).isWithin(1e-9).of(37.01)
    }

    @Test fun teleportsOnBigJumpAndDropsMissing() {
        val i = AircraftInterpolator()
        i.update(listOf(ac(37.0, -122.0), ac(38.0, -121.0, "def456")), 0)
        i.update(listOf(ac(40.0, -122.0)), 1_000)
        assertThat(i.frames(1_001).single().lat).isWithin(1e-9).of(40.0)
        assertThat(i.ids()).containsExactly("abc123")
    }

    @Test fun shortestArcHeading() {
        assertThat(AircraftInterpolator.lerpAngle(350.0, 10.0, 0.5).let { (it + 360) % 360 }).isWithin(1e-6).of(0.0)
    }
}
