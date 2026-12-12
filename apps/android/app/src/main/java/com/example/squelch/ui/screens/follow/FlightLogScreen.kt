package com.example.squelch.ui.screens.follow

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.domain.parseInstant
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.toFailed
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.screens.player.LogBody
import com.example.squelch.ui.screens.player.LogRow
import com.example.squelch.ui.screens.player.LogRows
import com.example.squelch.ui.theme.SquelchColors
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

class FlightLogViewModel(private val c: AppContainer, private val icao24: String) : ViewModel() {
    data class State(val title: String = "", val rows: Loadable<List<LogRow>> = Loadable.Loading)

    private val _state = MutableStateFlow(State())
    val state: StateFlow<State> = _state.asStateFlow()

    fun load() = viewModelScope.launch {
        _state.value = _state.value.copy(rows = Loadable.Loading)
        runCatching {
            val a = runCatching { c.api.aircraft(icao24) }.getOrNull()
            val txs = c.api.flightLog(icao24)
            val labels = txs.map { it.feedId }.distinct().associateWith { id -> runCatching { c.api.feed(id).label }.getOrDefault("ATC") }
            _state.value = State(
                title = Format.callsign(a?.callsign).ifEmpty { icao24.uppercase() },
                rows = Loadable.Ready(LogRows.build(txs, labels, handoffs = true)),
            )
        }.onFailure { _state.value = _state.value.copy(rows = it.toFailed()) }
    }
}

/** Per-flight transcript across every feed the aircraft used, with hand-off dividers. Premium. */
@Composable
fun FlightLogScreen(container: AppContainer, nav: AppNavigator, icao24: String) {
    val access by container.access.collectAsStateWithLifecycle()
    val vm: FlightLogViewModel = viewModel(key = "flightlog:$icao24") { FlightLogViewModel(container, icao24) }
    val state by vm.state.collectAsStateWithLifecycle()
    LaunchedEffect(access.isPremium) { if (access.canOpenFlightLog()) vm.load() }

    NavyScreen(if (state.title.isBlank()) "Flight log" else "Flight log · ${state.title}", nav::back) {
        if (!access.canOpenFlightLog()) {
            item {
                CaptionBox("Premium…", "The flight log keeps every word this flight said, across every channel.") {
                    Chip("See plans", fill = SquelchColors.GoldTint, onClick = { nav.paywall(PaywallTrigger.FLIGHT_LOG, icao24) })
                }
            }
            return@NavyScreen
        }
        item {
            LogBody(state.rows, { vm.load() }, showText = access.showsCaptionText()) { t ->
                nav.replay(feedId = t.feedId, atMs = parseInstant(t.startTs)?.toEpochMilli())
            }
        }
    }
}
