package com.example.squelch.core.auth

import com.example.squelch.core.net.ApiException
import com.example.squelch.core.net.SessionRequest
import com.example.squelch.core.net.SquelchJson
import com.squelch.contracts.Market
import com.squelch.contracts.Problem
import com.squelch.contracts.Session
import com.squelch.contracts.SessionUser
import com.squelch.contracts.Tier
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json
import okhttp3.Authenticator
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Interceptor
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.Route
import java.io.IOException

/**
 * Device-first session (POST /v1/session): anonymous on first launch, refreshed with the rotating
 * refresh token, upgraded with a Sign in with Google identity token. The access token lives 15 min.
 */
class SessionRepository(
    private val http: OkHttpClient,
    baseUrl: String,
    private val tokens: TokenStore,
    private val deviceId: () -> String,
    private val storefront: () -> String,
    private val json: Json = SquelchJson,
    private val clock: () -> Long = System::currentTimeMillis,
) {
    private val sessionUrl = baseUrl.toHttpUrl().newBuilder().addPathSegment("session").build()
    private val lock = Any()
    private val _user = MutableStateFlow(tokens.read(USER)?.let { runCatching { json.decodeFromString(SessionUser.serializer(), it) }.getOrNull() })

    /** Latest user claims from the server (tier, edition, home feed, trial end). Null before the first session. */
    val user: StateFlow<SessionUser?> = _user.asStateFlow()

    /** RevenueCat app user id to link purchases to this user; set by the billing layer. */
    @Volatile var revenuecatAppUserId: String? = null

    val tier: Tier get() = _user.value?.tier ?: Tier.FREE
    val edition: Market get() = _user.value?.edition ?: Market.US

    fun accessToken(): String? = tokens.read(TokenStore.ACCESS)

    private fun accessValid(): Boolean {
        val exp = tokens.read(TokenStore.ACCESS_EXPIRES_AT)?.toLongOrNull() ?: return false
        return accessToken() != null && clock() < exp - EXPIRY_SKEW_MS
    }

    /** Makes sure a valid access token exists; returns the current user. */
    suspend fun ensure(force: Boolean = false, accountToken: String? = null): SessionUser? = withContext(Dispatchers.IO) {
        refreshBlocking(force, accountToken)
        _user.value
    }

    /**
     * Blocking refresh used by [ensure] and the OkHttp [Authenticator]. Falls back to a new anonymous
     * session when the refresh token is rejected. Returns the access token or null when offline.
     */
    fun refreshBlocking(force: Boolean, accountToken: String? = null): String? = synchronized(lock) {
        if (!force && accountToken == null && accessValid()) return accessToken()
        val refresh = tokens.read(TokenStore.REFRESH)
        val first = runCatching { post(refresh, accountToken) }
        val session = first.getOrElse { e ->
            if (e is ApiException && e.status in 400..499 && refresh != null) {
                tokens.write(TokenStore.REFRESH, null)
                runCatching { post(null, accountToken) }.getOrNull()
            } else {
                null
            }
        } ?: return null
        store(session)
        session.accessToken
    }

    fun signOutLocally() = synchronized(lock) {
        listOf(TokenStore.ACCESS, TokenStore.ACCESS_EXPIRES_AT, TokenStore.REFRESH, USER).forEach { tokens.write(it, null) }
        _user.value = null
    }

    private fun post(refresh: String?, accountToken: String?): Session {
        val body = json.encodeToString(
            SessionRequest.serializer(),
            SessionRequest(
                deviceId = deviceId(),
                storefront = storefront(),
                accountToken = accountToken,
                refreshToken = refresh,
                revenuecatAppUserId = revenuecatAppUserId,
            ),
        )
        val req = Request.Builder().url(sessionUrl).post(body.toRequestBody("application/json".toMediaType())).build()
        http.newCall(req).execute().use { r ->
            val text = r.body.string()
            if (!r.isSuccessful) {
                throw ApiException(r.code, runCatching { json.decodeFromString(Problem.serializer(), text) }.getOrNull())
            }
            return json.decodeFromString(Session.serializer(), text)
        }
    }

    private fun store(s: Session) {
        tokens.write(TokenStore.ACCESS, s.accessToken)
        tokens.write(TokenStore.ACCESS_EXPIRES_AT, (clock() + s.expiresIn * 1000L).toString())
        tokens.write(TokenStore.REFRESH, s.refreshToken)
        tokens.write(USER, json.encodeToString(SessionUser.serializer(), s.user))
        _user.value = s.user
    }

    private companion object {
        const val USER = "session_user"
        const val EXPIRY_SKEW_MS = 30_000L
    }
}

/** Adds the bearer token, creating a session first if there is none. */
class AuthInterceptor(private val sessions: SessionRepository) : Interceptor {
    override fun intercept(chain: Interceptor.Chain): Response {
        val token = sessions.refreshBlocking(force = false)
        val req = chain.request().newBuilder().apply { if (token != null) header("Authorization", "Bearer $token") }.build()
        return chain.proceed(req)
    }
}

/** On 401, refreshes once and retries with the new token. */
class TokenAuthenticator(private val sessions: SessionRepository) : Authenticator {
    @Throws(IOException::class)
    override fun authenticate(route: Route?, response: Response): Request? {
        if (response.priorResponse != null) return null
        val token = sessions.refreshBlocking(force = true) ?: return null
        return response.request.newBuilder().header("Authorization", "Bearer $token").build()
    }
}
