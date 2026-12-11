package com.example.squelch.ui.screens.player

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.domain.SpeakerRole
import com.example.squelch.domain.parseInstant
import com.example.squelch.domain.speakerRoleOf
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.LoadableContent
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.SpeechBalloon
import com.example.squelch.ui.components.TailDirection
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.components.toFailed
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Transmission
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import java.time.Duration
import java.time.Instant
import java.time.ZoneId

/** One row of a transcript or flight log: a balloon or a divider. */
sealed interface LogRow {
    data class Divider(val text: String) : LogRow

    data class Line(val tx: Transmission, val role: SpeakerRole, val label: String) : LogRow
}

/**
 * Turns transmissions into rows: chronological, a date divider when the day changes, and (flight log) a
 * hand-off divider when the feed changes. Labels never name an aircraft the server did not attribute.
 */
object LogRows {
    fun build(txs: List<Transmission>, feedLabels: Map<String, String>, zone: ZoneId = ZoneId.systemDefault(), handoffs: Boolean = false): List<LogRow> {
        val out = mutableListOf<LogRow>()
        var day: java.time.LocalDate? = null
        var feed: String? = null
        txs.sortedBy { it.startTs }.forEach { t ->
            val at = parseInstant(t.startTs)
            val d = at?.atZone(zone)?.toLocalDate()
            if (d != null && d != day) {
                out += LogRow.Divider(if (d == java.time.LocalDate.now(zone)) "Today" else d.toString())
                day = d
            }
            if (handoffs && feed != null && t.feedId != feed) {
                out += LogRow.Divider("Handed to ${feedLabels[t.feedId] ?: "another channel"}")
            }
            feed = t.feedId
            val role = speakerRoleOf(t.transcript?.speakerRole)
            val label = when (role) {
                SpeakerRole.ATC -> feedLabels[t.feedId] ?: "ATC"
                else -> t.attribution?.icao24?.let { t.transcript?.callsigns?.firstOrNull()?.let(Format::callsign) } ?: "Pilot"
            }
            out += LogRow.Line(t, role, label)
        }
        return out
    }
}

class TranscriptViewModel(private val c: AppContainer, private val feedId: String, private val icao24: String?) : ViewModel() {
    data class State(val rows: Loadable<List<LogRow>> = Loadable.Loading, val filter: String? = null, val feedLabel: String = "")

    private val _state = MutableStateFlow(State(filter = icao24))
    val state: StateFlow<State> = _state.asStateFlow()
    private var all: List<Transmission> = emptyList()
    private var labels: Map<String, String> = emptyMap()

    init {
        load()
    }

    fun load() = viewModelScope.launch {
        _state.value = _state.value.copy(rows = Loadable.Loading)
        runCatching {
            val feed = c.api.feed(feedId)
            labels = mapOf(feed.id to feed.label)
            val to = Instant.now()
            all = c.api.history(feedId, to.minus(Duration.ofHours(1)), to).transmissions
            _state.value = _state.value.copy(feedLabel = feed.label)
            publish()
        }.onFailure { _state.value = _state.value.copy(rows = it.toFailed()) }
    }

    fun setFilter(icao: String?) {
        _state.value = _state.value.copy(filter = icao)
        publish()
    }

    /** Aircraft present in the log, by server attribution only. */
    fun aircraft(): List<Pair<String, String>> = all.mapNotNull { t ->
        val id = t.attribution?.icao24 ?: return@mapNotNull null
        id to (t.transcript?.callsigns?.firstOrNull()?.let(Format::callsign) ?: id.uppercase())
    }.distinctBy { it.first }

    private fun publish() {
        val f = _state.value.filter
        val txs = if (f == null) all else all.filter { it.attribution?.icao24 == f }
        _state.value = _state.value.copy(rows = Loadable.Ready(LogRows.build(txs, labels)))
    }
}

@Composable
fun TranscriptScreen(container: AppContainer, nav: AppNavigator, feedId: String, icao24: String?) {
    val vm: TranscriptViewModel = viewModel(key = "transcript:$feedId") { TranscriptViewModel(container, feedId, icao24) }
    val state by vm.state.collectAsStateWithLifecycle()
    val access by container.access.collectAsStateWithLifecycle()
    NavyScreen("Transcript", nav::back) {
        if (!access.showsCaptionText()) {
            item {
                CaptionBox("Psst…", "Words are a Premium thing. Free shows who talked and when.") {
                    Chip("Go live", fill = SquelchColors.GoldTint, onClick = { nav.paywall(PaywallTrigger.GO_LIVE, state.feedLabel) })
                }
            }
        }
        val planes = vm.aircraft()
        if (planes.isNotEmpty()) {
            item {
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    Chip("All", fill = if (state.filter == null) SquelchColors.Cyan else SquelchColors.Paper, onClick = { vm.setFilter(null) })
                    planes.take(4).forEach { (id, cs) ->
                        Chip(cs, fill = if (state.filter == id) SquelchColors.VioletTint else SquelchColors.Paper, onClick = { vm.setFilter(id) })
                    }
                }
            }
        }
        item { LogBody(state.rows, vm::load, showText = access.showsCaptionText()) { t -> nav.replay(feedId = t.feedId, atMs = parseInstant(t.startTs)?.toEpochMilli()) } }
    }
}

/** Shared body for transcript and flight log. */
@Composable
fun LogBody(rows: Loadable<List<LogRow>>, onRetry: () -> Unit, showText: Boolean, onLine: (Transmission) -> Unit) {
    LoadableContent(rows, onRetry, skeletons = 4) { list ->
        if (list.isEmpty()) {
            CaptionBox("Quiet…", "Nobody has talked here in the last hour.")
            return@LoadableContent
        }
        androidx.compose.foundation.layout.Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
            list.forEach { row ->
                when (row) {
                    is LogRow.Divider -> androidx.compose.material3.Text(
                        row.text.uppercase(),
                        style = SquelchType.Label,
                        color = SquelchColors.OnBaseMuted,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    is LogRow.Line -> {
                        val atc = row.role == SpeakerRole.ATC
                        val words = row.tx.transcript?.text?.takeIf { showText }?.split(" ")
                        Box(Modifier.fillMaxWidth(), contentAlignment = if (atc) Alignment.CenterStart else Alignment.CenterEnd) {
                            SpeechBalloon(
                                speaker = "${row.label} · ${Format.clockShort(parseInstant(row.tx.startTs))}",
                                dotColor = if (atc) SquelchColors.Cyan else SquelchColors.White,
                                words = words,
                                visibleWords = words?.size ?: 0,
                                tail = TailDirection.NONE,
                                modifier = Modifier.tap("Replay this line") { onLine(row.tx) },
                            )
                        }
                    }
                }
            }
        }
    }
}
