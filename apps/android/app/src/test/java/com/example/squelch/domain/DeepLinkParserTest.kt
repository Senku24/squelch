package com.example.squelch.domain

import com.google.common.truth.Truth.assertThat
import org.junit.Test

class DeepLinkParserTest {
    private fun p(s: String) = DeepLinkParser.parse(s, "squelch", "share.squelch.example")

    @Test fun customScheme() {
        assertThat(p("squelch://feed/abc-123")).isEqualTo(DeepLink.Feed("abc-123"))
        assertThat(p("squelch://event/e1")).isEqualTo(DeepLink.EventDetail("e1"))
        assertThat(p("squelch://clip/xyz")).isEqualTo(DeepLink.ClipLink("xyz"))
        assertThat(p("squelch://aircraft/ABC123")).isEqualTo(DeepLink.FollowAircraft("abc123"))
        assertThat(p("squelch://airport/KSFO")).isEqualTo(DeepLink.Airport("KSFO"))
        assertThat(p("squelch://airport/egll")).isEqualTo(DeepLink.Airport("EGLL"))
        assertThat(p("squelch://paywall")).isEqualTo(DeepLink.Paywall)
    }

    @Test fun appLinks() {
        assertThat(p("https://share.squelch.example/c/xyz")).isEqualTo(DeepLink.ClipLink("xyz"))
        assertThat(p("https://share.squelch.example/e/e1")).isEqualTo(DeepLink.EventDetail("e1"))
        assertThat(p("https://share.squelch.example/a/KSFO")).isEqualTo(DeepLink.Airport("KSFO"))
    }

    @Test fun rejectsJunkAndOtherHosts() {
        assertThat(p("https://evil.example/c/xyz")).isNull()
        assertThat(p("squelch://airport/K\$FO")).isNull()
        assertThat(p("squelch://aircraft/zzzzzz")).isNull()
        assertThat(p("squelch://feed/../../etc")).isNull()
        assertThat(p("")).isNull()
    }
}
