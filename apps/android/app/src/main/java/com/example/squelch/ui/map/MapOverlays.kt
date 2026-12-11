package com.example.squelch.ui.map

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.StartOffset
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.example.squelch.ADSB_ATTRIBUTION
import com.example.squelch.OSM_ATTRIBUTION
import com.example.squelch.domain.Balloon
import com.example.squelch.domain.BalloonAnchor
import com.example.squelch.domain.CaptionTimeline
import com.example.squelch.domain.Format
import com.example.squelch.domain.SpeakerRole
import com.example.squelch.ui.components.SpeechBalloon
import com.example.squelch.ui.components.TailDirection
import com.example.squelch.ui.theme.LocalUiPrefs
import com.example.squelch.ui.theme.Motion
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import kotlin.math.roundToInt

/** Two stroke rings expanding from r=18 to 2.1×, fading, 1.4 s loop, second delayed 0.7 s. Off with reduced motion. */
@Composable
fun HaloRings(center: Offset, color: Color) {
    val reduced = LocalUiPrefs.current.reducedMotion
    if (reduced) return
    val t = rememberInfiniteTransition(label = "halo")
    val a by t.animateFloat(0f, 1f, infiniteRepeatable(tween(Motion.HALO_LOOP_MS, easing = LinearEasing)), label = "r1")
    val b by t.animateFloat(
        0f,
        1f,
        infiniteRepeatable(tween(Motion.HALO_LOOP_MS, easing = LinearEasing), RepeatMode.Restart, StartOffset(Motion.HALO_LOOP_MS / 2)),
        label = "r2",
    )
    Canvas(Modifier.fillMaxSize()) {
        val r0 = 18.dp.toPx()
        listOf(a, b).forEach { p ->
            drawCircle(color.copy(alpha = (1f - p) * 0.9f), radius = r0 * (1f + 1.1f * p), center = center, style = Stroke(2.dp.toPx()))
        }
    }
}

/** Paper tag under an aircraft: cyan when talking, violet when followed, red in emergencies. Label text differs too. */
@Composable
fun AircraftTag(at: Offset, callsign: String, fill: Color, state: String) {
    val density = LocalDensity.current
    Box(
        Modifier
            .offset { IntOffset((at.x - with(density) { 30.dp.toPx() }).roundToInt(), (at.y + with(density) { 16.dp.toPx() }).roundToInt()) }
            .background(fill, RoundedCornerShape(5.dp))
            .border(2.dp, SquelchColors.Ink, RoundedCornerShape(5.dp))
            .padding(horizontal = 5.dp, vertical = 1.dp)
            .semantics { contentDescription = "$callsign, $state" },
    ) { Text(Format.callsign(callsign), style = SquelchType.Label, color = SquelchColors.Ink) }
}

/** Tower glyph with a cyan cab, the anchor for ATC balloons. */
@Composable
fun TowerIcon(at: Offset) {
    val density = LocalDensity.current
    Canvas(
        Modifier
            .offset { IntOffset((at.x - with(density) { 10.dp.toPx() }).roundToInt(), (at.y - with(density) { 26.dp.toPx() }).roundToInt()) }
            .size(20.dp, 26.dp)
            .semantics { contentDescription = "Control tower" },
    ) {
        val w = size.width
        val h = size.height
        val ink = SquelchColors.Ink
        drawRect(SquelchColors.Paper, topLeft = Offset(w * 0.35f, h * 0.35f), size = androidx.compose.ui.geometry.Size(w * 0.3f, h * 0.65f))
        drawRect(ink, topLeft = Offset(w * 0.35f, h * 0.35f), size = androidx.compose.ui.geometry.Size(w * 0.3f, h * 0.65f), style = Stroke(1.6.dp.toPx()))
        drawRect(SquelchColors.Cyan, topLeft = Offset(w * 0.1f, h * 0.08f), size = androidx.compose.ui.geometry.Size(w * 0.8f, h * 0.27f))
        drawRect(ink, topLeft = Offset(w * 0.1f, h * 0.08f), size = androidx.compose.ui.geometry.Size(w * 0.8f, h * 0.27f), style = Stroke(1.6.dp.toPx()))
    }
}

/** Map-corner attribution: OpenStreetMap and adsb.lol (ODbL). Always visible over the map. */
@Composable
fun BoxScope.MapAttribution(bottomPadding: Dp) {
    Text(
        "$OSM_ATTRIBUTION · $ADSB_ATTRIBUTION",
        style = SquelchType.Label.copy(fontSize = 9.sp),
        color = SquelchColors.OnBaseMuted,
        modifier = Modifier.align(Alignment.BottomStart).padding(start = 8.dp, bottom = bottomPadding + 4.dp)
            .background(SquelchColors.Map.Water.copy(alpha = 0.7f), RoundedCornerShape(4.dp)).padding(horizontal = 4.dp, vertical = 1.dp),
    )
}

/**
 * Places the visible balloons: ATC at the tower, pilots at their highlighted aircraft (tail pointing at it),
 * unsure pilots floating without a tail at the bottom of the map area. Balloons are clamped inside the safe
 * area above the sheet so they never leave the screen.
 */
@Composable
fun BalloonLayer(
    balloons: List<Balloon>,
    projector: MapProjector,
    towerLat: Double?,
    towerLon: Double?,
    topSafe: Dp,
    bottomSafe: Dp,
    playheadWallMs: Long?,
    nowMs: Long,
    fallbackLagMs: Long,
    catchingUp: Boolean,
    followedIcao: String? = null,
) {
    val density = LocalDensity.current
    val reduced = LocalUiPrefs.current.reducedMotion
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val wPx = with(density) { maxWidth.toPx() }
        val hPx = with(density) { maxHeight.toPx() }
        val topPx = with(density) { topSafe.toPx() }
        val bottomPx = hPx - with(density) { bottomSafe.toPx() }
        val margin = with(density) { 8.dp.toPx() }
        balloons.forEach { b ->
            key(b.transmissionId) {
                var size by remember { mutableStateOf(IntSize.Zero) }
                val anchor: Offset? = when (val a = b.anchor) {
                    BalloonAnchor.Tower -> if (towerLat != null && towerLon != null) projector.toScreen(towerLat, towerLon)?.let { it.copy(y = it.y - with(density) { 26.dp.toPx() }) } else null
                    is BalloonAnchor.Aircraft -> projector.aircraftScreen(a.icao24)?.let { it.copy(y = it.y - with(density) { 14.dp.toPx() }) }
                    BalloonAnchor.Floating -> null
                }
                val tail = when {
                    anchor == null -> TailDirection.NONE
                    anchor.y - size.height - margin < topPx -> TailDirection.UP_LEFT
                    anchor.x > wPx * 0.6f -> TailDirection.DOWN_RIGHT
                    else -> TailDirection.DOWN_LEFT
                }
                val tailInset = with(density) { 22.dp.toPx() }
                val rawX = when {
                    anchor == null -> (wPx - size.width) / 2
                    tail == TailDirection.DOWN_RIGHT -> anchor.x - size.width + tailInset
                    else -> anchor.x - tailInset
                }
                val rawY = when {
                    anchor == null -> bottomPx - size.height - margin
                    tail == TailDirection.UP_LEFT -> anchor.y + with(density) { 28.dp.toPx() }
                    else -> anchor.y - size.height
                }
                val x = rawX.coerceIn(margin, (wPx - size.width - margin).coerceAtLeast(margin))
                val y = rawY.coerceIn(topPx, (bottomPx - size.height - margin).coerceAtLeast(topPx))
                val words = b.words
                val visible = if (words == null) 0 else CaptionTimeline.visibleWordCount(words, b.startTs, playheadWallMs, b.receivedAtMs, nowMs, reduced, fallbackLagMs)
                val dot = when {
                    b.emergency -> SquelchColors.Red
                    b.anchor is BalloonAnchor.Aircraft && b.anchor.icao24 == followedIcao -> SquelchColors.Violet
                    b.role == SpeakerRole.ATC -> SquelchColors.Cyan
                    else -> SquelchColors.White
                }
                SpeechBalloon(
                    speaker = b.speakerLabel,
                    dotColor = dot,
                    words = words?.map { it.w },
                    visibleWords = visible,
                    tail = tail,
                    catchingUp = catchingUp,
                    modifier = Modifier.offset { IntOffset(x.roundToInt(), y.roundToInt()) }.onSizeChanged { size = it },
                )
            }
        }
    }
}
