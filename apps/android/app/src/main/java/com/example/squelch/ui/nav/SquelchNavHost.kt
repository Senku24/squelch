package com.example.squelch.ui.nav

import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.navigation.NavDestination.Companion.hasRoute
import androidx.navigation.NavHostController
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.toRoute
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.DeepLink
import com.example.squelch.domain.Format
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.ui.components.MiniPlayer
import com.example.squelch.ui.screens.about.AboutScreen
import com.example.squelch.ui.screens.follow.FlightLogScreen
import com.example.squelch.ui.screens.follow.FollowScreen
import com.example.squelch.ui.screens.home.HomeScreen
import com.example.squelch.ui.screens.learn.LessonPlayerScreen
import com.example.squelch.ui.screens.learn.LessonsScreen
import com.example.squelch.ui.screens.logbook.LogbookScreen
import com.example.squelch.ui.screens.onboarding.OnboardingScreen
import com.example.squelch.ui.screens.paywall.PaywallScreen
import com.example.squelch.ui.screens.player.PlayerScreen
import com.example.squelch.ui.screens.player.TranscriptScreen
import com.example.squelch.ui.screens.replay.ReplayScreen
import com.example.squelch.ui.screens.requests.AirportRequestScreen
import com.example.squelch.ui.screens.search.SearchScreen
import com.example.squelch.ui.screens.settings.SettingsScreen
import com.example.squelch.ui.theme.SquelchColors

/** Bottom space screens leave for the mini player when it is showing. */
val LocalMiniPlayerInset = staticCompositionLocalOf { 0.dp }

/** Navigation actions shared by every screen. */
class AppNavigator(private val nav: NavHostController) {
    fun back() {
        if (!nav.popBackStack()) home()
    }

    fun home() = nav.navigate(HomeRoute) { popUpTo(0) { inclusive = true } }

    /** After account deletion: clear the back stack and start over. */
    fun restartOnboarding() = nav.navigate(OnboardingRoute) { popUpTo(0) { inclusive = true } }

    fun finishOnboarding(feedId: String?) {
        nav.navigate(HomeRoute) { popUpTo(OnboardingRoute) { inclusive = true } }
        if (feedId != null) player(feedId)
    }

    fun player(feedId: String, mapOnly: Boolean = false, airportIcao: String? = null) =
        nav.navigate(PlayerRoute(feedId, mapOnly, airportIcao)) { launchSingleTop = true }

    /** Airport by ICAO: the player resolves its busiest channel (map only when it has none, e.g. UK/IN). */
    fun airport(icao: String) = player(feedId = "", airportIcao = icao)

    fun follow(icao24: String) = nav.navigate(FollowRoute(icao24)) { launchSingleTop = true }

    fun replay(feedId: String? = null, eventId: String? = null, clipSlug: String? = null, atMs: Long? = null) =
        nav.navigate(ReplayRoute(feedId, eventId, clipSlug, atMs))

    fun search() = nav.navigate(SearchRoute) { launchSingleTop = true }

    fun paywall(trigger: PaywallTrigger, subject: String? = null) = nav.navigate(PaywallRoute(trigger.name, subject)) { launchSingleTop = true }

    fun settings() = nav.navigate(SettingsRoute)

    fun about() = nav.navigate(AboutRoute)

    fun airportRequest(icao: String? = null) = nav.navigate(AirportRequestRoute(icao))

    fun logbook() = nav.navigate(LogbookRoute)

    fun lessons() = nav.navigate(LessonsRoute)

    fun lesson(id: String) = nav.navigate(LessonRoute(id))

    fun transcript(feedId: String, icao24: String? = null) = nav.navigate(TranscriptRoute(feedId, icao24))

    fun flightLog(icao24: String) = nav.navigate(FlightLogRoute(icao24))

    fun open(link: DeepLink) = when (link) {
        is DeepLink.Feed -> player(link.feedId)
        is DeepLink.EventDetail -> replay(eventId = link.eventId)
        is DeepLink.ClipLink -> replay(clipSlug = link.slug)
        is DeepLink.FollowAircraft -> follow(link.icao24)
        is DeepLink.Airport -> airport(link.icao)
        DeepLink.Paywall -> paywall(PaywallTrigger.SETTINGS)
    }
}

@Composable
fun SquelchNavHost(container: AppContainer, onboardingDone: Boolean, pendingLink: DeepLink?, onLinkHandled: () -> Unit) {
    val navController = rememberNavController()
    val nav = remember(navController) { AppNavigator(navController) }
    val nowPlaying by container.audio.state.collectAsStateWithLifecycle()
    val access by container.access.collectAsStateWithLifecycle()
    val entry by navController.currentBackStackEntryAsState()
    val dest = entry?.destination
    val fullScreenAudio = dest != null && (
        dest.hasRoute<PlayerRoute>() || dest.hasRoute<FollowRoute>() || dest.hasRoute<PaywallRoute>() ||
            dest.hasRoute<OnboardingRoute>() || dest.hasRoute<ReplayRoute>() || dest.hasRoute<LessonRoute>()
        )
    val showMini = nowPlaying != null && !fullScreenAudio
    val miniInset: Dp = if (showMini) 84.dp else 0.dp

    LaunchedEffect(pendingLink, onboardingDone) {
        val link = pendingLink ?: return@LaunchedEffect
        if (onboardingDone) {
            nav.open(link)
            onLinkHandled()
        }
    }

    CompositionLocalProvider(LocalMiniPlayerInset provides miniInset) {
        Box(Modifier.fillMaxSize().background(SquelchColors.Base)) {
            NavHost(navController, startDestination = if (onboardingDone) HomeRoute else OnboardingRoute) {
                composable<OnboardingRoute> { OnboardingScreen(container, nav) }
                composable<HomeRoute> { HomeScreen(container, nav) }
                composable<PlayerRoute> { PlayerScreen(container, nav, it.toRoute()) }
                composable<FollowRoute> { FollowScreen(container, nav, it.toRoute<FollowRoute>().icao24) }
                composable<ReplayRoute> { ReplayScreen(container, nav, it.toRoute()) }
                composable<SearchRoute>(
                    enterTransition = { slideInVertically { h -> h } },
                    exitTransition = { slideOutVertically { h -> h } },
                ) { SearchScreen(container, nav) }
                composable<PaywallRoute>(
                    enterTransition = { slideInVertically { h -> h } },
                    exitTransition = { slideOutVertically { h -> h } },
                ) {
                    val r = it.toRoute<PaywallRoute>()
                    PaywallScreen(container, nav, runCatching { PaywallTrigger.valueOf(r.trigger) }.getOrDefault(PaywallTrigger.SETTINGS), r.subject)
                }
                composable<SettingsRoute> { SettingsScreen(container, nav) }
                composable<AboutRoute> { AboutScreen(nav) }
                composable<AirportRequestRoute> { AirportRequestScreen(container, nav, it.toRoute<AirportRequestRoute>().icao) }
                composable<LogbookRoute> { LogbookScreen(container, nav) }
                composable<LessonsRoute> { LessonsScreen(container, nav) }
                composable<LessonRoute> { LessonPlayerScreen(container, nav, it.toRoute<LessonRoute>().lessonId) }
                composable<TranscriptRoute> {
                    val r = it.toRoute<TranscriptRoute>()
                    TranscriptScreen(container, nav, r.feedId, r.icao24)
                }
                composable<FlightLogRoute> { FlightLogScreen(container, nav, it.toRoute<FlightLogRoute>().icao24) }
            }
            val np = nowPlaying
            if (showMini && np != null) {
                MiniPlayer(
                    title = "${np.feed.label} ${Format.frequency(np.feed.frequencyMhz)}",
                    subtitle = when {
                        np.error != null -> np.error
                        np.delaySeconds > 0 -> "Listening ${np.delaySeconds} s behind"
                        access.isPremium -> "Live"
                        else -> "Live at your home airport"
                    },
                    playing = np.isPlaying,
                    onToggle = { container.audio.togglePause() },
                    onOpen = { nav.player(np.feed.id) },
                    modifier = Modifier.align(Alignment.BottomCenter).navigationBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp),
                )
            }
        }
    }
}
