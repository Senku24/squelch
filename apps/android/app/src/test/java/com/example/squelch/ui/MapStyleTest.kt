package com.example.squelch.ui

import com.example.squelch.ui.map.MapStyle
import com.google.common.truth.Truth.assertThat
import org.junit.Test
import java.io.File

class MapStyleTest {
    private val raw = File("src/main/assets/map/night-style.json").readText()

    @Test fun withoutTilesOnlyBackgroundLayersRemain() {
        val out = MapStyle.build(raw, "", "")
        assertThat(out).doesNotContain("{{TILES_URL}}")
        assertThat(out).doesNotContain("\"source\"")
        assertThat(out).doesNotContain("\"symbol\"")
    }

    @Test fun withTilesKeepsSources() {
        val out = MapStyle.build(raw, "https://tiles.example/{z}/{x}/{y}.pbf", "https://glyphs.example/{fontstack}/{range}.pbf")
        assertThat(out).contains("tiles.example")
        assertThat(out).contains("glyphs.example")
    }
}
