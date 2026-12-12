package com.example.squelch.domain

import com.google.common.truth.Truth.assertThat
import com.squelch.contracts.WordTiming
import com.squelch.contracts.WsCaption
import com.squelch.contracts.WsHighlight
import org.junit.Test
import java.time.Instant

class HighlightRulesTest {
    private fun h(icao: String?, state: String = "transmitting", tx: String = "t1") = WsHighlight(transmissionId = tx, feedId = "f1", icao24 = icao, score = 0.9, state = state)

    @Test fun haloOnlyForServerAttributedAircraftOnMap() {
        assertThat(HighlightRules.haloTarget(h("abc123"), setOf("abc123"))).isEqualTo("abc123")
        assertThat(HighlightRules.haloTarget(h("abc123"), setOf("def456"))).isNull()
        assertThat(HighlightRules.haloTarget(h(null), setOf("abc123"))).isNull()
        assertThat(HighlightRules.haloTarget(h("abc123", state = "ended"), setOf("abc123"))).isNull()
        assertThat(HighlightRules.haloTarget(null, setOf("abc123"))).isNull()
    }

    @Test fun anchorNeverGuesses() {
        assertThat(HighlightRules.anchor(SpeakerRole.ATC, "t1", null, emptySet())).isEqualTo(BalloonAnchor.Tower)
        assertThat(HighlightRules.anchor(SpeakerRole.PILOT, "t1", null, setOf("abc123"))).isEqualTo(BalloonAnchor.Floating)
        // Highlight for a different transmission must not anchor this one.
        assertThat(HighlightRules.anchor(SpeakerRole.PILOT, "t1", h("abc123", tx = "t2"), setOf("abc123"))).isEqualTo(BalloonAnchor.Floating)
        assertThat(HighlightRules.anchor(SpeakerRole.PILOT, "t1", h("abc123"), setOf("abc123"))).isEqualTo(BalloonAnchor.Aircraft("abc123"))
    }
}

class BalloonReducerTest {
    private fun caption(tx: String, role: String, final: Boolean = false) = WsCaption(
        transmissionId = tx, feedId = "f1", startTs = "2026-12-12T10:00:00Z",
        words = listOf(WordTiming("cleared", 0, 300), WordTiming("mayday", 300, 600)), final = final, speakerRole = role,
    )

    @Test fun freeTierHasNoWords() {
        val b = BalloonReducer.fromCaption(caption("t1", "pilot"), null, emptySet(), showText = false, nowMs = 0)
        assertThat(b.words).isNull()
        assertThat(b.emergency).isTrue()
    }

    @Test fun atMostOneAtcAndOnePilot() {
        var list = emptyList<Balloon>()
        list = BalloonReducer.merge(list, BalloonReducer.fromCaption(caption("t1", "atc"), null, emptySet(), true, 0))
        list = BalloonReducer.merge(list, BalloonReducer.fromCaption(caption("t2", "pilot"), null, emptySet(), true, 0))
        list = BalloonReducer.merge(list, BalloonReducer.fromCaption(caption("t3", "atc"), null, emptySet(), true, 0))
        assertThat(list.map { it.transmissionId }).containsExactly("t2", "t3")
    }

    @Test fun lateHighlightReanchors() {
        val b = BalloonReducer.fromCaption(caption("t1", "pilot"), null, setOf("abc123"), true, 0)
        assertThat(b.anchor).isEqualTo(BalloonAnchor.Floating)
        val h = WsHighlight(transmissionId = "t1", feedId = "f1", icao24 = "abc123", score = 0.9, state = "transmitting")
        assertThat(BalloonReducer.applyHighlight(listOf(b), h, setOf("abc123")).single().anchor).isEqualTo(BalloonAnchor.Aircraft("abc123"))
    }
}

class CaptionTimelineTest {
    private val words = listOf(WordTiming("a", 0, 100), WordTiming("b", 500, 600), WordTiming("c", 1000, 1100))
    private val start = Instant.parse("2026-12-12T10:00:00Z")

    @Test fun followsPlayhead() {
        val t0 = start.toEpochMilli()
        assertThat(CaptionTimeline.visibleWordCount(words, start, t0 - 10, 0, 0, false)).isEqualTo(0)
        assertThat(CaptionTimeline.visibleWordCount(words, start, t0 + 600, 0, 0, false)).isEqualTo(2)
    }

    @Test fun reducedMotionShowsAll() {
        assertThat(CaptionTimeline.visibleWordCount(words, start, null, 0, 0, true)).isEqualTo(3)
    }

    @Test fun fallbackUsesArrivalPlusLag() {
        assertThat(CaptionTimeline.visibleWordCount(words, null, null, receivedAtMs = 1_000, nowMs = 61_600, reducedMotion = false, fallbackLagMs = 60_000)).isEqualTo(2)
    }
}
