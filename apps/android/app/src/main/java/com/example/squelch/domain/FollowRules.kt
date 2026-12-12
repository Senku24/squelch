package com.example.squelch.domain

/** Client side of AutoSwitch (BUSINESS_LOGIC §2.3). The server decides where; the client decides when. */
object FollowRules {
    /** Never switch mid-transmission: wait until this long after the current feed's transmission ended. */
    const val QUIET_AFTER_MS = 2_000L

    /**
     * Milliseconds to wait before switching to a new feed. [talking] is true while a highlight on the
     * current feed is `transmitting`/`addressed`; [lastEndedAtMs] is when the last one ended (0 = never).
     * Returns null while someone is still talking (re-check when the highlight ends).
     */
    fun switchDelayMs(talking: Boolean, lastEndedAtMs: Long, nowMs: Long): Long? {
        if (talking) return null
        if (lastEndedAtMs <= 0) return 0
        return (lastEndedAtMs + QUIET_AFTER_MS - nowMs).coerceAtLeast(0)
    }

    /** Copy for the follow state caption box. Null for the normal tuned state. */
    fun stateCaption(state: String, callsign: String, toLabel: String?, etaSeconds: Int?, lastSeen: String?): Pair<String, String>? = when (state) {
        "gap" -> "No coverage on this leg." to buildString {
            append("We'll pick it up")
            if (!toLabel.isNullOrBlank()) append(" at $toLabel")
            if (etaSeconds != null && etaSeconds > 0) append(" in about ${(etaSeconds + 59) / 60} min")
            append(".")
        }
        "landed" -> "Landed." to "$callsign is on the ground. Keep following on Ground?"
        "lost" -> "Lost signal." to (lastSeen?.let { "Last seen $it." } ?: "We'll show it again when a receiver hears it.")
        else -> null
    }

    /** "Meanwhile… NorCal Approach handed UAL 574 to SFO Tower 120.5. We switched with it." */
    fun handoffCaption(fromLabel: String?, toLabel: String?, callsign: String): String? {
        if (toLabel.isNullOrBlank()) return null
        val from = fromLabel?.takeIf { it.isNotBlank() } ?: "ATC"
        return "$from handed $callsign to $toLabel. We switched with it."
    }
}
