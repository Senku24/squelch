package com.example.squelch.ui.screens.replay

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import androidx.media3.common.MediaItem
import androidx.media3.exoplayer.ExoPlayer
import com.example.squelch.core.net.ApiException
import com.example.squelch.core.net.PositionTrack
import com.example.squelch.di.AppContainer
import com.example.squelch.domain.AircraftInterpolator
import com.example.squelch.domain.Balloon
import com.example.squelch.domain.BalloonAnchor
import com.example.squelch.domain.Capsule
import com.example.squelch.domain.PaywallTrigger
import com.example.squelch.domain.ReplayTimeline
import com.example.squelch.domain.SpeakerRole
import com.example.squelch.domain.parseInstant
import com.example.squelch.ui.screens.common.KnownAirports
import com.squelch.contracts.Clip
import com.squelch.contracts.Event
import com.squelch.contracts.Feed
import com.squelch.contracts.WordTiming
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.time.Duration
import java.time.Instant

data class ReplayState(
    val loading: Boolean = true,
    val event: Event? = null,
    val feed: Feed? = null,
    val clip: Clip? = null,
    val fromMs: Long = 0,
    val toMs: Long = 0,
    val playheadMs: Long = 0,
    val playing: Boolean = false,
    val capsules: List<Capsule> = emptyList(),
    val balloons: List<Balloon> = emptyList(),
    val haloIcao: String? = null,
    val trail: List<Pair<Double, Double>> = emptyList(),
    val lat: Double? = null,
    val lon: Double? = null,
    val replaysLeft: Int? = null,
    val audioExpired: Boolean = false,
    /** One-shot: open this paywall now (consumed by the screen). */
    val upgrade: PaywallTrigger? = null,
    /** The replay itself was refused with 402: the paywall the error caption offers. */
    val blocked: PaywallTrigger? = null,
    val error: String? = null,
    val sharing: Boolean = false,
    val shareUrl: String? = null,
    val message: String? = null,
)

/**
 * Replay: a virtual clock over [fromMs, toMs]. Map positions, balloons and transmission audio all follow
 * the playhead, so scrubbing keeps them in sync. Audio uses its own ExoPlayer (live audio pauses).
 */
class ReplayViewModel(
    private val c: AppContainer,
    private val feedId: String?,
    private val eventId: String?,
    private val clipSlug: String?,
    private val atMs: Long?,
) : ViewModel() {
    val interpolator = AircraftInterpolator(durationMs = 400)
    private val _state = MutableStateFlow(ReplayState())
    val state: StateFlow<ReplayState> = _state.asStateFlow()
    private var tracks: List<PositionTrack> = emptyList()
    private val player: ExoPlayer = ExoPlayer.Builder(c.app).build()
    private var loadedTx: String? = null

    init {
        if (c.audio.state.value?.isPlaying == true) c.audio.togglePause()
        viewModelScope.launch { load() }
        viewModelScope.launch { clock() }
    }

    private suspend fun load() {
        try {
            if (clipSlug != null) {
                val clip = c.api.clip(clipSlug)
                _state.update { it.copy(loading = false, clip = clip, audioExpired = clip.audioUrl == null) }
                clip.audioUrl?.let { player.setMediaItem(MediaItem.fromUri(it)); player.prepare() }
                return
            }
            val event = eventId?.let { c.api.event(it) }
            val fid = event?.feedId ?: feedId ?: error("nothing to replay")
            val feed = runCatching { c.api.feed(fid) }.getOrNull()
            val at = atMs?.let(Instant::ofEpochMilli)
            val from = parseInstant(event?.replayFrom) ?: at?.minus(Duration.ofMinutes(2)) ?: Instant.now().minus(Duration.ofMinutes(10))
            val to = parseInstant(event?.replayTo) ?: at?.plus(Duration.ofMinutes(3)) ?: Instant.now()
            val history = c.api.history(fid, from, to)
            val capsules = ReplayTimeline.capsules(history.transmissions)
            val airport = KnownAirports.byIcao(event?.airportIcao ?: feed?.airportIcao)
            val remote = if (airport == null) (event?.airportIcao ?: feed?.airportIcao)?.let { runCatching { c.api.search(it, "airports").airports.firstOrNull() }.getOrNull() } else null
            val lat = airport?.lat ?: remote?.lat
            val lon = airport?.lon ?: remote?.lon
            if (lat != null && lon != null) {
                tracks = runCatching { c.api.positions(KnownAirports.bbox(lat, lon), from, to).aircraft }.getOrDefault(emptyList())
            }
            val start = at?.toEpochMilli()?.coerceIn(from.toEpochMilli(), to.toEpochMilli()) ?: capsules.firstOrNull()?.startMs?.minus(ReplayTimeline.LEAD_IN_MS) ?: from.toEpochMilli()
            _state.update {
                it.copy(
                    loading = false,
                    event = event,
                    feed = feed,
                    fromMs = from.toEpochMilli(),
                    toMs = to.toEpochMilli(),
                    playheadMs = start,
                    capsules = capsules,
                    lat = lat,
                    lon = lon,
                    replaysLeft = history.replaysLeftToday,
                    audioExpired = capsules.isNotEmpty() && capsules.all { cap -> cap.tx.audioUrl == null },
                )
            }
            render(start, scrubbed = true)
            play()
        } catch (e: ApiException) {
            val trigger = when (e.code) {
                "replay_quota" -> PaywallTrigger.REPLAY_QUOTA
                "tier_window", "upgrade_required" -> PaywallTrigger.TIER_WINDOW
                else -> null
            }
            _state.update {
                it.copy(
                    loading = false,
                    upgrade = trigger,
                    blocked = trigger,
                    error = when {
                        trigger == PaywallTrigger.REPLAY_QUOTA -> "You used today's free replays."
                        trigger == PaywallTrigger.TIER_WINDOW -> e.problem?.detail ?: "Annual members can rewind 30 days."
                        e.status == 404 -> "This moment isn't available any more."
                        e.status == 0 -> "You're offline. Check your connection."
                        else -> "Couldn't load this replay."
                    },
                )
            }
        } catch (e: Exception) {
            _state.update { it.copy(loading = false, error = "Couldn't load this replay.") }
        }
    }

    private suspend fun clock() {
        var last = System.currentTimeMillis()
        while (viewModelScope.isActive) {
            delay(100)
            val now = System.currentTimeMillis()
            val s = state.value
            if (s.playing && s.clip == null) {
                var ph = s.playheadMs + (now - last)
                ph = ReplayTimeline.advance(s.capsules, ph)
                if (ph >= s.toMs) {
                    ph = s.toMs
                    pause()
                }
                render(ph, scrubbed = false)
            } else if (s.clip != null) {
                _state.update { it.copy(playing = player.isPlaying) }
            }
            last = now
        }
    }

    /** Moves everything to [ms]: aircraft, halo, trail, balloons, and the transmission audio. */
    private fun render(ms: Long, scrubbed: Boolean) {
        val s = state.value
        interpolator.update(ReplayTimeline.aircraftAt(tracks, ms), System.currentTimeMillis())
        val onMap = interpolator.ids()
        val active = ReplayTimeline.activeAt(s.capsules, ms)
        val halo = active?.tx?.attribution?.icao24?.takeIf { it in onMap }
        val showText = c.access.value.showsCaptionText()
        val balloons = ReplayTimeline.visible(s.capsules, ms).map { cap -> balloonOf(cap, onMap, showText, s.event) }
        val trailFor = s.event?.icao24 ?: halo
        _state.update {
            it.copy(
                playheadMs = ms,
                haloIcao = halo,
                balloons = balloons,
                trail = trailFor?.let { id -> ReplayTimeline.trail(tracks, id, ms) }.orEmpty(),
            )
        }
        syncAudio(active, ms, scrubbed)
    }

    private fun balloonOf(cap: Capsule, onMap: Set<String>, showText: Boolean, event: Event?): Balloon {
        val icao = cap.tx.attribution?.icao24
        val anchor = when {
            cap.role == SpeakerRole.ATC -> BalloonAnchor.Tower
            icao != null && icao in onMap -> BalloonAnchor.Aircraft(icao)
            else -> BalloonAnchor.Floating
        }
        val words = if (showText) {
            cap.tx.transcript?.words?.mapNotNull { w -> if (w.w == null) null else WordTiming(w.w!!, w.t0Ms ?: 0, w.t1Ms ?: 0, w.conf) }
        } else {
            null
        }
        val label = when (cap.role) {
            SpeakerRole.ATC -> state.value.feed?.label ?: "ATC"
            else -> if (icao != null) cap.tx.transcript?.callsigns?.firstOrNull() ?: "Pilot" else "Pilot"
        }
        return Balloon(
            transmissionId = cap.tx.id,
            feedId = cap.tx.feedId,
            role = cap.role,
            speakerLabel = label,
            startTs = parseInstant(cap.tx.startTs),
            words = words,
            final = true,
            anchor = anchor,
            emergency = event?.type == "emergency" && icao != null && icao == event.icao24,
            receivedAtMs = cap.startMs,
        )
    }

    private fun syncAudio(active: Capsule?, ms: Long, scrubbed: Boolean) {
        val playing = state.value.playing
        val url = active?.tx?.audioUrl
        if (active == null || url == null) {
            if (player.isPlaying) player.pause()
            loadedTx = null
            return
        }
        val offset = (ms - active.startMs).coerceAtLeast(0)
        if (loadedTx != active.tx.id) {
            loadedTx = active.tx.id
            player.setMediaItem(MediaItem.fromUri(url), offset)
            player.prepare()
        } else if (scrubbed) {
            player.seekTo(offset)
        }
        player.playWhenReady = playing
    }

    fun play() {
        val s = state.value
        if (s.clip != null) {
            player.play()
            return
        }
        val ph = if (s.playheadMs >= s.toMs) s.fromMs else s.playheadMs
        _state.update { it.copy(playing = true) }
        render(ph, scrubbed = true)
    }

    fun pause() {
        _state.update { it.copy(playing = false) }
        player.pause()
    }

    fun togglePlay() = if (state.value.playing || player.isPlaying) pause() else play()

    fun seekTo(ms: Long) {
        val s = state.value
        render(ms.coerceIn(s.fromMs, s.toMs), scrubbed = true)
    }

    fun skip(deltaMs: Long) = seekTo(state.value.playheadMs + deltaMs)

    /** Share link at the playhead: a 30 s clip around it (POST /clips, idempotent). */
    fun share(withVideo: Boolean = false) = viewModelScope.launch {
        val s = state.value
        val fid = s.feed?.id ?: s.event?.feedId ?: return@launch
        _state.update { it.copy(sharing = true, message = null) }
        try {
            val from = Instant.ofEpochMilli((s.playheadMs - 15_000).coerceAtLeast(s.fromMs))
            val to = Instant.ofEpochMilli((s.playheadMs + 15_000).coerceAtMost(s.toMs))
            val clip = c.api.createClip(fid, from, to, withVideo)
            _state.update { it.copy(sharing = false, shareUrl = clip.shareUrl, clip = if (withVideo) clip else it.clip) }
        } catch (e: ApiException) {
            _state.update { it.copy(sharing = false, upgrade = if (e.needsUpgrade) PaywallTrigger.DOWNLOAD else it.upgrade, message = "Couldn't make a link. Try again.") }
        }
    }

    /** Download (premium): creates a clip and returns its audio URL for the download manager. */
    suspend fun downloadUrl(): String? {
        val s = state.value
        val fid = s.feed?.id ?: return null
        val from = Instant.ofEpochMilli((s.playheadMs - 15_000).coerceAtLeast(s.fromMs))
        val to = Instant.ofEpochMilli((s.playheadMs + 15_000).coerceAtMost(s.toMs))
        return runCatching { c.api.createClip(fid, from, to, withVideo = true) }.getOrNull()?.let { it.videoUrl ?: it.audioUrl }
    }

    fun consumeShare() = _state.update { it.copy(shareUrl = null) }

    fun consumeUpgrade() = _state.update { it.copy(upgrade = null) }

    override fun onCleared() {
        player.release()
    }
}
