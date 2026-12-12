package com.example.squelch.ui.screens.logbook

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.domain.parseInstant
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.EventCard
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.LoadableContent
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.RollingNumber
import com.example.squelch.ui.components.SectionTitle
import com.example.squelch.ui.components.StampView
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.toFailed
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Logbook
import com.squelch.contracts.Stamp
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

class LogbookViewModel(private val c: AppContainer) : ViewModel() {
    private val _state = MutableStateFlow<Loadable<Logbook>>(Loadable.Loading)
    val state: StateFlow<Loadable<Logbook>> = _state.asStateFlow()

    init {
        load()
    }

    fun load() = viewModelScope.launch {
        _state.value = Loadable.Loading
        _state.value = runCatching { c.api.logbook() }.fold({ Loadable.Ready(it) }, { it.toFailed() })
    }
}

/** Logbook: hours, streak, airports with rolling digits; stamps grid; recently heard (SCREENS §9). */
@Composable
fun LogbookScreen(container: AppContainer, nav: AppNavigator) {
    val vm: LogbookViewModel = viewModel { LogbookViewModel(container) }
    val state by vm.state.collectAsStateWithLifecycle()
    var detail by remember { mutableStateOf<Stamp?>(null) }

    NavyScreen("My logbook", nav::back) {
        item {
            LoadableContent(state, vm::load, skeletons = 3) { log ->
                Column(verticalArrangement = Arrangement.spacedBy(Space.l)) {
                    Row(horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                        Stat("Hours listened", Format.count(log.hoursListened?.toInt()), Modifier.weight(1f))
                        Stat("Days in a row", Format.count(log.streakDays), Modifier.weight(1f))
                        Stat("Airports", Format.count(log.airportsHeard), Modifier.weight(1f))
                    }
                    val stamps = log.stamps.orEmpty()
                    val collected = stamps.count { it.locked != true }
                    if (collected == 0 && (log.hoursListened ?: 0.0) <= 0.0) {
                        CaptionBox("New here?", "Listen for 5 minutes to start your streak.")
                    }
                    SectionTitle("Stamps · $collected of ${stamps.size} collected")
                    stamps.chunked(3).forEachIndexed { row, chunk ->
                        Row(horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                            chunk.forEachIndexed { i, s -> StampView(s, row * 3 + i, { detail = s }, Modifier.weight(1f)) }
                            repeat(3 - chunk.size) { Spacer(Modifier.weight(1f)) }
                        }
                    }
                    val recent = log.recent.orEmpty()
                    if (recent.isNotEmpty()) {
                        SectionTitle("Recently heard")
                        recent.forEach { e -> EventCard(e, { e.id?.let { nav.replay(eventId = it) } }, Modifier.fillMaxWidth(), compact = true) }
                    }
                }
            }
        }
    }

    detail?.let { s ->
        AlertDialog(
            onDismissRequest = { detail = null },
            confirmButton = { TextButton({ detail = null }) { Text("Nice") } },
            title = { Text(s.title.orEmpty(), style = SquelchType.Section) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                    s.description?.let { Text(it, style = SquelchType.Body) }
                    Text(
                        if (s.locked == true) "Not earned yet." else "Earned ${Format.clock(parseInstant(s.awardedAt))}",
                        style = SquelchType.Label,
                        color = SquelchColors.Muted,
                    )
                }
            },
            containerColor = SquelchColors.Paper,
        )
    }
}

@Composable
private fun Stat(label: String, value: String, modifier: Modifier = Modifier) {
    Column(modifier.comicPanel().padding(Space.m).semantics(mergeDescendants = true) { contentDescription = "$label $value" }) {
        RollingNumber(value, SquelchType.CodeLg, SquelchColors.Ink)
        Text(label, style = SquelchType.Label, color = SquelchColors.Muted)
    }
}
