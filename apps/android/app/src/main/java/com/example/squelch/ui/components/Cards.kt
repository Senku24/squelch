package com.example.squelch.ui.components

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material.icons.filled.Pause
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.example.squelch.domain.Format
import com.example.squelch.domain.Plan
import com.example.squelch.domain.PaywallRules
import com.example.squelch.domain.TimelineStep
import com.example.squelch.domain.parseInstant
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Shadow
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Event
import com.squelch.contracts.Stamp

/** Airport card: code (Bangers 34), city, live dot + rolling listener count. Long-press to unpin. */
@Composable
fun AirportCard(
    code: String,
    city: String,
    listeners: Int,
    live: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    onLongClick: (() -> Unit)? = null,
    subtitle: String? = null,
) {
    Column(
        modifier
            .width(96.dp)
            .comicPanel()
            .combinedClickable(onClickLabel = "Listen to $code", onLongClickLabel = onLongClick?.let { "Unpin $code" }, onLongClick = onLongClick, onClick = onClick)
            .semantics(mergeDescendants = true) {
                contentDescription = "$code, $city, ${if (live) "live" else "off air"}, ${subtitle ?: "$listeners listening"}"
            }
            .padding(10.dp),
    ) {
        Text(code, style = SquelchType.CodeLg, color = SquelchColors.Ink, maxLines = 1)
        Text(city, style = SquelchType.Label.copy(fontSize = 11.sp), color = SquelchColors.Muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        Spacer(Modifier.height(4.dp))
        Row(verticalAlignment = Alignment.CenterVertically) {
            Dot(if (live) SquelchColors.Red else SquelchColors.Muted, size = 7.dp)
            Spacer(Modifier.width(4.dp))
            if (subtitle != null) {
                Text(subtitle, style = SquelchType.Label, color = SquelchColors.Ink)
            } else {
                RollingNumber(Format.count(listeners), SquelchType.Label, SquelchColors.Ink)
            }
        }
    }
}

/** Night-map thumbnail used on event cards: runway, trail (red for emergencies) and a halo on the aircraft. */
@Composable
fun MapThumbnail(emergency: Boolean, modifier: Modifier = Modifier) {
    Canvas(modifier.background(SquelchColors.Map.Water)) {
        val w = size.width
        val h = size.height
        drawRect(SquelchColors.Map.Land, topLeft = Offset(0f, h * 0.2f), size = androidx.compose.ui.geometry.Size(w, h * 0.8f))
        drawLine(SquelchColors.Map.Runway, Offset(w * 0.1f, h * 0.78f), Offset(w * 0.9f, h * 0.55f), strokeWidth = 14.dp.toPx())
        drawLine(
            SquelchColors.Map.RunwayMarking,
            Offset(w * 0.12f, h * 0.775f),
            Offset(w * 0.88f, h * 0.555f),
            strokeWidth = 1.5.dp.toPx(),
            pathEffect = PathEffect.dashPathEffect(floatArrayOf(14f, 12f)),
        )
        val trail = Path().apply {
            moveTo(w * 0.2f, h * 0.72f)
            quadraticTo(w * 0.55f, h * 0.55f, w * 0.68f, h * 0.3f)
        }
        drawPath(trail, if (emergency) SquelchColors.Red else SquelchColors.Violet, style = Stroke(width = 3.dp.toPx()))
        val p = Offset(w * 0.68f, h * 0.3f)
        val ring = if (emergency) SquelchColors.Red else SquelchColors.Cyan
        drawCircle(ring, radius = 18.dp.toPx(), center = p, style = Stroke(2.dp.toPx()))
        drawCircle(ring.copy(alpha = 0.5f), radius = 28.dp.toPx(), center = p, style = Stroke(2.dp.toPx()))
        drawCircle(SquelchColors.White, radius = 5.dp.toPx(), center = p)
        drawCircle(SquelchColors.Ink, radius = 5.dp.toPx(), center = p, style = Stroke(1.6.dp.toPx()))
    }
}

/** Large event card: map thumbnail with a quoted balloon and optional MAYDAY burst, metadata line, headline. */
@Composable
fun EventCard(event: Event, onClick: () -> Unit, modifier: Modifier = Modifier, compact: Boolean = false) {
    val emergency = event.type == "emergency" || event.severity == "high"
    val meta = listOfNotNull(
        event.airportIcao?.removePrefix("K"),
        Format.age(parseInstant(event.publishedAt ?: event.detectedAt)).takeIf { it.isNotEmpty() },
        event.viewCount?.let { "${Format.count(it)} views" },
    ).joinToString(" · ")
    Column(
        modifier
            .comicPanel()
            .clickable(role = Role.Button, onClickLabel = "Replay this event", onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = "${Format.eventTypeLabel(event.type)}. ${event.title.orEmpty()}. $meta" },
    ) {
        if (compact) {
            Column(Modifier.padding(Space.m)) {
                Text(Format.eventTypeLabel(event.type), style = SquelchType.CodeMd, color = SquelchColors.Ink)
                Text(meta, style = SquelchType.Label, color = SquelchColors.Muted)
                event.quote?.let { Text("“$it”", style = SquelchType.Body, color = SquelchColors.Ink, maxLines = 3, overflow = TextOverflow.Ellipsis) }
            }
            return@Column
        }
        Box(Modifier.fillMaxWidth().height(136.dp)) {
            MapThumbnail(emergency, Modifier.fillMaxWidth().height(136.dp))
            event.quote?.let {
                SpeechBalloon(
                    speaker = Format.eventTypeLabel(event.type),
                    dotColor = if (emergency) SquelchColors.Red else SquelchColors.Cyan,
                    words = "“$it”".split(' '),
                    visibleWords = Int.MAX_VALUE,
                    tail = TailDirection.DOWN_RIGHT,
                    modifier = Modifier.align(Alignment.TopStart).padding(8.dp),
                )
            }
            if (event.type == "emergency") BurstSticker("MAYDAY", Modifier.align(Alignment.BottomStart).offset(x = 4.dp, y = 8.dp), size = 72.dp)
            Box(Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(2.5.dp).background(SquelchColors.Ink))
        }
        Column(Modifier.padding(Space.m)) {
            Text(meta, style = SquelchType.Label, color = SquelchColors.Muted)
            Spacer(Modifier.height(2.dp))
            Text(event.title.orEmpty(), style = SquelchType.Headline, color = SquelchColors.Ink)
        }
    }
}

/** Radio-style plan card: ring + dot, name, sub line, price (Bangers 24) + period; selected = cyan tint. */
@Composable
fun PlanCard(plan: Plan, selected: Boolean, onSelect: () -> Unit, modifier: Modifier = Modifier) {
    Box(modifier) {
        Row(
            Modifier
                .fillMaxWidth()
                .comicPanel(fill = if (selected) SquelchColors.CyanTint else SquelchColors.Paper, shadow = if (selected) Shadow.Panel else Shadow.Small)
                .clickable(role = Role.RadioButton, onClick = onSelect)
                .semantics(mergeDescendants = true) {
                    this.selected = selected
                    contentDescription = "${PaywallRules.name(plan)}, ${plan.priceFormatted} ${PaywallRules.periodLabel(plan)}. ${PaywallRules.subLine(plan)}"
                }
                .padding(Space.m),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(Modifier.size(22.dp).border(2.5.dp, SquelchColors.Ink, CircleShape), contentAlignment = Alignment.Center) {
                if (selected) Box(Modifier.size(10.dp).background(SquelchColors.Ink, CircleShape))
            }
            Spacer(Modifier.width(Space.m))
            Column(Modifier.weight(1f)) {
                Text(PaywallRules.name(plan), style = SquelchType.Headline, color = SquelchColors.Ink)
                Text(PaywallRules.subLine(plan), style = SquelchType.Label.copy(fontSize = 12.sp), color = SquelchColors.Muted)
            }
            Column(horizontalAlignment = Alignment.End) {
                Text(plan.priceFormatted, style = SquelchType.CodeMd, color = SquelchColors.Ink)
                Text(PaywallRules.periodLabel(plan), style = SquelchType.Label, color = SquelchColors.Muted)
            }
        }
        if (plan.kind == com.example.squelch.domain.PlanKind.ANNUAL) {
            Box(
                Modifier.align(Alignment.TopEnd).offset(x = (-12).dp, y = (-10).dp).rotate(3f)
                    .background(SquelchColors.Red, RoundedCornerShape(6.dp)).border(2.dp, SquelchColors.Ink, RoundedCornerShape(6.dp))
                    .padding(horizontal = 8.dp, vertical = 2.dp),
            ) { Text("Best value", style = SquelchType.Label, color = SquelchColors.White) }
        }
    }
}

/** Today → Day 5 → Day 7 on a dashed ink line (trial plans only). */
@Composable
fun TrialTimeline(steps: List<TimelineStep>, modifier: Modifier = Modifier) {
    Column(modifier.comicPanel().padding(Space.m).semantics(mergeDescendants = true) {}) {
        Text("How your free week works", style = SquelchType.Headline, color = SquelchColors.Ink)
        Spacer(Modifier.height(Space.s))
        steps.forEachIndexed { i, s ->
            Row(verticalAlignment = Alignment.Top) {
                Column(horizontalAlignment = Alignment.CenterHorizontally) {
                    Box(Modifier.size(16.dp).background(if (i == 0) SquelchColors.Cyan else SquelchColors.Paper, CircleShape).border(2.5.dp, SquelchColors.Ink, CircleShape))
                    if (i < steps.lastIndex) {
                        Canvas(Modifier.width(2.dp).height(26.dp)) {
                            drawLine(SquelchColors.Ink, Offset(size.width / 2, 0f), Offset(size.width / 2, size.height), 2.dp.toPx(), pathEffect = PathEffect.dashPathEffect(floatArrayOf(6f, 5f)))
                        }
                    }
                }
                Spacer(Modifier.width(Space.m))
                Column {
                    Text(s.label, style = SquelchType.Label.copy(fontSize = 13.sp), color = SquelchColors.Ink)
                    Text(s.text, style = SquelchType.Body, color = SquelchColors.Muted)
                }
            }
        }
    }
}

/** 86 dp stamp; locked stamps at 45% with a lock icon. */
@Composable
fun StampView(stamp: Stamp, index: Int, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val locked = stamp.locked != false && stamp.awardedAt == null
    val tints = listOf(SquelchColors.RedTint, SquelchColors.GoldTint, SquelchColors.CyanTint, SquelchColors.VioletTint)
    Box(
        modifier
            .size(86.dp)
            .rotate(listOf(-6f, 3f, -2f, 5f, -4f)[index % 5])
            .alpha(if (locked) 0.45f else 1f)
            .background(tints[index % tints.size], CircleShape)
            .border(3.dp, SquelchColors.Ink, CircleShape)
            .clickable(role = Role.Button, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = "${stamp.title.orEmpty()} stamp, ${if (locked) "locked" else "earned"}" },
        contentAlignment = Alignment.Center,
    ) {
        Column(horizontalAlignment = Alignment.CenterHorizontally) {
            if (locked) Icon(Icons.Filled.Lock, contentDescription = null, tint = SquelchColors.Ink, modifier = Modifier.size(16.dp))
            Text(stamp.title.orEmpty(), style = SquelchType.Section.copy(fontSize = 15.sp), color = SquelchColors.Ink, maxLines = 2, modifier = Modifier.padding(horizontal = 6.dp))
        }
    }
}

/** Mini player (paper bar) shown on every screen while audio plays. */
@Composable
fun MiniPlayer(
    title: String,
    subtitle: String,
    playing: Boolean,
    onToggle: () -> Unit,
    onOpen: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Row(
        modifier
            .fillMaxWidth()
            .comicPanel(radius = Radius.Panel)
            .clickable(onClickLabel = "Open player", onClick = onOpen)
            .padding(horizontal = Space.m, vertical = Space.s),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            Modifier.size(44.dp).comicPanel(fill = SquelchColors.Cyan, radius = 22.dp, shadow = Shadow.Small)
                .clickable(role = Role.Button, onClickLabel = if (playing) "Pause" else "Play", onClick = onToggle)
                .semantics { contentDescription = if (playing) "Pause" else "Play" },
            contentAlignment = Alignment.Center,
        ) { Icon(if (playing) Icons.Filled.Pause else Icons.Filled.PlayArrow, null, tint = SquelchColors.Ink) }
        Spacer(Modifier.width(Space.m))
        Column(Modifier.weight(1f)) {
            Text(title, style = SquelchType.Headline.copy(fontSize = 15.sp), color = SquelchColors.Ink, maxLines = 1)
            Text(subtitle, style = SquelchType.Label.copy(fontSize = 12.sp), color = SquelchColors.Muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        Waveform(playing)
    }
}

