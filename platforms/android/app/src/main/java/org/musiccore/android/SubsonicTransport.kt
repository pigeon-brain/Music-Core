package org.musiccore.android

import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import java.util.UUID
import java.util.concurrent.TimeUnit

/** Platform HTTP/auth only. Catalog, playlists and queue rules live in the shared player. */
internal object SubsonicTransport {
    val client = OkHttpClient.Builder().followRedirects(false).followSslRedirects(false)
        .connectTimeout(8,TimeUnit.SECONDS).readTimeout(15,TimeUnit.SECONDS).build()
    private var context:android.content.Context?=null
    private val certificateClients=java.util.LinkedHashMap<String,OkHttpClient>()
    fun initialize(value:android.content.Context){context=value.applicationContext}
    @Synchronized fun client(row:JSONObject):OkHttpClient {
        val alias=row.optJSONObject("transport")?.optJSONObject("certificate")?.optString("alias")?.takeIf {it.isNotBlank()} ?: return client
        certificateClients[alias]?.let {return it}
        val next=ConnectionTransport.client(client,row,checkNotNull(context));if(certificateClients.size>=4)certificateClients.remove(certificateClients.keys.first());certificateClients[alias]=next;return next
    }
    fun request(row:JSONObject,secret:String,endpoint:String,params:JSONObject=JSONObject()):Request.Builder {
        val b=Request.Builder().url(url(row,secret,endpoint,params));ConnectionTransport.headers(row,secret).forEach {(name,value)->b.header(name,value)};return b
    }
    fun server(value:String):String {
        val u=value.trim().toHttpUrl()
        require(u.isHttps && u.username.isBlank() && u.password.isBlank() && u.query==null && u.fragment==null)
        return u.toString().trimEnd('/')
    }
    fun url(row:JSONObject, secret:String, endpoint:String, params:JSONObject=JSONObject()):HttpUrl {
        require(Regex("^[A-Za-z][A-Za-z0-9]*$").matches(endpoint))
        val b=(server(row.getString("url"))+"/rest/$endpoint.view").toHttpUrl().newBuilder()
            .addQueryParameter("v","1.16.1").addQueryParameter("c","MusicCore").addQueryParameter("f","json")
        val reserved=setOf("u","p","t","s","apiKey","v","c","f")
        params.keys().forEach { key ->
            require(key !in reserved && Regex("^[A-Za-z][A-Za-z0-9_]*$").matches(key))
            val value=params.opt(key)
            if(value is JSONArray) for(i in 0 until value.length())b.addQueryParameter(key,value.get(i).toString())
            else if(value!=null && value!=JSONObject.NULL)b.addQueryParameter(key,value.toString())
        }
        if(row.optString("auth","password")=="apiKey")b.addQueryParameter("apiKey",secret)
        else if(row.optJSONObject("transport")?.optBoolean("legacy")==true) {
            val encoded=secret.toByteArray(Charsets.UTF_8).joinToString(""){"%02x".format(it)}
            b.addQueryParameter("u",row.getString("username")).addQueryParameter("p","enc:$encoded")
        }
        else {
            val salt=UUID.randomUUID().toString().replace("-","")
            val digest=MessageDigest.getInstance("MD5").digest((secret+salt).toByteArray(Charsets.UTF_8)).joinToString(""){"%02x".format(it)}
            b.addQueryParameter("u",row.getString("username")).addQueryParameter("t",digest).addQueryParameter("s",salt)
        }
        return b.build()
    }
    fun json(row:JSONObject,secret:String,endpoint:String,params:JSONObject=JSONObject()):JSONObject {
        client(row).newCall(request(row,secret,endpoint,params).build()).execute().use { response ->
            if(!response.isSuccessful)throw CoreApi.Failure(response.code,"음악 서버 요청 실패 (${response.code}).")
            val body=response.body ?: error("빈 서버 응답")
            require(body.contentLength()<=16*1024*1024) {"서버 응답이 너무 큽니다."}
            val output=java.io.ByteArrayOutputStream()
            val buffer=ByteArray(8192)
            body.byteStream().use { input -> while(output.size()<=16*1024*1024) {
                val n=input.read(buffer);if(n<0)break;output.write(buffer,0,n)
            } }
            val bytes=output.toByteArray()
            require(bytes.size<=16*1024*1024) {"서버 응답이 너무 큽니다."}
            val data=JSONObject(String(bytes,Charsets.UTF_8)).getJSONObject("subsonic-response")
            if(data.optString("status")!="ok") {
                val code=data.optJSONObject("error")?.optInt("code") ?: 0
                throw CoreApi.Failure(if(code in setOf(40,44))401 else 502,"음악 서버 요청 실패 (Subsonic $code).")
            }
            return JSONObject().put("data",data).put("total",JSONObject.NULL)
        }
    }
}
