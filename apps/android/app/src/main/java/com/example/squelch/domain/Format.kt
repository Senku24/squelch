package com.example.squelch.domain

import java.text.NumberFormat
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

/** Display formatting shared by screens (plain, factual copy; tabular numerals are set by the type styles). */
object Format {
    fun count(n: Int?, locale: Locale = Locale.getDefault()): String = NumberFormat.getIntegerInstance(locale).format(n ?: 0)

    /** "120.500" → "120.5"; "119.100" → "119.1"; keeps at least one decimal. */
    fun frequency(mhz: String): String {
        val trimmed = mhz.trim().trimEnd('0')
        return if (trimmed.endsWith('.')) trimmed + "0" else trimmed
    }

    fun age(from: Instant?, now: Instant = Instant.now()): String {
        if (from == null) return ""
        val d = Duration.between(from, now)
        return when {
            d.isNegative || d.seconds < 60 -> "just now"
            d.toMinutes() < 60 -> "${d.toMinutes()} min ago"
            d.toHours() < 24 -> "${d.toHours()} h ago"
            else -> "${d.toDays()} d ago"
        }
    }

    fun shortAge(from: Instant?, now: Instant = Instant.now()): String {
        if (from == null) return ""
        val d = Duration.between(from, now)
        return when {
            d.toMinutes() < 60 -> "${d.toMinutes().coerceAtLeast(1)} min"
            d.toHours() < 24 -> "${d.toHours()} h"
            else -> "${d.toDays()} d"
        }
    }

    fun altitude(ft: Int?, locale: Locale = Locale.getDefault()): String = ft?.let { "${count(it, locale)} ft" } ?: "—"

    fun speed(kt: Double?): String = kt?.let { "${it.toInt()} kt" } ?: "—"

    fun clock(t: Instant?, zone: ZoneId = ZoneId.systemDefault()): String =
        t?.let { DateTimeFormatter.ofPattern("H:mm:ss").withZone(zone).format(it) } ?: "--:--"

    fun clockShort(t: Instant?, zone: ZoneId = ZoneId.systemDefault()): String =
        t?.let { DateTimeFormatter.ofPattern("H:mm").withZone(zone).format(it) } ?: "--:--"

    /** "UAL574" → "UAL 574" for display. */
    fun callsign(cs: String?): String {
        val s = cs?.trim().orEmpty()
        val m = Regex("^([A-Z]{3})(\\d.*)$").find(s) ?: return s
        return "${m.groupValues[1]} ${m.groupValues[2]}"
    }

    fun eventTypeLabel(type: String?): String = when (type) {
        "emergency" -> "Emergency"
        "hijack" -> "Squawk 7500"
        "radio_failure" -> "Radio failure"
        "go_around" -> "Go-around"
        "bird_strike" -> "Bird strike"
        "runway_incursion" -> "Runway incursion"
        "medical" -> "Medical"
        "diversion" -> "Diversion"
        "tfr" -> "TFR"
        "laser" -> "Laser"
        "banter" -> "Banter"
        else -> "Event"
    }
}
