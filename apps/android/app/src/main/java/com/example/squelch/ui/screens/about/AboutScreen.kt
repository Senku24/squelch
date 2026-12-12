package com.example.squelch.ui.screens.about

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import com.example.squelch.ADSB_ATTRIBUTION
import com.example.squelch.APP_NAME
import com.example.squelch.BuildConfig
import com.example.squelch.OSM_ATTRIBUTION
import com.example.squelch.PRIVACY_URL
import com.example.squelch.TERMS_URL
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType

/** About: version, data sources and their required attribution, font licences, legal links. */
@Composable
fun AboutScreen(nav: AppNavigator) {
    val context = LocalContext.current
    fun open(url: String) = runCatching { context.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, android.net.Uri.parse(url))) }
    NavyScreen("About", nav::back) {
        item {
            Block(APP_NAME, "Version ${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE}). Live airband audio from our own receivers, with AI captions.")
        }
        item {
            Block(
                "Aircraft data",
                "$ADSB_ATTRIBUTION. Licensed under the Open Database License (ODbL) 1.0. Aircraft whose owners asked not to be shown (FAA LADD and owner requests) are removed before we store anything.",
            ) { Chip("adsb.lol", onClick = { open("https://adsb.lol") }) }
        }
        item {
            Block("Map data", "$OSM_ATTRIBUTION. Available under the Open Database License.") {
                Chip("openstreetmap.org/copyright", onClick = { open("https://www.openstreetmap.org/copyright") })
            }
        }
        item {
            Block(
                "Audio",
                "Live audio comes only from receivers we operate in the USA and Canada. Audio is never available for UK or Indian facilities.",
            )
        }
        item {
            Block("Fonts", "Bangers by Vernon Adams and Inter by Rasmus Andersson, both under the SIL Open Font License 1.1. Map rendering by MapLibre (BSD).")
        }
        item {
            Block("Legal", "Read the terms and how we handle your data.") {
                Chip("Terms", onClick = { open(TERMS_URL) })
                Chip("Privacy", onClick = { open(PRIVACY_URL) })
            }
        }
    }
}

@Composable
private fun Block(title: String, text: String, actions: (@Composable () -> Unit)? = null) {
    Column(Modifier.fillMaxWidth().comicPanel().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Text(title, style = SquelchType.Section, color = SquelchColors.Ink, modifier = Modifier.semantics { heading() })
        Text(text, style = SquelchType.Body, color = SquelchColors.Ink)
        if (actions != null) androidx.compose.foundation.layout.Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) { actions() }
    }
}
