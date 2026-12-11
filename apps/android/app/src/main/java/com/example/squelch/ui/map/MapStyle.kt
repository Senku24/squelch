package com.example.squelch.ui.map

import android.content.Context
import com.example.squelch.BuildConfig
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.jsonObject

/**
 * Loads assets/map/night-style.json (design/map-style.md) and fills in the tile and glyph URLs. With no
 * tiles URL configured (e.g. a plain emulator run) every layer that needs a source is dropped, leaving the
 * night background: the app still works, aircraft and balloons are runtime layers/overlays.
 */
object MapStyle {
    private val json = Json { ignoreUnknownKeys = true }

    fun load(context: Context, tilesUrl: String = BuildConfig.MAP_TILES_URL, glyphsUrl: String = BuildConfig.MAP_GLYPHS_URL): String {
        val raw = context.assets.open("map/night-style.json").bufferedReader().use { it.readText() }
        return build(raw, tilesUrl, glyphsUrl)
    }

    /** Pure function for tests. */
    fun build(raw: String, tilesUrl: String, glyphsUrl: String): String {
        val root = json.parseToJsonElement(raw.replace("{{TILES_URL}}", tilesUrl).replace("{{GLYPHS_URL}}", glyphsUrl)).jsonObject
        val out = root.toMutableMap()
        if (tilesUrl.isBlank()) {
            out["sources"] = JsonObject(emptyMap())
            out["layers"] = JsonArray((root["layers"] as JsonArray).filter { !it.jsonObject.containsKey("source") })
        }
        if (glyphsUrl.isBlank()) {
            out.remove("glyphs")
            out["layers"] = JsonArray((out["layers"] as JsonArray).filter { (it.jsonObject["type"] as? JsonPrimitive)?.content != "symbol" })
        }
        return JsonObject(out).toString()
    }

    val hasGlyphs: Boolean get() = BuildConfig.MAP_GLYPHS_URL.isNotBlank()
}
