package com.example.squelch.audio

import android.content.ComponentName
import android.content.Context
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.Timeline
import androidx.media3.session.MediaController
import androidx.media3.session.SessionToken
import com.example.squelch.core.net.ApiException
import com.example.squelch.core.net.SquelchApi
import com.example.squelch.core.prefs.UserPrefs
import com.example.squelch.core.ws.RealtimeClient
import com.example.squelch.domain.Format
import com.example.squelch.ui.theme.Motion
import com.squelch.contracts.Feed
import com.squelch.contracts.Stamp
import com.squelch.contracts.StreamGrant
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.guava.await
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.time.Instant
import java.util.UUID

/** What the mini player and player sheet show. */
data class NowPlaying(
    val feed: Feed,
    val rendition: String = "d60",
    val delaySeconds: Int = 0,
    val isPlaying: Boolean = false,
    val isBuffering: Boolean = true,
    /** User-facing problem (feed off air, disabled, network). Null while healthy. */
    val error: String? = null,
)

/**
 * App-wide audio front end. Fetches the signed stream grant (rt or d60 by tier), hands it to the
 * [PlaybackService] player, crossfades channel switches (150 ms), reports listening sessions for the
 * logbook and air-to-ear samples for the SLO. Must be used from the main thread (MediaController).
 */
class AudioController(
    private val context: Context,
    private val api: SquelchApi,
    private val realtime: RealtimeClient,
    private val prefs: UserPrefs,
    private val scope: CoroutineScope,
) {
    private val _state = MutableStateFlow<NowPlaying?>(null)
    val state: StateFlow<NowPlaying?> = _state.asStateFlow()

    private val _newStamps = MutableSharedFlow<List<Stamp>>(extraBufferCapacity = 4)
    val newStamps: SharedFlow<List<Stamp>> = _newStamps.asSharedFlow()

    private var controller: MediaController? = null
    private val connectLock = Mutex()
    private var grant: StreamGrant? = null
    private var usingFallback = false
    private var regrantJob: Job? = null
    private var reportJob: Job? = null
    private var listenStart: Instant? = null
    private var listenFeedId: String? = null

    init {
        ProcessLifecycleOwner.get().lifecycle.addObserver(
            object : DefaultLifecycleObserver {
                override fun onStop(owner: LifecycleOwner) {
                    scope.launch { if (prefs.current().stopAudioOnLeave) stop() }
                }
            },
        )
    }

    private suspend fun controller(): MediaController = connectLock.withLock {
        controller?.let { return it }
        val token = SessionToken(context, ComponentName(context, PlaybackService::class.java))
        val c = MediaController.Builder(context, token).buildAsync().await()
        c.addListener(listener)
        controller = c
        c
    }

    /**
     * Starts [feed]. Throws [ApiException] for 403 `feed_disabled`, 404, 503 `feed_offline` so the caller can
     * show the off-air state; the previous channel keeps playing in that case.
     */
    suspend fun play(feed: Feed) {
        val g = withContext(Dispatchers.IO) { api.stream(feed.id) }
        val c = controller()
        val switching = c.isPlaying
        if (switching) fade(c, from = 1f, to = 0f)
        endListening()
        grant = g
        usingFallback = false
        _state.value = NowPlaying(feed, g.rendition, g.delaySeconds ?: 0, isPlaying = false, isBuffering = true)
        c.setMediaItem(mediaItem(feed, g.url))
        c.prepare()
        c.play()
        if (switching) fade(c, from = 0f, to = 1f) else c.volume = 1f
        scheduleRegrant(feed)
        startReports()
    }

    fun togglePause() {
        val c = controller ?: return
        if (c.isPlaying) {
            c.pause()
        } else {
            // A paused live stream resumes at the live edge.
            c.seekToDefaultPosition()
            c.play()
        }
    }

    fun stop() {
        controller?.stop()
        controller?.clearMediaItems()
        endListening()
        regrantJob?.cancel()
        reportJob?.cancel()
        _state.value = null
    }

    /** Wall-clock time of the sample being heard, from EXT-X-PROGRAM-DATE-TIME; null if unknown. */
    fun playheadWallClockMs(): Long? {
        val c = controller ?: return null
        val tl = c.currentTimeline
        if (tl.isEmpty) return null
        val w = tl.getWindow(c.currentMediaItemIndex, Timeline.Window())
        if (w.windowStartTimeMs == C.TIME_UNSET) return null
        return w.windowStartTimeMs + c.currentPosition
    }

    private fun mediaItem(feed: Feed, url: String) = MediaItem.Builder()
        .setMediaId(feed.id)
        .setUri(url)
        .setMimeType(MimeTypes.APPLICATION_M3U8)
        .setMediaMetadata(
            MediaMetadata.Builder()
                .setTitle(feed.label)
                .setArtist("${Format.frequency(feed.frequencyMhz)} MHz")
                .setAlbumTitle(feed.airportIcao)
                .setIsPlayable(true)
                .build(),
        )
        .build()

    private suspend fun fade(c: MediaController, from: Float, to: Float) {
        val steps = 5
        val stepMs = Motion.CROSSFADE_MS / 2 / steps
        for (i in 1..steps) {
            c.volume = from + (to - from) * i / steps
            delay(stepMs)
        }
    }

    /**
     * A grant's token lets a session continue for exp + 3600 s (contracts/relay.md). Swap to a fresh grant
     * before that, at a quiet moment, so hour-long sessions never break.
     */
    private fun scheduleRegrant(feed: Feed) {
        regrantJob?.cancel()
        regrantJob = scope.launch {
            delay(REGRANT_AFTER_MS)
            if (_state.value?.feed?.id == feed.id) runCatching { play(feed) }
        }
    }

    private fun startReports() {
        reportJob?.cancel()
        reportJob = scope.launch {
            while (isActive) {
                delay(REPORT_EVERY_MS)
                val s = _state.value ?: continue
                val heard = playheadWallClockMs() ?: continue
                if (s.isPlaying) {
                    val latency = (System.currentTimeMillis() - heard - s.delaySeconds * 1000L).coerceAtLeast(0)
                    realtime.reportLatency(s.feed.id, latency.toInt(), s.rendition)
                }
            }
        }
    }

    private fun endListening() {
        val start = listenStart ?: return
        val feedId = listenFeedId
        listenStart = null
        val end = Instant.now()
        if (end.toEpochMilli() - start.toEpochMilli() < MIN_LISTEN_MS) return
        scope.launch(Dispatchers.IO) {
            runCatching { api.reportListening(UUID.randomUUID().toString(), feedId, start, end) }
                .onSuccess { if (it.isNotEmpty()) _newStamps.tryEmit(it) }
        }
    }

    private val listener = object : Player.Listener {
        override fun onIsPlayingChanged(isPlaying: Boolean) {
            _state.value = _state.value?.copy(isPlaying = isPlaying, isBuffering = false, error = if (isPlaying) null else _state.value?.error)
            if (isPlaying) {
                if (listenStart == null) {
                    listenStart = Instant.now()
                    listenFeedId = _state.value?.feed?.id
                }
            } else {
                endListening()
            }
        }

        override fun onPlaybackStateChanged(playbackState: Int) {
            _state.value = _state.value?.copy(isBuffering = playbackState == Player.STATE_BUFFERING)
        }

        override fun onPlayerError(error: PlaybackException) {
            val c = controller ?: return
            val g = grant
            val s = _state.value ?: return
            // Opus-in-fMP4 decode failure: fall back once to the AAC-LC rendition.
            if (!usingFallback && g?.fallbackUrl != null && error.errorCode in DECODE_ERRORS) {
                usingFallback = true
                c.setMediaItem(mediaItem(s.feed, g.fallbackUrl!!))
                c.prepare()
                c.play()
                return
            }
            val msg = when (error.errorCode) {
                PlaybackException.ERROR_CODE_IO_BAD_HTTP_STATUS -> "This channel is off air right now."
                PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED,
                PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT,
                -> "Heads up… you're offline. We'll keep trying."
                else -> "Audio stopped. Tap play to retry."
            }
            _state.value = s.copy(isPlaying = false, isBuffering = false, error = msg)
        }
    }

    private companion object {
        const val REGRANT_AFTER_MS = 55 * 60 * 1000L
        const val REPORT_EVERY_MS = 30_000L
        const val MIN_LISTEN_MS = 5_000L
        val DECODE_ERRORS = setOf(
            PlaybackException.ERROR_CODE_DECODER_INIT_FAILED,
            PlaybackException.ERROR_CODE_DECODING_FAILED,
            PlaybackException.ERROR_CODE_DECODING_FORMAT_UNSUPPORTED,
            PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED,
        )
    }
}
