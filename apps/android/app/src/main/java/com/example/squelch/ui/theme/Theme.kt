package com.example.squelch.ui.theme

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.unit.Dp

/** Accessibility and display preferences that every component reads. */
@Immutable
data class UiPrefs(
    /** System "Remove animations" (animator duration scale 0): no halos, typing, pop-in or waveform; camera cuts. */
    val reducedMotion: Boolean = false,
    /** Settings > Captions > high contrast: strokes thicken to 3 dp. */
    val highContrast: Boolean = false,
    /** Settings > Captions text size multiplier applied to balloon text on top of the system font scale. */
    val captionScale: Float = 1f,
    /** Settings > Audio > read transmissions aloud: balloons become polite live regions for TalkBack. */
    val readAloud: Boolean = false,
) {
    val panelStroke: Dp get() = if (highContrast) Stroke.HighContrast else Stroke.Panel
    val smallStroke: Dp get() = if (highContrast) Stroke.HighContrast else Stroke.Small
}

val LocalUiPrefs = staticCompositionLocalOf { UiPrefs() }

private val colorScheme = darkColorScheme(
    primary = SquelchColors.Cyan,
    onPrimary = SquelchColors.Ink,
    secondary = SquelchColors.Violet,
    onSecondary = SquelchColors.Ink,
    tertiary = SquelchColors.Red,
    background = SquelchColors.Base,
    onBackground = SquelchColors.OnBase,
    surface = SquelchColors.Paper,
    onSurface = SquelchColors.Ink,
    surfaceVariant = SquelchColors.Paper,
    onSurfaceVariant = SquelchColors.Muted,
    surfaceContainer = SquelchColors.Paper,
    surfaceContainerHigh = SquelchColors.Paper,
    surfaceContainerLow = SquelchColors.Paper,
    outline = SquelchColors.Ink,
    error = SquelchColors.Red,
    onError = SquelchColors.White,
)

private val typography = Typography(
    displayLarge = SquelchType.Display,
    headlineLarge = SquelchType.Title,
    headlineMedium = SquelchType.Section,
    titleLarge = SquelchType.Headline,
    bodyLarge = SquelchType.Balloon,
    bodyMedium = SquelchType.Body,
    labelLarge = SquelchType.Button,
    labelMedium = SquelchType.LabelLg,
    labelSmall = SquelchType.Label,
)

/** Material3 themed with the comic tokens; components use [SquelchColors]/[SquelchType] directly. */
@Composable
fun SquelchTheme(prefs: UiPrefs = UiPrefs(), content: @Composable () -> Unit) {
    CompositionLocalProvider(LocalUiPrefs provides prefs) {
        MaterialTheme(colorScheme = colorScheme, typography = typography, content = content)
    }
}
