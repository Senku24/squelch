package com.example.squelch.core.ws

import com.example.squelch.core.net.SquelchJson
import com.squelch.contracts.WsClientFollow
import com.squelch.contracts.WsClientMessage
import com.squelch.contracts.WsClientPing
import com.squelch.contracts.WsClientPlayerReport
import com.squelch.contracts.WsClientSubscribe
import com.squelch.contracts.WsClientUnfollow
import com.squelch.contracts.WsClientUnsubscribe
import com.squelch.contracts.WsServerMessage
import com.squelch.contracts.WsServerMessageSerializer
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlin.math.min
import kotlin.random.Random

/** Decodes/encodes contracts/websocket.md messages with the generated types. */
object WsCodec {
    private val json: Json = SquelchJson

    /** Null for unknown `type`s or malformed frames: newer servers may add messages; the client ignores them. */
    fun decode(text: String): WsServerMessage? = try {
        json.decodeFromString(WsServerMessageSerializer, text)
    } catch (_: SerializationException) {
        null
    } catch (_: IllegalArgumentException) {
        null
    }

    fun encode(msg: WsClientMessage): String = when (msg) {
        is WsClientSubscribe -> json.encodeToString(WsClientSubscribe.serializer(), msg)
        is WsClientUnsubscribe -> json.encodeToString(WsClientUnsubscribe.serializer(), msg)
        is WsClientFollow -> json.encodeToString(WsClientFollow.serializer(), msg)
        is WsClientUnfollow -> json.encodeToString(WsClientUnfollow.serializer(), msg)
        is WsClientPing -> json.encodeToString(WsClientPing.serializer(), msg)
        is WsClientPlayerReport -> json.encodeToString(WsClientPlayerReport.serializer(), msg)
    }
}

/** Reconnect delays 1, 2, 4, 8 … capped at 30 s (contracts/websocket.md), with optional ±[jitter] fraction. */
class Backoff(private val baseMs: Long = 1_000, private val maxMs: Long = 30_000, private val jitter: Double = 0.2, private val random: Random = Random.Default) {
    var attempt: Int = 0
        private set

    fun next(): Long {
        val raw = min(maxMs, baseMs shl min(attempt, 20))
        attempt++
        if (jitter <= 0.0) return raw
        val spread = (raw * jitter).toLong()
        return (raw - spread + random.nextLong(spread * 2 + 1)).coerceIn(0, maxMs)
    }

    fun reset() {
        attempt = 0
    }
}
