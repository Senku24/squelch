package com.example.squelch.core.net

import com.squelch.contracts.Problem
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.DeserializationStrategy
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import okhttp3.Call
import okhttp3.Callback
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.IOException
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** One JSON configuration for REST, WebSocket and local storage. Forward compatible with new fields. */
val SquelchJson: Json = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
    coerceInputValues = true
    isLenient = false
}

/**
 * An RFC 7807 problem (or a transport failure with [status] 0). [code] values come from
 * contracts/openapi.yaml `Problem.code`.
 */
class ApiException(
    val status: Int,
    val problem: Problem?,
    message: String = problem?.title ?: "HTTP $status",
    cause: Throwable? = null,
) : IOException(message, cause) {
    val code: String? get() = problem?.code

    /** 402-style answers that should open the paywall with [Problem.upgradeContext]. */
    val needsUpgrade: Boolean get() = code in UPGRADE_CODES

    companion object {
        val UPGRADE_CODES = setOf("upgrade_required", "tier_window", "replay_quota")
    }
}

private val JSON_MEDIA = "application/json; charset=utf-8".toMediaType()

/** Thin coroutine wrapper over OkHttp + kotlinx.serialization. Auth is added by [AuthInterceptor]. */
class ApiClient(
    baseUrl: String,
    private val http: OkHttpClient,
    private val json: Json = SquelchJson,
) {
    private val base: HttpUrl = baseUrl.toHttpUrl()

    fun url(path: String, query: Map<String, String?> = emptyMap()): HttpUrl {
        val b = base.newBuilder()
        path.trim('/').split('/').filter { it.isNotEmpty() }.forEach { b.addPathSegment(it) }
        query.forEach { (k, v) -> if (v != null) b.addQueryParameter(k, v) }
        return b.build()
    }

    suspend fun <T> get(path: String, query: Map<String, String?> = emptyMap(), de: DeserializationStrategy<T>): T =
        execute(Request.Builder().url(url(path, query)).get().build(), de)

    suspend fun <T> send(
        method: String,
        path: String,
        body: String?,
        de: DeserializationStrategy<T>?,
        headers: Map<String, String> = emptyMap(),
    ): T? {
        val rb = Request.Builder().url(url(path)).method(method, (body ?: if (method == "DELETE") null else "{}")?.toRequestBody(JSON_MEDIA))
        headers.forEach { (k, v) -> rb.header(k, v) }
        return executeNullable(rb.build(), de)
    }

    private suspend fun <T> execute(request: Request, de: DeserializationStrategy<T>): T =
        executeNullable(request, de) ?: throw ApiException(0, null, "Empty response")

    private suspend fun <T> executeNullable(request: Request, de: DeserializationStrategy<T>?): T? {
        val response = try {
            http.newCall(request).await()
        } catch (e: IOException) {
            throw ApiException(0, null, e.message ?: "Network error", e)
        }
        response.use { r ->
            val text = r.body.string()
            if (!r.isSuccessful) throw ApiException(r.code, parseProblem(text))
            if (de == null || text.isBlank()) return null
            return try {
                json.decodeFromString(de, text)
            } catch (e: SerializationException) {
                throw ApiException(r.code, null, "Bad response: ${e.message}", e)
            } catch (e: IllegalArgumentException) {
                throw ApiException(r.code, null, "Bad response: ${e.message}", e)
            }
        }
    }

    private fun parseProblem(text: String): Problem? = try {
        json.decodeFromString(Problem.serializer(), text)
    } catch (_: Exception) {
        null
    }
}

suspend fun Call.await(): Response = suspendCancellableCoroutine { cont ->
    cont.invokeOnCancellation { cancel() }
    enqueue(
        object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                if (cont.isActive) cont.resumeWithException(e)
            }

            override fun onResponse(call: Call, response: Response) {
                if (cont.isActive) cont.resume(response) else response.close()
            }
        },
    )
}
