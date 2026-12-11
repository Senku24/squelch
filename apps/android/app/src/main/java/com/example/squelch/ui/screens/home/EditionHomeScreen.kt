package com.example.squelch.ui.screens.home

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.MenuBook
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.APP_NAME
import com.example.squelch.di.AppContainer
import com.example.squelch.ui.components.AirportCard
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.MapThumbnail
import com.example.squelch.ui.components.SectionTitle
import com.example.squelch.ui.components.SpeechBalloon
import com.example.squelch.ui.components.TailDirection
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.nav.LocalMiniPlayerInset
import com.example.squelch.ui.screens.common.KnownAirport
import com.example.squelch.ui.screens.common.KnownAirports
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Feed
import com.squelch.contracts.LessonSummary
import com.squelch.contracts.Market
import kotlinx.coroutines.async
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class EditionState(
    val edition: Market,
    val notice: String,
    val counts: Map<String, Int> = emptyMap(),
    val lessons: List<LessonSummary> = emptyList(),
    val onAir: List<Pair<KnownAirport, Feed?>> = emptyList(),
)

class EditionHomeViewModel(private val c: AppContainer) : ViewModel() {
    private val edition = c.access.value.edition
    private val _state = MutableStateFlow(EditionState(edition, c.config.value?.notice ?: defaultNotice(edition)))
    val state = _state.asStateFlow()

    init {
        viewModelScope.launch {
            val counts = KnownAirports.forEdition(edition).map { a ->
                async { a.icao to (runCatching { c.api.search(a.icao, "airports").airports.firstOrNull()?.aircraftInAir }.getOrNull() ?: 0) }
            }.map { it.await() }.toMap()
            _state.update { it.copy(counts = counts) }
        }
        viewModelScope.launch {
            runCatching { c.api.lessons(edition) }.onSuccess { l -> _state.update { it.copy(lessons = l) } }
        }
        viewModelScope.launch {
            // UK and India users may listen to US and live Canadian feeds (MARKETS_AND_LEGAL rule 5).
            val onAir = KnownAirports.NORTH_AMERICA_ON_AIR.take(3).map { a ->
                async { a to runCatching { c.api.feeds(airport = a.icao, limit = 5).maxByOrNull { it.listeners ?: 0 } }.getOrNull() }
            }.map { it.await() }
            _state.update { it.copy(onAir = onAir) }
        }
    }

    companion object {
        fun country(m: Market) = if (m == Market.IN) "Indian" else "UK"

        fun defaultNotice(m: Market) =
            "${if (m == Market.IN) "Indian" else "UK"} law restricts receiving ATC radio, so there is no live ${country(m)} audio. " +
                "You still get live traffic, airport maps and lessons."
    }
}

/** UK and India edition home (docs/SCREENS.md §8): no local audio, live traffic, maps and lessons. */
@Composable
fun EditionHomeScreen(container: AppContainer, nav: AppNavigator) {
    val vm: EditionHomeViewModel = viewModel { EditionHomeViewModel(container) }
    val state by vm.state.collectAsStateWithLifecycle()
    val airports = KnownAirports.forEdition(state.edition)
    Column(Modifier.fillMaxSize().background(SquelchColors.Base)) {
        Row(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s), verticalAlignment = Alignment.CenterVertically) {
            ComicIconButton(Icons.Filled.Search, "Search", nav::search)
            Column(Modifier.weight(1f).padding(horizontal = Space.m)) {
                Text(APP_NAME.uppercase(), style = SquelchType.Title, color = SquelchColors.OnBase, modifier = Modifier.semantics { heading() })
                Text(if (state.edition == Market.IN) "India edition" else "UK edition", style = SquelchType.Label, color = SquelchColors.OnBaseMuted)
            }
            ComicIconButton(Icons.AutoMirrored.Filled.MenuBook, "My logbook", nav::logbook)
            Box(Modifier.width(Space.s))
            ComicIconButton(Icons.Filled.Settings, "Settings", nav::settings)
        }
        LazyColumn(
            contentPadding = PaddingValues(top = Space.s, bottom = 32.dp + LocalMiniPlayerInset.current),
            verticalArrangement = Arrangement.spacedBy(Space.l),
        ) {
            item { CaptionBox("Heads up…", state.notice.removePrefix("Heads up… "), Modifier.padding(horizontal = Space.Gutter).fillMaxWidth()) }
            item { SectionTitle("Live traffic", Modifier.padding(horizontal = Space.Gutter)) }
            item {
                LazyRow(contentPadding = PaddingValues(horizontal = Space.Gutter, vertical = 4.dp), horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                    items(airports, key = { it.icao }) { a ->
                        val n = state.counts[a.icao] ?: 0
                        AirportCard(a.code, a.city, n, live = true, subtitle = "$n in the air", onClick = { nav.player("", mapOnly = true, airportIcao = a.icao) })
                    }
                }
            }
            item {
                val first = airports.first()
                Box(
                    Modifier.padding(horizontal = Space.Gutter).fillMaxWidth().height(160.dp).comicPanel()
                        .tap("Open the live map of ${first.name}") { nav.player("", mapOnly = true, airportIcao = first.icao) },
                ) {
                    MapThumbnail(emergency = false, modifier = Modifier.fillMaxSize())
                    Text("Open the live map", style = SquelchType.Button, color = SquelchColors.OnBase, modifier = Modifier.align(Alignment.BottomStart).padding(Space.m))
                }
            }
            item { SectionTitle("Learn ATC", Modifier.padding(horizontal = Space.Gutter)) }
            item {
                val lesson = state.lessons.firstOrNull()
                Column(Modifier.padding(horizontal = Space.Gutter).fillMaxWidth().comicPanel().padding(Space.m), verticalArrangement = Arrangement.spacedBy(Space.s)) {
                    SpeechBalloon(if (state.edition == Market.IN) "Mumbai Ground" else "Heathrow Ground", SquelchColors.Cyan, "Push and start approved, face west".split(' '), Int.MAX_VALUE, tail = TailDirection.NONE)
                    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                        SpeechBalloon("Pilot", SquelchColors.White, "Push and start approved, facing west".split(' '), Int.MAX_VALUE, tail = TailDirection.NONE)
                    }
                    Text(lesson?.title ?: "Your first lesson", style = SquelchType.Headline, color = SquelchColors.Ink)
                    val steps = lesson?.steps ?: 1
                    LinearProgressIndicator(progress = { (lesson?.progressStep ?: 0).toFloat() / steps.coerceAtLeast(1) }, modifier = Modifier.fillMaxWidth(), color = SquelchColors.Cyan, trackColor = SquelchColors.Lock)
                    ComicButton("Play lesson", { lesson?.id?.let(nav::lesson) ?: nav.lessons() })
                }
            }
            item { SectionTitle("On air in North America", Modifier.padding(horizontal = Space.Gutter)) }
            item {
                LazyRow(contentPadding = PaddingValues(horizontal = Space.Gutter, vertical = 4.dp), horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                    items(state.onAir, key = { it.first.icao }) { (a, feed) ->
                        AirportCard(a.code, a.city, feed?.listeners ?: 0, live = feed?.status == "live", onClick = { feed?.let { nav.player(it.id) } ?: nav.airport(a.icao) })
                    }
                }
            }
            item { ComicButton("All lessons", nav::lessons, Modifier.padding(horizontal = Space.Gutter), kind = ButtonKind.SECONDARY) }
        }
    }
}
