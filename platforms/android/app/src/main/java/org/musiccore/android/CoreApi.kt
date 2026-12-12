package org.musiccore.android

import android.content.Context
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.CancellationException
import org.json.JSONObject
import org.json.JSONArray
import java.net.URI
import java.util.UUID

open class CoreApi(private val context: Context, private val http: CoreHttp = CoreHttp.shared) {
    companion object {
        @Volatile var token = "" // Session-only; never log or write credentials to the APK.
        fun origin(value: String): String {
            val uri = URI(value.trim())
            require(uri.scheme == "https" && !uri.host.isNullOrBlank() && uri.userInfo == null && uri.query == null && uri.fragment == null)
            require(uri.path.isNullOrEmpty() || uri.path == "/")
            return "https://${uri.host}${if (uri.port != -1 && uri.port != 443) ":${uri.port}" else ""}"
        }
    }
    private val settings = context.getSharedPreferences("connection", Context.MODE_PRIVATE)
    @Volatile private var epoch=settings.getLong("epoch",0)
    val base: String get() = settings.getString("origin", BuildConfig.DEFAULT_CORE_URL)?.takeIf { it.isNotBlank() }?.let(::origin) ?: ""
    val clientId: String get() = settings.getString("client_id", null) ?: UUID.randomUUID().toString().also { settings.edit().putString("client_id", it).commit() }
    var sessionId: String
        get() = settings.getString("session_id", "") ?: ""
        set(value) { settings.edit().putString("session_id", value).apply() }
    var userId: String
        get() = settings.getString("user_id", "") ?: ""
        set(value) { require(Regex("^[A-Za-z0-9_-]{1,100}$").matches(value)); settings.edit().putString("user_id",value).commit() }
    var resumeScope:String
        get()=settings.getString("resume_scope","") ?: ""
        set(value) {check(settings.edit().putString("resume_scope",value).commit()) {"재개 설정을 저장하지 못했습니다."}}
    fun configure(value: String, resetIdentity:Boolean=false) {
        val target=origin(value)
        val next=settings.getLong("epoch",0)+1
        val edit=settings.edit().putString("origin",target).putLong("epoch",next)
        if(target!=base || resetIdentity) edit.remove("user_id").remove("session_id").remove("resume_scope")
        check(edit.commit()) {"연결 설정 저장 실패"}
        epoch=next
    }

    class Failure(val status: Int, message: String): Exception(message)
    internal suspend fun playbackEvents(origin: String, credential: String, changed: (JSONObject) -> Unit) {
        require(base == origin && token == credential && settings.getLong("epoch",0) == epoch)
        http.playbackEvents(origin, credential, changed)
    }
    open suspend fun request(path: String, method: String = "GET", body: JSONObject? = null, expectedOrigin:String?=null): JSONObject {
        val value = exchange(path, method, body,expectedOrigin)
        return if (value is JSONObject) value else JSONObject().put("items", value)
    }
    suspend fun exchange(path: String, method: String = "GET", body: JSONObject? = null, expectedOrigin:String?=null): Any {
        val expectedEpoch=epoch
        if(settings.getLong("epoch",0)!=expectedEpoch)throw CancellationException("Core 연결 설정이 변경됐습니다.")
        val target=base
        val credential=token
        return withContext(Dispatchers.IO) {
            ensureActive()
            if (settings.getLong("epoch",0)!=expectedEpoch || base != target || token != credential) throw CancellationException("Core 연결 설정이 변경됐습니다.")
            require(expectedOrigin==null || expectedOrigin==target) {"Core 주소가 변경됐습니다."}
            require(path.startsWith("/") && !path.startsWith("//") && target.isNotBlank())
            require(method in setOf("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"))
            val (status, text) = http.exchange(target + "/api" + path, path, method, body?.toString(), credential)
            ensureActive()
            if (settings.getLong("epoch",0)!=expectedEpoch || base != target || token != credential) throw CancellationException("Core 연결 설정이 변경됐습니다.")
            if (status !in 200..299) throw Failure(status, runCatching { JSONObject(text).optString("detail", "Core 요청 실패 ($status)") }.getOrDefault("Core 요청 실패 ($status)"))
            if (text.isBlank()) JSONObject() else if (text.trimStart().startsWith("[")) JSONArray(text) else JSONObject(text).also { if (path == "/status" && it.has("user_id")) userId = it.getString("user_id") }
        }
    }
}
