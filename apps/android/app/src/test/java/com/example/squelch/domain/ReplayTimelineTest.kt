package com.example.squelch.domain

import com.example.squelch.core.net.PositionTrack
import com.google.common.truth.Truth.assertThat
import com.squelch.contracts.Position
import com.squelch.contracts.Transmission
import com.squelch.contracts.TransmissionTranscript
import org.junit.Test
import java.time.Instant

class ReplayTimelineTest {
    private val t0 = Instant.parse("2026-12-12T10:00:00Z")
    private fun tx(id: String, startS: Long, endS: Long, role: String) = Transmission(
        id = id, feedId = "f1", startTs = t0.plusSeconds(startS).toString(), endTs = t0.plusSeconds(endS).toString(),
        transcript = TransmissionTranscript(speakerRole = role),
    )
    private val caps = ReplayTimeline.capsules(listOf(tx("b", 20, 24, "pilot"), tx("a", 0, 3, "atc")))
    private val base = t0.toEpochMilli()

    @Test fun sortsAndFindsActive() {
        assertThat(caps.map { it.tx.id }).containsExactly("a", "b").inOrder()
        assertThat(ReplayTimeline.activeAt(caps, base + 1_000)?.tx?.id).isEqualTo("a")
        assertThat(ReplayTimeline.activeAt(caps, base + 10_000)).isNull()
    }

    @Test fun skipsLongSilence() {
        assertThat(ReplayTimeline.advance(caps, base + 4_000)).isEqualTo(base + 20_000 - ReplayTimeline.LEAD_IN_MS)
        assertThat(ReplayTimeline.advance(caps, base + 1_000)).isEqualTo(base + 1_000)
    }

    @Test fun aircraftAtPlayhead() {
        val track = PositionTrack("abc123", "UAL574", listOf(Position(t = t0.toString(), lat = 1.0, lon = 2.0), Position(t = t0.plusSeconds(10).toString(), lat = 1.1, lon = 2.1)))
        assertThat(ReplayTimeline.aircraftAt(listOf(track), base + 5_000).single().lat).isEqualTo(1.0)
        assertThat(ReplayTimeline.aircraftAt(listOf(track), base - 1)).isEmpty()
        assertThat(ReplayTimeline.trail(listOf(track), "abc123", base + 11_000)).hasSize(2)
    }
}
