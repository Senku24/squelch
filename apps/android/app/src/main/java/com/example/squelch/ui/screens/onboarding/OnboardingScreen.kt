package com.example.squelch.ui.screens.onboarding

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Shadow as TextShadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.core.prefs.PinnedAirport
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.push.SquelchMessagingService
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.Dot
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.LoadableContent
import com.example.squelch.ui.components.MapThumbnail
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.toFailed
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.screens.common.KnownAirports
import com.example.squelch.ui.screens.common.currentCoarseLocation
import com.example.squelch.ui.screens.common.feedsByAirport
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Feed
import com.squelch.contracts.Market
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/** One coverage row: an airport and the feed we will start on. */
data class CoverageRow(val icao: String, val code: String, val name: String, val distanceKm: Double?, val feed: Feed?, val live: Boolean, val aircraft: Int? = null)

data class OnboardingState(
    val step: Int = 1,
    val located: Boolean = false,
    val coverage: Loadable<List<CoverageRow>> = Loadable.Loading,
    /** True when nothing is within 300 km (rows are then the most-listened airports). */
    val noneNearby: Boolean = false,
    val edition: Market = Market.US,
    val starting: Boolean = false,
    val chosen: CoverageRow? = null,
)

class OnboardingViewModel(private val c: AppContainer) : ViewModel() {
    private val _state = MutableStateFlow(OnboardingState(edition = c.access.value.edition))
    val state: StateFlow<OnboardingState> = _state.asStateFlow()

    init {
        load(null)
    }

    fun load(location: Pair<Double, Double>?) {
        _state.update { it.copy(coverage = Loadable.Loading, located = location != null, edition = c.access.value.edition) }
        viewModelScope.launch {
            val edition = c.access.value.edition
            runCatching {
                if (edition == Market.UK || edition == Market.IN) {
                    // No local audio in these editions: show live traffic counts instead.
                    KnownAirports.forEdition(edition).take(3).map { a ->
                        val count = runCatching { c.api.search(a.icao, "airports").airports.firstOrNull()?.aircraftInAir }.getOrNull()
                        CoverageRow(a.icao, a.code, a.name, null, null, live = true, aircraft = count)
                    } to false
                } else {
                    val near = location?.let { (lat, lon) -> c.api.feeds(near = "$lat,$lon", limit = 30) }.orEmpty()
                    val within = near.filter { (it.distanceKm ?: Double.MAX_VALUE) <= 300.0 }
                    val source = within.ifEmpty { c.api.feeds(limit = 30).sortedByDescending { it.listeners ?: 0 } }
                    val rows = feedsByAirport(source).take(3).map { (icao, feeds) ->
                        val f = feeds.first()
                        CoverageRow(icao, KnownAirports.code(icao), f.facility?.name ?: f.label, f.distanceKm, f, f.status == "live")
                    }
                    rows to (location != null && within.isEmpty())
                }
            }.onSuccess { (rows, none) ->
                _state.update { it.copy(coverage = Loadable.Ready(rows), noneNearby = none || location == null && false) }
            }.onFailure { e -> _state.update { it.copy(coverage = e.toFailed()) } }
        }
    }

    /** "Start listening free": home airport = chosen airport, audio starts now (no paywall), then step 2. */
    fun start(row: CoverageRow?) {
        val r = row ?: (state.value.coverage as? Loadable.Ready)?.value?.firstOrNull() ?: return
        _state.update { it.copy(starting = true, chosen = r) }
        viewModelScope.launch {
            r.feed?.let { f ->
                c.prefs.setHome(f.id, r.icao)
                c.prefs.pin(PinnedAirport(f.id, r.code, KnownAirports.city(r.icao).ifEmpty { r.name }, f.listeners ?: 0, r.live))
                runCatching { c.api.setHomeFeed(f.id) }
                runCatching { c.sessions.ensure(force = true) } // new home_feed_id claim: real-time at home
                runCatching { c.audio.play(f) }
            }
            _state.update { it.copy(starting = false, step = 2) }
        }
    }

    /** Skip: Home with the nearest (or most-listened) airport pinned. */
    fun skip(onDone: () -> Unit) {
        viewModelScope.launch {
            (state.value.coverage as? Loadable.Ready)?.value?.firstOrNull()?.let { r ->
                r.feed?.let { f -> c.prefs.pin(PinnedAirport(f.id, r.code, KnownAirports.city(r.icao).ifEmpty { r.name }, f.listeners ?: 0, r.live)) }
            }
            c.prefs.setOnboardingDone()
            onDone()
        }
    }

    fun finish(notificationsAllowed: Boolean, onDone: (String?) -> Unit) {
        viewModelScope.launch {
            c.prefs.setOnboardingDone()
            if (notificationsAllowed) SquelchMessagingService.enable(c.app) { c.api.registerPushToken(it) }
            onDone(state.value.chosen?.feed?.id)
        }
    }
}

@Composable
fun OnboardingScreen(container: AppContainer, nav: AppNavigator) {
    val vm: OnboardingViewModel = viewModel { OnboardingViewModel(container) }
    val state by vm.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val locationPermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) vm.viewModelScope.launch { vm.load(currentCoarseLocation(context)) }
    }
    val notificationPermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        vm.finish(granted) { nav.finishOnboarding(it) }
    }
    LaunchedEffect(Unit) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.ACCESS_COARSE_LOCATION) == PackageManager.PERMISSION_GRANTED) {
            vm.load(currentCoarseLocation(context))
        }
    }
    val editionNoAudio = state.edition == Market.UK || state.edition == Market.IN

    Column(
        Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().navigationBarsPadding()
            .verticalScroll(rememberScrollState()).padding(Space.Gutter),
        verticalArrangement = Arrangement.spacedBy(Space.l),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.comicPanel(radius = 10.dp, shadow = 2.dp).padding(horizontal = 10.dp, vertical = 4.dp)) {
                Text("Step ${state.step} of 2", style = SquelchType.Label, color = SquelchColors.Ink)
            }
            Spacer(Modifier.weight(1f))
            if (state.step == 1) ComicButton("Skip", { vm.skip { nav.home() } }, kind = ButtonKind.SECONDARY)
        }
        if (state.step == 1) {
            Text(
                "Hear the tower. See the plane. Read every word.",
                style = SquelchType.Display.copy(fontSize = 46.sp, shadow = TextShadow(SquelchColors.InkShadow, Offset(4f, 4f), 0f)),
                color = SquelchColors.OnBase,
                modifier = Modifier.semantics { heading() },
            )
            ComicStrip()
            CoveragePanel(state, editionNoAudio, onAskLocation = { locationPermission.launch(Manifest.permission.ACCESS_COARSE_LOCATION) }, onRetry = { vm.load(null) }, onPick = vm::start)
            if (editionNoAudio) {
                val first = (state.coverage as? Loadable.Ready)?.value?.firstOrNull()
                ComicButton("Open the live map", {
                    vm.finish(false) { _ -> }
                    nav.home()
                    if (first != null) nav.player(feedId = "", mapOnly = true, airportIcao = first.icao)
                }, Modifier.fillMaxWidth())
            } else {
                ComicButton("Start listening free", { vm.start(null) }, Modifier.fillMaxWidth(), loading = state.starting, enabled = state.coverage is Loadable.Ready)
                ComicButton("Pick another airport", {
                    vm.skip { nav.search() }
                }, Modifier.fillMaxWidth(), kind = ButtonKind.SECONDARY)
                if (state.noneNearby) {
                    ComicButton("Request your airport", { vm.skip { nav.airportRequest() } }, Modifier.fillMaxWidth(), kind = ButtonKind.SECONDARY)
                }
            }
        } else {
            val code = state.chosen?.code ?: "your airport"
            Text("Get Mayday alerts for $code", style = SquelchType.Display.copy(fontSize = 42.sp), color = SquelchColors.OnBase, modifier = Modifier.semantics { heading() })
            Text(
                "We tell you when something happens at $code: emergencies, go-arounds, bird strikes. Five alerts a day at most, quiet at night.",
                style = SquelchType.Body,
                color = SquelchColors.OnBaseMuted,
            )
            ComicButton("Allow", {
                if (Build.VERSION.SDK_INT >= 33) notificationPermission.launch(Manifest.permission.POST_NOTIFICATIONS) else vm.finish(true) { nav.finishOnboarding(it) }
            }, Modifier.fillMaxWidth())
            ComicButton("Not now", { vm.finish(false) { nav.finishOnboarding(it) } }, Modifier.fillMaxWidth(), kind = ButtonKind.SECONDARY)
        }
    }
}

@Composable
private fun ComicStrip() {
    val panels = listOf(
        "Tower talks" to "Live from the airport",
        "Plane answers" to "It lights up on the map",
        "You hear it" to "About 3 s behind real life",
    )
    Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
        panels.forEachIndexed { i, (title, sub) ->
            Column(Modifier.weight(1f).comicPanel().semantics(mergeDescendants = true) { contentDescription = "$title. $sub" }) {
                MapThumbnail(emergency = false, modifier = Modifier.fillMaxWidth().height(70.dp))
                Column(Modifier.padding(8.dp)) {
                    Text(title, style = SquelchType.Section.copy(fontSize = 16.sp), color = SquelchColors.Ink)
                    Text(sub, style = SquelchType.Label, color = SquelchColors.Muted)
                }
            }
        }
    }
}

@Composable
private fun CoveragePanel(state: OnboardingState, editionNoAudio: Boolean, onAskLocation: () -> Unit, onRetry: () -> Unit, onPick: (CoverageRow) -> Unit) {
    Column(Modifier.fillMaxWidth().comicPanel().padding(Space.m), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        val rows = (state.coverage as? Loadable.Ready)?.value.orEmpty()
        val title = when {
            editionNoAudio -> "Live traffic near you"
            state.noneNearby -> "Nothing on air within 300 km yet"
            state.located -> "${rows.size} airports near you are on air"
            else -> "Popular right now"
        }
        Text(title, style = SquelchType.Headline, color = SquelchColors.Ink)
        if (!state.located && !editionNoAudio) {
            Text(
                "Find live airports near you",
                style = SquelchType.Body.copy(color = SquelchColors.Ink),
                modifier = Modifier.clickable(role = Role.Button, onClick = onAskLocation).background(SquelchColors.CyanTint, RoundedCornerShape(8.dp)).padding(8.dp),
            )
        }
        LoadableContent(state.coverage, onRetry) { list ->
            list.forEach { r ->
                Row(
                    Modifier.fillMaxWidth().clickable(enabled = r.feed != null, role = Role.Button) { onPick(r) }.padding(vertical = 6.dp)
                        .semantics(mergeDescendants = true) {},
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(r.code, style = SquelchType.CodeMd, color = SquelchColors.Ink, modifier = Modifier.width(64.dp))
                    Column(Modifier.weight(1f)) {
                        Text(r.name, style = SquelchType.Body, color = SquelchColors.Ink)
                        val sub = when {
                            r.aircraft != null -> "${Format.count(r.aircraft)} aircraft in the air"
                            r.distanceKm != null -> "${r.distanceKm.toInt()} km away"
                            else -> ""
                        }
                        if (sub.isNotEmpty()) Text(sub, style = SquelchType.Label, color = SquelchColors.Muted)
                    }
                    Dot(if (r.live) SquelchColors.Red else SquelchColors.Muted)
                    Spacer(Modifier.width(4.dp))
                    Text(if (r.live) "Live" else "Off air", style = SquelchType.Label, color = SquelchColors.Ink)
                }
            }
        }
    }
}
