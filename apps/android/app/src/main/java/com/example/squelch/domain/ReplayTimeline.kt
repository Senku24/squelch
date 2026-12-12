package com.example.squelch.domain

import com.example.squelch.core.net.PositionTrack
import com.squelch.contracts.Transmission
import com.squelch.contracts.WsPositionAircraft

/** A transmission placed on the replay timeline (epoch ms). */
data class Capsule(val tx: Transmission, val startMs: Long, val endMs: Long, val role: SpeakerRole)

/** Pure timeline maths for Replay: capsules, what is talking at the playhead, aircraft at the playhead. */
object ReplayTimeline {
    /** Gaps longer than this are skipped while playing (jump to just before the next transmission). */
    const val SKIP_GAP_MS = 3_000L
    const val LEAD_IN_MS = 800L
    private const val DEFAULT_TX_MS = 4_000L

    fun capsules(txs: List<Transmission>): List<Capsule> = txs.mapNotNull { t ->
        val s = parseInstant(t.startTs)?.toEpochMilli() ?: return@mapNotNull null
        val e = parseInstant(t.endTs)?.toEpochMilli() ?: (s + (t.transcript?.words?.lastOrNull()?.t1Ms?.toLong() ?: DEFAULT_TX_MS))
        Capsule(t, s, maxOf(e, s + 300), speakerRoleOf(t.transcript?.speakerRole))
    }.sortedBy { it.startMs }

    fun activeAt(capsules: List<Capsule>, ms: Long): Capsule? = capsules.lastOrNull { ms >= it.startMs && ms < it.endMs }

    /** Where the playhead should go next while playing: same place, or the next capsule if in a long gap. */
    fun advance(capsules: List<Capsule>, ms: Long): Long {
        if (activeAt(capsules, ms) != null) return ms
        val next = capsules.firstOrNull { it.startMs > ms } ?: return ms
        return if (next.startMs - ms > SKIP_GAP_MS) next.startMs - LEAD_IN_MS else ms
    }

    /** Balloons visible at [ms]: talking now or ended less than [holdMs] ago; at most one ATC and one pilot. */
    fun visible(capsules: List<Capsule>, ms: Long, holdMs: Long = 3_000L): List<Capsule> {
        val recent = capsules.filter { ms >= it.startMs && ms < it.endMs + holdMs }
        val atc = recent.lastOrNull { it.role == SpeakerRole.ATC }
        val pilot = recent.lastOrNull { it.role != SpeakerRole.ATC }
        return listOfNotNull(atc, pilot).sortedBy { it.startMs }
    }

    /** Last fix at or before [ms] for each track (ignoring fixes older than [maxAgeMs]). */
    fun aircraftAt(tracks: List<PositionTrack>, ms: Long, maxAgeMs: Long = 60_000L): List<WsPositionAircraft> = tracks.mapNotNull { tr ->
        val p = tr.points.lastOrNull { (parseInstant(it.t)?.toEpochMilli() ?: Long.MAX_VALUE) <= ms } ?: return@mapNotNull null
        val t = parseInstant(p.t)?.toEpochMilli() ?: return@mapNotNull null
        if (ms - t > maxAgeMs) return@mapNotNull null
        val lat = p.lat ?: return@mapNotNull null
        val lon = p.lon ?: return@mapNotNull null
        WsPositionAircraft(icao24 = tr.icao24, callsign = tr.callsign, lat = lat, lon = lon, altFt = p.altFt, gsKt = p.gsKt, trackDeg = p.trackDeg, onGround = p.onGround ?: false, category = null, typeCode = null)
    }

    /** Trail of one aircraft up to [ms], as (lat, lon). */
    fun trail(tracks: List<PositionTrack>, icao24: String, ms: Long): List<Pair<Double, Double>> =
        tracks.firstOrNull { it.icao24 == icao24 }?.points.orEmpty()
            .filter { (parseInstant(it.t)?.toEpochMilli() ?: Long.MAX_VALUE) <= ms && it.lat != null && it.lon != null }
            .map { it.lat!! to it.lon!! }
}
