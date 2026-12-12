package com.example.squelch.widget

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.glance.GlanceId
import androidx.glance.GlanceModifier
import androidx.glance.action.clickable
import androidx.glance.appwidget.GlanceAppWidget
import androidx.glance.appwidget.GlanceAppWidgetReceiver
import androidx.glance.appwidget.action.actionStartActivity
import androidx.glance.appwidget.cornerRadius
import androidx.glance.appwidget.provideContent
import androidx.glance.appwidget.updateAll
import androidx.glance.background
import androidx.glance.layout.Alignment
import androidx.glance.layout.Column
import androidx.glance.layout.Row
import androidx.glance.layout.Spacer
import androidx.glance.layout.fillMaxSize
import androidx.glance.layout.padding
import androidx.glance.layout.width
import androidx.glance.semantics.contentDescription
import androidx.glance.semantics.semantics
import androidx.glance.text.FontWeight
import androidx.glance.text.Text
import androidx.glance.text.TextStyle
import androidx.glance.unit.ColorProvider
import com.example.squelch.APP_NAME
import com.example.squelch.BuildConfig
import com.example.squelch.MainActivity
import com.example.squelch.core.prefs.FollowSnapshot
import com.example.squelch.core.prefs.PinnedAirport
import com.example.squelch.core.prefs.UserPrefs
import kotlinx.coroutines.flow.first

private val Paper = ColorProvider(Color(0xFFFBF8F1))
private val Ink = ColorProvider(Color(0xFF11131B))
private val Muted = ColorProvider(Color(0xFF5D6475))
private val Base = Color(0xFF1C2440)

private fun openIntent(context: Context, link: String?): Intent = Intent(context, MainActivity::class.java).apply {
    action = Intent.ACTION_VIEW
    if (link != null) data = Uri.parse(link)
}

/** Home-screen widget: pinned airports with live dot and listener count; tap opens the player. */
class PinnedAirportsWidget : GlanceAppWidget() {
    override suspend fun provideGlance(context: Context, id: GlanceId) {
        val pinned = UserPrefs(context).pinned.first().take(4)
        provideContent { PinnedContent(context, pinned) }
    }

    @Composable
    private fun PinnedContent(context: Context, pinned: List<PinnedAirport>) {
        Column(GlanceModifier.fillMaxSize().background(Base).cornerRadius(14.dp).padding(10.dp)) {
            Text(APP_NAME.uppercase(), style = TextStyle(color = Paper, fontSize = 14.sp, fontWeight = FontWeight.Bold))
            if (pinned.isEmpty()) {
                Text(
                    "Pin an airport to see it here",
                    style = TextStyle(color = ColorProvider(Color(0xFFAAB2C4)), fontSize = 12.sp),
                    modifier = GlanceModifier.clickable(actionStartActivity(openIntent(context, null))),
                )
            }
            Row {
                pinned.forEach { a ->
                    Column(
                        GlanceModifier.padding(end = 6.dp).background(Paper).cornerRadius(10.dp).padding(6.dp)
                            .semantics { contentDescription = "${a.code}, ${a.city}, ${if (a.live) "live" else "off air"}, ${a.listeners} listening" }
                            .clickable(actionStartActivity(openIntent(context, "${BuildConfig.URL_SCHEME}://feed/${a.feedId}"))),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Text(a.code, style = TextStyle(color = Ink, fontSize = 20.sp, fontWeight = FontWeight.Bold))
                        Text(if (a.live) "● ${a.listeners}" else "off air", style = TextStyle(color = Muted, fontSize = 11.sp))
                    }
                }
            }
        }
    }
}

/** Widget (home or lock screen) for the followed flight: the Android counterpart of the iOS Live Activity. */
class FollowedFlightWidget : GlanceAppWidget() {
    override suspend fun provideGlance(context: Context, id: GlanceId) {
        val s = UserPrefs(context).followSnapshot.first()
        provideContent { FollowContent(context, s) }
    }

    @Composable
    private fun FollowContent(context: Context, s: FollowSnapshot?) {
        val link = s?.let { "${BuildConfig.URL_SCHEME}://aircraft/${it.icao24}" }
        Column(
            GlanceModifier.fillMaxSize().background(Paper).cornerRadius(14.dp).padding(10.dp)
                .clickable(actionStartActivity(openIntent(context, link))),
        ) {
            if (s == null) {
                Text("Not following a flight", style = TextStyle(color = Ink, fontSize = 14.sp, fontWeight = FontWeight.Bold))
                Text("Tap an aircraft on the map to follow it", style = TextStyle(color = Muted, fontSize = 12.sp))
                return@Column
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(s.callsign, style = TextStyle(color = Ink, fontSize = 20.sp, fontWeight = FontWeight.Bold))
                Spacer(GlanceModifier.width(8.dp))
                Text(s.route, style = TextStyle(color = Muted, fontSize = 12.sp))
            }
            Text(
                listOfNotNull(s.altitudeFt?.let { "%,d ft".format(it) }, s.controller).joinToString(" · "),
                style = TextStyle(color = Ink, fontSize = 13.sp),
            )
            s.lastLine?.let { Text("“$it”", style = TextStyle(color = Muted, fontSize = 12.sp), maxLines = 2) }
        }
    }
}

class PinnedAirportsWidgetReceiver : GlanceAppWidgetReceiver() {
    override val glanceAppWidget: GlanceAppWidget = PinnedAirportsWidget()
}

class FollowedFlightWidgetReceiver : GlanceAppWidgetReceiver() {
    override val glanceAppWidget: GlanceAppWidget = FollowedFlightWidget()
}

object Widgets {
    suspend fun refreshPinned(context: Context) = runCatching { PinnedAirportsWidget().updateAll(context) }

    suspend fun refreshFollow(context: Context) = runCatching { FollowedFlightWidget().updateAll(context) }
}
