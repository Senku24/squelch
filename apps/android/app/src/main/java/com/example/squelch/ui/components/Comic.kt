package com.example.squelch.ui.components

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke as DrawStroke
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.example.squelch.ui.theme.LocalUiPrefs
import com.example.squelch.ui.theme.Motion
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Shadow
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.sin

/** Comic material: paper fill, ink outline, hard offset shadow (no blur, no gradient). */
@Composable
fun Modifier.comicPanel(
    fill: Color = SquelchColors.Paper,
    radius: Dp = Radius.Panel,
    shadow: Dp = Shadow.Panel,
    stroke: Dp = LocalUiPrefs.current.panelStroke,
    strokeColor: Color = SquelchColors.Ink,
): Modifier {
    val shape = RoundedCornerShape(radius)
    return this
        .drawBehind {
            if (shadow > 0.dp) {
                val s = shadow.toPx()
                translate(s, s) { drawRoundRect(SquelchColors.InkShadow, cornerRadius = CornerRadius(radius.toPx())) }
            }
        }
        .clip(shape)
        .background(fill, shape)
        .border(stroke, strokeColor, shape)
}

@Composable
fun Panel(modifier: Modifier = Modifier, fill: Color = SquelchColors.Paper, padding: Dp = Space.m, content: @Composable () -> Unit) {
    Box(modifier.comicPanel(fill = fill).padding(padding)) { content() }
}

enum class ButtonKind { PRIMARY, SECONDARY, DANGER }

/** Primary (cyan) / secondary (white) comic button; pressed state moves 2 dp and shrinks the shadow. */
@Composable
fun ComicButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    kind: ButtonKind = ButtonKind.PRIMARY,
    enabled: Boolean = true,
    loading: Boolean = false,
    icon: ImageVector? = null,
    contentDescription: String? = null,
) {
    val source = remember { MutableInteractionSource() }
    val pressed by source.collectIsPressedAsState()
    val fill = when (kind) {
        ButtonKind.PRIMARY -> SquelchColors.Cyan
        ButtonKind.SECONDARY -> SquelchColors.White
        ButtonKind.DANGER -> SquelchColors.Red
    }
    Box(
        modifier
            .defaultMinSize(minHeight = Space.TouchTarget)
            .offset(if (pressed) 2.dp else 0.dp, if (pressed) 2.dp else 0.dp)
            .comicPanel(fill = if (enabled) fill else fill.copy(alpha = 0.5f), radius = Radius.Button, shadow = if (pressed) 1.dp else Shadow.Button)
            .clickable(interactionSource = source, indication = null, enabled = enabled && !loading, role = Role.Button, onClick = onClick)
            .semantics { this.contentDescription = contentDescription ?: text }
            .padding(horizontal = Space.l, vertical = Space.m),
        contentAlignment = Alignment.Center,
    ) {
        if (loading) {
            CircularProgressIndicator(Modifier.size(20.dp), color = SquelchColors.Ink, strokeWidth = 2.5.dp)
        } else {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                if (icon != null) Icon(icon, contentDescription = null, tint = SquelchColors.Ink, modifier = Modifier.size(18.dp))
                Text(text, style = SquelchType.Button, color = if (kind == ButtonKind.DANGER) SquelchColors.White else SquelchColors.Ink, textAlign = TextAlign.Center)
            }
        }
    }
}

/** 44×44 paper icon button whose icon depicts its label. */
@Composable
fun ComicIconButton(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, fill: Color = SquelchColors.Paper) {
    Box(
        modifier
            .size(Space.TouchTarget)
            .comicPanel(fill = fill, radius = Radius.Button, shadow = Shadow.Small)
            .clickable(role = Role.Button, onClickLabel = label, onClick = onClick)
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, contentDescription = null, tint = SquelchColors.Ink, modifier = Modifier.size(20.dp))
    }
}

/** Recessed segmented switch with a raised paper knob (never flat black tabs). */
@Composable
fun WellSwitch(options: List<String>, selected: Int, onSelect: (Int) -> Unit, modifier: Modifier = Modifier, badges: Map<Int, Int> = emptyMap()) {
    val scrollable = options.size > 4
    Row(
        modifier
            .clip(RoundedCornerShape(Radius.Button))
            .background(SquelchColors.WellTrack)
            .border(2.dp, SquelchColors.Ink, RoundedCornerShape(Radius.Button))
            .then(if (scrollable) Modifier.horizontalScroll(rememberScrollState()) else Modifier)
            .padding(4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        options.forEachIndexed { i, label ->
            val isSel = i == selected
            Box(
                (if (scrollable) Modifier else Modifier.weight(1f))
                    .defaultMinSize(minHeight = 40.dp)
                    .then(if (isSel) Modifier.comicPanel(radius = 9.dp, shadow = Shadow.Small, stroke = 2.dp) else Modifier)
                    .clickable(role = Role.Tab) { onSelect(i) }
                    .semantics { this.selected = isSel }
                    .padding(horizontal = Space.m, vertical = Space.s),
                contentAlignment = Alignment.Center,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(label, style = SquelchType.LabelLg, color = if (isSel) SquelchColors.Ink else SquelchColors.OnBaseMuted)
                    badges[i]?.takeIf { it > 0 }?.let {
                        Spacer(Modifier.width(6.dp))
                        Box(Modifier.background(SquelchColors.Red, RoundedCornerShape(8.dp)).padding(horizontal = 6.dp, vertical = 1.dp)) {
                            Text("$it", style = SquelchType.Label, color = SquelchColors.White)
                        }
                    }
                }
            }
        }
    }
}

/** Comic caption box: "Meanwhile…" / "Heads up…" label in Bangers, then a sentence. */
@Composable
fun CaptionBox(label: String, text: String, modifier: Modifier = Modifier, action: (@Composable () -> Unit)? = null) {
    Column(
        modifier
            .comicPanel(fill = SquelchColors.GoldTint, radius = Radius.Caption)
            .semantics(mergeDescendants = true) {}
            .padding(horizontal = Space.m, vertical = Space.s),
    ) {
        Text(label, style = SquelchType.Section.copy(fontSize = 18.sp), color = SquelchColors.Ink)
        Text(text, style = SquelchType.Body.copy(fontSize = 13.sp), color = SquelchColors.Ink)
        if (action != null) {
            Spacer(Modifier.height(Space.s))
            action()
        }
    }
}

/** 14-point red star sticker ("MAYDAY"). Never more than one per screen. */
@Composable
fun BurstSticker(text: String, modifier: Modifier = Modifier, rotation: Float = -10f, size: Dp = 92.dp) {
    Box(modifier.size(size).rotate(rotation).semantics { contentDescription = text }, contentAlignment = Alignment.Center) {
        Canvas(Modifier.matchParentSizeCompat(size)) {
            val path = Path()
            val c = Offset(this.size.width / 2, this.size.height / 2)
            val outer = this.size.minDimension / 2
            val inner = outer * 0.74f
            val points = 14
            for (i in 0 until points * 2) {
                val r = if (i % 2 == 0) outer else inner
                val a = (PI * i / points - PI / 2).toFloat()
                val p = Offset(c.x + r * cos(a), c.y + r * sin(a))
                if (i == 0) path.moveTo(p.x, p.y) else path.lineTo(p.x, p.y)
            }
            path.close()
            drawPath(path, SquelchColors.Red)
            drawPath(path, SquelchColors.Ink, style = DrawStroke(width = 3.dp.toPx()))
        }
        Text(text, style = SquelchType.Section.copy(fontSize = (size.value / 4.6f).sp), color = SquelchColors.White)
    }
}

private fun Modifier.matchParentSizeCompat(size: Dp) = this.size(size)

enum class AirState { ON_AIR, STATIC, OFF_AIR }

/** ON AIR (red, breathing), STATIC (grey, degraded), OFF AIR (ink). Text differs too: colour is never the only signal. */
@Composable
fun AirPill(state: AirState, modifier: Modifier = Modifier) {
    val reduced = LocalUiPrefs.current.reducedMotion
    val alpha = if (state == AirState.ON_AIR && !reduced) {
        val t = rememberInfiniteTransition(label = "breathe")
        t.animateFloat(1f, 0.55f, infiniteRepeatable(tween(Motion.LIVE_BREATHE_MS / 2, easing = FastOutSlowInEasing), RepeatMode.Reverse), label = "a").value
    } else {
        1f
    }
    val (fill, label) = when (state) {
        AirState.ON_AIR -> SquelchColors.Red to "ON AIR"
        AirState.STATIC -> SquelchColors.Muted to "STATIC"
        AirState.OFF_AIR -> SquelchColors.Ink to "OFF AIR"
    }
    Box(
        modifier
            .graphicsLayer { this.alpha = alpha }
            .background(fill, RoundedCornerShape(8.dp))
            .border(2.dp, SquelchColors.Ink, RoundedCornerShape(8.dp))
            .padding(horizontal = 10.dp, vertical = 3.dp),
    ) {
        Text(label, style = SquelchType.Section.copy(fontSize = 16.sp), color = SquelchColors.White)
    }
}

/** Small pill chip on paper (e.g. "60 s behind · Go live", "2 of 3 free replays left today"). */
@Composable
fun Chip(text: String, modifier: Modifier = Modifier, fill: Color = SquelchColors.Paper, onClick: (() -> Unit)? = null) {
    Box(
        modifier
            .comicPanel(fill = fill, radius = 10.dp, shadow = Shadow.Small, stroke = LocalUiPrefs.current.smallStroke)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .defaultMinSize(minHeight = 32.dp)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(text, style = SquelchType.LabelLg, color = SquelchColors.Ink)
    }
}

/** 14 bars, scaleY animation while audio plays; static when paused or reduced motion. */
@Composable
fun Waveform(playing: Boolean, modifier: Modifier = Modifier, color: Color = SquelchColors.Ink) {
    val animate = playing && !LocalUiPrefs.current.reducedMotion
    val t = rememberInfiniteTransition(label = "wave")
    val phase by t.animateFloat(0f, 1f, infiniteRepeatable(tween(900, easing = LinearEasing)), label = "p")
    Canvas(modifier.size(width = 14 * 5.dp, height = 18.dp).semantics { contentDescription = if (playing) "Audio playing" else "Audio paused" }) {
        val w = 3.dp.toPx()
        val gap = 2.dp.toPx()
        for (i in 0 until 14) {
            val base = 0.35f + 0.65f * ((i * 37 % 11) / 10f)
            val s = if (animate) 0.35f + 0.65f * ((sin((phase + i / 14f) * 2 * PI).toFloat() + 1) / 2) * base else base * 0.6f
            val h = size.height * s
            drawRoundRect(color, topLeft = Offset(i * (w + gap), size.height - h), size = Size(w, h), cornerRadius = CornerRadius(w / 2))
        }
    }
}

/** Rolling digits per column, 300 ms, tabular figures. Reduced motion: instant. */
@Composable
fun RollingNumber(text: String, style: TextStyle, color: Color, modifier: Modifier = Modifier) {
    val reduced = LocalUiPrefs.current.reducedMotion
    Row(modifier.semantics(mergeDescendants = true) { contentDescription = text }) {
        text.forEachIndexed { index, ch ->
            if (reduced || !ch.isDigit()) {
                Text(ch.toString(), style = style, color = color)
            } else {
                AnimatedContent(
                    targetState = ch,
                    transitionSpec = {
                        val up = targetState > initialState
                        (slideInVertically(tween(Motion.DIGIT_ROLL_MS)) { if (up) it else -it }) togetherWith
                            (slideOutVertically(tween(Motion.DIGIT_ROLL_MS)) { if (up) -it else it })
                    },
                    label = "digit$index",
                ) { d -> Text(d.toString(), style = style, color = color) }
            }
        }
    }
}

/** Section heading on navy (Bangers 24). */
@Composable
fun SectionTitle(text: String, modifier: Modifier = Modifier) {
    Text(text, style = SquelchType.Section, color = SquelchColors.OnBase, modifier = modifier.semantics { heading() })
}

/** Loading skeleton: paper panel with 40% ink lines. */
@Composable
fun SkeletonPanel(modifier: Modifier = Modifier, lines: Int = 3) {
    Column(modifier.comicPanel().padding(Space.m).semantics { contentDescription = "Loading" }, verticalArrangement = Arrangement.spacedBy(Space.s)) {
        repeat(lines) { i ->
            Box(Modifier.fillMaxWidth(if (i == lines - 1) 0.6f else 1f).height(12.dp).background(SquelchColors.Ink.copy(alpha = 0.4f), RoundedCornerShape(4.dp)))
        }
    }
}

/** Error/empty state with a retry action. */
@Composable
fun ProblemPanel(title: String, text: String, modifier: Modifier = Modifier, actionLabel: String? = null, onAction: (() -> Unit)? = null) {
    CaptionBox(title, text, modifier) {
        if (actionLabel != null && onAction != null) ComicButton(actionLabel, onAction, kind = ButtonKind.SECONDARY)
    }
}

@Composable
fun OfflineBanner(modifier: Modifier = Modifier) {
    CaptionBox("Heads up…", "you're offline. Audio and the map come back when you reconnect.", modifier)
}

/** Dot used in balloon headers and live indicators. */
@Composable
fun Dot(color: Color, modifier: Modifier = Modifier, size: Dp = 8.dp) {
    Box(modifier.size(size).background(color, RoundedCornerShape(50)).border(1.dp, SquelchColors.Ink, RoundedCornerShape(50)))
}

/** Spring used for control motion: critically damped, no overshoot. */
fun <T> controlSpring() = spring<T>(dampingRatio = Motion.SPRING_DAMPING_RATIO, stiffness = Motion.SPRING_STIFFNESS)

/** clickable with a TalkBack action label and button role. */
fun Modifier.tap(label: String, onClick: () -> Unit): Modifier = this.clickable(onClickLabel = label, role = Role.Button, onClick = onClick)
