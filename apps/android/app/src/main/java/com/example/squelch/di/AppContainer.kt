package com.example.squelch.di

import android.app.Application
import com.example.squelch.BuildConfig
import com.example.squelch.audio.AudioController
import com.example.squelch.billing.Billing
import com.example.squelch.billing.NoopBilling
import com.example.squelch.billing.RevenueCatBilling
import com.example.squelch.billing.TrialReminderScheduler
import com.example.squelch.core.auth.AuthInterceptor
import com.example.squelch.core.auth.KeystoreTokenStore
import com.example.squelch.core.auth.SessionRepository
import com.example.squelch.core.auth.TokenAuthenticator
import com.example.squelch.core.net.ApiClient
import com.example.squelch.core.net.SquelchApi
import com.example.squelch.core.prefs.UserPrefs
import com.example.squelch.core.system.ConnectivityMonitor
import com.example.squelch.core.system.storefrontCountry
import com.example.squelch.core.ws.RealtimeClient
import com.example.squelch.domain.Access
import com.example.squelch.domain.PaywallRules
import com.example.squelch.push.SquelchMessagingService
import com.squelch.contracts.Config
import com.squelch.contracts.Tier
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import okhttp3.OkHttpClient
import java.time.Instant
import java.util.concurrent.TimeUnit

/**
 * Manual dependency injection: one container built in [com.example.squelch.SquelchApp]. Chosen over Hilt to
 * keep the build free of annotation processing and the graph readable in one file (docs/DECISIONS.md).
 */
class AppContainer(val app: Application) {
    val appScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    val prefs = UserPrefs(app)
    private val tokens = KeystoreTokenStore(app)

    private val baseHttp = OkHttpClient.Builder()
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(20, TimeUnit.SECONDS)
        .callTimeout(30, TimeUnit.SECONDS)
        .build()

    private val deviceId: String by lazy { runBlocking(Dispatchers.IO) { prefs.deviceId() } }

    val sessions = SessionRepository(
        http = baseHttp,
        baseUrl = BuildConfig.API_BASE_URL,
        tokens = tokens,
        deviceId = { deviceId },
        storefront = { storefrontCountry(app) },
    )

    private val apiHttp = baseHttp.newBuilder()
        .addInterceptor(AuthInterceptor(sessions))
        .authenticator(TokenAuthenticator(sessions))
        .build()

    val api = SquelchApi(ApiClient(BuildConfig.API_BASE_URL, apiHttp))

    val realtime = RealtimeClient(baseHttp.newBuilder().readTimeout(0, TimeUnit.MILLISECONDS).callTimeout(0, TimeUnit.MILLISECONDS).build(), BuildConfig.WS_URL, sessions, appScope)

    val connectivity = ConnectivityMonitor(app, appScope)

    val billing: Billing = if (BuildConfig.REVENUECAT_KEY.isBlank()) NoopBilling() else RevenueCatBilling(app, BuildConfig.REVENUECAT_KEY, BuildConfig.DEBUG)

    val trialReminder = TrialReminderScheduler(app)

    val audio = AudioController(app, api, realtime, prefs, appScope)

    private val _config = MutableStateFlow<Config?>(null)
    val config: StateFlow<Config?> = _config.asStateFlow()

    /**
     * Effective access. The store entitlement unlocks the UI immediately after purchase (B9); the server tier
     * catches up through the session refresh and webhook, and the server decides which stream it signs.
     */
    val access: StateFlow<Access> = combine(sessions.user, billing.state, config, prefs.settings) { user, store, cfg, settings ->
        Access(
            tier = if (user?.tier == Tier.PREMIUM || store.active) Tier.PREMIUM else Tier.FREE,
            product = user?.product ?: store.productId?.let(::productKind),
            homeFeedId = user?.homeFeedId ?: settings.homeFeedId,
            edition = cfg?.edition ?: user?.edition ?: sessions.edition,
            followFreeSeconds = cfg?.followFreeSeconds ?: 120,
            freeDelaySeconds = cfg?.freeDelaySeconds ?: 60,
        )
    }.stateIn(appScope, SharingStarted.Eagerly, Access(Tier.FREE))

    /** Session, config, RevenueCat identity and push registration. Safe to call again (pull to refresh, reconnect). */
    fun bootstrap() {
        appScope.launch {
            val user = runCatching { sessions.ensure() }.getOrNull()
            user?.id?.let { id ->
                sessions.revenuecatAppUserId = id
                billing.logIn(id)
            }
            runCatching { api.config() }.onSuccess { _config.value = it }
            if (prefs.current().onboardingDone) SquelchMessagingService.enable(app) { api.registerPushToken(it) }
        }
        // Day-5 reminder follows the store: cancelled as soon as the subscription will not renew.
        appScope.launch {
            billing.state.map { it.willRenew to it.inTrial }.distinctUntilChanged().collect { (willRenew, inTrial) ->
                if (!willRenew || !inTrial) trialReminder.cancel()
            }
        }
    }

    /** Called after a successful purchase: schedule the local reminder and pull the new tier from the server. */
    fun onPurchased(trialDays: Int, priceFormatted: String?) {
        val st = billing.state.value
        if (st.inTrial || trialDays > 0) {
            PaywallRules.reminderAt(Instant.now(), trialDays, st.expiresAt)?.let { trialReminder.schedule(it, priceFormatted) }
        }
        appScope.launch { runCatching { sessions.ensure(force = true) } }
    }

    private fun productKind(id: String): String = when {
        id.contains("flight_pass") -> "flight_pass"
        id.contains("student") -> "student_annual"
        id.contains("annual") || id.contains("year") -> "annual"
        else -> "monthly"
    }
}
