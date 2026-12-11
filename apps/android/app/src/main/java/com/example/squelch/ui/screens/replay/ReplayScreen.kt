package com.example.squelch.ui.screens.replay

import android.app.DownloadManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Environment
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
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
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Download
import androidx.compose.material.icons.filled.Forward10
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Replay10
import androidx.compose.material.icons.filled.Share
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameMillis
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.setProgress
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Capsule
import com.example.squelch.domain.Format
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.domain.SpeakerRole
import com.example.squelch.ui.components.BurstSticker
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.ProblemPanel
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.map.AircraftTag
import com.example.squelch.ui.map.BalloonLayer
import com.example.squelch.ui.map.HaloRings
import com.example.squelch.ui.map.MapAttribution
import com.example.squelch.ui.map.MapStyle
import com.example.squelch.ui.map.NightMap
import com.example.squelch.ui.map.TowerIcon
import com.example.squelch.ui.map.TrailLine
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.nav.ReplayRoute
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import kotlinx.coroutines.launch
import java.time.Instant

@Composable
fun ReplayScreen(container: AppContainer, nav: AppNavigator, route: ReplayRoute) {
    val vm: ReplayViewModel = viewModel(key = "replay:${route.feedId}:${route.eventId}:${route.clipSlug}:${route.atMs}") {
        ReplayViewModel(container, route.feedId, route.eventId, route.clipSlug, route.atMs)
    }
    val state by vm.state.collectAsStateWithLifecycle()
    val access by container.access.collectAsStateWithLifecycle()
    val config by container.config.collectAsStateWithLifecycle()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val styleJson = remember { MapStyle.load(context) }
    var nowMs by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(Unit) {
        while (true) withFrameMillis { nowMs = System.currentTimeMillis() }
    }
    LaunchedEffect(state.upgrade) {
        state.upgrade?.let {
            nav.paywall(it, state.event?.airportIcao)
            vm.consumeUpgrade()
        }
    }
    LaunchedEffect(state.shareUrl) {
        state.shareUrl?.let { url ->
            val send = Intent(Intent.ACTION_SEND).apply {
                type = "text/plain"
                putExtra(Intent.EXTRA_TEXT, listOfNotNull(state.event?.title, url).joinToString("\n"))
            }
            context.startActivity(Intent.createChooser(send, "Share this moment"))
            vm.consumeShare()
        }
    }

    if (state.loading) {
        Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            SkeletonPanel(Modifier.fillMaxWidth().weight(1f), lines = 1)
            SkeletonPanel(Modifier.fillMaxWidth(), lines = 3)
        }
        return
    }
    if (state.error != null) {
        Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            val blocked = state.blocked
            if (blocked != null) {
                CaptionBox("Psst…", state.error!!) { Chip("See plans", fill = SquelchColors.GoldTint, onClick = { nav.paywall(blocked, state.event?.airportIcao) }) }
            } else {
                ProblemPanel("Hmm…", state.error!!, Modifier.fillMaxWidth(), "Back", nav::back)
            }
        }
        return
    }
    if (state.clip != null && state.capsules.isEmpty()) {
        ClipOnly(state, vm, nav)
        return
    }

    val lat = state.lat
    val lon = state.lon
    val emergency = state.event?.type == "emergency"
    val density = LocalDensity.current
    val sheetHeight = 220.dp
    val trailColor = if (emergency) "#FF4A3D" else "#8E7CFF"
    val trails = remember(state.trail) { state.event?.icao24?.let { listOf(TrailLine(it, state.trail, trailColor, 3.5f)) } ?: emptyList() }

    Box(Modifier.fillMaxSize().background(SquelchColors.Map.Water)) {
        if (lat != null && lon != null) {
            NightMap(
                styleJson = styleJson,
                initialLat = lat,
                initialLon = lon,
                interpolator = vm.interpolator,
                modifier = Modifier.fillMaxSize(),
                trails = trails,
                bottomInsetPx = with(density) { sheetHeight.roundToPx() },
            ) { projector ->
                projector.toScreen(lat, lon)?.let { TowerIcon(it) }
                state.haloIcao?.let { h ->
                    projector.aircraftScreen(h)?.let { at ->
                        val color = if (emergency && h == state.event?.icao24) SquelchColors.Red else SquelchColors.White
                        HaloRings(at, color)
                        state.balloons.firstOrNull { it.anchor is com.example.squelch.domain.BalloonAnchor.Aircraft }?.speakerLabel?.let { cs ->
                            AircraftTag(at, Format.callsign(cs), color, "transmitting")
                        }
                    }
                }
                BalloonLayer(
                    balloons = state.balloons,
                    projector = projector,
                    towerLat = lat,
                    towerLon = lon,
                    topSafe = 150.dp,
                    bottomSafe = sheetHeight + 12.dp,
                    playheadWallMs = state.playheadMs,
                    nowMs = nowMs,
                    fallbackLagMs = 0,
                    catchingUp = false,
                )
                MapAttribution(bottomPadding = sheetHeight + 4.dp)
            }
        }
        if (emergency) BurstSticker("MAYDAY", Modifier.statusBarsPadding().padding(start = Space.Gutter, top = 72.dp))

        // Top panel.
        Column(
            Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s),
            verticalArrangement = Arrangement.spacedBy(Space.s),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
                Spacer(Modifier.width(Space.s))
                Column(Modifier.weight(1f).comicPanel(radius = Radius.Button).padding(horizontal = Space.m, vertical = Space.s)) {
                    val header = listOfNotNull("Replay", state.event?.airportIcao?.let { com.example.squelch.ui.screens.common.KnownAirports.code(it) } ?: state.feed?.label, state.event?.viewCount?.let { "${Format.count(it)} views" })
                    Text(header.joinToString(" · "), style = SquelchType.Label, color = SquelchColors.Muted)
                    state.event?.title?.let { Text(it, style = SquelchType.Headline, color = SquelchColors.Ink, maxLines = 2, modifier = Modifier.semantics { heading() }) }
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                state.feed?.let { f -> Chip("Back to live", fill = SquelchColors.Cyan, onClick = { nav.player(f.id) }) }
                val left = state.replaysLeft
                if (!access.isPremium && left != null) {
                    Chip("$left of ${config?.freeReplaysPerDay ?: 3} free replays left today", fill = SquelchColors.GoldTint)
                }
            }
            if (state.audioExpired) CaptionBox("Heads up…", "This clip is older than 30 days, so the audio is gone. Words and map still work.")
            state.message?.let { CaptionBox("Hmm…", it) }
        }

        // Sheet: timeline + controls.
        Column(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().padding(horizontal = Space.s).navigationBarsPadding()
                .comicPanel(radius = Radius.Sheet).padding(Space.l),
            verticalArrangement = Arrangement.spacedBy(Space.m),
        ) {
            Timeline(state.capsules, state.fromMs, state.toMs, state.playheadMs, vm::seekTo)
            Row {
                Text(Format.clock(Instant.ofEpochMilli(state.fromMs)), style = SquelchType.Label, color = SquelchColors.Muted)
                Spacer(Modifier.weight(1f))
                Text(Format.clock(Instant.ofEpochMilli(state.playheadMs)), style = SquelchType.LabelLg, color = SquelchColors.Red)
                Spacer(Modifier.weight(1f))
                Text(Format.clock(Instant.ofEpochMilli(state.toMs)), style = SquelchType.Label, color = SquelchColors.Muted)
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                ComicIconButton(Icons.Filled.Replay10, "Back 15 seconds", { vm.skip(-15_000) })
                ComicIconButton(if (state.playing) Icons.Filled.Pause else Icons.Filled.PlayArrow, if (state.playing) "Pause" else "Play", vm::togglePlay, fill = SquelchColors.Cyan)
                ComicIconButton(Icons.Filled.Forward10, "Forward 15 seconds", { vm.skip(15_000) })
                Spacer(Modifier.weight(1f))
                ComicIconButton(Icons.Filled.Download, "Download clip", {
                    if (!access.canDownloadClips()) {
                        nav.paywall(PaywallTrigger.DOWNLOAD)
                    } else {
                        scope.launch { vm.downloadUrl()?.let { download(context, it) } }
                    }
                })
                ComicIconButton(Icons.Filled.Share, if (state.sharing) "Making a link" else "Share this moment", { if (!state.sharing) vm.share() })
            }
        }
    }
}

/** Timeline strip: capsules (ink = ATC, white = pilot), red playhead; drag or tap to scrub. */
@Composable
private fun Timeline(capsules: List<Capsule>, fromMs: Long, toMs: Long, playheadMs: Long, onSeek: (Long) -> Unit) {
    val span = (toMs - fromMs).coerceAtLeast(1)
    fun msAt(x: Float, width: Int) = fromMs + (span * (x / width.coerceAtLeast(1))).toLong()
    Canvas(
        Modifier.fillMaxWidth().height(36.dp)
            .background(SquelchColors.WellTrack, androidx.compose.foundation.shape.RoundedCornerShape(8.dp))
            .pointerInput(fromMs, toMs) { detectTapGestures { onSeek(msAt(it.x, size.width)) } }
            .pointerInput(fromMs, toMs) { detectHorizontalDragGestures { change, _ -> onSeek(msAt(change.position.x, size.width)) } }
            .semantics {
                contentDescription = "Replay timeline"
                progressBarRangeInfo = ProgressBarRangeInfo((playheadMs - fromMs).toFloat() / span, 0f..1f)
                setProgress { f ->
                    onSeek(fromMs + (span * f).toLong())
                    true
                }
            },
    ) {
        val h = size.height
        capsules.forEach { c ->
            val x0 = size.width * (c.startMs - fromMs) / span
            val x1 = size.width * (c.endMs - fromMs) / span
            drawRoundRect(
                color = if (c.role == SpeakerRole.ATC) SquelchColors.Ink else SquelchColors.White,
                topLeft = Offset(x0.coerceAtLeast(0f), h * 0.25f),
                size = Size((x1 - x0).coerceAtLeast(3.dp.toPx()), h * 0.5f),
                cornerRadius = CornerRadius(4.dp.toPx()),
            )
            if (c.role == SpeakerRole.ATC) {
                drawRoundRect(SquelchColors.OnBaseMuted, Offset(x0.coerceAtLeast(0f), h * 0.25f), Size((x1 - x0).coerceAtLeast(3.dp.toPx()), h * 0.5f), CornerRadius(4.dp.toPx()), style = androidx.compose.ui.graphics.drawscope.Stroke(1.dp.toPx()))
            }
        }
        val px = size.width * (playheadMs - fromMs) / span
        drawLine(SquelchColors.Red, Offset(px, 0f), Offset(px, h), strokeWidth = 3.dp.toPx())
    }
}

@Composable
private fun ClipOnly(state: ReplayState, vm: ReplayViewModel, nav: AppNavigator) {
    Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
        ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
        Text("Shared clip", style = SquelchType.Title, color = SquelchColors.OnBase, modifier = Modifier.semantics { heading() })
        if (state.audioExpired) {
            CaptionBox("Heads up…", "This clip is older than 30 days, so the audio is gone.")
        } else {
            ComicButton(if (state.playing) "Pause" else "Play clip", vm::togglePlay, Modifier.fillMaxWidth(), icon = if (state.playing) Icons.Filled.Pause else Icons.Filled.PlayArrow)
        }
        ComicButton("Listen live", nav::home, Modifier.fillMaxWidth(), kind = ButtonKind.SECONDARY)
    }
}

private fun download(context: Context, url: String) {
    val dm = context.getSystemService(Context.DOWNLOAD_SERVICE) as DownloadManager
    val name = "${com.example.squelch.APP_NAME.lowercase()}-clip-${System.currentTimeMillis()}.${if (url.contains(".mp4")) "mp4" else "m4a"}"
    dm.enqueue(
        DownloadManager.Request(Uri.parse(url))
            .setTitle("Clip")
            .setNotificationVisibility(DownloadManager.Request.VISIBILITY_VISIBLE_NOTIFY_COMPLETED)
            .setDestinationInExternalPublicDir(Environment.DIRECTORY_DOWNLOADS, name),
    )
}
