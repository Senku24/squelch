package com.example.squelch.ui.screens.follow

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.example.squelch.core.prefs.FollowSnapshot
import com.example.squelch.core.ws.RealtimeClient
import com.example.squelch.core.ws.WsSub
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.AircraftInterpolator
import com.example.squelch.domain.Balloon
import com.example.squelch.domain.BalloonReducer
import com.example.squelch.domain.FollowRules
import com.example.squelch.domain.Format
import com.example.squelch.push.FollowNotifier
import com.example.squelch.ui.screens.common.KnownAirports
import com.example.squelch.ui.theme.Motion
import com.example.squelch.widget.Widgets
import com.squelch.contracts.Aircraft
import com.squelch.contracts.Feed
import com.squelch.contracts.WsCaption
import com.squelch.contracts.WsFollow
import com.squelch.contracts.WsHighlight
import com.squelch.contracts.WsPositions
import com.squelch.contracts.WsServerMessage
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.time.Instant

data class FollowUiState(
    val loading: Boolean = true,
    val aircraft: Aircraft? = null,
    val callsign: String = "",
    val following: Boolean = true,
    val followState: String = "tuned",
    val feed: Feed? = null,
    val toLabel: String? = null,
    val etaSeconds: Int? = null,
    val handoff: String? = null,
    val balloons: List<Balloon> = emptyList(),
    val trail: List<Pair<Double, Double>> = emptyList(),
    val speeds: List<Double> = emptyList(),
    val altitudes: List<Int> = emptyList(),
    val lastSeenAt: Instant? = null,
    val limitReached: Boolean = false,
    val error: String? = null,
)

/**
 * Follow a flight: map trail, stats, balloons from (or addressed to) the aircraft, and AutoSwitch. The
 * server picks the controlling feed (`follow` messages); this class only times the switch so it never
 * cuts a transmission (FollowRules) and keeps the widget + ongoing notification current.
 */
class FollowViewModel(private val c: AppContainer, val icao24: String) : ViewModel() {
    val interpolator = AircraftInterpolator()
    private val realtime: RealtimeClient = c.realtime
    private val _state = MutableStateFlow(FollowUiState())
    val state: StateFlow<FollowUiState> = _state.asStateFlow()

    private var aircraftHandle: RealtimeClient.Handle? = null
    private var bboxHandle: RealtimeClient.Handle? = null
    private var feedHandle: RealtimeClient.Handle? = null
    private var bboxCenter: Pair<Double, Double>? = null
    private val highlights = HashMap<String, WsHighlight>()
    private var talking = false
    private var lastEndedAtMs = 0L
    private var pendingSwitch: Job? = null
    private val startedAtMs = System.currentTimeMillis()
    private var lastSnapshotMs = 0L

    init {
        viewModelScope.launch { realtime.messages.collect(::onMessage) }
        viewModelScope.launch { load() }
        viewModelScope.launch { freeLimitWatch() }
    }

    private suspend fun load() {
        aircraftHandle = realtime.acquire(WsSub.Aircraft(icao24))
        realtime.follow(icao24)
        try {
            val a = c.api.aircraft(icao24)
            val f = runCatching { c.api.follow(icao24) }.getOrNull()
            val cs = Format.callsign(a.callsign ?: a.flightNumber).ifEmpty { icao24.uppercase() }
            _state.update { it.copy(loading = false, aircraft = a, callsign = cs, followState = f?.state ?: "tuned", toLabel = f?.toLabel, etaSeconds = f?.etaSeconds) }
            a.position?.let { p -> if (p.lat != null && p.lon != null) ensureBbox(p.lat!!, p.lon!!) }
            (f?.feedId ?: a.controllingFeedId)?.let { tune(it, immediate = true) }
            snapshot(force = true)
        } catch (e: Exception) {
            _state.update { it.copy(loading = false, error = if ((e as? com.example.squelch.core.net.ApiException)?.status == 0) "You're offline." else "We can't see this aircraft right now.") }
        }
    }

    private fun ensureBbox(lat: Double, lon: Double) {
        val center = bboxCenter
        if (center != null && kotlin.math.abs(center.first - lat) < 0.4 && kotlin.math.abs(center.second - lon) < 0.4) return
        bboxCenter = lat to lon
        bboxHandle?.close()
        bboxHandle = realtime.acquire(WsSub.Bbox(KnownAirports.bbox(lat, lon)))
    }

    private suspend fun freeLimitWatch() {
        while (viewModelScope.isActive) {
            delay(5_000)
            val elapsed = (System.currentTimeMillis() - startedAtMs) / 1000
            if (state.value.following && c.access.value.followLimitReached(elapsed) && !state.value.limitReached) {
                _state.update { it.copy(limitReached = true) }
                stopFollowing(keepMap = true)
            }
        }
    }

    /** Switch audio to [feedId] once the current feed is quiet (never mid-transmission). */
    private fun tune(feedId: String, immediate: Boolean = false) {
        if (state.value.feed?.id == feedId) return
        pendingSwitch?.cancel()
        pendingSwitch = viewModelScope.launch {
            if (!immediate) {
                while (true) {
                    val wait = FollowRules.switchDelayMs(talking, lastEndedAtMs, System.currentTimeMillis())
                    if (wait == 0L) break
                    delay(wait ?: 250L)
                }
            }
            val feed = runCatching { c.api.feed(feedId) }.getOrNull() ?: return@launch
            feedHandle?.close()
            feedHandle = realtime.acquire(WsSub.Feed(feed.id))
            highlights.clear()
            talking = false
            _state.update { it.copy(feed = feed, balloons = emptyList()) }
            if (c.audio.state.value?.feed?.id != feed.id) runCatching { c.audio.play(feed) }
            snapshot(force = true)
        }
    }

    fun setFollowing(on: Boolean) {
        if (on == state.value.following) return
        if (on) {
            if (c.access.value.followLimitReached((System.currentTimeMillis() - startedAtMs) / 1000)) {
                _state.update { it.copy(limitReached = true) }
                return
            }
            realtime.follow(icao24)
            _state.update { it.copy(following = true) }
            snapshot(force = true)
        } else {
            stopFollowing(keepMap = true)
        }
    }

    private fun stopFollowing(keepMap: Boolean) {
        realtime.unfollow(icao24)
        pendingSwitch?.cancel()
        _state.update { it.copy(following = false) }
        FollowNotifier.clear(c.app)
        viewModelScope.launch {
            c.prefs.setFollowSnapshot(null)
            Widgets.refreshFollow(c.app)
        }
        if (!keepMap) aircraftHandle?.close()
    }

    fun clearHandoff() = _state.update { it.copy(handoff = null) }

    private fun onMessage(m: WsServerMessage) {
        val now = System.currentTimeMillis()
        when (m) {
            is WsPositions -> {
                val mine = m.aircraft.firstOrNull { it.icao24 == icao24 }
                if (m.subId == realtime.subIdFor("bbox")) interpolator.update(m.aircraft, now)
                if (mine != null) {
                    if (m.subId != realtime.subIdFor("bbox")) interpolator.update(listOf(mine), now, replaceAll = false)
                    ensureBbox(mine.lat, mine.lon)
                    _state.update { s ->
                        s.copy(
                            trail = (s.trail + (mine.lat to mine.lon)).takeLast(TRAIL_MAX),
                            speeds = mine.gsKt?.let { (s.speeds + it).takeLast(SPARK_MAX) } ?: s.speeds,
                            altitudes = mine.altFt?.let { (s.altitudes + it).takeLast(SPARK_MAX) } ?: s.altitudes,
                            lastSeenAt = Instant.now(),
                        )
                    }
                    snapshot()
                }
            }
            is WsFollow -> if (m.icao24 == icao24 && state.value.following) {
                val previous = state.value.feed?.id
                _state.update { it.copy(followState = m.state, toLabel = m.toLabel, etaSeconds = m.etaSeconds) }
                val target = m.feedId
                if (m.state == "tuned" && target != null && target != previous) {
                    if (previous != null) {
                        FollowRules.handoffCaption(m.fromLabel, m.toLabel, state.value.callsign)?.let { text ->
                            _state.update { it.copy(handoff = text) }
                            viewModelScope.launch {
                                delay(Motion.HANDOFF_HOLD_MS)
                                if (state.value.handoff == text) clearHandoff()
                            }
                        }
                    }
                    tune(target)
                }
            }
            is WsHighlight -> if (m.feedId == state.value.feed?.id) {
                highlights[m.transmissionId] = m
                if (m.state == "ended") {
                    talking = false
                    lastEndedAtMs = now
                } else {
                    talking = true
                }
                if (m.icao24 == icao24 && m.state != "ended") {
                    val onMap = interpolator.ids()
                    _state.update { s ->
                        val known = s.balloons.any { it.transmissionId == m.transmissionId }
                        val b = if (known) BalloonReducer.applyHighlight(s.balloons, m, onMap) else BalloonReducer.merge(s.balloons, BalloonReducer.fromHighlight(m, labelFor(m), onMap, now))
                        s.copy(balloons = b)
                    }
                }
            }
            is WsCaption -> if (m.feedId == state.value.feed?.id) {
                val h = highlights[m.transmissionId] ?: return
                if (h.icao24 != icao24) return // only lines from or to the followed aircraft
                val b = BalloonReducer.fromCaption(m, h, interpolator.ids(), c.access.value.showsCaptionText(), now)
                _state.update { it.copy(balloons = BalloonReducer.merge(it.balloons, b).takeLast(2)) }
                if (m.final) snapshot(lastLine = m.words.joinToString(" ") { it.w }.takeIf { c.access.value.showsCaptionText() })
            }
            else -> Unit
        }
    }

    private fun labelFor(h: WsHighlight): String = if (h.state == "addressed") state.value.feed?.label ?: "ATC" else state.value.callsign

    /** Widget + ongoing notification, at most every 10 s unless forced. */
    private fun snapshot(force: Boolean = false, lastLine: String? = null) {
        val s = state.value
        if (!s.following || s.callsign.isEmpty()) return
        val now = System.currentTimeMillis()
        if (!force && lastLine == null && now - lastSnapshotMs < 10_000) return
        lastSnapshotMs = now
        val a = s.aircraft
        val snap = FollowSnapshot(
            icao24 = icao24,
            callsign = s.callsign,
            route = listOfNotNull(a?.origin, a?.destination).joinToString(" → "),
            altitudeFt = s.altitudes.lastOrNull() ?: a?.position?.altFt,
            controller = s.feed?.label,
            lastLine = lastLine,
        )
        FollowNotifier.show(c.app, snap)
        viewModelScope.launch {
            c.prefs.setFollowSnapshot(snap)
            Widgets.refreshFollow(c.app)
        }
    }

    override fun onCleared() {
        realtime.unfollow(icao24)
        FollowNotifier.clear(c.app)
        c.appScope.launch {
            c.prefs.setFollowSnapshot(null)
            Widgets.refreshFollow(c.app)
        }
        aircraftHandle?.close()
        bboxHandle?.close()
        feedHandle?.close()
    }

    private companion object {
        const val TRAIL_MAX = 900
        const val SPARK_MAX = 40
    }
}
