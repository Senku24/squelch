package com.example.squelch.ui.components

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.example.squelch.ui.theme.LocalUiPrefs
import com.example.squelch.ui.theme.Motion
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType

enum class TailDirection { DOWN_LEFT, DOWN_RIGHT, UP_LEFT, NONE }

/**
 * Speech balloon: paper panel (radius 18, max width 270), header dot + speaker label, Inter 700 text that
 * reveals word by word, and a 22×16 tail pointing at the anchor. [words] null shows "· · ·" (free tier).
 */
@Composable
fun SpeechBalloon(
    speaker: String,
    dotColor: Color,
    words: List<String>?,
    visibleWords: Int,
    modifier: Modifier = Modifier,
    tail: TailDirection = TailDirection.DOWN_LEFT,
    catchingUp: Boolean = false,
    fading: Boolean = false,
) {
    val prefs = LocalUiPrefs.current
    var appeared by remember { mutableStateOf(prefs.reducedMotion) }
    LaunchedEffect(Unit) { appeared = true }
    val scale by animateFloatAsState(
        when {
            fading -> 0.85f
            appeared -> 1f
            else -> 0.92f
        },
        if (prefs.reducedMotion) tween(0) else tween(if (fading) Motion.BALLOON_FADE_MS else Motion.BALLOON_POP_MS),
        label = "pop",
    )
    val alpha by animateFloatAsState(
        if (fading) 0f else if (appeared) 1f else 0f,
        if (prefs.reducedMotion) tween(0) else tween(if (fading) Motion.BALLOON_FADE_MS else Motion.BALLOON_POP_MS),
        label = "alpha",
    )
    val fullText = words?.joinToString(" ") ?: "· · ·"
    Column(
        modifier
            .graphicsLayer {
                scaleX = scale
                scaleY = scale
                this.alpha = alpha
                transformOrigin = androidx.compose.ui.graphics.TransformOrigin(if (tail == TailDirection.DOWN_RIGHT) 1f else 0f, if (tail == TailDirection.UP_LEFT) 0f else 1f)
            }
            .semantics(mergeDescendants = true) {
                contentDescription = if (words == null) "$speaker is talking" else "$speaker: $fullText"
                if (prefs.readAloud) liveRegion = LiveRegionMode.Polite
            },
        horizontalAlignment = if (tail == TailDirection.DOWN_RIGHT) Alignment.End else Alignment.Start,
    ) {
        if (tail == TailDirection.UP_LEFT) Tail(up = true, modifier = Modifier.padding(start = 22.dp).offset(y = 3.dp))
        Column(
            Modifier
                .widthIn(max = 270.dp)
                .comicPanel(radius = Radius.Balloon)
                .padding(horizontal = 12.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(3.dp),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Dot(dotColor)
                Text(speaker, style = SquelchType.Label, color = SquelchColors.Muted)
                if (catchingUp) Text("· Words catching up", style = SquelchType.Label, color = SquelchColors.Muted)
            }
            val style = SquelchType.Balloon.copy(fontSize = (15 * prefs.captionScale).sp)
            if (words == null) {
                Text("· · ·", style = style, color = SquelchColors.Ink)
            } else {
                // Unrevealed words are laid out but transparent so the balloon never jumps in size.
                val shown = visibleWords.coerceIn(0, words.size)
                Text(
                    buildAnnotatedString {
                        words.forEachIndexed { i, w ->
                            withStyle(SpanStyle(color = if (i < shown) SquelchColors.Ink else Color.Transparent)) { append(w) }
                            if (i < words.lastIndex) append(' ')
                        }
                    },
                    style = style,
                )
            }
        }
        if (tail == TailDirection.DOWN_LEFT || tail == TailDirection.DOWN_RIGHT) {
            Tail(up = false, mirrored = tail == TailDirection.DOWN_RIGHT, modifier = Modifier.padding(horizontal = 22.dp).offset(y = (-3).dp))
        }
    }
}

/** 22×16 triangle; ink only on its two slanted edges so it merges into the balloon border. */
@Composable
private fun Tail(up: Boolean, modifier: Modifier = Modifier, mirrored: Boolean = false) {
    val stroke = LocalUiPrefs.current.panelStroke
    Canvas(modifier.size(22.dp, 16.dp)) {
        val w = size.width
        val h = size.height
        val tipX = if (mirrored) w else 0f
        val baseY = if (up) h else 0f
        val tipY = if (up) 0f else h
        val fill = Path().apply {
            moveTo(0f, baseY)
            lineTo(w, baseY)
            lineTo(tipX, tipY)
            close()
        }
        drawPath(fill, SquelchColors.Paper)
        val edges = Path().apply {
            moveTo(0f, baseY)
            lineTo(tipX, tipY)
            lineTo(w, baseY)
        }
        drawPath(edges, SquelchColors.Ink, style = Stroke(width = stroke.toPx(), cap = StrokeCap.Round))
    }
}
