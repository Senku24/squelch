package com.example.squelch.domain

import java.net.URI

/** Where a link should take the user. */
sealed interface DeepLink {
    data class Feed(val feedId: String) : DeepLink

    data class EventDetail(val eventId: String) : DeepLink

    data class ClipLink(val slug: String) : DeepLink

    data class FollowAircraft(val icao24: String) : DeepLink

    /** Airport by ICAO code: opens its busiest live channel, or the map-only player when it has no audio. */
    data class Airport(val icao: String) : DeepLink

    data object Paywall : DeepLink
}

/**
 * Parses `squelch://feed/{id}`, `squelch://event/{id}`, `squelch://clip/{slug}`, `squelch://airport/{ICAO}`,
 * `squelch://aircraft/{icao24}`, `squelch://paywall` and app links `https://<share host>/c/{slug}`, `/e/{id}`,
 * `/a/{ICAO}` (airport; apps/web-share serves assetlinks.json for /c/*, /e/*, /a/*).
 * Pure JVM (java.net.URI) so it is unit-testable.
 */
object DeepLinkParser {
    private val ICAO = Regex("^[0-9a-f]{6}$")
    private val AIRPORT = Regex("^[A-Z0-9]{3,4}$")
    private val SAFE = Regex("^[A-Za-z0-9_-]{1,64}$")

    fun parse(raw: String?, scheme: String, shareHost: String): DeepLink? {
        if (raw.isNullOrBlank()) return null
        val uri = runCatching { URI(raw) }.getOrNull() ?: return null
        val segments: List<String>
        when {
            uri.scheme.equals(scheme, ignoreCase = true) -> {
                // squelch://feed/abc → host "feed", path "/abc"
                segments = listOfNotNull(uri.host) + uri.path.orEmpty().split('/').filter { it.isNotEmpty() }
                return when (segments.firstOrNull()) {
                    "feed" -> segments.getOrNull(1)?.safe()?.let { DeepLink.Feed(it) }
                    "event" -> segments.getOrNull(1)?.safe()?.let { DeepLink.EventDetail(it) }
                    "clip" -> segments.getOrNull(1)?.safe()?.let { DeepLink.ClipLink(it) }
                    "aircraft" -> segments.getOrNull(1)?.lowercase()?.takeIf { ICAO.matches(it) }?.let { DeepLink.FollowAircraft(it) }
                    "airport" -> segments.getOrNull(1)?.airport()?.let { DeepLink.Airport(it) }
                    "paywall" -> DeepLink.Paywall
                    else -> null
                }
            }
            uri.scheme.equals("https", ignoreCase = true) && uri.host.equals(shareHost, ignoreCase = true) -> {
                segments = uri.path.orEmpty().split('/').filter { it.isNotEmpty() }
                return when (segments.firstOrNull()) {
                    "c" -> segments.getOrNull(1)?.safe()?.let { DeepLink.ClipLink(it) }
                    "e" -> segments.getOrNull(1)?.safe()?.let { DeepLink.EventDetail(it) }
                    "a" -> segments.getOrNull(1)?.airport()?.let { DeepLink.Airport(it) }
                    else -> null
                }
            }
            else -> return null
        }
    }

    private fun String.airport(): String? = uppercase().takeIf { AIRPORT.matches(it) }

    private fun String.safe(): String? = takeIf { SAFE.matches(it) }
}
