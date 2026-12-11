package com.example.squelch.ui.screens.follow

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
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
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.Notes
import androidx.compose.material.icons.filled.Flight
import androidx.compose.material3.Icon
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameMillis
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke as DrawStroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.FollowRules
import com.example.squelch.domain.Format
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.domain.parseInstant
import com.example.squelch.ui.components.AirPill
import com.example.squelch.ui.components.AirState
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.ProblemPanel
import com.example.squelch.ui.components.RollingNumber
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.Waveform
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.map.AircraftTag
import com.example.squelch.ui.map.BalloonLayer
import com.example.squelch.ui.map.CameraCommand
import com.example.squelch.ui.map.HaloRings
import com.example.squelch.ui.map.MapAttribution
import com.example.squelch.ui.map.MapStyle
import com.example.squelch.ui.map.NightMap
import com.example.squelch.ui.map.TrailLine
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Shadow
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import kotlinx.coroutines.delay

private const val VIOLET_HEX = "#8E7CFF"

@Composable
fun FollowScreen(container: AppContainer, nav: AppNavigator, icao24: String) {
    val vm: FollowViewModel = viewModel(key = "follow:$icao24") { FollowViewModel(container, icao24) }
    val state by vm.state.collectAsStateWithLifecycle()
    val playing by container.audio.state.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val styleJson = remember { MapStyle.load(context) }
    var camera by remember { mutableStateOf<CameraCommand?>(null) }
    var pannedAt by remember { mutableLongStateOf(0L) }
    var nowMs by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(Unit) {
        while (true) withFrameMillis { nowMs = System.currentTimeMillis() }
    }
    // Keep the camera on the aircraft unless the user moved the map (a chip brings it back).
    val last = state.trail.lastOrNull()
    LaunchedEffect(last, pannedAt) {
        if (last == null) return@LaunchedEffect
        if (pannedAt != 0L) return@LaunchedEffect
        camera = CameraCommand(last.first, last.second)
    }
    // Free follow limit: paywall sheet over the map, closable; follow stops, map stays.
    var paywallShown by remember { mutableStateOf(false) }
    LaunchedEffect(state.limitReached) {
        if (state.limitReached && !paywallShown) {
            paywallShown = true
            delay(300)
            nav.paywall(PaywallTrigger.FOLLOW_LIMIT, state.callsign)
        }
    }

    if (state.loading) {
        Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            SkeletonPanel(Modifier.fillMaxWidth().weight(1f), lines = 1)
            SkeletonPanel(Modifier.fillMaxWidth(), lines = 4)
        }
        return
    }
    val a = state.aircraft
    val start = last ?: a?.position?.let { p -> if (p.lat != null && p.lon != null) p.lat!! to p.lon!! else null }
    if (a == null || start == null) {
        Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            ProblemPanel("Hmm…", state.error ?: "We can't see this aircraft right now.", Modifier.fillMaxWidth(), "Back", nav::back)
        }
        return
    }

    val density = LocalDensity.current
    val sheetHeight = 300.dp
    val trails = remember(state.trail) { listOf(TrailLine(icao24, state.trail, VIOLET_HEX, 3.5f)) }

    Box(Modifier.fillMaxSize().background(SquelchColors.Map.Water)) {
        NightMap(
            styleJson = styleJson,
            initialLat = start.first,
            initialLon = start.second,
            interpolator = vm.interpolator,
            modifier = Modifier.fillMaxSize(),
            initialZoom = 10.5,
            trails = trails,
            camera = camera,
            bottomInsetPx = with(density) { sheetHeight.roundToPx() },
            onAircraftTap = { if (it != icao24) nav.follow(it) },
            onUserGesture = { pannedAt = System.currentTimeMillis() },
        ) { projector ->
            projector.aircraftScreen(icao24)?.let { at ->
                HaloRings(at, SquelchColors.Violet)
                AircraftTag(at, state.callsign, SquelchColors.Violet, "following")
            }
            BalloonLayer(
                balloons = state.balloons,
                projector = projector,
                towerLat = null,
                towerLon = null,
                topSafe = 150.dp,
                bottomSafe = sheetHeight + 12.dp,
                playheadWallMs = container.audio.playheadWallClockMs(),
                nowMs = nowMs,
                fallbackLagMs = (playing?.delaySeconds ?: 0) * 1000L,
                catchingUp = false,
                followedIcao = icao24,
            )
            MapAttribution(bottomPadding = sheetHeight + 4.dp)
        }

        Column(Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s), verticalArrangement = Arrangement.spacedBy(Space.s)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
                Spacer(Modifier.width(Space.s))
                Text(
                    if (state.following) "Following ${state.callsign}" else state.callsign,
                    style = SquelchType.LabelLg,
                    color = SquelchColors.Ink,
                    modifier = Modifier.comicPanel(fill = SquelchColors.VioletTint, radius = Radius.Button).padding(horizontal = Space.m, vertical = Space.s).semantics { heading() },
                )
                Spacer(Modifier.weight(1f))
                if (state.feed != null) AirPill(if (state.followState == "gap") AirState.STATIC else AirState.ON_AIR)
            }
            if (pannedAt != 0L) {
                Chip("Back to ${state.callsign}", fill = SquelchColors.VioletTint, onClick = { pannedAt = 0L })
            }
            state.handoff?.let { CaptionBox("Meanwhile…", it) }
            FollowRules.stateCaption(state.followState, state.callsign, state.toLabel, state.etaSeconds, state.lastSeenAt?.let { Format.age(it) })?.let { (label, text) ->
                CaptionBox(label, text)
            }
            if (state.limitReached) {
                CaptionBox("Free follow ended.", "Premium follows ${state.callsign} all the way to the gate.") {
                    Chip("Go Premium", fill = SquelchColors.GoldTint, onClick = { nav.paywall(PaywallTrigger.FOLLOW_LIMIT, state.callsign) })
                }
            }
        }

        // Follow sheet.
        Column(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().padding(horizontal = Space.s).navigationBarsPadding()
                .comicPanel(radius = Radius.Sheet).padding(Space.l),
            verticalArrangement = Arrangement.spacedBy(Space.m),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.size(48.dp).comicPanel(fill = SquelchColors.VioletTint, radius = Radius.Button, shadow = Shadow.Small), contentAlignment = Alignment.Center) {
                    Icon(Icons.Filled.Flight, contentDescription = null, tint = SquelchColors.Ink)
                }
                Spacer(Modifier.width(Space.m))
                Column(Modifier.weight(1f)) {
                    Text(state.callsign, style = SquelchType.Title.copy(fontSize = SquelchType.Title.fontSize * 0.9f), color = SquelchColors.Ink)
                    val route = listOfNotNull(a.typeCode, listOfNotNull(a.origin, a.destination).joinToString(" → ").ifBlank { null }).joinToString(" · ")
                    if (route.isNotBlank()) Text(route, style = SquelchType.Label, color = SquelchColors.Muted)
                }
                Switch(
                    checked = state.following,
                    onCheckedChange = vm::setFollowing,
                    colors = SwitchDefaults.colors(checkedTrackColor = SquelchColors.Violet, checkedThumbColor = SquelchColors.Paper),
                    modifier = Modifier.semantics {
                        contentDescription = "Following"
                        stateDescription = if (state.following) "On" else "Off"
                    },
                )
            }
            Row(horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                StatBox("Ground speed", state.speeds.lastOrNull()?.let { "${it.toInt()}" } ?: "—", "kt", state.speeds, Modifier.weight(1f))
                StatBox("Altitude", state.altitudes.lastOrNull()?.let { Format.count(it) } ?: Format.count(a.position?.altFt), "ft", state.altitudes.map { it.toDouble() }, Modifier.weight(1f))
            }
            a.summary?.let { summary ->
                Text(
                    "$summary · ${Format.age(parseInstant(a.summaryAt))}",
                    style = SquelchType.Body,
                    color = SquelchColors.Ink,
                    maxLines = 2,
                )
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Waveform(playing?.isPlaying == true && playing?.feed?.id == state.feed?.id, Modifier.size(width = 36.dp, height = 20.dp))
                Spacer(Modifier.width(Space.s))
                Text(
                    state.feed?.let { "${it.label} ${Format.frequency(it.frequencyMhz)}" } ?: "Finding the right channel…",
                    style = SquelchType.LabelLg,
                    color = SquelchColors.Ink,
                    modifier = Modifier.weight(1f),
                    maxLines = 1,
                )
                ComicButton("Flight log", { nav.flightLog(icao24) }, kind = ButtonKind.SECONDARY, icon = Icons.AutoMirrored.Filled.Notes)
            }
        }
    }
}

@Composable
private fun StatBox(label: String, value: String, unit: String, history: List<Double>, modifier: Modifier = Modifier) {
    Column(
        modifier.comicPanel(fill = SquelchColors.Paper, radius = Radius.Button, shadow = Shadow.Small).padding(Space.m)
            .semantics(mergeDescendants = true) { contentDescription = "$label $value $unit" },
    ) {
        Text(label.uppercase(), style = SquelchType.Label, color = SquelchColors.Muted)
        Row(verticalAlignment = Alignment.Bottom) {
            RollingNumber(value, SquelchType.CodeMd, SquelchColors.Ink)
            Spacer(Modifier.width(Space.xs))
            Text(unit, style = SquelchType.Label, color = SquelchColors.Muted, modifier = Modifier.padding(bottom = 3.dp))
        }
        Sparkline(history, Modifier.fillMaxWidth().height(18.dp))
    }
}

@Composable
private fun Sparkline(values: List<Double>, modifier: Modifier = Modifier) {
    Canvas(modifier.background(SquelchColors.VioletTint.copy(alpha = 0.4f), RoundedCornerShape(4.dp))) {
        if (values.size < 2) return@Canvas
        val min = values.min()
        val span = (values.max() - min).takeIf { it > 0 } ?: 1.0
        val path = Path()
        values.forEachIndexed { i, v ->
            val p = Offset(size.width * i / (values.size - 1), size.height - (size.height * ((v - min) / span)).toFloat())
            if (i == 0) path.moveTo(p.x, p.y) else path.lineTo(p.x, p.y)
        }
        drawPath(path, SquelchColors.Violet, style = DrawStroke(width = 2.dp.toPx()))
    }
}
