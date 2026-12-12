package com.example.squelch.ui.screens.paywall

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.FlightTakeoff
import androidx.compose.material.icons.filled.History
import androidx.compose.material.icons.filled.NotificationsActive
import androidx.compose.material.icons.filled.Radio
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.PLAY_SUBSCRIPTIONS_URL
import com.example.squelch.PRIVACY_URL
import com.example.squelch.TERMS_URL
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.PaywallRules
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.ui.components.AirPill
import com.example.squelch.ui.components.AirState
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.PlanCard
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.SpeechBalloon
import com.example.squelch.ui.components.TailDirection
import com.example.squelch.ui.components.TrialTimeline
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Shadow
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import kotlinx.coroutines.delay

/**
 * Paywall (SCREENS §6, BUSINESS_LOGIC §6). Close button always visible; price and trial timeline before
 * the store sheet; no weekly plan; "Keep listening free" always available.
 */
@Composable
fun PaywallScreen(container: AppContainer, nav: AppNavigator, trigger: PaywallTrigger, subject: String?) {
    val config by container.config.collectAsStateWithLifecycle()
    val access by container.access.collectAsStateWithLifecycle()
    val store by container.billing.state.collectAsStateWithLifecycle()
    val vm: PaywallViewModel = viewModel {
        PaywallViewModel(container.billing, config?.paywall?.offeringId, container::onPurchased)
    }
    val state by vm.state.collectAsStateWithLifecycle()
    val context = LocalContext.current

    LaunchedEffect(state.success) {
        if (state.success) {
            delay(1_400)
            nav.back() // return to the triggering action
        }
    }

    Box(Modifier.fillMaxSize().background(SquelchColors.Base)) {
        Column(
            Modifier.fillMaxSize().verticalScroll(rememberScrollState()).statusBarsPadding().navigationBarsPadding()
                .padding(horizontal = Space.Gutter).padding(top = 64.dp, bottom = Space.xl),
            verticalArrangement = Arrangement.spacedBy(Space.l),
        ) {
            Text(
                config?.paywall?.headline ?: PaywallRules.HEADLINE,
                style = SquelchType.Display.copy(fontSize = SquelchType.Display.fontSize * 0.8f),
                color = SquelchColors.OnBase,
                modifier = Modifier.semantics { heading() },
            )
            PaywallRules.contextLine(trigger, subject)?.let { Text(it, style = SquelchType.Headline, color = SquelchColors.OnBaseMuted) }

            if (access.isPremium) {
                Subscribed(store.productId ?: access.product, store.managementUrl, context)
                return@Column
            }

            Comparison()
            Column(verticalArrangement = Arrangement.spacedBy(Space.s)) {
                Benefit(Icons.Filled.Radio, "Live, not 60 seconds late")
                Benefit(Icons.Filled.FlightTakeoff, "Follow any flight")
                Benefit(Icons.Filled.History, "Rewind 30 days")
                Benefit(Icons.Filled.NotificationsActive, "Mayday alerts")
            }

            when {
                state.loading -> repeat(3) { SkeletonPanel(Modifier.fillMaxWidth(), lines = 2) }
                state.unavailable -> CaptionBox("Heads up…", "Purchases aren't available right now. Everything free keeps working.") {
                    Chip("Retry", onClick = { vm.load() })
                }
                else -> {
                    state.plans.forEach { plan -> PlanCard(plan, plan.id == state.selectedId, { vm.select(plan.id) }, Modifier.fillMaxWidth()) }
                    val selected = state.selected
                    if (selected != null) {
                        val steps = PaywallRules.timeline(selected)
                        if (steps != null) {
                            TrialTimeline(steps, Modifier.fillMaxWidth())
                        } else if (selected.kind == com.example.squelch.domain.PlanKind.FLIGHT_PASS) {
                            Text(PaywallRules.PASS_NOTE, style = SquelchType.Body, color = SquelchColors.OnBase)
                        }
                        state.failure?.let { msg ->
                            CaptionBox("Hmm…", msg) { Chip("Retry", onClick = { activityOf(context)?.let(vm::purchase) }) }
                        }
                        ComicButton(
                            PaywallRules.cta(selected),
                            { activityOf(context)?.let(vm::purchase) },
                            Modifier.fillMaxWidth(),
                            enabled = !state.purchasing,
                            loading = state.purchasing,
                        )
                    }
                }
            }
            Text(
                "Keep listening free",
                style = SquelchType.Button,
                color = SquelchColors.Cyan,
                textAlign = TextAlign.Center,
                modifier = Modifier.fillMaxWidth().tap("Keep listening free", nav::back).padding(Space.s),
            )
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceEvenly) {
                FooterLink(if (state.restoring) "Restoring…" else "Restore purchase") { vm.restore() }
                FooterLink("Terms") { open(context, TERMS_URL) }
                FooterLink("Privacy") { open(context, PRIVACY_URL) }
            }
        }
        // Close (X), always, on top of everything.
        ComicIconButton(
            Icons.Filled.Close,
            "Close",
            nav::back,
            Modifier.align(Alignment.TopEnd).statusBarsPadding().padding(Space.Gutter),
        )
        if (state.success) {
            Text(
                "You're live",
                style = SquelchType.Section,
                color = SquelchColors.Ink,
                modifier = Modifier.align(Alignment.Center)
                    .comicPanel(fill = SquelchColors.Cyan, radius = Radius.Button)
                    .padding(horizontal = Space.xl, vertical = Space.m)
                    .semantics { liveRegion = LiveRegionMode.Polite },
            )
        }
    }
}

@Composable
private fun Comparison() {
    Row(horizontalArrangement = Arrangement.spacedBy(Space.m)) {
        Column(
            Modifier.weight(1f).comicPanel(fill = SquelchColors.Lock).padding(Space.m),
            verticalArrangement = Arrangement.spacedBy(Space.s),
        ) {
            Text("FREE", style = SquelchType.Label, color = SquelchColors.OnBaseMuted)
            Icon(Icons.Filled.FlightTakeoff, contentDescription = null, tint = SquelchColors.OnBaseMuted, modifier = Modifier.size(28.dp))
            SpeechBalloon(speaker = "Pilot", dotColor = SquelchColors.White, words = null, visibleWords = 0, tail = TailDirection.NONE)
            Text("60 s behind, no words", style = SquelchType.Label, color = SquelchColors.OnBase)
        }
        Column(
            Modifier.weight(1f).comicPanel(fill = SquelchColors.CyanTint).padding(Space.m),
            verticalArrangement = Arrangement.spacedBy(Space.s),
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("PREMIUM", style = SquelchType.Label, color = SquelchColors.Ink)
                Spacer(Modifier.weight(1f))
                AirPill(AirState.ON_AIR)
            }
            Icon(Icons.Filled.FlightTakeoff, contentDescription = null, tint = SquelchColors.Ink, modifier = Modifier.size(28.dp))
            SpeechBalloon(speaker = "Tower", dotColor = SquelchColors.Cyan, words = listOf("Cleared"), visibleWords = 1, tail = TailDirection.NONE)
            Text("Live, every word", style = SquelchType.Label, color = SquelchColors.Ink)
        }
    }
}

@Composable
private fun Benefit(icon: ImageVector, text: String) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.size(36.dp).comicPanel(fill = SquelchColors.Cyan, radius = 18.dp, shadow = Shadow.Small), contentAlignment = Alignment.Center) {
            Icon(icon, contentDescription = null, tint = SquelchColors.Ink, modifier = Modifier.size(20.dp))
        }
        Spacer(Modifier.width(Space.m))
        Text(text, style = SquelchType.Headline, color = SquelchColors.OnBase)
    }
}

@Composable
private fun Subscribed(product: String?, managementUrl: String?, context: Context) {
    Column(Modifier.fillMaxWidth().comicPanel().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Text("You're Premium", style = SquelchType.Section, color = SquelchColors.Ink)
        Text(
            when {
                product == null -> "Everything is unlocked."
                product.contains("flight_pass") -> "Flight pass: 24 hours of everything. Nothing renews."
                product.contains("annual") -> "Annual plan. Everything is unlocked."
                else -> "Monthly plan. Everything is unlocked."
            },
            style = SquelchType.Body,
            color = SquelchColors.Ink,
        )
        ComicButton("Manage in Google Play", { open(context, managementUrl ?: PLAY_SUBSCRIPTIONS_URL) }, Modifier.fillMaxWidth(), kind = ButtonKind.SECONDARY)
    }
    Spacer(Modifier.height(Space.l))
}

@Composable
private fun FooterLink(text: String, onClick: () -> Unit) {
    Text(text, style = SquelchType.Label, color = SquelchColors.OnBaseMuted, modifier = Modifier.tap(text, onClick).padding(Space.s))
}

private fun open(context: Context, url: String) {
    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
}

private tailrec fun activityOf(context: Context): Activity? = when (context) {
    is Activity -> context
    is ContextWrapper -> activityOf(context.baseContext)
    else -> null
}
