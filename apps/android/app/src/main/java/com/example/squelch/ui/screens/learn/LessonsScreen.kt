package com.example.squelch.ui.screens.learn

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.LoadableContent
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.SectionTitle
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.tap
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.LessonSummary
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

class LessonsViewModel(private val c: AppContainer) : ViewModel() {
    private val _state = MutableStateFlow<Loadable<List<LessonSummary>>>(Loadable.Loading)
    val state: StateFlow<Loadable<List<LessonSummary>>> = _state.asStateFlow()

    init {
        load()
    }

    fun load() = viewModelScope.launch {
        _state.value = Loadable.Loading
        _state.value = runCatching { c.api.lessons(c.access.value.edition) }.fold({ Loadable.Ready(it) }, { Loadable.Failed(if ((it as? com.example.squelch.core.net.ApiException)?.status == 0) "You're offline. Lessons need a connection the first time." else "Couldn't load lessons.", offline = (it as? com.example.squelch.core.net.ApiException)?.status == 0) })
    }
}

/** Learn ATC: lessons grouped by track; the first two per track are free (BUSINESS_LOGIC §5). */
@Composable
fun LessonsScreen(container: AppContainer, nav: AppNavigator) {
    val vm: LessonsViewModel = viewModel { LessonsViewModel(container) }
    val state by vm.state.collectAsStateWithLifecycle()
    val access by container.access.collectAsStateWithLifecycle()

    NavyScreen("Learn ATC", nav::back) {
        item {
            LoadableContent(state, { vm.load() }, skeletons = 3) { lessons ->
                if (lessons.isEmpty()) {
                    CaptionBox("Coming soon…", "Lessons for your edition are on the way.")
                    return@LoadableContent
                }
                Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
                    lessons.groupBy { it.track ?: "lessons" }.forEach { (track, list) ->
                        SectionTitle(track.replace('-', ' ').replaceFirstChar(Char::uppercase))
                        list.sortedBy { it.ordinal ?: 0 }.forEach { l ->
                            val open = access.canOpenLesson(l.free, l.ordinal)
                            LessonRow(l, open) {
                                if (open) l.id?.let(nav::lesson) else nav.paywall(PaywallTrigger.LESSON, l.title)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun LessonRow(l: LessonSummary, open: Boolean, onClick: () -> Unit) {
    Column(
        Modifier.fillMaxWidth().comicPanel(fill = if (open) SquelchColors.Paper else SquelchColors.Lock)
            .tap(if (open) "Play lesson ${l.title.orEmpty()}" else "Locked lesson ${l.title.orEmpty()}, Premium", onClick).padding(Space.m),
        verticalArrangement = Arrangement.spacedBy(Space.s),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(l.title.orEmpty(), style = SquelchType.Headline, color = if (open) SquelchColors.Ink else SquelchColors.OnBaseMuted, modifier = Modifier.weight(1f))
            Spacer(Modifier.width(Space.s))
            Icon(if (open) Icons.Filled.PlayArrow else Icons.Filled.Lock, contentDescription = null, tint = if (open) SquelchColors.Ink else SquelchColors.OnBaseMuted)
        }
        val steps = (l.steps ?: 0).coerceAtLeast(1)
        if (open) {
            LinearProgressIndicator(
                progress = { (l.progressStep ?: 0).toFloat() / steps },
                modifier = Modifier.fillMaxWidth(),
                color = SquelchColors.Cyan,
                trackColor = SquelchColors.CyanTint,
            )
        }
    }
}
