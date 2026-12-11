package com.example.squelch.ui.screens.home

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.example.squelch.core.prefs.PinnedAirport
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.toFailed
import com.squelch.contracts.Event
import com.squelch.contracts.Feed
import com.squelch.contracts.HomeFeed
import com.squelch.contracts.WsFeedStatus
import com.squelch.contracts.WsServerMessage
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.time.Instant

/** Everything Home needs, as an interface so the view model is unit-testable without Android. */
interface HomeSource {
    val pinned: Flow<List<PinnedAirport>>
    val online: Flow<Boolean>
    val messages: Flow<WsServerMessage>
    val alertsSeenAtMs: Flow<Long>
    val homeAirport: Flow<String?>

    suspend fun homeFeed(near: String?): HomeFeed

    suspend fun nearby(near: String): List<Feed>

    suspend fun unpin(feedId: String)

    suspend fun savePinned(list: List<PinnedAirport>)

    suspend fun markAlertsSeen()

    /** Subscribes to feed_status for up to 3 pinned feeds; returns a closer. */
    fun watchFeeds(feedIds: List<String>): () -> Unit
}

enum class HomeTab { LIVE, NEAR, ALERTS }

data class HomeState(
    val tab: HomeTab = HomeTab.LIVE,
    val pinned: List<PinnedAirport> = emptyList(),
    val feed: Loadable<HomeFeed> = Loadable.Loading,
    val near: Loadable<List<Feed>>? = null,
    val online: Boolean = true,
    val refreshing: Boolean = false,
    val alertsSeenAtMs: Long = 0,
    val homeAirport: String? = null,
) {
    /** Alert history: emergencies and other published events, newest first. */
    val alerts: List<Event>
        get() = (feed as? Loadable.Ready)?.value?.sections.orEmpty()
            .flatMap { it.cards.orEmpty() }
            .filter { it.type != "banter" }
            .distinctBy { it.id }
            .sortedByDescending { it.publishedAt ?: it.detectedAt }

    val unreadAlerts: Int
        get() = alerts.count { e ->
            val t = (e.publishedAt ?: e.detectedAt)?.let { runCatching { Instant.parse(it).toEpochMilli() }.getOrNull() } ?: 0
            t > alertsSeenAtMs
        }
}

class HomeViewModel(private val src: HomeSource, private val location: suspend () -> Pair<Double, Double>?) : ViewModel() {
    private val _state = MutableStateFlow(HomeState())
    val state: StateFlow<HomeState> = _state.asStateFlow()
    private var closeWatch: (() -> Unit)? = null

    init {
        viewModelScope.launch {
            src.pinned.collect { list ->
                _state.update { it.copy(pinned = list) }
                closeWatch?.invoke()
                closeWatch = src.watchFeeds(list.take(3).map { it.feedId })
            }
        }
        viewModelScope.launch { src.online.collect { on -> _state.update { it.copy(online = on) }; if (on && state.value.feed is Loadable.Failed) refresh() } }
        viewModelScope.launch { src.alertsSeenAtMs.collect { t -> _state.update { it.copy(alertsSeenAtMs = t) } } }
        viewModelScope.launch { src.homeAirport.collect { a -> _state.update { it.copy(homeAirport = a) } } }
        viewModelScope.launch { src.messages.collect { m -> if (m is WsFeedStatus) applyStatus(m) } }
        refresh()
    }

    fun refresh() {
        _state.update { it.copy(refreshing = it.feed is Loadable.Ready) }
        viewModelScope.launch {
            val loc = runCatching { location() }.getOrNull()
            runCatching { src.homeFeed(loc?.let { "${it.first},${it.second}" }) }
                .onSuccess { hf ->
                    _state.update { it.copy(feed = Loadable.Ready(hf), refreshing = false) }
                    mergePinned(hf.pinned.orEmpty())
                }
                .onFailure { e -> _state.update { s -> s.copy(feed = if (s.feed is Loadable.Ready) s.feed else e.toFailed(), refreshing = false) } }
        }
    }

    fun selectTab(tab: HomeTab) {
        _state.update { it.copy(tab = tab) }
        when (tab) {
            HomeTab.NEAR -> loadNear()
            HomeTab.ALERTS -> viewModelScope.launch { src.markAlertsSeen() }
            HomeTab.LIVE -> Unit
        }
    }

    fun loadNear() {
        _state.update { it.copy(near = Loadable.Loading) }
        viewModelScope.launch {
            val loc = runCatching { location() }.getOrNull()
            if (loc == null) {
                _state.update { it.copy(near = Loadable.Failed("Turn on location to see airports near you.")) }
                return@launch
            }
            runCatching { src.nearby("${loc.first},${loc.second}") }
                .onSuccess { list -> _state.update { it.copy(near = Loadable.Ready(list)) } }
                .onFailure { e -> _state.update { it.copy(near = e.toFailed()) } }
        }
    }

    fun unpin(feedId: String) = viewModelScope.launch { src.unpin(feedId) }

    private suspend fun mergePinned(server: List<Feed>) {
        val local = state.value.pinned
        if (local.isEmpty()) return
        val updated = local.map { p ->
            server.firstOrNull { it.id == p.feedId }?.let { f -> p.copy(listeners = f.listeners ?: p.listeners, live = f.status == "live") } ?: p
        }
        if (updated != local) src.savePinned(updated)
    }

    private fun applyStatus(m: WsFeedStatus) {
        val local = state.value.pinned
        if (local.none { it.feedId == m.feedId }) return
        viewModelScope.launch {
            src.savePinned(local.map { if (it.feedId == m.feedId) it.copy(live = m.state == "live", listeners = m.listeners ?: it.listeners) else it })
        }
    }

    override fun onCleared() {
        closeWatch?.invoke()
    }
}
