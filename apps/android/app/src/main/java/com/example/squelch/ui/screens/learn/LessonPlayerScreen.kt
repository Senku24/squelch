package com.example.squelch.ui.screens.learn

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import androidx.media3.common.MediaItem
import androidx.media3.exoplayer.ExoPlayer
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.ui.components.ButtonKind
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.ComicIconButton
import com.example.squelch.ui.components.ProblemPanel
import com.example.squelch.ui.components.SkeletonPanel
import com.example.squelch.ui.components.SpeechBalloon
import com.example.squelch.ui.components.TailDirection
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Lesson
import com.squelch.contracts.LessonLine
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class LessonUi(
    val loading: Boolean = true,
    val lesson: Lesson? = null,
    /** Lines revealed so far (index of the current line). */
    val step: Int = 0,
    val choice: Int? = null,
    val locked: Boolean = false,
    val done: Boolean = false,
    val error: String? = null,
)

/**
 * Lesson player: one line per step. Spoken lines play their TTS clip and reveal a balloon; "Your turn"
 * lines ask for the correct readback out of three. Progress is saved after every step.
 */
class LessonViewModel(private val c: AppContainer, private val lessonId: String) : ViewModel() {
    private val _ui = MutableStateFlow(LessonUi())
    val ui: StateFlow<LessonUi> = _ui.asStateFlow()
    private val player = ExoPlayer.Builder(c.app).build()

    init {
        if (c.audio.state.value?.isPlaying == true) c.audio.togglePause()
        viewModelScope.launch { load() }
    }

    private suspend fun load() {
        try {
            val l = c.api.lesson(lessonId)
            val open = c.access.value.canOpenLesson(l.free, l.ordinal)
            val start = (l.progressStep ?: 0).coerceIn(0, (l.lines.orEmpty().size - 1).coerceAtLeast(0))
            _ui.update { it.copy(loading = false, lesson = l, locked = !open, step = if (l.progressStep != null && l.progressStep!! >= l.lines.orEmpty().size) 0 else start) }
            if (open) playCurrent()
        } catch (e: com.example.squelch.core.net.ApiException) {
            _ui.update { it.copy(loading = false, locked = e.needsUpgrade, error = if (e.needsUpgrade) null else if (e.status == 0) "You're offline." else "Couldn't load this lesson.") }
        }
    }

    val current: LessonLine? get() = ui.value.lesson?.lines?.getOrNull(ui.value.step)

    private fun playCurrent() {
        val url = current?.audioUrl ?: return
        player.setMediaItem(MediaItem.fromUri(url))
        player.prepare()
        player.play()
    }

    fun replayLine() = playCurrent()

    fun choose(i: Int) {
        if (ui.value.choice != null) return
        _ui.update { it.copy(choice = i) }
    }

    fun next() {
        val l = ui.value.lesson ?: return
        val lines = l.lines.orEmpty()
        val nextStep = ui.value.step + 1
        val done = nextStep >= lines.size
        _ui.update { it.copy(step = if (done) it.step else nextStep, choice = null, done = done) }
        viewModelScope.launch { runCatching { c.api.saveLessonProgress(lessonId, if (done) lines.size else nextStep, done) } }
        if (!done) playCurrent() else player.stop()
    }

    fun restart() {
        _ui.update { it.copy(step = 0, choice = null, done = false) }
        playCurrent()
    }

    override fun onCleared() {
        player.release()
    }
}

@Composable
fun LessonPlayerScreen(container: AppContainer, nav: AppNavigator, lessonId: String) {
    val vm: LessonViewModel = viewModel(key = "lesson:$lessonId") { LessonViewModel(container, lessonId) }
    val ui by vm.ui.collectAsStateWithLifecycle()

    LaunchedEffect(ui.locked) {
        if (ui.locked) nav.paywall(PaywallTrigger.LESSON, ui.lesson?.title)
    }

    Column(Modifier.fillMaxSize().background(SquelchColors.Base).statusBarsPadding().navigationBarsPadding().padding(Space.Gutter), verticalArrangement = Arrangement.spacedBy(Space.m)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", nav::back)
            Spacer(Modifier.width(Space.m))
            Text(ui.lesson?.title ?: "Lesson", style = SquelchType.Section, color = SquelchColors.OnBase, modifier = Modifier.weight(1f).semantics { heading() }, maxLines = 2)
        }
        val lesson = ui.lesson
        when {
            ui.loading -> repeat(3) { SkeletonPanel(Modifier.fillMaxWidth(), lines = 2) }
            ui.error != null -> ProblemPanel("Hmm…", ui.error!!, Modifier.fillMaxWidth(), "Back", nav::back)
            ui.locked || lesson == null -> CaptionBox("Premium…", "This lesson is part of Premium.") {
                ComicButton("See plans", { nav.paywall(PaywallTrigger.LESSON, lesson?.title) })
            }
            else -> {
                val lines = lesson.lines.orEmpty()
                LinearProgressIndicator(
                    progress = { if (lines.isEmpty()) 1f else (ui.step + if (ui.done) 1 else 0).toFloat() / lines.size },
                    modifier = Modifier.fillMaxWidth(),
                    color = SquelchColors.Cyan,
                    trackColor = SquelchColors.Lock,
                )
                Column(Modifier.weight(1f).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(Space.m)) {
                    // Every spoken line up to the current one, as a comic panel of balloons.
                    lines.take(ui.step + 1).forEachIndexed { i, line ->
                        val q = line.quiz
                        if (q != null) {
                            if (i == ui.step && !ui.done) Quiz(line, ui.choice, vm::choose)
                        } else {
                            val atc = line.role == "atc"
                            val words = line.text.orEmpty().split(" ")
                            Box(Modifier.fillMaxWidth(), contentAlignment = if (atc) Alignment.CenterStart else Alignment.CenterEnd) {
                                SpeechBalloon(
                                    speaker = line.speaker ?: if (atc) "ATC" else "Pilot",
                                    dotColor = if (atc) SquelchColors.Cyan else SquelchColors.White,
                                    words = words,
                                    visibleWords = words.size,
                                    tail = if (atc) TailDirection.DOWN_LEFT else TailDirection.DOWN_RIGHT,
                                )
                            }
                        }
                    }
                    if (ui.done) {
                        Text(
                            "Lesson complete!",
                            style = SquelchType.Section,
                            color = SquelchColors.Ink,
                            modifier = Modifier.comicPanel(fill = SquelchColors.Cyan).padding(Space.l).semantics { liveRegion = LiveRegionMode.Polite },
                        )
                    }
                }
                val line = vm.current
                val quizPending = line?.quiz != null && ui.choice == null
                Row(horizontalArrangement = Arrangement.spacedBy(Space.m)) {
                    if (ui.done) {
                        ComicButton("Again", vm::restart, Modifier.weight(1f), kind = ButtonKind.SECONDARY)
                        ComicButton("More lessons", nav::lessons, Modifier.weight(1f))
                    } else {
                        if (line?.audioUrl != null) ComicButton("Hear it again", vm::replayLine, Modifier.weight(1f), kind = ButtonKind.SECONDARY)
                        ComicButton(if (quizPending) "Pick one" else "Next", vm::next, Modifier.weight(1f), enabled = !quizPending)
                    }
                }
            }
        }
    }
}

@Composable
private fun Quiz(line: LessonLine, choice: Int?, onChoose: (Int) -> Unit) {
    val q = line.quiz ?: return
    Column(Modifier.fillMaxWidth().comicPanel(fill = SquelchColors.GoldTint).padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.s)) {
        Text("YOUR TURN", style = SquelchType.Label, color = SquelchColors.Ink)
        Text(q.prompt.orEmpty(), style = SquelchType.Headline, color = SquelchColors.Ink)
        q.choices.orEmpty().forEachIndexed { i, text ->
            val kind = when {
                choice == null -> ButtonKind.SECONDARY
                i == q.answerIndex -> ButtonKind.PRIMARY
                i == choice -> ButtonKind.DANGER
                else -> ButtonKind.SECONDARY
            }
            ComicButton(text, { onChoose(i) }, Modifier.fillMaxWidth(), kind = kind, enabled = choice == null || i == choice || i == q.answerIndex)
        }
        if (choice != null) {
            Text(
                if (choice == q.answerIndex) "Spot on. That's the readback." else "Close! The highlighted answer is the readback.",
                style = SquelchType.Body,
                color = SquelchColors.Ink,
                modifier = Modifier.semantics { liveRegion = LiveRegionMode.Polite },
            )
        }
    }
}
