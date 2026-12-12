package com.example.squelch.ui.theme

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

/** design/tokens.json as Kotlin. Keep in sync with the JSON (source of truth). */
object SquelchColors {
    val Base = Color(0xFF1C2440)
    val Paper = Color(0xFFFBF8F1)
    val Ink = Color(0xFF11131B)
    val InkShadow = Color(0xFF070910)
    val Muted = Color(0xFF5D6475)
    val OnBase = Color(0xFFFBF8F1)
    val OnBaseMuted = Color(0xFFAAB2C4)
    val Cyan = Color(0xFF33DCCB)
    val CyanTint = Color(0xFFE4FBF7)
    val Violet = Color(0xFF8E7CFF)
    val VioletTint = Color(0xFFD9D3FF)
    val Red = Color(0xFFFF4A3D)
    val RedTint = Color(0xFFFFB4AC)
    val GoldTint = Color(0xFFFFE7A8)
    val Lock = Color(0xFF2A3248)
    val WellTrack = Color(0xFF0E1326)
    val White = Color(0xFFFFFFFF)

    object Map {
        val Water = Color(0xFF0E1524)
        val Land = Color(0xFF161F31)
        val Apron = Color(0xFF1B2638)
        val Infield = Color(0xFF2E5546)
        val Runway = Color(0xFF2A3142)
        val RunwayMarking = Color(0xFFE9EEF7)
        val Taxiline = Color(0xFFD9A441)
        val Label = Color(0xFFAEB8C8)
        val Building = Color(0xFF252E40)
    }
}

object Stroke {
    val Panel = 2.5.dp
    val Small = 2.dp
    val HighContrast = 3.dp
}

object Radius {
    val Panel = 14.dp
    val Balloon = 18.dp
    val Button = 12.dp
    val Sheet = 22.dp
    val Caption = 4.dp
    val Tag = 5.dp
}

object Shadow {
    val Panel = 4.dp
    val Button = 3.dp
    val Small = 2.dp
}

object Space {
    val xs = 4.dp
    val s = 8.dp
    val m = 12.dp
    val l = 16.dp
    val xl = 22.dp
    val Gutter = 16.dp
    val TouchTarget = 44.dp
}

object Motion {
    const val SPRING_STIFFNESS = 300f
    const val SPRING_DAMPING_RATIO = 1f // critically damped: no overshoot on controls
    const val BALLOON_POP_MS = 320
    const val BALLOON_FADE_MS = 400
    const val CAMERA_EASE_MS = 700
    const val HALO_LOOP_MS = 1400
    const val LIVE_BREATHE_MS = 2000
    const val DIGIT_ROLL_MS = 300
    const val HANDOFF_HOLD_MS = 4000L
    const val CROSSFADE_MS = 150L
}
