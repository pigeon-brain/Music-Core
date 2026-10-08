package org.musiccore.android

import kotlinx.coroutines.suspendCancellableCoroutine
import okhttp3.*
import okhttp3.MediaType.Companion.toMediaType
import okio.BufferedSink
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
    private val preview = client.newBuilder().readTimeout(45, TimeUnit.SECONDS).callTimeout(45, TimeUnit.SECONDS).build()

    private val imports = client.newBuilder().writeTimeout(120, TimeUnit.SECONDS).readTimeout(120, TimeUnit.SECONDS).callTimeout(120, TimeUnit.SECONDS).build()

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
            else if(path.startsWith("/offline/assets/") && path.endsWith("/prepare")) offlinePrepare
            else when (path) { "/offline/manifest" -> manifest; "/discovery/preview" -> preview; else -> client }
        val call = http.newCall(request)
        return suspendCancellableCoroutine { continuation ->
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object: Callback {
                override fun onFailure(call: Call, e: IOException) { continuation.resumeWithException(e) }
                override fun onResponse(call: Call, response: Response) {
                    val result = runCatching { response.use {
                        val text=if(path=="/player-updates"&&it.body!=null) {
                            val output=java.io.ByteArrayOutputStream()
                            it.body!!.byteStream().use {stream->val buffer=ByteArray(4096)
                                while(true){val count=stream.read(buffer);if(count<0)break
                                    if(output.size()+count>16384)throw IOException("업데이트 정보가 너무 큽니다.")
                                    output.write(buffer,0,count)
                                }
                            };output.toString("UTF-8")
                        } else it.body?.string() ?: "{}"
                        it.code to text
                    } }
                    result.fold({ continuation.resume(it) }, { continuation.resumeWithException(it) })
                }
            })
        }
    }
}
