package com.example.squelch.snapshots

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import app.cash.paparazzi.DeviceConfig
import app.cash.paparazzi.Paparazzi
import com.example.squelch.domain.Plan
import com.example.squelch.domain.PlanKind
import com.example.squelch.domain.PaywallRules
import com.example.squelch.ui.components.AirPill
import com.example.squelch.ui.components.AirState
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.PlanCard
import com.example.squelch.ui.components.SpeechBalloon
import com.example.squelch.ui.components.TailDirection
import com.example.squelch.ui.components.TrialTimeline
import com.example.squelch.ui.components.WellSwitch
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchTheme
import com.example.squelch.ui.theme.UiPrefs
import org.junit.Rule
import org.junit.Test

/**
 * Paparazzi snapshots of the comic components. Golden images are not committed yet:
 * record with `./gradlew recordPaparazziDebug`, then CI runs `verifyPaparazziDebug`.
 */
class ComponentSnapshots {
    @get:Rule val paparazzi = Paparazzi(deviceConfig = DeviceConfig.PIXEL_5)

    private val annual = Plan("annual", PlanKind.ANNUAL, "$49.99", 49_990_000, "USD", trialDays = 7)

    @Test fun balloons() = paparazzi.snapshot {
        SquelchTheme {
            Column(Modifier.background(SquelchColors.Base).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                SpeechBalloon("SFO Tower", SquelchColors.Cyan, listOf("United", "2209,", "cleared", "to", "land"), 5, tail = TailDirection.DOWN_LEFT)
                SpeechBalloon("Pilot", SquelchColors.White, null, 0, tail = TailDirection.DOWN_RIGHT)
                SpeechBalloon("UAL 574", SquelchColors.Violet, listOf("Runway", "28", "left"), 2, catchingUp = true)
            }
        }
    }

    @Test fun controls() = paparazzi.snapshot {
        SquelchTheme {
            Column(Modifier.background(SquelchColors.Base).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                AirPill(AirState.ON_AIR)
                AirPill(AirState.STATIC)
                AirPill(AirState.OFF_AIR)
                WellSwitch(listOf("Ground", "Tower", "Approach", "ATIS"), 1, {})
                ComicButton("Start listening free", {})
                CaptionBox("Heads up…", "the receiver is noisy right now.")
            }
        }
    }

    @Test fun paywallPlan() = paparazzi.snapshot {
        SquelchTheme {
            Column(Modifier.background(SquelchColors.Base).padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                PlanCard(annual, selected = true, onSelect = {})
                TrialTimeline(PaywallRules.timeline(annual)!!)
            }
        }
    }

    @Test fun highContrastLargeText() = paparazzi.snapshot {
        SquelchTheme(UiPrefs(highContrast = true, captionScale = 1.6f)) {
            Column(Modifier.background(SquelchColors.Base).padding(16.dp)) {
                SpeechBalloon("SFO Tower", SquelchColors.Cyan, listOf("Hold", "short", "runway", "28", "left"), 5)
            }
        }
    }
}
