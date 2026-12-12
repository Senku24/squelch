package com.example.squelch.ui.screens

import com.example.squelch.core.prefs.PinnedAirport
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.screens.home.HomeSource
import com.example.squelch.ui.screens.home.HomeTab
import com.example.squelch.ui.screens.home.HomeViewModel
import com.google.common.truth.Truth.assertThat
import com.squelch.contracts.Event
import com.squelch.contracts.Feed
import com.squelch.contracts.HomeFeed
import com.squelch.contracts.HomeFeedSection
import com.squelch.contracts.WsFeedStatus
import com.squelch.contracts.WsServerMessage
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Rule
import org.junit.Test

class HomeViewModelTest {
    @get:Rule val main = MainDispatcherRule()

    private class FakeSource(var fail: Boolean = false) : HomeSource {
        val pinnedFlow = MutableStateFlow(listOf(PinnedAirport("f1", "SFO", "San Francisco")))
        val msgs = MutableSharedFlow<WsServerMessage>(extraBufferCapacity = 8)
        var watched: List<String> = emptyList()
        override val pinned: Flow<List<PinnedAirport>> = pinnedFlow
        override val online = MutableStateFlow(true)
        override val messages: Flow<WsServerMessage> = msgs
        override val alertsSeenAtMs = MutableStateFlow(0L)
        override val homeAirport = MutableStateFlow<String?>("KSFO")

        override suspend fun homeFeed(near: String?): HomeFeed {
            if (fail) throw RuntimeException("boom")
            return HomeFeed(
                pinned = listOf(Feed(id = "f1", label = "SFO Tower", kind = "tower", frequencyMhz = "120.5", status = "live", listeners = 42)),
                sections = listOf(HomeFeedSection(id = "now", title = "Happening now", cards = listOf(Event(id = "e1", type = "emergency", publishedAt = "2026-12-12T10:00:00Z")))),
            )
        }

        override suspend fun nearby(near: String) = emptyList<Feed>()

        override suspend fun unpin(feedId: String) {
            pinnedFlow.value = pinnedFlow.value.filterNot { it.feedId == feedId }
        }

        override suspend fun savePinned(list: List<PinnedAirport>) {
            pinnedFlow.value = list
        }

        override suspend fun markAlertsSeen() {
            alertsSeenAtMs.value = Long.MAX_VALUE
        }

        override fun watchFeeds(feedIds: List<String>): () -> Unit {
            watched = feedIds
            return { watched = emptyList() }
        }
    }

    @Test fun loadsFeedAndMergesListenerCounts() {
        val src = FakeSource()
        val vm = HomeViewModel(src) { null }
        assertThat(vm.state.value.feed).isInstanceOf(Loadable.Ready::class.java)
        assertThat(vm.state.value.pinned.single().listeners).isEqualTo(42)
        assertThat(src.watched).containsExactly("f1")
        assertThat(vm.state.value.unreadAlerts).isEqualTo(1)
    }

    @Test fun feedStatusMarksPinnedOffAir() {
        val src = FakeSource()
        val vm = HomeViewModel(src) { null }
        src.msgs.tryEmit(WsFeedStatus(feedId = "f1", state = "offline"))
        assertThat(vm.state.value.pinned.single().live).isFalse()
    }

    @Test fun errorStateAndNearNeedsLocation() {
        val vm = HomeViewModel(FakeSource(fail = true)) { null }
        assertThat(vm.state.value.feed).isInstanceOf(Loadable.Failed::class.java)
        vm.selectTab(HomeTab.NEAR)
        assertThat((vm.state.value.near as Loadable.Failed).message).contains("location")
    }

    @Test fun openingAlertsMarksThemSeen() {
        val vm = HomeViewModel(FakeSource()) { null }
        vm.selectTab(HomeTab.ALERTS)
        assertThat(vm.state.value.unreadAlerts).isEqualTo(0)
    }
}
