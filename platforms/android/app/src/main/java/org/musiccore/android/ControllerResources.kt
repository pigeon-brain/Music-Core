package org.musiccore.android

import android.content.Context
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import java.io.ByteArrayInputStream
import java.io.FilterInputStream
import java.net.HttpURLConnection
import java.net.URI
import org.json.JSONObject

internal fun coverArtParams(id:String,size:String?):JSONObject = JSONObject().put("id",id).also {params->
    // OpenSubsonic returns the source image when size is omitted.
    if(size!="0")params.put("size",size ?: "384")
}

/** Package the exact common Controller build so navigation is available without a server. */
class ControllerResources(private val context: Context, private val api: CoreApi) {
    private val profiles=ConnectionProfiles(context,api)
    fun intercept(request: WebResourceRequest): WebResourceResponse? {
        val uri = request.url
        val setup="${uri.scheme}://${uri.authority}"==ConnectionProfiles.SETUP
        val player="${uri.scheme}://${uri.authority}"==ConnectionProfiles.PLAYER
        if (request.method != "GET" || (!setup && !player && "${uri.scheme}://${uri.authority}" != api.base)) return null
        if(setup && uri.path!="/" && !uri.path.orEmpty().startsWith("/assets/"))return empty(404)
        val path = uri.path ?: return null
        if(player && profiles.source() && path=="/source-media") {
            return try {
                val encoded=uri.getQueryParameter("spec") ?: return empty(400)
                require(encoded.length<=32768);val spec=JSONObject(encoded)
                val original=uri.getQueryParameter("size")=="0"
                val range=request.requestHeaders.entries.firstOrNull {it.key.equals("Range",true)}?.value
                val response=SourceTransport.openMedia(profiles.transportRow(),profiles.credential(),spec,range,original)
                if(response.code !in setOf(200,206)){val status=response.code;response.close();empty(if(status in 400..599)status else 502)}
                else {
                    val body=response.body ?: run {response.close();return empty(502)}
                    WebResourceResponse(body.contentType()?.toString()?.substringBefore(';') ?: "application/octet-stream",null,response.code,"OK",
                        response.headers.toMap().filterKeys {it.lowercase() in setOf("content-length","content-range","accept-ranges")}+
                            mapOf("Cache-Control" to "no-store","X-Content-Type-Options" to "nosniff"),SourceTransport.stream(response))
                }
            }catch(e:CoreApi.Failure){empty(e.status)}catch(_:Exception){empty(503)}
        }
        if(player && profiles.subsonic() && (path=="/subsonic-stream" || Regex("^/api/assets/[^/]+/artwork$").matches(path))) {
            return try {
                val row=profiles.transportRow()
                val cover=path.endsWith("/artwork")
                val params=if(cover)coverArtParams(uri.pathSegments[2],uri.getQueryParameter("size")) else JSONObject()
                val original=cover && uri.getQueryParameter("size")=="0"
                if(!cover)for(key in listOf("id","maxBitRate","format","timeOffset"))uri.getQueryParameter(key)?.let {params.put(key,it)}
                val endpoint=if(cover)"getCoverArt" else if(uri.getQueryParameter("download")=="1")"download" else "stream"
                val cached=if(!cover)DirectMediaFiles(context,profiles).file(params.optString("id")) else null
                if(cached?.isFile==true && !params.has("maxBitRate"))return WebResourceResponse("application/octet-stream",null,200,"OK",emptyMap(),cached.inputStream())
                val query=SubsonicTransport.request(row,profiles.credential(),endpoint,params)
                if(original)query.header("Cache-Control","no-store").header("Pragma","no-cache")
                request.requestHeaders.entries.firstOrNull {it.key.equals("Range",true)}?.value?.takeIf {Regex("^bytes=[0-9]*-[0-9]*$").matches(it)}?.let {query.header("Range",it)}
                val response=SubsonicTransport.client(row).newCall(query.build()).execute()
                if(response.code !in setOf(200,206)) {val status=response.code;response.close();empty(if(status in 400..599)status else 502)}
                else {
                    val body=response.body ?: run {response.close();return empty(502)}
                    val stream=object:FilterInputStream(body.byteStream()) {override fun close(){try{super.close()}finally{response.close()}}}
                    WebResourceResponse(body.contentType()?.toString()?.substringBefore(';') ?: "application/octet-stream",null,response.code,"OK",
                        response.headers.toMap().filterKeys {it.lowercase() in setOf("content-length","content-range","accept-ranges")}+
                            if(original)mapOf("Cache-Control" to "no-store","X-Content-Type-Options" to "nosniff") else emptyMap(),stream)
                }
            }catch(_:Exception){empty(503)}
        }
        if(path.startsWith("/_offline/")) {
            val match=Regex("^/_offline/([a-f0-9]{32})/([a-f0-9-]{36})/([a-f0-9]{64})/artwork$").matchEntire(path) ?: return empty(404)
            // Offline extras contain a thumbnail, never an original to enlarge.
            if(uri.getQueryParameter("size")=="0")return empty(404)
            return try {
                OfflineStore(context,api).use {store->
                    if(store.scope!=match.groupValues[1]) return empty(404)
                    val state=store.extras.state(match.groupValues[2],match.groupValues[3]).getJSONObject("artwork")
                    val data=store.extras.bytes(match.groupValues[2],match.groupValues[3],"artwork") ?: return empty(404)
                    if(state.getString("status")!="ready") return empty(404)
                    // The cache accepts raster image MIME types only; browser sniffing stays disabled.
                    val mime=when {data.take(3)==listOf(255.toByte(),216.toByte(),255.toByte())->"image/jpeg";data.size>8 && data[0]==137.toByte()->"image/png";else->"image/webp"}
                    WebResourceResponse(mime,null,200,"OK",mapOf("Cache-Control" to "no-store","X-Content-Type-Options" to "nosniff"),ByteArrayInputStream(data))
                }
            } catch(_:Exception) {empty(404)}
        }
        if (path == "/" || Regex("^/assets/[A-Za-z0-9._-]+\\.(js|css|svg|png|jpg|jpeg|webp)$").matches(path)) {
            val asset = "controller/" + if (path == "/") (if(setup) "connect.html" else "index.html") else path.removePrefix("/")
            val mime = when {path.endsWith(".js")->"text/javascript"; path.endsWith(".css")->"text/css"; path.endsWith(".svg")->"image/svg+xml"; path.endsWith(".png")->"image/png"; path.endsWith(".jpg")||path.endsWith(".jpeg")->"image/jpeg"; path.endsWith(".webp")->"image/webp"; else->"text/html"}
            return try {
                WebResourceResponse(mime, if(mime.startsWith("image/")) null else "UTF-8", 200, "OK", mapOf("Cache-Control" to "no-store", "X-Content-Type-Options" to "nosniff", "Content-Security-Policy" to
                    "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; connect-src 'self'; media-src 'self' blob:; frame-src 'none'; object-src 'none'; base-uri 'none'"), context.assets.open(asset))
            } catch (_: Exception) { empty(404) }
        }
        if (Regex("^/api/assets/[a-f0-9-]{36}/artwork$").matches(path)) {
            val connection = URI(api.base + path + (uri.encodedQuery?.let { "?" + it } ?: "")).toURL().openConnection() as HttpURLConnection
            return try {
                connection.instanceFollowRedirects=false; connection.connectTimeout=8000; connection.readTimeout=8000
                if(uri.getQueryParameter("size")=="0") {connection.useCaches=false;connection.setRequestProperty("Cache-Control","no-store")}
                val authorization = request.requestHeaders.entries.firstOrNull { it.key.equals("Authorization",true) }?.value
                if (authorization != null) connection.setRequestProperty("Authorization", authorization)
                else if (CoreApi.token.isNotBlank()) connection.setRequestProperty("Authorization", "Bearer ${CoreApi.token}")
                val status = connection.responseCode
                if (status != 200) { connection.disconnect(); empty(if (status in 400..599) status else 204) }
                else {
                    val stream = object: FilterInputStream(connection.inputStream) { override fun close() { try {super.close()} finally {connection.disconnect()} } }
                    WebResourceResponse(connection.contentType?.substringBefore(';') ?: "image/jpeg", null, 200, "OK", mapOf("Cache-Control" to "no-store"), stream)
                }
            } catch (_: Exception) { connection.disconnect(); empty(503) }
        }
        return if(player)empty(404) else null
    }
    private fun empty(status: Int) = WebResourceResponse("text/plain","UTF-8",status,"Unavailable",emptyMap(),ByteArrayInputStream(byteArrayOf()))
}
