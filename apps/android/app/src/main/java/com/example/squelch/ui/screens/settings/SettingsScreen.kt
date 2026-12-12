package com.example.squelch.ui.screens.settings

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Slider
import androidx.compose.material3.SliderDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.semantics.toggleableState
import androidx.compose.ui.state.ToggleableState
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.PLAY_SUBSCRIPTIONS_URL
import com.example.squelch.core.net.AlertsUpdate
import com.example.squelch.core.net.ApiException
import com.example.squelch.core.net.QuietHours
import com.example.squelch.core.prefs.AppSettings
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.push.FollowNotifier
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.screens.common.KnownAirports
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.AlertSubscription
import com.squelch.contracts.Market
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.time.ZoneId

data class SettingsUi(
    val alerts: List<AlertSubscription> = emptyList(),
    val alertsLoaded: Boolean = false,
    val saving: Boolean = false,
    val message: String? = null,
    val deleting: Boolean = false,
    val deleted: Boolean = false,
)

class SettingsViewModel(private val c: AppContainer) : ViewModel() {
    private val _ui = MutableStateFlow(SettingsUi())
    val ui: StateFlow<SettingsUi> = _ui.asStateFlow()

    init {
        viewModelScope.launch {
            runCatching { c.api.alerts() }.onSuccess { list -> _ui.update { it.copy(alerts = list, alertsLoaded = true) } }
                .onFailure { _ui.update { it.copy(alertsLoaded = true) } }
        }
    }

    /** Free: one airport, high severity only (BUSINESS_LOGIC §5); the server enforces the same. */
    fun toggleAirportAlerts(icao: String, on: Boolean, settings: AppSettings) {
        val access = c.access.value
        val current = ui.value.alerts.filterNot { it.scopeKind == "airport" && it.scopeValue == icao }
        val airports = current.count { it.scopeKind == "airport" }
        if (on && airports >= access.maxAlertAirports()) {
            _ui.update { it.copy(message = "upgrade") }
            return
        }
        val next = if (on) current + AlertSubscription(scopeKind = "airport", scopeValue = icao, minSeverity = access.allowedSeverities().first(), includeBanter = false) else current
        save(next, settings)
    }

    fun setBanter(on: Boolean, settings: AppSettings) = save(ui.value.alerts.map { it.copy(includeBanter = on) }, settings)

    fun setMinSeverity(sev: String, settings: AppSettings) {
        if (sev !in c.access.value.allowedSeverities()) {
            _ui.update { it.copy(message = "upgrade") }
            return
        }
        save(ui.value.alerts.map { it.copy(minSeverity = sev) }, settings)
    }

    fun saveSchedule(settings: AppSettings) = save(ui.value.alerts, settings)

    private fun save(list: List<AlertSubscription>, s: AppSettings) {
        val previous = ui.value.alerts
        _ui.update { it.copy(alerts = list, saving = true, message = null) }
        viewModelScope.launch {
            try {
                c.api.saveAlerts(
                    AlertsUpdate(
                        subscriptions = list,
                        dailyCap = s.dailyCap,
                        quietHours = if (s.quietHoursOn) QuietHours(s.quietStart, s.quietEnd, ZoneId.systemDefault().id) else null,
                    ),
                )
                _ui.update { it.copy(saving = false) }
            } catch (e: ApiException) {
                _ui.update { it.copy(alerts = previous, saving = false, message = if (e.needsUpgrade) "upgrade" else "Couldn't save alerts. Try again.") }
            }
        }
    }

    fun setDailyCap(v: Int, s: AppSettings) = viewModelScope.launch {
        c.prefs.setDailyCap(v)
        saveSchedule(s.copy(dailyCap = v))
    }

    fun setQuiet(on: Boolean, s: AppSettings) = viewModelScope.launch {
        c.prefs.setQuietHours(on, s.quietStart, s.quietEnd)
        saveSchedule(s.copy(quietHoursOn = on))
    }

    fun export() = viewModelScope.launch {
        _ui.update { it.copy(message = null) }
        val ok = runCatching { c.api.exportData() }.isSuccess
        _ui.update { it.copy(message = if (ok) "Export requested. We'll have it ready in the app within 30 days." else "Couldn't request the export. Try again.") }
    }

    /** PIPEDA / UK GDPR / DPDP deletion: server deletes within 30 days; the device forgets everything now. */
    fun deleteAccount() = viewModelScope.launch {
        _ui.update { it.copy(deleting = true, message = null) }
        try {
            c.api.deleteAccount()
            c.audio.stop()
            FollowNotifier.clear(c.app)
            c.trialReminder.cancel()
            c.prefs.clearAll()
            c.sessions.signOutLocally()
            _ui.update { it.copy(deleting = false, deleted = true) }
        } catch (e: ApiException) {
            _ui.update { it.copy(deleting = false, message = if (e.status == 0) "You're offline. Try again when connected." else "Couldn't delete the account. Try again.") }
        }
    }

    fun restore() = viewModelScope.launch {
        val r = c.billing.restore()
        _ui.update { it.copy(message = if (r is com.example.squelch.billing.PurchaseOutcome.Failed) r.message else if (c.billing.state.value.active) "Purchase restored." else "No purchase found for this account.") }
        if (c.billing.state.value.active) c.onPurchased(0, null)
    }

    fun clearMessage() = _ui.update { it.copy(message = null) }
}

@Composable
fun SettingsScreen(container: AppContainer, nav: AppNavigator) {
    val vm: SettingsViewModel = viewModel { SettingsViewModel(container) }
    val ui by vm.ui.collectAsStateWithLifecycle()
    val settings by container.prefs.settings.collectAsStateWithLifecycle(AppSettings())
    val access by container.access.collectAsStateWithLifecycle()
    val store by container.billing.state.collectAsStateWithLifecycle()
    val scope = androidx.compose.runtime.rememberCoroutineScope()
    val context = LocalContext.current
    var confirmDelete by remember { mutableStateOf(false) }

    if (ui.deleted) {
        androidx.compose.runtime.LaunchedEffect(Unit) { nav.restartOnboarding() }
    }
    if (ui.message == "upgrade") {
        androidx.compose.runtime.LaunchedEffect(Unit) {
            vm.clearMessage()
            nav.paywall(PaywallTrigger.ALERTS)
        }
    }

    NavyScreen("Settings", nav::back) {
        ui.message?.takeIf { it != "upgrade" }?.let { msg -> item { CaptionBox("Note…", msg) { Chip("OK", onClick = vm::clearMessage) } } }

        item {
            Section("Home airport") {
                val home = settings.homeAirport
                Text(
                    home?.let { "${KnownAirports.code(it)} ${KnownAirports.city(it)}".trim() } ?: "Not set",
                    style = SquelchType.Headline,
                    color = SquelchColors.Ink,
                )
                Text("Your home airport is live for free. You can change it once every 7 days.", style = SquelchType.Label, color = SquelchColors.Muted)
                ComicButton("Change home airport", nav::search, kind = ButtonKind.SECONDARY)
            }
        }

        item {
            Section("Alerts") {
                // Home airport plus any airport already subscribed (both are ICAO codes).
                val airports = (listOfNotNull(settings.homeAirport) + ui.alerts.filter { it.scopeKind == "airport" }.map { it.scopeValue }).distinct()
                if (!ui.alertsLoaded) Text("Loading…", style = SquelchType.Label, color = SquelchColors.Muted)
                if (airports.isEmpty()) Text("Set a home airport to get alerts.", style = SquelchType.Label, color = SquelchColors.Muted)
                airports.forEach { icao ->
                    val on = ui.alerts.any { it.scopeKind == "airport" && it.scopeValue == icao }
                    ToggleRow("Alerts for ${KnownAirports.code(icao)}", on) { vm.toggleAirportAlerts(icao, it, settings) }
                }
                if (!access.isPremium) Text("Free: one airport, Mayday-level events only.", style = SquelchType.Label, color = SquelchColors.Muted)
                val minSev = ui.alerts.firstOrNull()?.minSeverity ?: "high"
                Text("Event types", style = SquelchType.LabelLg, color = SquelchColors.Ink)
                Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) {
                    listOf("high" to "Emergencies", "medium" to "+ Go-arounds", "low" to "Everything").forEach { (sev, label) ->
                        Chip(label, fill = if (minSev == sev) SquelchColors.Cyan else SquelchColors.Paper, onClick = { vm.setMinSeverity(sev, settings) })
                    }
                }
                ToggleRow("Include banter", ui.alerts.any { it.includeBanter == true }) { vm.setBanter(it, settings) }
                ToggleRow("Quiet hours ${settings.quietStart}–${settings.quietEnd}", settings.quietHoursOn) { vm.setQuiet(it, settings) }
                Text("Daily cap: ${settings.dailyCap} alerts", style = SquelchType.LabelLg, color = SquelchColors.Ink)
                Slider(
                    value = settings.dailyCap.toFloat(),
                    onValueChange = { vm.setDailyCap(it.toInt(), settings) },
                    valueRange = 0f..20f,
                    steps = 19,
                    colors = SliderDefaults.colors(thumbColor = SquelchColors.Ink, activeTrackColor = SquelchColors.Cyan),
                    modifier = Modifier.semantics { contentDescription = "Daily alert cap" },
                )
            }
        }

        item {
            Section("Audio") {
                ToggleRow("Stop audio when I leave the app", settings.stopAudioOnLeave) { v -> scope.launch { container.prefs.setStopAudioOnLeave(v) } }
                ToggleRow("Camera follows the speaker", settings.autoCamera) { v -> scope.launch { container.prefs.setAutoCamera(v) } }
                ToggleRow("Read transmissions aloud (TalkBack)", settings.readAloud) { v -> scope.launch { container.prefs.setReadAloud(v) } }
            }
        }

        item {
            Section("Captions") {
                Text("Text size ${"%.0f".format(settings.captionScale * 100)}%", style = SquelchType.LabelLg, color = SquelchColors.Ink)
                Slider(
                    value = settings.captionScale,
                    onValueChange = { v -> scope.launch { container.prefs.setCaptionScale(v) } },
                    valueRange = 0.85f..1.6f,
                    colors = SliderDefaults.colors(thumbColor = SquelchColors.Ink, activeTrackColor = SquelchColors.Cyan),
                    modifier = Modifier.semantics { contentDescription = "Caption text size" },
                )
                ToggleRow("High contrast", settings.highContrast) { v -> scope.launch { container.prefs.setHighContrast(v) } }
            }
        }

        item {
            Section("Edition") {
                val name = when (access.edition) {
                    Market.US -> "United States"
                    Market.CA -> "Canada"
                    Market.UK -> "United Kingdom"
                    Market.IN -> "India"
                }
                Text(name, style = SquelchType.Headline, color = SquelchColors.Ink)
                Text(
                    if (access.localAudioEdition) {
                        "Set from your store country. Live local audio is available."
                    } else {
                        "Set from your store country. Local law restricts receiving ATC radio, so there is no local live audio. Traffic, maps and lessons work, and you can listen to North American airports."
                    },
                    style = SquelchType.Label,
                    color = SquelchColors.Muted,
                )
            }
        }

        item {
            Section("Premium") {
                if (access.isPremium) {
                    Text(
                        when {
                            access.product?.contains("flight_pass") == true -> "Flight pass"
                            access.product?.contains("annual") == true -> "Annual"
                            else -> "Monthly"
                        } + if (store.inTrial) " · free trial" else "",
                        style = SquelchType.Headline,
                        color = SquelchColors.Ink,
                    )
                    ComicButton("Manage in Google Play", {
                        runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(store.managementUrl ?: PLAY_SUBSCRIPTIONS_URL))) }
                    }, kind = ButtonKind.SECONDARY)
                } else {
                    Text("Free", style = SquelchType.Headline, color = SquelchColors.Ink)
                    ComicButton("See Premium", { nav.paywall(PaywallTrigger.SETTINGS) })
                }
                Text("Restore purchase", style = SquelchType.Button, color = SquelchColors.Ink, modifier = Modifier.tap("Restore purchase") { vm.restore() }.padding(vertical = Space.s))
            }
        }

        item {
            Section("Privacy") {
                Text("We never show private owners. You can export or delete your data at any time.", style = SquelchType.Label, color = SquelchColors.Muted)
                ComicButton("Export my data", { vm.export() }, kind = ButtonKind.SECONDARY)
                ComicButton("Delete my account", { confirmDelete = true }, kind = ButtonKind.DANGER, loading = ui.deleting, enabled = !ui.deleting)
            }
        }

        item {
            Section("About") {
                Text("Attributions: OpenStreetMap, adsb.lol (ODbL), fonts (OFL).", style = SquelchType.Label, color = SquelchColors.Muted)
                ComicButton("About", nav::about, kind = ButtonKind.SECONDARY)
            }
        }
    }

    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            title = { Text("Delete your account?", style = SquelchType.Section) },
            text = {
                Text(
                    "This removes your logbook, alerts and listening history. Deletion completes within 30 days. A store subscription keeps billing until you cancel it in Google Play.",
                    style = SquelchType.Body,
                )
            },
            confirmButton = {
                TextButton({
                    confirmDelete = false
                    vm.deleteAccount()
                }) { Text("Delete", color = SquelchColors.Red) }
            },
            dismissButton = { TextButton({ confirmDelete = false }) { Text("Keep it") } },
            containerColor = SquelchColors.Paper,
        )
    }
}

@Composable
private fun Section(title: String, content: @Composable () -> Unit) {
    Column(Modifier.fillMaxWidth().comicPanel().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Text(title, style = SquelchType.Section, color = SquelchColors.Ink, modifier = Modifier.semantics { heading() })
        content()
    }
}

@Composable
private fun ToggleRow(label: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(
        Modifier.fillMaxWidth().semantics(mergeDescendants = true) {
            stateDescription = if (checked) "On" else "Off"
            toggleableState = ToggleableState(checked)
        },
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, style = SquelchType.Body, color = SquelchColors.Ink, modifier = Modifier.weight(1f))
        Switch(checked, onChange, colors = SwitchDefaults.colors(checkedTrackColor = SquelchColors.Cyan, checkedThumbColor = SquelchColors.Ink))
    }
}
