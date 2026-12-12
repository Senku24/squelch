package com.example.squelch.ui.screens.requests

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewModelScope
import androidx.lifecycle.viewmodel.compose.viewModel
import com.example.squelch.core.net.AirportRequest
import com.example.squelch.core.net.ApiException
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.Format
import com.example.squelch.ui.components.CaptionBox
import com.example.squelch.ui.components.Chip
import com.example.squelch.ui.components.ComicButton
import com.example.squelch.ui.components.Loadable
import com.example.squelch.ui.components.LoadableContent
import com.example.squelch.ui.components.NavyScreen
import com.example.squelch.ui.components.SectionTitle
import com.example.squelch.ui.components.comicPanel
import com.example.squelch.ui.components.toFailed
import com.example.squelch.ui.nav.AppNavigator
import com.example.squelch.ui.theme.Radius
import com.example.squelch.ui.theme.Space
import com.example.squelch.ui.theme.SquelchColors
import com.example.squelch.ui.theme.SquelchType
import com.squelch.contracts.Market
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class RequestsState(
    val query: String = "",
    val list: Loadable<List<AirportRequest>> = Loadable.Loading,
    val voting: String? = null,
    val message: String? = null,
)

class AirportRequestViewModel(private val c: AppContainer, initial: String?) : ViewModel() {
    private val _state = MutableStateFlow(RequestsState(query = initial.orEmpty()))
    val state: StateFlow<RequestsState> = _state.asStateFlow()

    init {
        load()
    }

    fun load() = viewModelScope.launch {
        _state.update { it.copy(list = Loadable.Loading) }
        val r = runCatching { c.api.airportRequests() }
        _state.update { s -> s.copy(list = r.fold({ Loadable.Ready(it.sortedByDescending { req -> req.votes }) }, { it.toFailed() })) }
    }

    fun setQuery(q: String) = _state.update { it.copy(query = q.uppercase().filter(Char::isLetterOrDigit).take(4), message = null) }

    fun vote(icao: String = state.value.query) {
        val code = icao.trim().uppercase()
        if (!Regex("^[A-Z0-9]{3,4}$").matches(code)) {
            _state.update { it.copy(message = "Type the airport's 4-letter ICAO code, like KPDX.") }
            return
        }
        // Audio requests only make sense where we may operate receivers (USA, Canada).
        if (c.access.value.edition == Market.UK || c.access.value.edition == Market.IN) {
            if (!code.startsWith("K") && !code.startsWith("C") && !code.startsWith("P")) {
                _state.update { it.copy(message = "We can only add live audio for airports in the USA and Canada.") }
                return
            }
        }
        _state.update { it.copy(voting = code, message = null) }
        viewModelScope.launch {
            try {
                c.api.voteAirport(code)
                _state.update { it.copy(voting = null, message = "Thanks! Your vote for $code is in.") }
                load()
            } catch (e: ApiException) {
                _state.update {
                    it.copy(
                        voting = null,
                        message = when (e.code) {
                            "not_eligible", "market_not_allowed" -> "We can only add live audio for airports in the USA and Canada."
                            else -> e.problem?.detail ?: "Couldn't send your vote. Try again."
                        },
                    )
                }
            }
        }
    }
}

/** Request an airport: vote, vote counts, status (Requested / Planned / Live). */
@Composable
fun AirportRequestScreen(container: AppContainer, nav: AppNavigator, icao: String?) {
    val vm: AirportRequestViewModel = viewModel { AirportRequestViewModel(container, icao) }
    val state by vm.state.collectAsStateWithLifecycle()

    NavyScreen("Request an airport", nav::back) {
        item {
            Column(Modifier.fillMaxWidth().comicPanel().padding(Space.l), verticalArrangement = Arrangement.spacedBy(Space.m)) {
                Text("Which airport should we put a receiver at next?", style = SquelchType.Headline, color = SquelchColors.Ink)
                Row(verticalAlignment = Alignment.CenterVertically) {
                    BasicTextField(
                        value = state.query,
                        onValueChange = vm::setQuery,
                        singleLine = true,
                        textStyle = SquelchType.CodeMd.copy(color = SquelchColors.Ink),
                        cursorBrush = SolidColor(SquelchColors.Ink),
                        keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Characters, imeAction = ImeAction.Send),
                        keyboardActions = KeyboardActions(onSend = { vm.vote() }),
                        modifier = Modifier.weight(1f).comicPanel(fill = SquelchColors.White, radius = Radius.Button).padding(Space.m)
                            .semantics { contentDescription = "Airport ICAO code" },
                        decorationBox = { inner ->
                            if (state.query.isEmpty()) Text("KPDX", style = SquelchType.CodeMd, color = SquelchColors.Muted)
                            inner()
                        },
                    )
                    Spacer(Modifier.width(Space.m))
                    ComicButton("Vote", { vm.vote() }, loading = state.voting != null, enabled = state.voting == null)
                }
                state.message?.let { Text(it, style = SquelchType.Body, color = SquelchColors.Ink) }
            }
        }
        item { SectionTitle("Most wanted") }
        item {
            LoadableContent(state.list, { vm.load() }, skeletons = 3) { list ->
                if (list.isEmpty()) {
                    CaptionBox("Be first…", "No requests yet. Your vote starts the list.")
                    return@LoadableContent
                }
                Column(verticalArrangement = Arrangement.spacedBy(Space.m)) {
                    list.forEach { r ->
                        Row(Modifier.fillMaxWidth().comicPanel().padding(Space.m), verticalAlignment = Alignment.CenterVertically) {
                            Text(r.airportIcao, style = SquelchType.CodeMd, color = SquelchColors.Ink, modifier = Modifier.width(84.dp))
                            Column(Modifier.weight(1f)) {
                                Text("${Format.count(r.votes)} votes", style = SquelchType.Headline, color = SquelchColors.Ink)
                                Text(
                                    when (r.status) {
                                        "planned" -> "Planned"
                                        "live" -> "Live"
                                        else -> "Requested"
                                    },
                                    style = SquelchType.Label,
                                    color = SquelchColors.Muted,
                                )
                            }
                            when {
                                r.status == "live" -> Chip("Listen", fill = SquelchColors.CyanTint, onClick = { nav.airport(r.airportIcao) })
                                r.youVoted -> Chip("Voted", fill = SquelchColors.GoldTint)
                                else -> Chip("+1", fill = SquelchColors.Paper, onClick = { vm.vote(r.airportIcao) })
                            }
                        }
                    }
                }
            }
        }
    }
}
