package com.example.squelch

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.example.squelch.core.prefs.AppSettings
import com.example.squelch.core.system.isReducedMotion
import com.example.squelch.domain.DeepLink
import com.example.squelch.domain.DeepLinkParser
import com.example.squelch.ui.nav.SquelchNavHost
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchTheme
import com.example.squelch.ui.theme.UiPrefs
import kotlinx.coroutines.flow.MutableStateFlow

class MainActivity : ComponentActivity() {
    private val pendingLink = MutableStateFlow<DeepLink?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        val container = (application as SquelchApp).container
        handle(intent)
        setContent {
            val settings: AppSettings? by container.prefs.settings.collectAsStateWithLifecycle(initialValue = null)
            val link by pendingLink.collectAsStateWithLifecycle()
            val s = settings
            SquelchTheme(
                UiPrefs(
                    reducedMotion = isReducedMotion(this),
                    highContrast = s?.highContrast ?: false,
                    captionScale = s?.captionScale ?: 1f,
                    readAloud = s?.readAloud ?: false,
                ),
            ) {
                if (s == null) {
                    Box(Modifier.fillMaxSize().background(SquelchColors.Base))
                } else {
                    SquelchNavHost(container, s.onboardingDone, link) { pendingLink.value = null }
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handle(intent)
    }

    private fun handle(intent: Intent?) {
        DeepLinkParser.parse(intent?.dataString, BuildConfig.URL_SCHEME, BuildConfig.SHARE_HOST)?.let { pendingLink.value = it }
    }
}
