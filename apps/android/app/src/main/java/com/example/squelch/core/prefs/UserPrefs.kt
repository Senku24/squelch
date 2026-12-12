package com.example.squelch.core.prefs

import android.content.Context
import androidx.datastore.core.DataStore
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.floatPreferencesKey
import androidx.datastore.preferences.core.intPreferencesKey
import androidx.datastore.preferences.core.longPreferencesKey
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import com.example.squelch.core.net.SquelchJson
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.serializer
import java.util.UUID

private val Context.dataStore: DataStore<Preferences> by preferencesDataStore(name = "squelch_prefs")

/** A pinned airport, cached so Home and the widget render before the network answers. */
@Serializable
data class PinnedAirport(
    val feedId: String,
    val code: String,
    val city: String = "",
    val listeners: Int = 0,
    val live: Boolean = true,
)

/** Snapshot of the followed flight for the widget and ongoing notification. */
@Serializable
data class FollowSnapshot(
    val icao24: String,
    val callsign: String,
    val route: String = "",
    val altitudeFt: Int? = null,
    val controller: String? = null,
    val lastLine: String? = null,
)

data class AppSettings(
    val onboardingDone: Boolean = false,
    val homeFeedId: String? = null,
    val homeAirport: String? = null,
    val homeChangedAtMs: Long = 0,
    val stopAudioOnLeave: Boolean = false,
    val autoCamera: Boolean = true,
    val readAloud: Boolean = false,
    val captionScale: Float = 1f,
    val highContrast: Boolean = false,
    val captionsOn: Boolean = true,
    val alertsSeenAtMs: Long = 0,
    val dailyCap: Int = 5,
    val quietStart: String = "22:00",
    val quietEnd: String = "07:00",
    val quietHoursOn: Boolean = false,
)

/** DataStore-backed preferences (non-secret). Tokens live in [com.example.squelch.core.auth.TokenStore]. */
class UserPrefs(private val context: Context) {
    private val store get() = context.dataStore
    private val json = SquelchJson

    private object K {
        val onboarding = booleanPreferencesKey("onboarding_done")
        val deviceId = stringPreferencesKey("device_id")
        val homeFeed = stringPreferencesKey("home_feed_id")
        val homeAirport = stringPreferencesKey("home_airport")
        val homeChanged = longPreferencesKey("home_changed_at")
        val pinned = stringPreferencesKey("pinned")
        val recent = stringPreferencesKey("recent_searches")
        val stopOnLeave = booleanPreferencesKey("stop_audio_on_leave")
        val autoCamera = booleanPreferencesKey("auto_camera")
        val readAloud = booleanPreferencesKey("read_aloud")
        val captionScale = floatPreferencesKey("caption_scale")
        val highContrast = booleanPreferencesKey("high_contrast")
        val captionsOn = booleanPreferencesKey("captions_on")
        val alertsSeen = longPreferencesKey("alerts_seen_at")
        val follow = stringPreferencesKey("follow_snapshot")
        val dailyCap = intPreferencesKey("daily_cap")
        val quietStart = stringPreferencesKey("quiet_start")
        val quietEnd = stringPreferencesKey("quiet_end")
        val quietOn = booleanPreferencesKey("quiet_on")
    }

    val settings: Flow<AppSettings> = store.data.map { p ->
        AppSettings(
            onboardingDone = p[K.onboarding] ?: false,
            homeFeedId = p[K.homeFeed],
            homeAirport = p[K.homeAirport],
            homeChangedAtMs = p[K.homeChanged] ?: 0,
            stopAudioOnLeave = p[K.stopOnLeave] ?: false,
            autoCamera = p[K.autoCamera] ?: true,
            readAloud = p[K.readAloud] ?: false,
            captionScale = p[K.captionScale] ?: 1f,
            highContrast = p[K.highContrast] ?: false,
            captionsOn = p[K.captionsOn] ?: true,
            alertsSeenAtMs = p[K.alertsSeen] ?: 0,
            dailyCap = p[K.dailyCap] ?: 5,
            quietStart = p[K.quietStart] ?: "22:00",
            quietEnd = p[K.quietEnd] ?: "07:00",
            quietHoursOn = p[K.quietOn] ?: false,
        )
    }

    val pinned: Flow<List<PinnedAirport>> = store.data.map { p -> decodeList(p[K.pinned], PinnedAirport.serializer()) }
    val recentSearches: Flow<List<String>> = store.data.map { p -> decodeList(p[K.recent], String.serializer()) }
    val followSnapshot: Flow<FollowSnapshot?> = store.data.map { p ->
        p[K.follow]?.let { runCatching { json.decodeFromString(FollowSnapshot.serializer(), it) }.getOrNull() }
    }

    suspend fun current(): AppSettings = settings.first()

    /** Stable per-install id sent to POST /v1/session. Not a hardware identifier. */
    suspend fun deviceId(): String {
        store.data.first()[K.deviceId]?.let { return it }
        val id = UUID.randomUUID().toString()
        store.edit { it[K.deviceId] = id }
        return id
    }

    suspend fun setOnboardingDone() = store.edit { it[K.onboarding] = true }

    suspend fun setHome(feedId: String, airport: String?, nowMs: Long = System.currentTimeMillis()) = store.edit {
        it[K.homeFeed] = feedId
        if (airport != null) it[K.homeAirport] = airport
        it[K.homeChanged] = nowMs
    }

    suspend fun setPinned(list: List<PinnedAirport>) = store.edit {
        it[K.pinned] = json.encodeToString(ListSerializer(PinnedAirport.serializer()), list.distinctBy { a -> a.feedId })
    }

    suspend fun pin(a: PinnedAirport) = setPinned(pinned.first().filterNot { it.feedId == a.feedId } + a)

    suspend fun unpin(feedId: String) = setPinned(pinned.first().filterNot { it.feedId == feedId })

    suspend fun addRecentSearch(q: String) {
        val list = (listOf(q) + recentSearches.first().filterNot { it.equals(q, ignoreCase = true) }).take(8)
        store.edit { it[K.recent] = json.encodeToString(ListSerializer(String.serializer()), list) }
    }

    suspend fun clearRecentSearches() = store.edit { it.remove(K.recent) }

    suspend fun setStopAudioOnLeave(v: Boolean) = store.edit { it[K.stopOnLeave] = v }

    suspend fun setAutoCamera(v: Boolean) = store.edit { it[K.autoCamera] = v }

    suspend fun setReadAloud(v: Boolean) = store.edit { it[K.readAloud] = v }

    suspend fun setCaptionScale(v: Float) = store.edit { it[K.captionScale] = v.coerceIn(0.85f, 1.6f) }

    suspend fun setHighContrast(v: Boolean) = store.edit { it[K.highContrast] = v }

    suspend fun setCaptionsOn(v: Boolean) = store.edit { it[K.captionsOn] = v }

    suspend fun markAlertsSeen(nowMs: Long = System.currentTimeMillis()) = store.edit { it[K.alertsSeen] = nowMs }

    suspend fun setQuietHours(on: Boolean, start: String, end: String) = store.edit {
        it[K.quietOn] = on
        it[K.quietStart] = start
        it[K.quietEnd] = end
    }

    suspend fun setDailyCap(v: Int) = store.edit { it[K.dailyCap] = v.coerceIn(0, 20) }

    suspend fun setFollowSnapshot(s: FollowSnapshot?) = store.edit {
        if (s == null) it.remove(K.follow) else it[K.follow] = json.encodeToString(FollowSnapshot.serializer(), s)
    }

    /** Account deletion: wipe everything local. */
    suspend fun clearAll() = store.edit { it.clear() }

    private fun <T> decodeList(raw: String?, ser: kotlinx.serialization.KSerializer<T>): List<T> =
        raw?.let { runCatching { json.decodeFromString(ListSerializer(ser), it) }.getOrNull() }.orEmpty()
}
