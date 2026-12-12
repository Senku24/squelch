package com.example.squelch.core.ws

import com.example.squelch.core.auth.SessionRepository
import com.squelch.contracts.WsClientFollow
import com.squelch.contracts.WsClientMessage
import com.squelch.contracts.WsClientPing
import com.squelch.contracts.WsClientPlayerReport
import com.squelch.contracts.WsClientSubscribe
import com.squelch.contracts.WsClientUnfollow
import com.squelch.contracts.WsClientUnsubscribe
import com.squelch.contracts.WsError
import com.squelch.contracts.WsPong
import com.squelch.contracts.WsServerMessage
import com.squelch.contracts.WsSubscribed
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import java.time.Instant

/** A desired subscription. [key] identifies it across reconnects. */
sealed interface WsSub {
    val key: String
    val channel: String

    fun toMessage(since: String?): WsClientSubscribe

    data class Feed(val feedId: String) : WsSub {
        override val key get() = "feed:$feedId"
        override val channel get() = "feed"

        override fun toMessage(since: String?) = WsClientSubscribe(channel = channel, feedId = feedId, since = since)
    }

    /** [bbox] is [w, s, e, n], at most 5° per axis. */
    data class Bbox(val bbox: List<Double>) : WsSub {
        override val key get() = "bbox"
        override val channel get() = "bbox"

        override fun toMessage(since: String?) = WsClientSubscribe(channel = channel, bbox = bbox, since = since)
    }

    data class Aircraft(val icao24: String) : WsSub {
        override val key get() = "aircraft"
        override val channel get() = "aircraft"

        override fun toMessage(since: String?) = WsClientSubscribe(channel = channel, icao24 = icao24, since = since)
    }
}

enum class WsState { IDLE, CONNECTING, OPEN, RECONNECTING }

/**
 * The single app-wide WebSocket (contracts/websocket.md): ref-counted subscriptions, resubscribe with
 * `since` after reconnect, exponential backoff 1→30 s, ping every 20 s and reconnect if no pong in 10 s.
 * Audio never depends on this client (the player streams LL-HLS on its own).
 */
class RealtimeClient(
    private val http: OkHttpClient,
    private val wsUrl: String,
    private val sessions: SessionRepository,
    private val scope: CoroutineScope,
    private val backoff: Backoff = Backoff(),
) {
    private val _messages = MutableSharedFlow<WsServerMessage>(extraBufferCapacity = 256, onBufferOverflow = BufferOverflow.DROP_OLDEST)
    val messages: SharedFlow<WsServerMessage> = _messages.asSharedFlow()

    private val _state = MutableStateFlow(WsState.IDLE)
    val state: StateFlow<WsState> = _state.asStateFlow()

    /** delay_seconds the server applies per subscription key (60 for free tier off the home airport). */
    private val _delays = MutableStateFlow<Map<String, Int>>(emptyMap())
    val delays: StateFlow<Map<String, Int>> = _delays.asStateFlow()

    private val lock = Any()
    private val desired = LinkedHashMap<String, WsSub>()
    private val refCounts = HashMap<String, Int>()
    private val subIds = HashMap<String, String>()
    private val pending = HashMap<String, ArrayDeque<String>>()
    private val follows = LinkedHashSet<String>()
    private var socket: WebSocket? = null
    private var lastMessageAt: Instant? = null
    @Volatile private var lastPongAt = 0L
    private val wake = Channel<Unit>(Channel.CONFLATED)

    init {
        scope.launch(Dispatchers.IO) { runLoop() }
    }

    /** Handle returned by [acquire]; call [close] when the screen no longer needs the data. */
    fun interface Handle {
        fun close()
    }

    fun acquire(sub: WsSub): Handle {
        synchronized(lock) {
            val replacing = desired[sub.key]
            if (replacing != null && replacing != sub) {
                // bbox/aircraft slots hold one value: the newest request wins.
                subIds.remove(sub.key)?.let { send(WsClientUnsubscribe(subId = it)) }
                refCounts[sub.key] = 0
            }
            desired[sub.key] = sub
            refCounts[sub.key] = (refCounts[sub.key] ?: 0) + 1
            if (replacing != sub) sendSubscribe(sub)
        }
        wake.trySend(Unit)
        var closed = false
        return Handle {
            if (closed) return@Handle
            closed = true
            release(sub)
        }
    }

    private fun release(sub: WsSub) = synchronized(lock) {
        if (desired[sub.key] != sub) return@synchronized
        val n = (refCounts[sub.key] ?: 1) - 1
        if (n > 0) {
            refCounts[sub.key] = n
            return@synchronized
        }
        refCounts.remove(sub.key)
        desired.remove(sub.key)
        subIds.remove(sub.key)?.let { send(WsClientUnsubscribe(subId = it)) }
        _delays.value = _delays.value - sub.key
        maybeIdle()
    }

    /** Server sub_id currently bound to [key] (e.g. "bbox"), to route `positions` messages. */
    fun subIdFor(key: String): String? = synchronized(lock) { subIds[key] }

    fun follow(icao24: String) {
        synchronized(lock) {
            if (follows.add(icao24)) send(WsClientFollow(icao24 = icao24))
        }
        wake.trySend(Unit)
    }

    fun unfollow(icao24: String) = synchronized(lock) {
        if (follows.remove(icao24)) send(WsClientUnfollow(icao24 = icao24))
        maybeIdle()
    }

    /** Air-to-ear sample every 30 s while playing (SLO). Dropped silently when offline. */
    fun reportLatency(feedId: String, latencyMs: Int, rendition: String) {
        synchronized(lock) { send(WsClientPlayerReport(feedId = feedId, latencyMs = latencyMs, rendition = rendition)) }
    }

    private fun maybeIdle() {
        if (desired.isEmpty() && follows.isEmpty()) socket?.close(1000, "idle")
    }

    private fun sendSubscribe(sub: WsSub) {
        if (socket == null) return
        pending.getOrPut(sub.channel) { ArrayDeque() }.addLast(sub.key)
        send(sub.toMessage(null))
    }

    private fun send(msg: WsClientMessage): Boolean = socket?.send(WsCodec.encode(msg)) ?: false

    private suspend fun runLoop() {
        while (scope.isActive) {
            val idle = synchronized(lock) { desired.isEmpty() && follows.isEmpty() }
            if (idle) {
                _state.value = WsState.IDLE
                wake.receive()
                continue
            }
            _state.value = if (backoff.attempt == 0) WsState.CONNECTING else WsState.RECONNECTING
            val token = withContext(Dispatchers.IO) { sessions.refreshBlocking(force = false) }
            val closed = CompletableDeferred<Int>()
            val req = Request.Builder().url(wsUrl).apply { if (token != null) header("Authorization", "Bearer $token") }.build()
            val ws = http.newWebSocket(req, Listener(closed))
            val pinger = scope.launch { pingLoop(ws) }
            val code = closed.await()
            pinger.cancel()
            synchronized(lock) {
                if (socket === ws) socket = null
                subIds.clear()
                pending.clear()
            }
            if (code == CLOSE_UNAUTHORIZED) withContext(Dispatchers.IO) { sessions.refreshBlocking(force = true) }
            val stillWanted = synchronized(lock) { desired.isNotEmpty() || follows.isNotEmpty() }
            if (stillWanted) {
                _state.value = WsState.RECONNECTING
                withTimeoutOrNull(backoff.next()) { wake.receive() }
                    ?.let { delay(MIN_RETRY_MS) } // a new subscription arrived: retry soon, not instantly
            } else {
                backoff.reset()
            }
        }
    }

    private suspend fun pingLoop(ws: WebSocket) {
        while (true) {
            delay(PING_EVERY_MS - PONG_TIMEOUT_MS) // one ping every 20 s including the pong wait
            val sentAt = System.currentTimeMillis()
            ws.send(WsCodec.encode(WsClientPing(t = ((sentAt / 1000) % Int.MAX_VALUE).toInt())))
            delay(PONG_TIMEOUT_MS)
            if (lastPongAt < sentAt) {
                ws.cancel() // no pong in 10 s: reconnect
                return
            }
        }
    }

    private inner class Listener(private val closed: CompletableDeferred<Int>) : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            synchronized(lock) {
                socket = webSocket
                lastPongAt = System.currentTimeMillis()
                val since = lastMessageAt?.toString()
                desired.values.forEach { sub ->
                    pending.getOrPut(sub.channel) { ArrayDeque() }.addLast(sub.key)
                    webSocket.send(WsCodec.encode(sub.toMessage(since)))
                }
                follows.forEach { webSocket.send(WsCodec.encode(WsClientFollow(icao24 = it))) }
            }
            backoff.reset()
            _state.value = WsState.OPEN
        }

        override fun onMessage(webSocket: WebSocket, text: String) {
            val msg = WsCodec.decode(text) ?: return
            lastMessageAt = Instant.now()
            when (msg) {
                is WsPong -> lastPongAt = System.currentTimeMillis()
                is WsSubscribed -> synchronized(lock) {
                    val key = pending[msg.channel]?.removeFirstOrNull()
                    if (key != null && desired.containsKey(key)) {
                        subIds[key] = msg.subId
                        _delays.value = _delays.value + (key to msg.delaySeconds)
                    } else {
                        webSocket.send(WsCodec.encode(WsClientUnsubscribe(subId = msg.subId)))
                    }
                }
                is WsError -> if (msg.code == "unauthorized") webSocket.close(CLOSE_UNAUTHORIZED, "unauthorized")
                else -> Unit
            }
            _messages.tryEmit(msg)
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(code, null)
            closed.complete(code)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            closed.complete(code)
        }

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            closed.complete(if (response?.code == 401) CLOSE_UNAUTHORIZED else CLOSE_FAILURE)
        }
    }

    private companion object {
        const val PING_EVERY_MS = 20_000L
        const val PONG_TIMEOUT_MS = 10_000L
        const val MIN_RETRY_MS = 250L
        const val CLOSE_UNAUTHORIZED = 4401
        const val CLOSE_FAILURE = -1
    }
}
