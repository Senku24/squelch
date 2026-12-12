package com.example.squelch.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.example.squelch.core.net.ApiException
import com.example.squelch.ui.nav.LocalMiniPlayerInset
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType

/** Loading / ready / failed state for any screen section. */
sealed interface Loadable<out T> {
    data object Loading : Loadable<Nothing>

    data class Ready<T>(val value: T) : Loadable<T>

    data class Failed(val message: String, val offline: Boolean = false, val error: ApiException? = null) : Loadable<Nothing>
}

fun Throwable.toFailed(): Loadable.Failed {
    val api = this as? ApiException
    val offline = api?.status == 0
    return Loadable.Failed(
        message = when {
            offline -> "You're offline. Check your connection and try again."
            api?.problem?.detail != null -> api.problem.detail!!
            api?.problem != null -> api.problem.title
            else -> "Something went wrong. Try again."
        },
        offline = offline,
        error = api,
    )
}

/** Back button + Bangers title on navy, optional actions on the right. */
@Composable
fun ScreenHeader(title: String, onBack: (() -> Unit)?, modifier: Modifier = Modifier, actions: @Composable () -> Unit = {}) {
    Row(
        modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = Space.Gutter, vertical = Space.s),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (onBack != null) {
            ComicIconButton(Icons.AutoMirrored.Filled.ArrowBack, "Back", onBack)
            Spacer(Modifier.width(Space.m))
        }
        Text(title, style = SquelchType.Title, color = SquelchColors.OnBase, modifier = Modifier.weight(1f).semantics { heading() })
        Row(horizontalArrangement = Arrangement.spacedBy(Space.s)) { actions() }
    }
}

/** Navy page with a header and a scrolling column; leaves room for the mini player. */
@Composable
fun NavyScreen(
    title: String,
    onBack: (() -> Unit)?,
    actions: @Composable () -> Unit = {},
    content: LazyListScope.() -> Unit,
) {
    Box(Modifier.fillMaxSize().background(SquelchColors.Base)) {
        androidx.compose.foundation.layout.Column(Modifier.fillMaxSize()) {
            ScreenHeader(title, onBack, actions = actions)
            LazyColumn(
                Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = Space.Gutter, end = Space.Gutter, top = Space.s, bottom = 32.dp + LocalMiniPlayerInset.current),
                verticalArrangement = Arrangement.spacedBy(Space.m),
                content = content,
            )
        }
    }
}

/** Renders a [Loadable] with the standard skeleton / problem states. */
@Composable
fun <T> LoadableContent(state: Loadable<T>, onRetry: () -> Unit, skeletons: Int = 2, content: @Composable (T) -> Unit) {
    when (state) {
        Loadable.Loading -> androidx.compose.foundation.layout.Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
            repeat(skeletons) { SkeletonPanel(Modifier.fillMaxWidth()) }
        }
        is Loadable.Failed -> ProblemPanel(if (state.offline) "Heads up…" else "Hmm…", state.message, Modifier.fillMaxWidth(), "Try again", onRetry)
        is Loadable.Ready -> content(state.value)
    }
}
