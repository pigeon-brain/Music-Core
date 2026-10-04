package org.musiccore.android

import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.HttpUrl
import org.json.JSONArray
import org.json.JSONObject
import org.json.JSONTokener
import java.io.FilterInputStream

/** Auth and bounded HTTP for common-player providers. No catalog/queue logic lives here. */
internal object SourceTransport {
    val kinds=setOf("plex","emby","jellyfin","audiobookshelf","kodi","webdav","onedrive","gdrive","dropbox","box","pcloud")
    private val cloudOrigins=mapOf("onedrive" to "https://graph.microsoft.com", "gdrive" to "https://www.googleapis.com", "dropbox" to "https://api.dropboxapi.com", "box" to "https://api.box.com", "pcloud" to "https://api.pcloud.com")
    private val reserved=setOf("authorization","proxy-authorization","cookie","host","connection","content-length","transfer-encoding","x-plex-token","x-emby-token","x-mediabrowser-token","access_token","apikey","api_key","token","password","auth")
    private const val LIMIT=8L*1024*1024
    fun source(input:JSONObject?):JSONObject {
        val result=JSONObject()
        for(key in listOf("userId","libraryId","rootPath","region"))input?.opt(key)?.takeIf {it!=JSONObject.NULL}?.let {value->
            require(value is String && value.length<=4096 && value.none {it=='\u0000'||it=='\r'||it=='\n'}) {"소스 연결 설정을 확인하세요."}
            if(value.isNotBlank())result.put(key,value)
        }
        return result
    }
    fun server(kind:String,value:String,source:JSONObject=JSONObject()):String {
        require(kind in kinds)
        val default=if(kind=="pcloud"&&source.optString("region")=="eu")"https://eapi.pcloud.com" else cloudOrigins[kind]
        val normalized=SubsonicTransport.server(value.ifBlank {default ?: error("서버 주소를 입력하세요.")})
        if(default!=null) {
            val allowed=if(kind=="pcloud")setOf("https://api.pcloud.com","https://eapi.pcloud.com") else setOf(default)
            require(normalized in allowed) {"이 클라우드의 공식 API 주소를 사용하세요."}
        }
        return normalized
    }
    private fun base(row:JSONObject)=server(row.getString("kind"),row.getString("url"),source(row.optJSONObject("source")))
    fun request(row:JSONObject,secret:String,spec:JSONObject):Request {
        val kind=row.getString("kind");require(kind in kinds)
        if(kind !in setOf("webdav","kodi"))require(secret.length<=16384&&secret.all {it in '\u0021'..'\u007e'}) {"로그인 토큰 형식을 확인하세요."}
        val path=spec.getString("path")
        require(path.length<=8192&&path.startsWith("/")&&!path.startsWith("//")&&!path.contains('\\')&&!path.contains('#')&&!path.contains('?')&&path.none {it=='\u0000'||it=='\r'||it=='\n'}) {"잘못된 소스 요청 경로입니다."}
        require(path.split('/').none {part->val decoded=java.net.URLDecoder.decode(part,Charsets.UTF_8.name());decoded.split('/').any {it==".."||it=="."}||decoded.contains('\\')}) {"잘못된 소스 요청 경로입니다."}
        val target=(base(row)+path).toHttpUrl().newBuilder()
        val query=spec.optJSONObject("query") ?: JSONObject()
        require(query.length()<=100)
        for(key in query.keys()) {
            require(key.lowercase() !in reserved && key.length<=100 && key.none {it=='\r'||it=='\n'}) {"인증은 설치형 앱에서 처리합니다."}
            val value=query.opt(key)
            if(value is JSONArray)for(i in 0 until value.length()){require(value.length()<=100);target.addQueryParameter(key,value.get(i).toString())}
            else if(value!=null&&value!=JSONObject.NULL)target.addQueryParameter(key,value.toString())
        }
        val url=target.build();require(url.toString().length<=16384)
        val method=spec.optString("method","GET").uppercase();require(method in setOf("GET","HEAD","POST","PUT","PATCH","DELETE","PROPFIND","OPTIONS"))
        val result=Request.Builder().url(url)
        val custom=spec.optJSONObject("headers") ?: JSONObject();require(custom.length()<=20)
        for(name in custom.keys()) {
            val value=custom.getString(name)
            require(name.lowercase() !in reserved && name.lowercase() !in setOf("range","accept-encoding") && Regex("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$").matches(name) && value.length<=8192 && value.none {it=='\r'||it=='\n'||it=='\u0000'})
            result.header(name,value)
        }
        ConnectionTransport.headers(row,secret).forEach {(name,value)->result.header(name,value)}
        when(kind) {
            "plex"->result.header("X-Plex-Token",secret).header("X-Plex-Product","Music Core").header("X-Plex-Client-Identifier",row.getString("id")).header("Accept","application/json")
            "emby","jellyfin"->result.header("X-Emby-Token",secret).header("X-Emby-Authorization","MediaBrowser Client=\"Music Core\", Device=\"Android\", DeviceId=\"${row.getString("id")}\", Version=\"1\"")
            "webdav","kodi"->if(row.optString("username").isNotBlank())result.header("Authorization",okhttp3.Credentials.basic(row.getString("username"),secret,Charsets.UTF_8))
            else->result.header("Authorization","Bearer $secret")
        }
        val body=spec.opt("body")?.takeUnless {it==JSONObject.NULL}
        val text=when(body){null->null;is String->body;else->body.toString()}
        require(text==null||text.toByteArray(Charsets.UTF_8).size<=LIMIT)
        val type=if(body is String)custom.optString("Content-Type",custom.optString("content-type","application/xml; charset=utf-8")) else "application/json; charset=utf-8"
        val payload=if(method in setOf("GET","HEAD")){require(body==null);null} else (text ?: "").toRequestBody(type.toMediaType())
        if(kind=="dropbox"&&path.startsWith("/2/files/")&&path.substringAfterLast('/') in setOf("download","get_thumbnail","get_thumbnail_v2"))result.url(url.newBuilder().host("content.dropboxapi.com").build())
        return result.method(method,payload).build()
    }
    fun exchange(row:JSONObject,secret:String,spec:JSONObject):Any = SubsonicTransport.client(row).newCall(request(row,secret,spec)).execute().use {response->decode(response,spec)}
    internal fun decode(response:Response,spec:JSONObject):Any {
        if(!response.isSuccessful)throw CoreApi.Failure(response.code,"소스 요청 실패 (${response.code}).")
        val text=response.body?.let {BoundedJsonResponse.text(it,LIMIT)} ?: ""
        val format=spec.optString("response","json");require(format in setOf("json","text"))
        return if(format=="text")text else if(text.isBlank())JSONObject() else JSONTokener(text).nextValue()
    }
    /** Native login consumes passwords and publishes only identity/library IDs. */
    fun probe(row:JSONObject,secret:String,login:Boolean):String = probeWithExchange(row,secret,login) {nativeSecret,spec->exchange(row,nativeSecret,spec)}
    internal fun probeWithExchange(row:JSONObject,secret:String,login:Boolean,lookup:(String,JSONObject)->Any):String {
        val kind=row.getString("kind");val source=source(row.optJSONObject("source"));row.put("source",source)
        if(login&&kind in setOf("jellyfin","emby","audiobookshelf")) {
            val spec=if(kind=="audiobookshelf")JSONObject().put("path","/login").put("method","POST").put("body",JSONObject().put("username",row.getString("username")).put("password",secret))
                else JSONObject().put("path","/Users/AuthenticateByName").put("method","POST").put("body",JSONObject().put("Username",row.getString("username")).put("Pw",secret))
            val response=lookup("",spec) as? JSONObject ?: error("로그인 응답을 확인하세요.")
            return loginResult(kind,source,response).also {row.put("auth","token")}
        }
        val spec=when(kind) {
            "plex"->JSONObject().put("path","/library/sections")
            "jellyfin","emby"->JSONObject().put("path","/Users/Me")
            "audiobookshelf"->JSONObject().put("path","/api/me")
            "kodi"->JSONObject().put("path","/jsonrpc").put("method","POST").put("body",JSONObject().put("jsonrpc","2.0").put("id",1).put("method","JSONRPC.Ping"))
            "webdav"->JSONObject().put("path",source.optString("rootPath","/")).put("method","PROPFIND").put("headers",JSONObject().put("Depth","0")).put("response","text")
            "onedrive"->JSONObject().put("path","/v1.0/me/drive")
            "gdrive"->JSONObject().put("path","/drive/v3/about").put("query",JSONObject().put("fields","user"))
            "dropbox"->JSONObject().put("path","/2/users/get_current_account").put("method","POST")
            "box"->JSONObject().put("path","/2.0/users/me")
            "pcloud"->JSONObject().put("path","/userinfo")
            else->error("지원하지 않는 소스입니다.")
        }
        val data=lookup(secret,spec)
        if(kind=="plex")require((data as? JSONObject)?.optJSONObject("MediaContainer")!=null) {"Plex 미디어 서버 응답을 확인하세요."}
        if(kind=="webdav")require(data is String&&data.contains("multistatus",ignoreCase=true)) {"WebDAV 서버 응답을 확인하세요."}
        if(kind in setOf("jellyfin","emby")){val id=(data as? JSONObject)?.optString("Id");require(!id.isNullOrBlank()){ "로그인 계정 응답을 확인하세요." };source.put("userId",id)}
        if(kind=="audiobookshelf"){val id=(data as? JSONObject)?.optString("id");require(!id.isNullOrBlank()){ "로그인 계정 응답을 확인하세요." };source.put("userId",id)}
        if(kind=="kodi")require((data as? JSONObject)?.optString("result")=="pong") {"Kodi JSON-RPC 응답을 확인하세요."}
        if(kind=="pcloud")require((data as? JSONObject)?.optInt("result",-1)==0) {"pCloud 로그인 정보를 확인하세요."}
        return secret
    }
    internal fun loginResult(kind:String,source:JSONObject,response:JSONObject):String {
        val absUser=if(kind=="audiobookshelf")response.optJSONObject("user")?:response else null
        val token=if(kind=="audiobookshelf")sequenceOf(absUser?.optString("accessToken"),absUser?.optString("token"),response.optString("accessToken"),response.optString("token")).firstOrNull { !it.isNullOrBlank() } else response.optString("AccessToken")
        val id=if(kind=="audiobookshelf")absUser?.optString("id") else response.optJSONObject("User")?.optString("Id")
        require(!token.isNullOrBlank()&&token.length<=16384&&!id.isNullOrBlank()) {"서버 로그인 응답에 토큰·계정 정보가 없습니다."}
        source.put("userId",id)
        if(kind=="audiobookshelf")response.optString("userDefaultLibraryId").takeIf {it.isNotBlank()&&source.optString("libraryId").isBlank()}?.let {source.put("libraryId",it)}
        return token
    }
    internal fun redirectAllowed(kind:String,base:HttpUrl,target:HttpUrl):Boolean {
        if(!target.isHttps||target.username.isNotBlank()||target.password.isNotBlank())return false
        if(target.host==base.host&&target.port==base.port)return true
        val host=target.host
        fun suffix(value:String)=host==value||host.endsWith(".$value")
        return when(kind){
            "onedrive"->suffix("sharepoint.com")||suffix("1drv.com")||suffix("onedrive.com")||suffix("files.1drv.com")||suffix("storage.live.com")
            "gdrive"->suffix("googleusercontent.com")||host=="www.googleapis.com"
            "box"->suffix("boxcloud.com")||suffix("box.com")
            "dropbox"->suffix("dropboxusercontent.com")||host=="content.dropboxapi.com"
            "pcloud"->suffix("pcloud.com")
            else->false
        }
    }
    internal fun redirectedRequest(kind:String,original:Request,location:String):Request {
        val url=original.url.resolve(location) ?: error("잘못된 미디어 이동 주소입니다.")
        require(redirectAllowed(kind,original.url,url)) {"허용되지 않은 미디어 이동 주소입니다."}
        if(url.host==original.url.host&&url.port==original.url.port)return original.newBuilder().url(url).get().build()
        // Signed CDN links need no server/account credentials. Carry only media Range/cache policy.
        return Request.Builder().url(url).get().apply {for(name in listOf("Range","Cache-Control","Pragma"))original.header(name)?.let {header(name,it)}}.build()
    }
    fun mediaRequest(row:JSONObject,secret:String,spec:JSONObject,lookup:(JSONObject)->Any={exchange(row,secret,it)}):Request {
        val kind=row.getString("kind");val resolve=spec.optString("resolve")
        if(resolve.isBlank())return request(row,secret,spec)
        require(resolve==kind&&kind in setOf("pcloud","plex","kodi","audiobookshelf")) {"미디어 소스 종류가 다릅니다."}
        if(kind=="audiobookshelf") {
            val id=spec.getString("id");val item=id.substringBefore("::");val track=id.substringAfter("::","")
            require(item.isNotBlank()&&track.isNotBlank()&&id.length<=4096)
            val data=lookup(JSONObject().put("path","/api/items/"+java.net.URLEncoder.encode(item,Charsets.UTF_8.name()).replace("+","%20")).put("query",JSONObject().put("expanded",1))) as JSONObject
            val tracks=data.getJSONObject("media").getJSONArray("tracks")
            val selected=(0 until tracks.length()).map {tracks.getJSONObject(it)}.firstOrNull {it.optJSONObject("metadata")?.opt("ino")?.toString()==track||it.opt("index")?.toString()==track} ?: error("오디오북 원본 트랙을 찾지 못했습니다.")
            val content=selected.getString("contentUrl")
            val path=if(content.startsWith("https://"))content.toHttpUrl().let {url->val host=base(row).toHttpUrl();require(url.host==host.host&&url.port==host.port&&url.query==null);url.encodedPath.removePrefix(host.encodedPath.trimEnd('/'))} else content
            return request(row,secret,JSONObject().put("path",path))
        }
        if(kind=="pcloud") {
            val data=lookup(JSONObject().put("path","/getfilelink").put("query",JSONObject().put("fileid",spec.getString("id")))) as JSONObject
            if(data.optInt("result",-1)!=0)throw CoreApi.Failure(if(data.optInt("result") in setOf(1000,2000))401 else 502,"pCloud 원본 링크를 불러오지 못했습니다.")
            val host=data.getJSONArray("hosts").getString(0);require(host.endsWith(".pcloud.com")&&!host.contains('/')&&!host.contains(':'))
            val path=data.getString("path");require(path.startsWith("/")&&!path.startsWith("//"))
            val url=("https://$host$path").toHttpUrl();require(redirectAllowed(kind,base(row).toHttpUrl(),url))
            return Request.Builder().url(url).get().build()
        }
        if(kind=="plex") {
            val id=spec.getString("id");require(id.length<=512)
            val data=lookup(JSONObject().put("path","/library/metadata/"+java.net.URLEncoder.encode(id,Charsets.UTF_8.name()).replace("+","%20"))) as JSONObject
            val part=data.getJSONObject("MediaContainer").getJSONArray("Metadata").getJSONObject(0).getJSONArray("Media").getJSONObject(0).getJSONArray("Part").getJSONObject(0)
            return request(row,secret,JSONObject().put("path",part.getString("key")))
        }
        val id=spec.getString("id");require(id.length<=4096)
        var file=id
        if(Regex("^[0-9]+$").matches(id)) {
            val details=lookup(JSONObject().put("path","/jsonrpc").put("method","POST").put("body",JSONObject().put("jsonrpc","2.0").put("id",1).put("method","AudioLibrary.GetSongDetails").put("params",JSONObject().put("songid",id.toInt()).put("properties",JSONArray().put("file"))))) as JSONObject
            file=details.getJSONObject("result").getJSONObject("songdetails").getString("file")
        }
        val prepare=lookup(JSONObject().put("path","/jsonrpc").put("method","POST").put("body",JSONObject().put("jsonrpc","2.0").put("id",1).put("method","Files.PrepareDownload").put("params",JSONObject().put("path",file)))) as JSONObject
        val result=prepare.getJSONObject("result");require(result.optString("protocol")=="http") {"Kodi가 HTTP 원본 링크를 제공하지 않았습니다."}
        val path=result.getJSONObject("details").getString("path").trimStart('/')
        return request(row,secret,JSONObject().put("path","/$path"))
    }
    /** Returns the owned response; closing its stream closes/cancels the native call. */
    fun openMedia(row:JSONObject,secret:String,spec:JSONObject,range:String?=null,original:Boolean=false):Response {
        var request=mediaRequest(row,secret,spec).newBuilder().apply {
            range?.let {require(Regex("^bytes=[0-9]*-[0-9]*$").matches(it));header("Range",it)}
            if(original)header("Cache-Control","no-store").header("Pragma","no-cache")
        }.build()
        for(hops in 0..4) {
            val response=SubsonicTransport.client(row).newCall(request).execute()
            if(response.code !in setOf(301,302,303,307,308))return response
            val location=response.header("Location");response.close();require(hops<4&&!location.isNullOrBlank()) {"미디어 주소 이동을 완료하지 못했습니다."}
            request=redirectedRequest(row.getString("kind"),request,location)
        }
        error("미디어 주소 이동을 완료하지 못했습니다.")
    }
    fun stream(response:Response)=object:FilterInputStream(checkNotNull(response.body).byteStream()) {
        override fun close(){try{super.close()}finally{response.close()}}
    }
}
