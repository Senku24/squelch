package com.example.squelch.ui.screens.home

import android.Manifest
import android.content.pm.PackageManager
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
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Shadow as TextShadow
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.APP_NAME
import com.example.squelch.core.prefs.PinnedAirport
import com.example.squelch.core.ws.WsSub
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.ui.components.AirportCard
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.EventCard
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.LoadableContent
import com.example.squelch.ui.components.OfflineBanner
import com.example.squelch.ui.components.ProblemPanel
import com.example.squelch.ui.components.SectionTitle
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.WellSwitch
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.nav.LocalMiniPlayerInset
import com.example.squelch.ui.screens.common.KnownAirports
import com.example.squelch.ui.screens.common.currentCoarseLocation
import com.example.squelch.ui.screens.common.feedsByAirport
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Feed
import com.squelch.contracts.HomeFeed
import com.squelch.contracts.Market
import kotlinx.coroutines.flow.map

/** Production [HomeSource] backed by the container. */
class ContainerHomeSource(private val c: AppContainer) : HomeSource {
    override val pinned = c.prefs.pinned
    override val online = c.connectivity.online
    override val messages = c.realtime.messages
    override val alertsSeenAtMs = c.prefs.settings.map { it.alertsSeenAtMs }
    override val homeAirport = c.prefs.settings.map { it.homeAirport }

    override suspend fun homeFeed(near: String?): HomeFeed = c.api.homeFeed(near = near, edition = c.access.value.edition)

    override suspend fun nearby(near: String): List<Feed> = c.api.feeds(near = near, limit = 30)

    override suspend fun unpin(feedId: String) {
        c.prefs.unpin(feedId)
        com.example.squelch.widget.Widgets.refreshPinned(c.app)
    }

    override suspend fun savePinned(list: List<PinnedAirport>) {
        c.prefs.setPinned(list)
        com.example.squelch.widget.Widgets.refreshPinned(c.app)
    }

    override suspend fun markAlertsSeen() {
        c.prefs.markAlertsSeen()
    }

    override fun watchFeeds(feedIds: List<String>): () -> Unit {
        val handles = feedIds.map { c.realtime.acquire(WsSub.Feed(it)) }
        return { handles.forEach { it.close() } }
    }
}

@Composable
fun HomeScreen(container: AppContainer, nav: AppNavigator) {
    val access by container.access.collectAsStateWithLifecycle()
    if (access.edition == Market.UK || access.edition == Market.IN) {
        EditionHomeScreen(container, nav)
        return
    }
    val context = LocalContext.current
    val vm: HomeViewModel = viewModel {
        HomeViewModel(ContainerHomeSource(container)) {
            if (ContextCompat.checkSelfPermission(context, Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED) {
                currentCoarseLocation(context)
            } else {
                null
            }
        }
    }
    val state by vm.state.collectAsStateWithLifecycle()

    Column(Modifier.fillMaxSize().background(SquelchColors.Base)) {
        Row(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s), verticalAlignment = Alignment.CenterVertically) {
            ComicIconButton(Icons.Filled.Search, "Search", nav::search)
            Text(
                APP_NAME.uppercase(),
                style = SquelchType.Title.copy(shadow = TextShadow(SquelchColors.InkShadow, Offset(4f, 4f), 0f)),
                color = SquelchColors.OnBase,
                modifier = Modifier.weight(1f).padding(horizontal = Space.m).semantics { heading() },
            )
            ComicIconButton(Icons.AutoMirrored.Filled.MenuBook, "My logbook", nav::logbook)
            Box(Modifier.width(Space.s))
            ComicIconButton(Icons.Filled.Settings, "Settings", nav::settings)
        }
        WellSwitch(
            options = listOf("Live now", "Near me", "Alerts"),
            selected = state.tab.ordinal,
            onSelect = { vm.selectTab(HomeTab.entries[it]) },
            badges = mapOf(2 to state.unreadAlerts),
            modifier = Modifier.fillMaxWidth().padding(horizontal = Space.Gutter),
        )
        PullToRefreshBox(isRefreshing = state.refreshing, onRefresh = vm::refresh, modifier = Modifier.fillMaxSize()) {
            LazyColumn(
                Modifier.fillMaxSize(),
                contentPadding = PaddingValues(top = Space.m, bottom = 32.dp + LocalMiniPlayerInset.current),
                verticalArrangement = Arrangement.spacedBy(Space.l),
            ) {
                if (!state.online) item { OfflineBanner(Modifier.padding(horizontal = Space.Gutter).fillMaxWidth()) }
                when (state.tab) {
                    HomeTab.LIVE -> liveTab(state, nav, vm)
                    HomeTab.NEAR -> nearTab(state, nav, vm)
                    HomeTab.ALERTS -> alertsTab(state, nav)
                }
            }
        }
    }
}

private fun androidx.compose.foundation.lazy.LazyListScope.liveTab(state: HomeState, nav: AppNavigator, vm: HomeViewModel) {
    item { SectionTitle("Pinned", Modifier.padding(horizontal = Space.Gutter)) }
    item {
        LazyRow(contentPadding = PaddingValues(horizontal = Space.Gutter, vertical = 4.dp), horizontalArrangement = Arrangement.spacedBy(Space.m)) {
            val pinned = state.pinned.ifEmpty {
                // First launch with no pins: show what the server suggests (nearby or popular).
                (state.feed as? Loadable.Ready)?.value?.pinned.orEmpty().map { f ->
                    PinnedAirport(f.id, KnownAirports.code(f.airportIcao), KnownAirports.city(f.airportIcao).ifEmpty { f.label }, f.listeners ?: 0, f.status == "live")
                }
            }
            items(pinned, key = { it.feedId }) { p ->
                AirportCard(p.code, p.city, p.listeners, p.live, onClick = { nav.player(p.feedId) }, onLongClick = { vm.unpin(p.feedId) })
            }
            item {
                Box(
                    Modifier.width(96.dp).height(92.dp).comicPanel(fill = SquelchColors.CyanTint)
                        .tap("Pin an airport") { nav.search() },
                    contentAlignment = Alignment.Center,
                ) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally) {
                        Icon(Icons.Filled.Add, null, tint = SquelchColors.Ink)
                        Text("Pin", style = SquelchType.LabelLg, color = SquelchColors.Ink)
                    }
                }
            }
        }
    }
    when (val f = state.feed) {
        Loadable.Loading -> items(3) { SkeletonPanel(Modifier.padding(horizontal = Space.Gutter).fillMaxWidth()) }
        is Loadable.Failed -> item { ProblemPanel(if (f.offline) "Heads up…" else "Hmm…", f.message, Modifier.padding(horizontal = Space.Gutter).fillMaxWidth(), "Try again", vm::refresh) }
        is Loadable.Ready -> {
            val sections = f.value.sections.orEmpty().filter { !it.cards.isNullOrEmpty() }
            if (sections.isEmpty()) {
                item {
                    ProblemPanel("Quiet skies…", "Nothing notable in the last few hours. Pick an airport and listen live.", Modifier.padding(horizontal = Space.Gutter).fillMaxWidth())
                }
            }
            sections.forEach { section ->
                item(key = "t-${section.id}") { SectionTitle(section.title ?: "", Modifier.padding(horizontal = Space.Gutter)) }
                val cards = section.cards.orEmpty()
                if (section.id == "happening_now") {
                    cards.firstOrNull()?.let { top ->
                        item(key = "top-${top.id}") { EventCard(top, { nav.replay(feedId = top.feedId, eventId = top.id) }, Modifier.padding(horizontal = Space.Gutter).fillMaxWidth()) }
                    }
                    cards.drop(1).chunked(2).forEachIndexed { i, pair ->
                        item(key = "pair-${section.id}-$i") {
                            Row(Modifier.padding(horizontal = Space.Gutter), horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                                pair.forEach { e -> EventCard(e, { nav.replay(feedId = e.feedId, eventId = e.id) }, Modifier.weight(1f), compact = true) }
                                if (pair.size == 1) Box(Modifier.weight(1f))
                            }
                        }
                    }
                } else {
                    cards.forEach { e ->
                        item(key = "${section.id}-${e.id}") {
                            EventCard(e, { nav.replay(feedId = e.feedId, eventId = e.id) }, Modifier.padding(horizontal = Space.Gutter).fillMaxWidth(), compact = section.id == "banter")
                        }
                    }
                }
            }
            item {
                Column(Modifier.padding(horizontal = Space.Gutter).fillMaxWidth().comicPanel().padding(Space.m), verticalArrangement = Arrangement.spacedBy(Space.s)) {
                    Text("Learn ATC", style = SquelchType.CodeMd, color = SquelchColors.Ink)
                    Text("Short lessons that teach you to follow the radio, one call at a time.", style = SquelchType.Body, color = SquelchColors.Muted)
                    ComicButton("Play a lesson", nav::lessons, kind = ButtonKind.SECONDARY)
                }
            }
        }
    }
}

private fun androidx.compose.foundation.lazy.LazyListScope.nearTab(state: HomeState, nav: AppNavigator, vm: HomeViewModel) {
    item {
        Column(Modifier.padding(horizontal = Space.Gutter)) {
            LoadableContent(state.near ?: Loadable.Loading, vm::loadNear) { feeds ->
                val groups = feedsByAirport(feeds)
                if (groups.isEmpty()) {
                    ProblemPanel("Nothing nearby…", "No airports on air within reach yet.", Modifier.fillMaxWidth(), "Request your airport") { nav.airportRequest() }
                }
                Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
                    groups.forEach { (icao, list) ->
                        val f = list.first()
                        Row(
                            Modifier.fillMaxWidth().comicPanel().tap("Listen to ${f.label}") { nav.player(f.id) }.padding(Space.m),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(KnownAirports.code(icao), style = SquelchType.CodeLg, color = SquelchColors.Ink, modifier = Modifier.width(84.dp))
                            Column(Modifier.weight(1f)) {
                                Text(f.facility?.name ?: f.label, style = SquelchType.Body, color = SquelchColors.Ink)
                                Text(
                                    listOfNotNull(f.distanceKm?.let { "${it.toInt()} km" }, "${list.size} channels", "${Format.count(list.sumOf { it.listeners ?: 0 })} listening").joinToString(" · "),
                                    style = SquelchType.Label,
                                    color = SquelchColors.Muted,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun androidx.compose.foundation.lazy.LazyListScope.alertsTab(state: HomeState, nav: AppNavigator) {
    val alerts = state.alerts
    if (state.feed is Loadable.Loading) {
        items(2) { SkeletonPanel(Modifier.padding(horizontal = Space.Gutter).fillMaxWidth()) }
        return
    }
    if (alerts.isEmpty()) {
        item {
            ProblemPanel(
                "No alerts yet.",
                "We'll tell you when something happens at ${state.homeAirport?.let { KnownAirports.code(it) } ?: "your home airport"}.",
                Modifier.padding(horizontal = Space.Gutter).fillMaxWidth(),
            )
        }
        return
    }
    items(alerts, key = { it.id ?: it.hashCode().toString() }) { e ->
        Row(
            Modifier.padding(horizontal = Space.Gutter).fillMaxWidth().comicPanel().tap("Replay ${e.title}") { nav.replay(feedId = e.feedId, eventId = e.id) }
                .semantics(mergeDescendants = true) { contentDescription = "${Format.eventTypeLabel(e.type)}: ${e.title}" }
                .padding(Space.m),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                Modifier.background(if (e.severity == "high") SquelchColors.Red else SquelchColors.GoldTint, androidx.compose.foundation.shape.RoundedCornerShape(6.dp))
                    .padding(horizontal = 6.dp, vertical = 2.dp),
            ) { Text(Format.eventTypeLabel(e.type), style = SquelchType.Label, color = if (e.severity == "high") SquelchColors.White else SquelchColors.Ink) }
            Column(Modifier.weight(1f).padding(start = Space.m)) {
                Text(e.title.orEmpty(), style = SquelchType.Body, color = SquelchColors.Ink)
                Text(
                    listOfNotNull(e.airportIcao?.let { KnownAirports.code(it) }, Format.age(com.example.squelch.domain.parseInstant(e.publishedAt ?: e.detectedAt))).joinToString(" · "),
                    style = SquelchType.Label,
                    color = SquelchColors.Muted,
                )
            }
        }
    }
}
