package com.example.squelch.core.ws

import com.google.common.truth.Truth.assertThat
import com.squelch.contracts.WsCaption
import com.squelch.contracts.WsClientSubscribe
import com.squelch.contracts.WsFollow
import com.squelch.contracts.WsHighlight
import com.squelch.contracts.WsPositions
import org.junit.Test
import kotlin.random.Random

class WsCodecTest {
    @Test fun decodesHighlight() {
        val m = WsCodec.decode("""{"type":"highlight","transmission_id":"t1","feed_id":"f1","icao24":"a1b2c3","score":0.93,"state":"transmitting"}""")
        assertThat(m).isInstanceOf(WsHighlight::class.java)
        m as WsHighlight
        assertThat(m.icao24).isEqualTo("a1b2c3")
        assertThat(m.state).isEqualTo("transmitting")
    }

    @Test fun decodesCaptionWords() {
        val m = WsCodec.decode(
            """{"type":"caption","transmission_id":"t1","feed_id":"f1","start_ts":"2026-12-12T10:00:00Z","final":true,"speaker_role":"atc",
               "words":[{"w":"cleared","t0_ms":0,"t1_ms":300},{"w":"to","t0_ms":300,"t1_ms":400}]}""",
        ) as WsCaption
        assertThat(m.words.map { it.w }).containsExactly("cleared", "to").inOrder()
        assertThat(m.final).isTrue()
    }

    @Test fun decodesPositionsAndFollow() {
        val p = WsCodec.decode("""{"type":"positions","sub_id":"s1","t":"2026-12-12T10:00:00Z","aircraft":[{"icao24":"abc123","lat":37.6,"lon":-122.4,"on_ground":false}]}""")
        assertThat((p as WsPositions).aircraft.single().icao24).isEqualTo("abc123")
        val f = WsCodec.decode("""{"type":"follow","icao24":"abc123","state":"gap","next_feed_id":"f2","eta_seconds":360}""") as WsFollow
        assertThat(f.state).isEqualTo("gap")
        assertThat(f.etaSeconds).isEqualTo(360)
    }

    @Test fun unknownOrMalformedIsIgnored() {
        assertThat(WsCodec.decode("""{"type":"brand_new_thing","x":1}""")).isNull()
        assertThat(WsCodec.decode("not json")).isNull()
    }

    @Test fun encodesSubscribeWithType() {
        val s = WsCodec.encode(WsClientSubscribe(channel = "feed", feedId = "f1"))
        assertThat(s).contains("\"type\":\"subscribe\"")
        assertThat(s).contains("\"feed_id\":\"f1\"")
    }
}

class BackoffTest {
    @Test fun doublesAndCapsAt30s() {
        val b = Backoff(jitter = 0.0)
        assertThat((1..7).map { b.next() }).containsExactly(1_000L, 2_000L, 4_000L, 8_000L, 16_000L, 30_000L, 30_000L).inOrder()
        b.reset()
        assertThat(b.next()).isEqualTo(1_000L)
    }

    @Test fun jitterStaysInBounds() {
        val b = Backoff(jitter = 0.2, random = Random(7))
        repeat(50) { assertThat(b.next()).isIn(com.google.common.collect.Range.closed(0L, 30_000L)) }
    }
}
