package com.example.squelch.core.net

import com.squelch.contracts.Aircraft
import com.squelch.contracts.Airport
import com.squelch.contracts.AlertSubscription
import com.squelch.contracts.Clip
import com.squelch.contracts.Config
import com.squelch.contracts.Event
import com.squelch.contracts.Facility
import com.squelch.contracts.Feed
import com.squelch.contracts.FollowState
import com.squelch.contracts.HomeFeed
import com.squelch.contracts.Lesson
import com.squelch.contracts.LessonSummary
import com.squelch.contracts.Logbook
import com.squelch.contracts.Market
import com.squelch.contracts.Position
import com.squelch.contracts.Stamp
import com.squelch.contracts.StreamGrant
import com.squelch.contracts.Transmission
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.Json
import java.time.Instant
import java.util.UUID

// Wrappers and request bodies for contracts/openapi.yaml operations whose shapes are inline in the spec
// (the generator only emits named component schemas).

@Serializable data class FeedsResponse(val feeds: List<Feed> = emptyList())

@Serializable data class HistoryResponse(
    val transmissions: List<Transmission> = emptyList(),
    @SerialName("replays_left_today") val replaysLeftToday: Int? = null,
)

@Serializable data class PositionTrack(val icao24: String, val callsign: String? = null, val points: List<Position> = emptyList())

@Serializable data class PositionsResponse(val aircraft: List<PositionTrack> = emptyList())

@Serializable data class FlightLogResponse(val transmissions: List<Transmission> = emptyList())

@Serializable data class SearchResponse(
    val flights: List<Aircraft> = emptyList(),
    val airports: List<Airport> = emptyList(),
    val centers: List<Facility> = emptyList(),
)

@Serializable data class AlertsResponse(val subscriptions: List<AlertSubscription> = emptyList())

@Serializable data class QuietHours(val start: String, val end: String, val tz: String)

@Serializable data class AlertsUpdate(
    val subscriptions: List<AlertSubscription>,
    @SerialName("daily_cap") val dailyCap: Int? = null,
    @SerialName("quiet_hours") val quietHours: QuietHours? = null,
)

@Serializable data class AirportRequest(
    @SerialName("airport_icao") val airportIcao: String,
    val votes: Int = 0,
    val status: String = "requested",
    @SerialName("you_voted") val youVoted: Boolean = false,
)

@Serializable data class AirportRequestsResponse(val requests: List<AirportRequest> = emptyList())

@Serializable data class LessonsResponse(val lessons: List<LessonSummary> = emptyList())

@Serializable data class NewStampsResponse(@SerialName("new_stamps") val newStamps: List<Stamp> = emptyList())

@Serializable data class SessionRequest(
    @SerialName("device_id") val deviceId: String,
    val storefront: String,
    @SerialName("account_token") val accountToken: String? = null,
    @SerialName("refresh_token") val refreshToken: String? = null,
    @SerialName("revenuecat_app_user_id") val revenuecatAppUserId: String? = null,
)

@Serializable private data class ClipRequest(
    @SerialName("feed_id") val feedId: String,
    val from: String,
    val to: String,
    @SerialName("with_video") val withVideo: Boolean,
)

@Serializable private data class PushTokenRequest(val token: String, val platform: String)

@Serializable private data class HomeFeedRequest(@SerialName("feed_id") val feedId: String)

@Serializable private data class ListeningRequest(
    val id: String,
    @SerialName("feed_id") val feedId: String?,
    @SerialName("started_at") val startedAt: String,
    @SerialName("ended_at") val endedAt: String,
)

@Serializable private data class AirportVote(@SerialName("airport_icao") val airportIcao: String)

@Serializable private data class LessonProgress(val step: Int, val completed: Boolean)

/** Every REST operation the app uses (contracts/openapi.yaml). All calls throw [ApiException]. */
class SquelchApi(private val client: ApiClient, private val json: Json = SquelchJson) {
    suspend fun config(): Config = client.get("config", de = Config.serializer())

    suspend fun feeds(near: String? = null, airport: String? = null, pinned: Boolean? = null, limit: Int? = null): List<Feed> =
        client.get(
            "feeds",
            mapOf("near" to near, "airport" to airport, "pinned" to pinned?.toString(), "limit" to limit?.toString()),
            FeedsResponse.serializer(),
        ).feeds

    suspend fun feed(id: String): Feed = client.get("feeds/$id", de = Feed.serializer())

    suspend fun stream(feedId: String): StreamGrant = client.get("feeds/$feedId/stream", de = StreamGrant.serializer())

    suspend fun history(feedId: String, from: Instant, to: Instant): HistoryResponse =
        client.get("feeds/$feedId/history", mapOf("from" to from.toString(), "to" to to.toString()), HistoryResponse.serializer())

    /** [bbox] is w,s,e,n. */
    suspend fun positions(bbox: List<Double>, from: Instant, to: Instant): PositionsResponse =
        client.get(
            "positions",
            mapOf("bbox" to bbox.joinToString(","), "from" to from.toString(), "to" to to.toString()),
            PositionsResponse.serializer(),
        )

    suspend fun aircraft(icao24: String): Aircraft = client.get("aircraft/$icao24", de = Aircraft.serializer())

    suspend fun follow(icao24: String): FollowState = client.get("aircraft/$icao24/follow", de = FollowState.serializer())

    suspend fun flightLog(icao24: String, since: Instant? = null): List<Transmission> =
        client.get("aircraft/$icao24/log", mapOf("since" to since?.toString()), FlightLogResponse.serializer()).transmissions

    suspend fun homeFeed(near: String? = null, edition: Market? = null, cursor: String? = null): HomeFeed =
        client.get("feed/home", mapOf("near" to near, "edition" to edition?.name, "cursor" to cursor), HomeFeed.serializer())

    suspend fun event(id: String): Event = client.get("events/$id", de = Event.serializer())

    suspend fun search(q: String, type: String = "all"): SearchResponse =
        client.get("search", mapOf("q" to q, "type" to type), SearchResponse.serializer())

    /** [idempotencyKey] must be stable across retries of the same user action (A8). */
    suspend fun createClip(feedId: String, from: Instant, to: Instant, withVideo: Boolean, idempotencyKey: String = UUID.randomUUID().toString()): Clip =
        client.send(
            "POST",
            "clips",
            json.encodeToString(ClipRequest.serializer(), ClipRequest(feedId, from.toString(), to.toString(), withVideo)),
            Clip.serializer(),
            mapOf("Idempotency-Key" to idempotencyKey),
        )!!

    suspend fun clip(slug: String): Clip = client.get("clips/$slug", de = Clip.serializer())

    suspend fun alerts(): List<AlertSubscription> = client.get("alerts", de = AlertsResponse.serializer()).subscriptions

    suspend fun saveAlerts(update: AlertsUpdate) {
        client.send("PUT", "alerts", json.encodeToString(AlertsUpdate.serializer(), update), Unit.serializer())
    }

    suspend fun registerPushToken(token: String) {
        client.send("POST", "devices/push-token", json.encodeToString(PushTokenRequest.serializer(), PushTokenRequest(token, "android")), Unit.serializer())
    }

    /** 409 `home_feed_locked` when changed within 7 days. */
    suspend fun setHomeFeed(feedId: String) {
        client.send("PUT", "me/home-feed", json.encodeToString(HomeFeedRequest.serializer(), HomeFeedRequest(feedId)), Unit.serializer())
    }

    suspend fun logbook(): Logbook = client.get("me/logbook", de = Logbook.serializer())

    suspend fun reportListening(id: String, feedId: String?, startedAt: Instant, endedAt: Instant): List<Stamp> =
        client.send(
            "POST",
            "sessions/listening",
            json.encodeToString(ListeningRequest.serializer(), ListeningRequest(id, feedId, startedAt.toString(), endedAt.toString())),
            NewStampsResponse.serializer(),
        )?.newStamps.orEmpty()

    suspend fun deleteAccount() {
        client.send("DELETE", "me", null, Unit.serializer())
    }

    suspend fun exportData() {
        client.send("POST", "me/export", null, Unit.serializer())
    }

    suspend fun airportRequests(airport: String? = null): List<AirportRequest> =
        client.get("airport-requests", mapOf("airport" to airport), AirportRequestsResponse.serializer()).requests

    suspend fun voteAirport(icao: String) {
        client.send("POST", "airport-requests", json.encodeToString(AirportVote.serializer(), AirportVote(icao)), Unit.serializer())
    }

    suspend fun lessons(edition: Market? = null): List<LessonSummary> =
        client.get("lessons", mapOf("edition" to edition?.name), LessonsResponse.serializer()).lessons

    suspend fun lesson(id: String): Lesson = client.get("lessons/$id", de = Lesson.serializer())

    suspend fun saveLessonProgress(id: String, step: Int, completed: Boolean) {
        client.send("PUT", "lessons/$id/progress", json.encodeToString(LessonProgress.serializer(), LessonProgress(step, completed)), Unit.serializer())
    }
}
