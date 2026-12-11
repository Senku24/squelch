package com.example.squelch.ui.theme

import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import com.example.squelch.R

/** Bangers (display only, never sentences > 8 words, never < 15 sp) and Inter (variable), both SIL OFL, bundled. */
val Bangers = FontFamily(Font(R.font.bangers_regular))

val Inter = FontFamily(
    Font(R.font.inter_variable, FontWeight.W400),
    Font(R.font.inter_variable, FontWeight.W600),
    Font(R.font.inter_variable, FontWeight.W700),
    Font(R.font.inter_variable, FontWeight.W800),
)

/** All numerals use tabular figures. */
private const val TNUM = "tnum"

object SquelchType {
    val Display = TextStyle(fontFamily = Bangers, fontSize = 52.sp, lineHeight = 0.95.em, letterSpacing = 0.5.sp)
    val Title = TextStyle(fontFamily = Bangers, fontSize = 34.sp, lineHeight = 1.em, letterSpacing = 0.5.sp, fontFeatureSettings = TNUM)
    val Section = TextStyle(fontFamily = Bangers, fontSize = 24.sp, lineHeight = 1.1.em, letterSpacing = 0.5.sp)
    val CodeLg = TextStyle(fontFamily = Bangers, fontSize = 34.sp, lineHeight = 1.em, fontFeatureSettings = TNUM)
    val CodeMd = TextStyle(fontFamily = Bangers, fontSize = 24.sp, lineHeight = 1.em, fontFeatureSettings = TNUM)
    val Balloon = TextStyle(fontFamily = Inter, fontWeight = FontWeight.W700, fontSize = 15.sp, lineHeight = 1.3.em, fontFeatureSettings = TNUM)
    val Body = TextStyle(fontFamily = Inter, fontWeight = FontWeight.W600, fontSize = 14.sp, lineHeight = 1.35.em, fontFeatureSettings = TNUM)
    val Label = TextStyle(fontFamily = Inter, fontWeight = FontWeight.W800, fontSize = 11.sp, fontFeatureSettings = TNUM)
    val LabelLg = TextStyle(fontFamily = Inter, fontWeight = FontWeight.W700, fontSize = 13.sp, fontFeatureSettings = TNUM)
    val Button = TextStyle(fontFamily = Inter, fontWeight = FontWeight.W800, fontSize = 15.sp, fontFeatureSettings = TNUM)
    val Headline = TextStyle(fontFamily = Inter, fontWeight = FontWeight.W800, fontSize = 17.sp, lineHeight = 1.25.em)
}
