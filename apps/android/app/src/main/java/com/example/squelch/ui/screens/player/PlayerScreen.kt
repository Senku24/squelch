package com.example.squelch.ui.screens.player

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.Notes
import androidx.compose.material.icons.filled.MyLocation
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.ViewInAr
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameMillis
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.domain.HighlightRules
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.ui.components.AirPill
import com.example.squelch.ui.components.AirState
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.ProblemPanel
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.Waveform
import com.example.squelch.ui.components.WellSwitch
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.map.AircraftTag
import com.example.squelch.ui.map.BalloonLayer
import com.example.squelch.ui.map.CameraCommand
import com.example.squelch.ui.map.HaloRings
import com.example.squelch.ui.map.MapAttribution
import com.example.squelch.ui.map.MapStyle
import com.example.squelch.ui.map.NightMap
import com.example.squelch.ui.map.TowerIcon
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.nav.PlayerRoute
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import kotlinx.coroutines.delay

/** How long auto-camera stays paused after the user drags the map (SCREENS §3). */
private const val GESTURE_PAUSE_MS = 10_000L

/** Captions this far behind the audio show "Words catching up". */
private const val CATCHING_UP_MS = 4_000L

@Composable
fun PlayerScreen(container: AppContainer, nav: AppNavigator, route: PlayerRoute) {
    val vm: PlayerViewModel = viewModel(key = "player:${route.feedId}:${route.airportIcao}") {
        PlayerViewModel(container, route.feedId, route.mapOnly, route.airportIcao)
    }
    val state by vm.state.collectAsStateWithLifecycle()
    val access by container.access.collectAsStateWithLifecycle()
    val playing by container.audio.state.collectAsStateWithLifecycle()
    val delays by container.realtime.delays.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val styleJson = remember { MapStyle.load(context) }
    var threeD by rememberSaveable { mutableStateOf(false) }
    var camera by remember { mutableStateOf<CameraCommand?>(null) }

    // Frame clock for balloons (word reveal) and auto-camera checks.
    var nowMs by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(Unit) {
        while (true) {
            withFrameMillis { nowMs = System.currentTimeMillis() }
        }
    }

    // Auto-camera: ease to the talking aircraft unless the user moved the map in the last 10 s.
    val halo = HighlightRules.haloTarget(state.highlight, vm.interpolator.ids())
    LaunchedEffect(halo, state.userPannedAtMs) {
        if (halo == null) return@LaunchedEffect
        val wait = state.userPannedAtMs + GESTURE_PAUSE_MS - System.currentTimeMillis()
        if (wait > 0) delay(wait)
        vm.interpolator.frames(System.currentTimeMillis()).firstOrNull { it.icao24 == halo }?.let { camera = CameraCommand(it.lat, it.lon) }
    }

    if (state.loading) {
        Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            SkeletonPanel(Modifier.fillMaxWidth().weight(1f), lines = 1)
            SkeletonPanel(Modifier.fillMaxWidth(), lines = 3)
        }
        return
    }
    val lat = state.lat
    val lon = state.lon
    if (lat == null || lon == null) {
        Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            ProblemPanel("Hmm…", state.error ?: "We couldn't find this airport.", Modifier.fillMaxWidth(), "Try again") { vm.retry() }
        }
        return
    }

    val feed = state.feed
    val airState = when (state.feedState) {
        "degraded" -> AirState.STATIC
        "offline" -> AirState.OFF_AIR
        else -> AirState.ON_AIR
    }
    val behind = feed != null && ((delays["feed:${feed.id}"] ?: playing?.delaySeconds ?: 0) > 0 || !access.isRealtime(feed.id))
    val density = LocalDensity.current
    val sheetHeightDp = if (state.mapOnly) 150.dp else 210.dp
    val playhead = container.audio.playheadWallClockMs()
    val catchingUp = state.balloons.any { b -> !b.final && b.words != null && playhead != null && b.startTs != null && playhead - b.startTs.toEpochMilli() > CATCHING_UP_MS + (b.words.lastOrNull()?.t1Ms ?: 0) }

    Box(Modifier.fillMaxSize().background(SquelchColors.Map.Water)) {
        NightMap(
            styleJson = styleJson,
            initialLat = lat,
            initialLon = lon,
            interpolator = vm.interpolator,
            modifier = Modifier.fillMaxSize(),
            threeD = threeD,
            camera = camera,
            bottomInsetPx = with(density) { sheetHeightDp.roundToPx() },
            onAircraftTap = { nav.follow(it) },
            onUserGesture = vm::onUserGesture,
        ) { projector ->
            projector.toScreen(lat, lon)?.let { TowerIcon(at = it) }
            if (halo != null) {
                projector.aircraftScreen(halo)?.let { at ->
                    val color = if (state.highlight?.state == "addressed") SquelchColors.Cyan else SquelchColors.White
                    HaloRings(at, color)
                    val cs = vm.interpolator.frames(nowMs).firstOrNull { it.icao24 == halo }?.callsign
                    if (!cs.isNullOrBlank()) AircraftTag(at, Format.callsign(cs), color, state.highlight?.state ?: "transmitting")
                }
            }
            BalloonLayer(
                balloons = state.balloons.takeLast(2),
                projector = projector,
                towerLat = lat,
                towerLon = lon,
                topSafe = 110.dp,
                bottomSafe = sheetHeightDp + 12.dp,
                playheadWallMs = playhead,
                nowMs = nowMs,
                fallbackLagMs = (playing?.delaySeconds ?: 0) * 1000L,
                catchingUp = catchingUp,
            )
            MapAttribution(bottomPadding = sheetHeightDp + 4.dp)
        }

        // Header: back, airport chip, pill; right column 3D and recenter.
        Row(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s), verticalAlignment = Alignment.Top) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            Spacer(Modifier.width(Space.s))
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Space.xs)) {
                Text(
                    state.airportName.ifBlank { state.airportIcao.orEmpty() },
                    style = SquelchType.LabelLg,
                    color = SquelchColors.Ink,
                    modifier = Modifier.comicPanel(radius = Radius.Button).padding(horizontal = Space.m, vertical = Space.s).semantics { heading() },
                )
                if (!state.mapOnly) AirPill(airState)
            }
            Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                ComicIconButton(Icons.Filled.ViewInAr, if (threeD) "Flat map" else "3D map", { threeD = !threeD }, fill = if (threeD) SquelchColors.Cyan else SquelchColors.Paper)
                if (state.userPannedAtMs != 0L && nowMs - state.userPannedAtMs < GESTURE_PAUSE_MS * 6) {
                    ComicIconButton(Icons.Filled.MyLocation, "Recenter on speaker", {
                        vm.recenter()
                        val target = halo?.let { h -> vm.interpolator.frames(System.currentTimeMillis()).firstOrNull { it.icao24 == h } }
                        camera = if (target != null) CameraCommand(target.lat, target.lon) else CameraCommand(lat, lon)
                    })
                }
            }
        }

        // Bottom sheet.
        Column(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().padding(horizontal = Space.s).navigationBarsPadding()
                .comicPanel(radius = Radius.Sheet).padding(Space.l),
            verticalArrangement = Arrangement.spacedBy(Space.m),
        ) {
            if (state.mapOnly || feed == null) {
                MapOnlySheet(state, nav)
            } else {
                when (airState) {
                    AirState.STATIC -> CaptionBox("Heads up…", "the receiver is noisy right now.")
                    AirState.OFF_AIR -> CaptionBox("Back soon.", state.lastHeardAt?.let { "Last heard ${Format.age(it)}." } ?: "This channel is off air right now.")
                    AirState.ON_AIR -> Unit
                }
                state.error?.let { CaptionBox("Hmm…", it) { Chip("Retry", onClick = { vm.retry() }) } }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    val isPlaying = playing?.feed?.id == feed.id && playing?.isPlaying == true
                    ComicIconButton(
                        if (isPlaying) Icons.Filled.Pause else Icons.Filled.PlayArrow,
                        if (isPlaying) "Pause" else "Play",
                        {
                            if (playing?.feed?.id == feed.id) container.audio.togglePause() else vm.retry()
                        },
                        fill = SquelchColors.Cyan,
                    )
                    Spacer(Modifier.width(Space.m))
                    Column(Modifier.weight(1f)) {
                        Text(feed.label, style = SquelchType.CodeMd, color = SquelchColors.Ink, maxLines = 1)
                        Text(
                            "${Format.frequency(feed.frequencyMhz)} · ${Format.count(state.listeners)} listening",
                            style = SquelchType.Label,
                            color = SquelchColors.Muted,
                        )
                    }
                    Waveform(playing?.isPlaying == true, Modifier.size(width = 44.dp, height = 24.dp))
                    Spacer(Modifier.width(Space.s))
                    ComicIconButton(Icons.AutoMirrored.Filled.Notes, "Transcript", { nav.transcript(feed.id, halo) })
                }
                if (behind) {
                    Chip(
                        "60 s behind · Go live",
                        fill = SquelchColors.GoldTint,
                        onClick = { nav.paywall(PaywallTrigger.GO_LIVE, state.airportName) },
                        modifier = Modifier.semantics { contentDescription = "Listening 60 seconds behind. Go live with Premium." },
                    )
                }
                if (state.channels.size > 1) {
                    val labels = state.channels.map { it.facility?.kind?.replaceFirstChar(Char::uppercase) ?: it.label }
                    val selected = state.channels.indexOfFirst { it.id == feed.id }.coerceAtLeast(0)
                    Box(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState())) {
                        WellSwitch(labels, selected, { i -> vm.selectChannel(state.channels[i]) })
                    }
                }
            }
        }
    }
}

@Composable
private fun MapOnlySheet(state: PlayerState, nav: AppNavigator) {
    Text("Live traffic", style = SquelchType.Section, color = SquelchColors.Ink)
    Text(
        "No live audio for this airport. You can still watch traffic and learn the radio.",
        style = SquelchType.Body,
        color = SquelchColors.Muted,
    )
    Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
        ComicButton("Lessons", nav::lessons, Modifier.weight(1f), kind = ButtonKind.SECONDARY)
        ComicButton("Listen to N. America", { nav.airport("KJFK") }, Modifier.weight(1f))
    }
    if (state.error != null) Text(state.error, style = SquelchType.Label, color = SquelchColors.Red)
}
