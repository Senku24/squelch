package com.example.squelch.ui.screens.common

import android.annotation.SuppressLint
import android.content.Context
import com.google.android.gms.location.LocationServices
import com.google.android.gms.location.Priority
import com.squelch.contracts.Feed
import com.squelch.contracts.Market
import kotlinx.coroutines.tasks.await
import kotlinx.coroutines.withTimeoutOrNull

/** A known airport with coordinates (for edition homes, map-only players and the tower anchor). */
data class KnownAirport(val icao: String, val code: String, val name: String, val city: String, val lat: Double, val lon: Double, val market: Market)

/**
 * Edition airports for UK and India (map only, no audio: docs/MARKETS_AND_LEGAL.md) and the North American
 * "on air" row. Aircraft counts come from the API; this is only the static list and coordinates.
 */
object KnownAirports {
    val UK = listOf(
        KnownAirport("EGLL", "LHR", "Heathrow", "London", 51.4700, -0.4543, Market.UK),
        KnownAirport("EGKK", "LGW", "Gatwick", "London", 51.1537, -0.1821, Market.UK),
        KnownAirport("EGCC", "MAN", "Manchester", "Manchester", 53.3537, -2.2750, Market.UK),
        KnownAirport("EGPH", "EDI", "Edinburgh", "Edinburgh", 55.9500, -3.3725, Market.UK),
        KnownAirport("EGBB", "BHX", "Birmingham", "Birmingham", 52.4539, -1.7480, Market.UK),
    )
    val IN = listOf(
        KnownAirport("VABB", "BOM", "Chhatrapati Shivaji Maharaj", "Mumbai", 19.0896, 72.8656, Market.IN),
        KnownAirport("VIDP", "DEL", "Indira Gandhi", "Delhi", 28.5562, 77.1000, Market.IN),
        KnownAirport("VOBL", "BLR", "Kempegowda", "Bengaluru", 13.1986, 77.7066, Market.IN),
        KnownAirport("VOMM", "MAA", "Chennai", "Chennai", 12.9941, 80.1709, Market.IN),
        KnownAirport("VECC", "CCU", "Netaji Subhas Chandra Bose", "Kolkata", 22.6547, 88.4467, Market.IN),
    )
    val NORTH_AMERICA_ON_AIR = listOf(
        KnownAirport("KJFK", "JFK", "John F. Kennedy", "New York", 40.6413, -73.7781, Market.US),
        KnownAirport("CYYZ", "YYZ", "Pearson", "Toronto", 43.6777, -79.6248, Market.CA),
        KnownAirport("KSFO", "SFO", "San Francisco Intl", "San Francisco", 37.6213, -122.3790, Market.US),
        KnownAirport("KORD", "ORD", "O'Hare", "Chicago", 41.9742, -87.9073, Market.US),
        KnownAirport("KATL", "ATL", "Hartsfield-Jackson", "Atlanta", 33.6407, -84.4277, Market.US),
        KnownAirport("KDFW", "DFW", "Dallas/Fort Worth", "Dallas", 32.8998, -97.0403, Market.US),
    )

    fun forEdition(m: Market): List<KnownAirport> = when (m) {
        Market.UK -> UK
        Market.IN -> IN
        else -> NORTH_AMERICA_ON_AIR
    }

    fun byIcao(icao: String?): KnownAirport? = (UK + IN + NORTH_AMERICA_ON_AIR).firstOrNull { it.icao.equals(icao, true) }

    /** Display code: IATA when known, else ICAO without the US "K". */
    fun code(icao: String?): String = byIcao(icao)?.code ?: icao?.let { if (it.length == 4 && it.startsWith("K")) it.drop(1) else it }.orEmpty()

    fun city(icao: String?): String = byIcao(icao)?.city.orEmpty()

    /** [w, s, e, n] around a point, within the 5° WebSocket limit. */
    fun bbox(lat: Double, lon: Double, halfDeg: Double = 0.6): List<Double> = listOf(lon - halfDeg, lat - halfDeg, lon + halfDeg, lat + halfDeg)
}

/** Groups feeds by airport for cards: one entry per airport with the busiest feed first. */
fun feedsByAirport(feeds: List<Feed>): List<Pair<String, List<Feed>>> =
    feeds.groupBy { it.airportIcao ?: it.facility?.ident ?: it.label }
        .map { (k, v) -> k to v.sortedByDescending { it.listeners ?: 0 } }
        .sortedBy { (_, v) -> v.first().distanceKm ?: Double.MAX_VALUE }

/** Coarse location for "airports near you"; null when denied, unavailable or slow. Never blocks the UI. */
@SuppressLint("MissingPermission")
suspend fun currentCoarseLocation(context: Context): Pair<Double, Double>? = runCatching {
    withTimeoutOrNull(5_000) {
        val client = LocationServices.getFusedLocationProviderClient(context)
        val loc = client.getCurrentLocation(Priority.PRIORITY_BALANCED_POWER_ACCURACY, null).await() ?: client.lastLocation.await()
        loc?.let { it.latitude to it.longitude }
    }
}.getOrNull()
