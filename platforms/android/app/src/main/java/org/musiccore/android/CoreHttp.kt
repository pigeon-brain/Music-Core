package org.musiccore.android

import kotlinx.coroutines.suspendCancellableCoroutine
import okhttp3.*
import okhttp3.MediaType.Companion.toMediaType
import okio.Buffer
import okio.BufferedSink
import org.json.JSONObject
import java.io.IOException
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** JSON control transport. Audio and permanent downloads have their own policies. */
class CoreHttp(private val client: OkHttpClient = defaultClient()) {
    companion object {
        val shared by lazy { CoreHttp() }
        internal fun defaultClient() = OkHttpClient.Builder()
            .followRedirects(false).followSslRedirects(false).retryOnConnectionFailure(false)
            .connectTimeout(8, TimeUnit.SECONDS).readTimeout(8, TimeUnit.SECONDS)
            .writeTimeout(8, TimeUnit.SECONDS).callTimeout(12, TimeUnit.SECONDS).build()
    }
    private val manifest = client.newBuilder().readTimeout(60, TimeUnit.SECONDS).callTimeout(60, TimeUnit.SECONDS).build()
    private val offlinePrepare = client.newBuilder().readTimeout(195, TimeUnit.SECONDS).callTimeout(195, TimeUnit.SECONDS).build()
    private val trackLevel = client.newBuilder().readTimeout(125, TimeUnit.SECONDS).callTimeout(130, TimeUnit.SECONDS).build()
    private val preview = client.newBuilder().readTimeout(45, TimeUnit.SECONDS).callTimeout(45, TimeUnit.SECONDS).build()

    private val imports = client.newBuilder().writeTimeout(120, TimeUnit.SECONDS).readTimeout(120, TimeUnit.SECONDS).callTimeout(120, TimeUnit.SECONDS).build()
    private val eventStream = client.newBuilder().readTimeout(35, TimeUnit.SECONDS).callTimeout(0, TimeUnit.SECONDS).build()

    suspend fun playbackEvents(origin: String, token: String, changed: (JSONObject) -> Unit): Unit =
        suspendCancellableCoroutine { continuation ->
            val request = Request.Builder().url("$origin/api/playback/events").header("Accept", "text/event-stream")
                .apply { if (token.isNotEmpty()) header("Authorization", "Bearer $token") }.build()
            val call = eventStream.newCall(request)
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object: Callback {
                override fun onFailure(call: Call, e: IOException) { continuation.resumeWithException(e) }
                override fun onResponse(call: Call, response: Response) {
                    val result = runCatching { response.use {
                        val body = it.body
                        if (!it.isSuccessful || body == null || !it.header("Content-Type").orEmpty().startsWith("text/event-stream"))
                            throw IOException("재생 변경 알림 연결 실패")
                        val source = body.source()
                        var event = ""
                        var data: String? = null
                        while (continuation.isActive && !source.exhausted()) {
                            val line = source.readUtf8LineStrict(65536)
                            when {
                                line.isEmpty() -> {
                                    if (event == "changed") data?.let { payload -> runCatching { JSONObject(payload) }.getOrNull()?.let(changed) }
                                    event = ""; data = null
                                }
                                line.startsWith("event:") -> event = line.substringAfter(':').trimStart()
                                line.startsWith("data:") -> data = line.substringAfter(':').trimStart()
                            }
                        }
                    } }
                    result.fold({ continuation.resume(Unit) }, { continuation.resumeWithException(it) })
                }
            })
        }

    suspend fun exchange(url: String, path: String, method: String, json: String?, token: String): Pair<Int, String> {
        // One-shot bodies also prevent OkHttp's 503/Retry-After:0 follow-up for mutations.
        val body = if (json != null || method in setOf("POST", "PUT", "PATCH", "DELETE")) object: RequestBody() {
            private val bytes = (json ?: "").toByteArray(Charsets.UTF_8)
            override fun contentType() = "application/json; charset=utf-8".toMediaType()
            override fun contentLength() = bytes.size.toLong()
            override fun isOneShot() = true
            override fun writeTo(sink: BufferedSink) { sink.write(bytes) }
        } else null
        val request = Request.Builder().url(url).method(method, body).header("X-Music-Core-Request", "controller")
            .apply { if (token.isNotEmpty()) header("Authorization", "Bearer $token") }.build()
        val http = if(path.startsWith("/imports/") || path.startsWith("/sources")) imports
            else if (method == "GET" && path.startsWith("/assets/") && path.endsWith("/track-level")) trackLevel
            else if(path.startsWith("/offline/assets/") && path.endsWith("/prepare")) offlinePrepare
            else when (path) { "/offline/manifest" -> manifest; "/discovery/preview" -> preview; else -> client }
        return awaitResponse(http.newCall(request)) { response ->
            response.code to (response.body?.string() ?: "{}")
        }
    }

    internal suspend fun playerUpdateFeed(origin: String, token: String,
        verify: (ByteArray, String?) -> Unit = PlayerUpdateSignature::verify): JSONObject {
        suspend fun get(path: String, installable: Boolean): JSONObject? {
            val request = Request.Builder().url(origin + path).header("X-Music-Core-Request", "controller")
                .apply { if (token.isNotEmpty()) header("Authorization", "Bearer $token") }.build()
            return awaitResponse(client.newCall(request)) { response ->
                if (installable && response.code == 404) return@awaitResponse null
                require(response.code == 200) { "업데이트 정보를 확인하지 못했습니다." }
                val source = requireNotNull(response.body).source()
                val bytes = Buffer()
                while (bytes.size <= 16384 && source.read(bytes, 16385 - bytes.size) != -1L) { }
                require(bytes.size <= 16384) { "업데이트 정보가 너무 큽니다." }
                val raw = bytes.readByteArray()
                if (installable) verify(raw, response.headers("X-Music-Core-Update-Signature").singleOrNull())
                JSONObject(raw.toString(Charsets.UTF_8)).put("installable", installable)
            }
        }
        return get("/api/player-updates/player-update.json", true)
            ?: checkNotNull(get("/assets/player-update.json", false))
    }

    private suspend fun <T> awaitResponse(call: Call, read: (Response) -> T): T {
        return suspendCancellableCoroutine { continuation ->
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object: Callback {
                override fun onFailure(call: Call, e: IOException) { continuation.resumeWithException(e) }
                override fun onResponse(call: Call, response: Response) {
                    val result = runCatching { response.use(read) }
                    result.fold({ continuation.resume(it) }, { continuation.resumeWithException(it) })
                }
            })
        }
    }
}
