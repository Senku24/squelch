package com.example.squelch.domain

import com.squelch.contracts.WsPositionAircraft

/** An aircraft as drawn on the map at one frame. */
data class AircraftFrame(
    val icao24: String,
    val callsign: String?,
    val lat: Double,
    val lon: Double,
    val trackDeg: Double,
    val altFt: Int?,
    val gsKt: Double?,
    val onGround: Boolean,
    val category: String?,
    val typeCode: String?,
)

/**
 * Smooth 60 fps motion between 1 Hz fixes: each new fix becomes the target and the drawn position eases
 * from where it was drawn to the target over [durationMs], with shortest-arc heading smoothing. Aircraft
 * never jump unless a fix is more than [teleportDeg] away (then they cut, which is also correct for the
 * free tier's delayed snapshots arriving after a gap).
 */
class AircraftInterpolator(private val durationMs: Long = 1_000, private val teleportDeg: Double = 0.2, private val staleMs: Long = 30_000) {
    private data class Track(
        var fromLat: Double,
        var fromLon: Double,
        var fromTrack: Double,
        var to: WsPositionAircraft,
        var startedAtMs: Long,
        var lastSeenMs: Long,
    )

    private val tracks = HashMap<String, Track>()

    /** Feed a `positions` message. Aircraft missing from [aircraft] are kept until stale. */
    fun update(aircraft: List<WsPositionAircraft>, nowMs: Long, replaceAll: Boolean = true) {
        val seen = HashSet<String>()
        for (a in aircraft) {
            seen += a.icao24
            val t = tracks[a.icao24]
            if (t == null) {
                tracks[a.icao24] = Track(a.lat, a.lon, a.trackDeg ?: 0.0, a, nowMs - durationMs, nowMs)
                continue
            }
            val cur = frameOf(t, nowMs)
            val jump = kotlin.math.abs(a.lat - cur.lat) > teleportDeg || kotlin.math.abs(a.lon - cur.lon) > teleportDeg
            t.fromLat = if (jump) a.lat else cur.lat
            t.fromLon = if (jump) a.lon else cur.lon
            t.fromTrack = if (jump) (a.trackDeg ?: cur.trackDeg) else cur.trackDeg
            t.to = a
            t.startedAtMs = nowMs
            t.lastSeenMs = nowMs
        }
        // The server leaves out aircraft not heard for 30 s; a bbox message is a full snapshot.
        if (replaceAll) tracks.keys.retainAll(seen)
        tracks.entries.removeAll { nowMs - it.value.lastSeenMs > staleMs }
    }

    fun clear() = tracks.clear()

    fun frames(nowMs: Long): List<AircraftFrame> = tracks.values.map { frameOf(it, nowMs) }

    fun ids(): Set<String> = tracks.keys.toSet()

    private fun frameOf(t: Track, nowMs: Long): AircraftFrame {
        val f = ((nowMs - t.startedAtMs).toDouble() / durationMs).coerceIn(0.0, 1.0)
        val e = easeOut(f)
        val to = t.to
        return AircraftFrame(
            icao24 = to.icao24,
            callsign = to.callsign,
            lat = lerp(t.fromLat, to.lat, e),
            lon = lerp(t.fromLon, to.lon, e),
            trackDeg = lerpAngle(t.fromTrack, to.trackDeg ?: t.fromTrack, e),
            altFt = to.altFt,
            gsKt = to.gsKt,
            onGround = to.onGround,
            category = to.category,
            typeCode = to.typeCode,
        )
    }

    companion object {
        fun lerp(a: Double, b: Double, f: Double) = a + (b - a) * f

        /** Shortest-arc interpolation in degrees, result in [0, 360). */
        fun lerpAngle(a: Double, b: Double, f: Double): Double {
            var d = ((b - a) % 360 + 540) % 360 - 180
            if (d == -180.0) d = 180.0
            return ((a + d * f) % 360 + 360) % 360
        }

        private fun easeOut(f: Double) = 1 - (1 - f) * (1 - f)
    }
}
