package com.example.squelch.ui.screens.search

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.core.net.SearchResponse
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.ui.components.BurstSticker
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.OfflineBanner
import com.example.squelch.ui.components.SectionTitle
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.WellSwitch
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.nav.LocalMiniPlayerInset
import com.example.squelch.ui.screens.common.KnownAirports
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Market
import kotlinx.coroutines.FlowPreview
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.debounce
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

enum class SearchTab(val label: String, val apiType: String) { ALL("All", "all"), FLIGHTS("Flights", "flights"), AIRPORTS("Airports", "airports"), CENTERS("Centers", "centers") }

data class SearchState(
    val query: String = "",
    val tab: SearchTab = SearchTab.ALL,
    val loading: Boolean = false,
    val results: SearchResponse? = null,
    val offline: Boolean = false,
    val error: String? = null,
)

/** Search with a 200 ms debounce (SCREENS §7); recent searches stay on the device. */
@OptIn(FlowPreview::class)
class SearchViewModel(private val c: AppContainer) : ViewModel() {
    private val _state = MutableStateFlow(SearchState())
    val state: StateFlow<SearchState> = _state.asStateFlow()
    private val input = MutableStateFlow("" to SearchTab.ALL)

    init {
        viewModelScope.launch {
            input.debounce(DEBOUNCE_MS).distinctUntilChanged().collectLatest { (q, tab) -> run(q, tab) }
        }
    }

    fun setQuery(q: String) {
        _state.update { it.copy(query = q) }
        input.value = q to state.value.tab
    }

    fun setTab(t: SearchTab) {
        _state.update { it.copy(tab = t) }
        input.value = state.value.query to t
    }

    fun commit(q: String = state.value.query) {
        if (q.isBlank()) return
        viewModelScope.launch { c.prefs.addRecentSearch(q.trim()) }
    }

    fun clearRecent() = viewModelScope.launch { c.prefs.clearRecentSearches() }

    private suspend fun run(q: String, tab: SearchTab) {
        if (q.isBlank()) {
            _state.update { it.copy(loading = false, results = null, error = null) }
            return
        }
        _state.update { it.copy(loading = true, error = null) }
        try {
            val r = c.api.search(q.trim(), tab.apiType)
            _state.update { it.copy(loading = false, results = r, offline = false) }
        } catch (e: com.example.squelch.core.net.ApiException) {
            _state.update { it.copy(loading = false, offline = e.status == 0, error = if (e.status == 0) null else "Search isn't working right now.") }
        }
    }

    private companion object {
        const val DEBOUNCE_MS = 200L
    }
}

@Composable
fun SearchScreen(container: AppContainer, nav: AppNavigator) {
    val vm: SearchViewModel = viewModel { SearchViewModel(container) }
    val state by vm.state.collectAsStateWithLifecycle()
    val recent by container.prefs.recentSearches.collectAsStateWithLifecycle(emptyList())
    val access by container.access.collectAsStateWithLifecycle()
    val focus = remember { FocusRequester() }
    LaunchedEffect(Unit) { runCatching { focus.requestFocus() } }

    Column(Modifier.fillMaxSize().background(SquelchColors.Base)) {
        Row(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s), verticalAlignment = Alignment.CenterVertically) {
            BasicTextField(
                value = state.query,
                onValueChange = vm::setQuery,
                singleLine = true,
                textStyle = SquelchType.Headline.copy(color = SquelchColors.Ink),
                cursorBrush = SolidColor(SquelchColors.Ink),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = { vm.commit() }),
                modifier = Modifier.weight(1f).focusRequester(focus).comicPanel(radius = Radius.Button).padding(Space.m)
                    .semantics { contentDescription = "Search flights, airports and centers" },
                decorationBox = { inner ->
                    if (state.query.isEmpty()) Text("Flight, airport or center", style = SquelchType.Headline, color = SquelchColors.Muted)
                    inner()
                },
            )
            Spacer(Modifier.width(Space.m))
            Text("Cancel", style = SquelchType.Button, color = SquelchColors.OnBase, modifier = Modifier.tap("Cancel search", nav::back).padding(Space.s))
        }
        WellSwitch(SearchTab.entries.map { it.label }, state.tab.ordinal, { vm.setTab(SearchTab.entries[it]) }, Modifier.padding(horizontal = Space.Gutter))
        if (state.offline) OfflineBanner(Modifier.padding(Space.Gutter))

        LazyColumn(
            Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = Space.Gutter, end = Space.Gutter, top = Space.m, bottom = 32.dp + LocalMiniPlayerInset.current),
            verticalArrangement = Arrangement.spacedBy(Space.m),
        ) {
            val r = state.results
            when {
                state.query.isBlank() -> {
                    if (recent.isNotEmpty()) {
                        item {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                SectionTitle("Recent", Modifier.weight(1f))
                                Text("Clear", style = SquelchType.Label, color = SquelchColors.OnBaseMuted, modifier = Modifier.tap("Clear recent searches") { vm.clearRecent() }.padding(Space.s))
                            }
                        }
                        items(recent) { q -> ResultRow(q, "Recent search", null, null, onClick = { vm.setQuery(q) }) }
                    }
                    item { SectionTitle("Popular") }
                    val popular = if (access.edition == Market.UK || access.edition == Market.IN) KnownAirports.forEdition(access.edition) else KnownAirports.NORTH_AMERICA_ON_AIR
                    items(popular) { a ->
                        ResultRow(a.code, a.name, a.city, "Listen", onClick = { nav.airport(a.icao) })
                    }
                }
                state.loading && r == null -> items(3) { SkeletonPanel(Modifier.fillMaxWidth(), lines = 2) }
                state.error != null -> item { CaptionBox("Hmm…", state.error!!) }
                r != null && r.flights.isEmpty() && r.airports.isEmpty() && r.centers.isEmpty() -> item {
                    CaptionBox("Nothing for \"${state.query}\".", "Request it as an airport?") {
                        Chip("Request", fill = SquelchColors.GoldTint, onClick = { nav.airportRequest(state.query.trim().uppercase().take(4)) })
                    }
                }
                r != null -> {
                    if (r.flights.isNotEmpty()) {
                        item { SectionTitle("Flights") }
                        items(r.flights, key = { "f:" + (it.icao24 ?: it.callsign) }) { a ->
                            val route = listOfNotNull(a.origin, a.destination).joinToString(" → ")
                            ResultRow(
                                Format.callsign(a.callsign ?: a.flightNumber).ifEmpty { a.icao24.orEmpty().uppercase() },
                                listOfNotNull(a.typeCode, route.ifBlank { null }).joinToString(" · ").ifBlank { "In the air" },
                                a.phase,
                                "Follow",
                                actionFill = SquelchColors.VioletTint,
                                onClick = {
                                    vm.commit()
                                    a.icao24?.let(nav::follow)
                                },
                            )
                        }
                    }
                    if (r.airports.isNotEmpty()) {
                        item { SectionTitle("Airports") }
                        items(r.airports, key = { "a:" + it.icao }) { a ->
                            val sub = listOfNotNull(a.city, a.aircraftInAir?.let { "${Format.count(it)} in the air" }).joinToString(" · ")
                            ResultRow(
                                KnownAirports.code(a.icao),
                                a.name.orEmpty(),
                                sub,
                                if (a.hasAudio == true) "Listen" else "Watch",
                                onClick = {
                                    vm.commit()
                                    a.icao?.let { icao -> if (a.hasAudio == true) nav.airport(icao) else nav.player("", mapOnly = true, airportIcao = icao) }
                                },
                            )
                        }
                    }
                    if (r.centers.isNotEmpty()) {
                        item { SectionTitle("Centers") }
                        items(r.centers, key = { "c:" + it.id }) { f ->
                            ResultRow(f.ident.orEmpty(), f.name.orEmpty(), f.kind, null, onClick = {})
                        }
                    }
                }
            }
            item { RequestFooter(nav) }
        }
    }
}

@Composable
private fun ResultRow(code: String, title: String, sub: String?, action: String?, actionFill: androidx.compose.ui.graphics.Color = SquelchColors.CyanTint, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().comicPanel().tap(listOfNotNull(action, code, title).joinToString(" "), onClick).padding(Space.m),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(code, style = SquelchType.CodeMd, color = SquelchColors.Ink, modifier = Modifier.width(76.dp), maxLines = 1)
        Column(Modifier.weight(1f)) {
            Text(title, style = SquelchType.Headline, color = SquelchColors.Ink, maxLines = 1)
            if (!sub.isNullOrBlank()) Text(sub, style = SquelchType.Label, color = SquelchColors.Muted, maxLines = 1)
        }
        if (action != null) Chip(action, fill = actionFill, onClick = onClick)
    }
}

@Composable
private fun RequestFooter(nav: AppNavigator) {
    Row(Modifier.fillMaxWidth().padding(top = Space.l), verticalAlignment = Alignment.CenterVertically) {
        BurstSticker("NEW?", size = 64.dp)
        Spacer(Modifier.width(Space.m))
        Text(
            "Airport missing? Request it.",
            style = SquelchType.Headline,
            color = SquelchColors.OnBase,
            modifier = Modifier.weight(1f).tap("Request an airport") { nav.airportRequest() },
        )
    }
}
