package com.example.squelch.ui.screens.player

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.example.squelch.core.net.ApiException
import com.example.squelch.core.ws.RealtimeClient
import com.example.squelch.core.ws.WsSub
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.AircraftInterpolator
import com.example.squelch.domain.Balloon
import com.example.squelch.domain.BalloonReducer
import com.example.squelch.domain.Format
import com.example.squelch.domain.HighlightRules
import com.example.squelch.domain.parseInstant
import com.example.squelch.ui.screens.common.KnownAirports
import com.squelch.contracts.Feed
import com.squelch.contracts.WsCaption
import com.squelch.contracts.WsFeedStatus
import com.squelch.contracts.WsHighlight
import com.squelch.contracts.WsPositions
import com.squelch.contracts.WsServerMessage
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.time.Instant

data class PlayerState(
    val loading: Boolean = true,
    val feed: Feed? = null,
    val channels: List<Feed> = emptyList(),
    val airportIcao: String? = null,
    val airportName: String = "",
    val lat: Double? = null,
    val lon: Double? = null,
    val mapOnly: Boolean = false,
    val feedState: String = "live",
    val lastHeardAt: Instant? = null,
    val listeners: Int = 0,
    val balloons: List<Balloon> = emptyList(),
    val highlight: WsHighlight? = null,
    val error: String? = null,
    val userPannedAtMs: Long = 0,
    val positionsAtMs: Long = 0,
)

/**
 * Live player: channel, balloons and highlight. Audio is started through [AudioController] and never waits
 * for anything here; captions, highlights and positions may arrive late or not at all.
 */
class PlayerViewModel(
    private val c: AppContainer,
    private val requestedFeedId: String,
    private val requestedMapOnly: Boolean,
    private val requestedAirport: String?,
) : ViewModel() {
    val interpolator = AircraftInterpolator()
    private val realtime: RealtimeClient = c.realtime
    private val _state = MutableStateFlow(PlayerState(mapOnly = requestedMapOnly, airportIcao = requestedAirport))
    val state: StateFlow<PlayerState> = _state.asStateFlow()
    private var feedHandle: RealtimeClient.Handle? = null
    private var bboxHandle: RealtimeClient.Handle? = null

    init {
        viewModelScope.launch { realtime.messages.collect(::onMessage) }
        viewModelScope.launch { load() }
        // Drop balloons that ended long ago (no next transmission to replace them).
        viewModelScope.launch {
            while (isActive) {
                delay(2_000)
                val now = System.currentTimeMillis()
                _state.update { s -> s.copy(balloons = s.balloons.filter { now - it.receivedAtMs < BALLOON_TTL_MS }) }
            }
        }
    }

    private suspend fun load() {
        try {
            var feed: Feed? = null
            var airport = requestedAirport
            if (requestedFeedId.isNotBlank()) {
                feed = c.api.feed(requestedFeedId)
                airport = feed.airportIcao ?: airport
            } else if (!requestedMapOnly && airport != null) {
                feed = runCatching { c.api.feeds(airport = airport, limit = 20) }.getOrNull()?.maxByOrNull { it.listeners ?: 0 }
            }
            val channels = airport?.let { runCatching { c.api.feeds(airport = it, limit = 20) }.getOrNull() }.orEmpty()
                .ifEmpty { listOfNotNull(feed) }
            val known = KnownAirports.byIcao(airport)
            val remote = if (known == null && airport != null) runCatching { c.api.search(airport, "airports").airports.firstOrNull() }.getOrNull() else null
            val lat = known?.lat ?: remote?.lat
            val lon = known?.lon ?: remote?.lon
            _state.update {
                it.copy(
                    loading = false,
                    feed = feed,
                    channels = channels.sortedBy { f -> KIND_ORDER.indexOf(f.kind).let { i -> if (i < 0) 99 else i } },
                    airportIcao = airport,
                    airportName = listOf(KnownAirports.code(airport), known?.name ?: remote?.name ?: feed?.facility?.name.orEmpty()).joinToString(" ").trim(),
                    lat = lat,
                    lon = lon,
                    mapOnly = feed == null,
                    feedState = feed?.status ?: "live",
                    listeners = feed?.listeners ?: 0,
                )
            }
            if (lat != null && lon != null) bboxHandle = realtime.acquire(WsSub.Bbox(KnownAirports.bbox(lat, lon)))
            feed?.let { startFeed(it) }
        } catch (e: ApiException) {
            _state.update {
                it.copy(
                    loading = false,
                    error = when (e.code) {
                        "feed_disabled" -> "This channel is switched off."
                        "not_found" -> "This channel isn't available."
                        else -> if (e.status == 0) "You're offline. Check your connection." else "Couldn't open this channel."
                    },
                )
            }
        }
    }

    private suspend fun startFeed(feed: Feed) {
        feedHandle?.close()
        feedHandle = realtime.acquire(WsSub.Feed(feed.id))
        if (c.audio.state.value?.feed?.id == feed.id) return
        try {
            c.audio.play(feed)
            _state.update { it.copy(error = null) }
        } catch (e: ApiException) {
            _state.update {
                it.copy(
                    feedState = if (e.code == "feed_offline") "offline" else it.feedState,
                    error = when (e.code) {
                        "feed_offline" -> null // shown as OFF AIR in the sheet
                        "feed_disabled" -> "This channel is switched off."
                        else -> if (e.status == 0) "You're offline. Audio comes back when you reconnect." else "Couldn't start audio."
                    },
                )
            }
        }
    }

    fun selectChannel(feed: Feed) {
        if (feed.id == state.value.feed?.id) return
        _state.update { it.copy(feed = feed, balloons = emptyList(), highlight = null, feedState = feed.status, listeners = feed.listeners ?: 0, lastHeardAt = null) }
        viewModelScope.launch { startFeed(feed) }
    }

    fun retry() = viewModelScope.launch {
        _state.update { it.copy(error = null) }
        state.value.feed?.let { startFeed(it) } ?: load()
    }

    fun onUserGesture() = _state.update { it.copy(userPannedAtMs = System.currentTimeMillis()) }

    fun recenter() = _state.update { it.copy(userPannedAtMs = 0) }

    private fun onMessage(m: WsServerMessage) {
        val feedId = state.value.feed?.id
        val now = System.currentTimeMillis()
        when (m) {
            is WsPositions -> if (m.subId == realtime.subIdFor("bbox")) {
                interpolator.update(m.aircraft, now)
                _state.update { it.copy(positionsAtMs = now) }
            }
            is WsCaption -> if (m.feedId == feedId) {
                val access = c.access.value
                val b = BalloonReducer.fromCaption(m, state.value.highlight, interpolator.ids(), access.showsCaptionText(), now)
                _state.update { it.copy(balloons = BalloonReducer.merge(it.balloons, b), lastHeardAt = Instant.now()) }
            }
            is WsHighlight -> if (m.feedId == feedId) {
                val onMap = interpolator.ids()
                _state.update { s ->
                    val known = s.balloons.any { it.transmissionId == m.transmissionId }
                    val balloons = when {
                        known -> BalloonReducer.applyHighlight(s.balloons, m, onMap)
                        m.state == "ended" -> s.balloons
                        else -> BalloonReducer.merge(s.balloons, BalloonReducer.fromHighlight(m, labelFor(m), onMap, now))
                    }
                    s.copy(highlight = m, balloons = balloons, lastHeardAt = Instant.now())
                }
            }
            is WsFeedStatus -> if (m.feedId == feedId) {
                _state.update { it.copy(feedState = m.state, listeners = m.listeners ?: it.listeners, lastHeardAt = parseInstant(m.lastHeardAt) ?: it.lastHeardAt) }
            }
            else -> Unit
        }
    }

    /** Speaker label for a dots balloon. Only the server's icao24 may name an aircraft. */
    private fun labelFor(h: WsHighlight): String {
        if (h.state == "addressed" || h.icao24 == null) return state.value.feed?.label ?: "ATC"
        val cs = interpolator.frames(System.currentTimeMillis()).firstOrNull { it.icao24 == h.icao24 }?.callsign
        return Format.callsign(cs).ifEmpty { "Pilot" }
    }

    /** Halo target right now: highlighted aircraft that is on the map, never a guess. */
    fun haloTarget(): String? = HighlightRules.haloTarget(state.value.highlight, interpolator.ids())

    override fun onCleared() {
        feedHandle?.close()
        bboxHandle?.close()
    }

    private companion object {
        const val BALLOON_TTL_MS = 20_000L
        val KIND_ORDER = listOf("atis", "clearance", "ramp", "ground", "tower", "departure", "approach", "center", "other")
    }
}
