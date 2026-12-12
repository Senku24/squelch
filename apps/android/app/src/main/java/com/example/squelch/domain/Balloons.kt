package com.example.squelch.domain

import com.squelch.contracts.WordTiming
import com.squelch.contracts.WsCaption
import com.squelch.contracts.WsHighlight
import java.time.Instant

enum class SpeakerRole { ATC, PILOT, UNKNOWN }

fun speakerRoleOf(raw: String?): SpeakerRole = when (raw) {
    "atc" -> SpeakerRole.ATC
    "pilot" -> SpeakerRole.PILOT
    else -> SpeakerRole.UNKNOWN
}

/** Where a balloon's tail points. */
sealed interface BalloonAnchor {
    data object Tower : BalloonAnchor

    data class Aircraft(val icao24: String) : BalloonAnchor

    /** No sure attribution: float at the bottom of the map area without a tail. */
    data object Floating : BalloonAnchor
}

/** One transmission shown as a balloon. [words] null means "· · ·" (free tier or no transcript yet). */
data class Balloon(
    val transmissionId: String,
    val feedId: String,
    val role: SpeakerRole,
    val speakerLabel: String,
    val startTs: Instant?,
    val words: List<WordTiming>?,
    val final: Boolean,
    val anchor: BalloonAnchor,
    val emergency: Boolean = false,
    val receivedAtMs: Long,
)

/**
 * "Never show a wrong highlight" (CLAUDE.md, BUSINESS_LOGIC §1). The client never infers an aircraft
 * from caption text or speaker labels: only a server `highlight` with a non-null icao24 may anchor a
 * balloon or draw a halo, and only if that aircraft is actually on the map.
 */
object HighlightRules {
    /** Aircraft to draw halo rings on, or null. */
    fun haloTarget(h: WsHighlight?, aircraftOnMap: Set<String>): String? {
        if (h == null || h.state == "ended") return null
        val icao = h.icao24 ?: return null
        return icao.takeIf { it in aircraftOnMap }
    }

    /**
     * Balloon anchor. ATC speech anchors to the tower. Pilot or unknown speech anchors to the aircraft only
     * if the matching highlight (same transmission) named one that is on the map; otherwise it floats.
     */
    fun anchor(role: SpeakerRole, transmissionId: String, highlight: WsHighlight?, aircraftOnMap: Set<String>): BalloonAnchor {
        if (role == SpeakerRole.ATC) return BalloonAnchor.Tower
        val h = highlight?.takeIf { it.transmissionId == transmissionId } ?: return BalloonAnchor.Floating
        val icao = h.icao24 ?: return BalloonAnchor.Floating
        return if (icao in aircraftOnMap) BalloonAnchor.Aircraft(icao) else BalloonAnchor.Floating
    }

    /**
     * Free tier has no `caption` messages: a highlight alone opens a dots balloon. `addressed` means the
     * controller is speaking to the aircraft (ATC balloon at the tower), `transmitting` means the aircraft speaks.
     */
    fun roleFromHighlight(h: WsHighlight): SpeakerRole = when (h.state) {
        "addressed" -> SpeakerRole.ATC
        "transmitting" -> if (h.icao24 != null) SpeakerRole.PILOT else SpeakerRole.UNKNOWN
        else -> SpeakerRole.UNKNOWN
    }
}

/** Builds and updates the at-most-two visible balloons (one ATC, one pilot) for a feed. */
object BalloonReducer {
    fun fromCaption(c: WsCaption, highlight: WsHighlight?, aircraftOnMap: Set<String>, showText: Boolean, nowMs: Long): Balloon {
        val role = speakerRoleOf(c.speakerRole)
        return Balloon(
            transmissionId = c.transmissionId,
            feedId = c.feedId,
            role = role,
            speakerLabel = c.speakerLabel ?: if (role == SpeakerRole.ATC) "ATC" else "Pilot",
            startTs = parseInstant(c.startTs),
            words = if (showText) c.words else null,
            final = c.final,
            anchor = HighlightRules.anchor(role, c.transmissionId, highlight, aircraftOnMap),
            emergency = c.words.any { it.w.equals("mayday", true) || it.w.equals("pan-pan", true) },
            receivedAtMs = nowMs,
        )
    }

    fun fromHighlight(h: WsHighlight, label: String, aircraftOnMap: Set<String>, nowMs: Long): Balloon {
        val role = HighlightRules.roleFromHighlight(h)
        return Balloon(
            transmissionId = h.transmissionId,
            feedId = h.feedId,
            role = role,
            speakerLabel = label,
            startTs = null,
            words = null,
            final = false,
            anchor = HighlightRules.anchor(role, h.transmissionId, h, aircraftOnMap),
            receivedAtMs = nowMs,
        )
    }

    /** Max one ATC + one pilot balloon. A new balloon replaces the previous one of the same side. */
    fun merge(current: List<Balloon>, incoming: Balloon): List<Balloon> {
        val same = current.firstOrNull { it.transmissionId == incoming.transmissionId }
        val next = if (same != null) {
            // Keep the original anchor/role unless the update is more certain (a later highlight).
            incoming.copy(
                receivedAtMs = same.receivedAtMs,
                anchor = if (incoming.anchor is BalloonAnchor.Floating) same.anchor else incoming.anchor,
                words = incoming.words ?: same.words,
            )
        } else {
            incoming
        }
        val side = next.role == SpeakerRole.ATC
        return current.filter { it.transmissionId != next.transmissionId && (it.role == SpeakerRole.ATC) != side } + next
    }

    /** Re-anchor balloons after a highlight arrives (it can come after the caption). */
    fun applyHighlight(current: List<Balloon>, h: WsHighlight, aircraftOnMap: Set<String>): List<Balloon> = current.map { b ->
        if (b.transmissionId != h.transmissionId) b else b.copy(anchor = HighlightRules.anchor(b.role, b.transmissionId, h, aircraftOnMap))
    }
}

/**
 * Word-by-word reveal: a word shows once the audio playhead reaches `start_ts + t0_ms`. The playhead is
 * the wall clock of the sample being heard (stream program date time). Without it, reveal paces from the
 * moment the caption arrived plus [fallbackLagMs].
 */
object CaptionTimeline {
    fun visibleWordCount(
        words: List<WordTiming>,
        startTs: Instant?,
        playheadWallMs: Long?,
        receivedAtMs: Long,
        nowMs: Long,
        reducedMotion: Boolean,
        fallbackLagMs: Long = 0,
    ): Int {
        if (reducedMotion || words.isEmpty()) return words.size
        val elapsed = if (playheadWallMs != null && startTs != null) {
            playheadWallMs - startTs.toEpochMilli()
        } else {
            nowMs - receivedAtMs - fallbackLagMs
        }
        if (elapsed < 0) return 0
        return words.count { it.t0Ms <= elapsed }
    }
}

fun parseInstant(s: String?): Instant? = s?.let { runCatching { Instant.parse(it) }.getOrNull() }
