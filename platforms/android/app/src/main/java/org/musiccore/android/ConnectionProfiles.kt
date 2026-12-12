package org.musiccore.android

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import org.json.JSONArray
import org.json.JSONObject
import java.security.KeyStore
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Connection persistence is platform plumbing; its screen is the common Controller. */
internal class ConnectionProfiles(private val appContext:Context, private val api:CoreApi,
    private val sourceProbe:(JSONObject,String,Boolean)->String=SourceTransport::probe) {
    private val prefs=appContext.getSharedPreferences("core_profiles",Context.MODE_PRIVATE)
    companion object {
        const val SETUP="https://app.musiccore.invalid"
        const val PLAYER="https://player.musiccore.invalid"
        private const val KEY="music-core-connections"
        private val sessionTokens=java.util.concurrent.ConcurrentHashMap<String,String>()
    }
    private fun items()=JSONArray(prefs.getString("items","[]"))
    private fun save(items:JSONArray,active:String?=null) {
        val edit=prefs.edit().putString("items",items.toString())
        if(active!=null)edit.putString("active",active)
        check(edit.commit()) {"접속 설정을 저장하지 못했습니다."}
    }
    init {
        SubsonicTransport.initialize(appContext)
        if(items().length()==0 && api.base.isNotBlank()) {
            val id=UUID.randomUUID().toString()
            save(JSONArray().put(JSONObject().put("id",id).put("name","Music Core 서버").put("url",api.base).put("kind","core")),id)
        }
    }
    private fun key():SecretKey {
        val store=KeyStore.getInstance("AndroidKeyStore").apply {load(null)}
        return (store.getKey(KEY,null) as? SecretKey) ?: KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES,"AndroidKeyStore").apply {
            init(KeyGenParameterSpec.Builder(KEY,KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build())
        }.generateKey()
    }
    fun current()=prefs.getString("active","") ?: ""
    internal fun updateConnection():Pair<String,String> {
        val rows=items();var selected:JSONObject?=null
        for(i in 0 until rows.length()) {val row=rows.getJSONObject(i);if(row.optString("kind")=="core") {if(selected==null||row.getString("id")==current())selected=row}}
        val row=selected ?: error("업데이트 정보를 제공하는 저장된 Music Core 연결이 없습니다.")
        val target=CoreApi.origin(row.getString("url"))
        require(java.net.URI(target).scheme=="https") {"업데이트에는 HTTPS 서버 연결이 필요합니다."}
        return target to credential(row.getString("id"))
    }
    suspend fun playerUpdates():JSONObject {
        val (target,token)=updateConnection()
        return CoreHttp.shared.playerUpdateFeed(target,token)
    }
    fun context():JSONObject? = current().takeIf {it.isNotBlank()}?.let {id->
        JSONObject(item(id).toString()).apply {remove("secret");remove("iv");remove("transportSecret");remove("transportIv")}
    }
    fun direct()=context()?.optString("kind")?.let {it=="subsonic"||it in SourceTransport.kinds}==true
    fun subsonic()=context()?.optString("kind")=="subsonic"
    fun source()=context()?.optString("kind") in SourceTransport.kinds
    fun item(id:String):JSONObject {val all=items();for(i in 0 until all.length())if(all.getJSONObject(i).getString("id")==id)return all.getJSONObject(i);error("저장된 연결을 찾을 수 없습니다.")}
    fun list():JSONObject {
        val all=items();val public=JSONArray()
        for(i in 0 until all.length()) {val row=JSONObject(all.getJSONObject(i).toString());row.remove("secret");row.remove("iv");row.remove("transportSecret");row.remove("transportIv");public.put(row)}
        return JSONObject().put("items",public).put("activeId",current()).put("localSupported",false)
    }
    fun credential(id:String=current()):String {
        if(id.isBlank())return ""
        sessionTokens[id]?.let {return it}
        val row=item(id);if(!row.has("secret"))return ""
        return try {val cipher=Cipher.getInstance("AES/GCM/NoPadding");cipher.init(Cipher.DECRYPT_MODE,key(),GCMParameterSpec(128,Base64.decode(row.getString("iv"),Base64.NO_WRAP)))
            String(cipher.doFinal(Base64.decode(row.getString("secret"),Base64.NO_WRAP)),Charsets.UTF_8)
        } catch(_:Exception) {error("저장된 로그인 정보를 읽지 못했습니다. 서버를 다시 추가해 주세요.")}
    }
    private fun decrypt(row:JSONObject,field:String,iv:String):String {
        val cipher=Cipher.getInstance("AES/GCM/NoPadding");cipher.init(Cipher.DECRYPT_MODE,key(),GCMParameterSpec(128,Base64.decode(row.getString(iv),Base64.NO_WRAP)))
        return String(cipher.doFinal(Base64.decode(row.getString(field),Base64.NO_WRAP)),Charsets.UTF_8)
    }
    private fun encrypt(row:JSONObject,field:String,iv:String,value:String) {
        val cipher=Cipher.getInstance("AES/GCM/NoPadding");cipher.init(Cipher.ENCRYPT_MODE,key())
        row.put(field,Base64.encodeToString(cipher.doFinal(value.toByteArray(Charsets.UTF_8)),Base64.NO_WRAP)).put(iv,Base64.encodeToString(cipher.iv,Base64.NO_WRAP))
    }
    fun transport(id:String=current()):JSONObject {
        val row=item(id);sessionTokens["transport:$id"]?.let {return JSONObject(it)}
        return if(row.has("transportSecret"))JSONObject(decrypt(row,"transportSecret","transportIv")) else JSONObject()
    }
    fun transportRow(id:String=current())=JSONObject(item(id).toString()).put("transport",transport(id))
    fun configuration(id:String):JSONObject {
        val row=item(id);val config=transport(id);config.optJSONObject("basic")?.put("password","")
        config.optJSONArray("headers")?.let {headers->for(i in 0 until headers.length())headers.getJSONObject(i).put("value","")}
        config.optJSONObject("certificate")?.remove("alias")
        return JSONObject().put("id",id).put("name",row.getString("name")).put("url",row.getString("url")).put("kind",row.getString("kind")).put("username",row.optString("username")).put("auth",row.optString("auth","password")).put("remember",row.has("secret")||row.has("transportSecret")).put("advanced",config).put("source",SourceTransport.source(row.optJSONObject("source")))
    }
    private fun sameScope(previous:JSONObject,row:JSONObject,old:JSONObject,config:JSONObject,token:String):Boolean {
        val kind=row.getString("kind")
        if(previous.optString("kind")!=kind||previous.optString("url")!=row.getString("url"))return false
        if(kind=="core")return true
        val username=row.optString("username");val auth=row.optString("auth")
        if(previous.optString("username")!=username||previous.optString("auth","password")!=auth)return false
        val oldSource=previous.optJSONObject("source");val source=row.optJSONObject("source")
        if(listOf("libraryId","rootPath","region").any {oldSource?.optString(it).orEmpty()!=source?.optString(it).orEmpty()})return false
        fun headers(value:JSONObject):Map<String,String> {
            val rows=value.optJSONArray("headers")?:return emptyMap()
            return (0 until rows.length()).associate {val header=rows.getJSONObject(it);header.getString("name") to header.getString("value")}
        }
        fun basicUser(value:JSONObject)=value.optJSONObject("basic")?.takeIf {it.optBoolean("enabled")}?.let {
            if(it.optBoolean("sameCredentials",true))username else it.optString("username")
        }
        if(headers(old)!=headers(config)||basicUser(old)!=basicUser(config)||
            old.optJSONObject("certificate")?.optString("alias")!=config.optJSONObject("certificate")?.optString("alias"))return false
        val owner=oldSource?.optString("userId").orEmpty();val verifiedOwner=source?.optString("userId").orEmpty()
        if(owner.isNotEmpty()&&verifiedOwner.isNotEmpty()){
            if(owner!=verifiedOwner)return false
            if(kind in setOf("jellyfin","emby","audiobookshelf"))return true
        }
        // Opaque replacement credentials cannot prove that the previous account owns the new login.
        return (auth=="password"&&username.isNotEmpty())||runCatching {credential(previous.getString("id"))==token}.getOrDefault(false)
    }
    suspend fun add(body:JSONObject):JSONObject {
        val kind=body.optString("kind","core");require(kind=="core"||kind=="subsonic"||kind in SourceTransport.kinds) {"지원하지 않는 연결 종류입니다."}
        val direct=kind!="core"
        val suppliedSource=SourceTransport.source(body.optJSONObject("source"))
        val url=when(kind){"subsonic"->SubsonicTransport.server(body.getString("url"));"core"->CoreApi.origin(body.getString("url"));else->SourceTransport.server(kind,body.optString("url"),suppliedSource)}
        val name=body.getString("name").trim();val username=body.optString("username").trim();val auth=body.optString("auth","password")
        val all=items();var previous:JSONObject?=null
        if(body.optString("id").isNotBlank())previous=item(body.getString("id")) else if(kind !in SourceTransport.kinds)for(i in 0 until all.length()) {
            val r=all.getJSONObject(i);if(r.getString("url")==url&&r.optString("kind")==kind)if(!direct||r.optString("username")==username)previous=r
        }
        var token=if(direct)body.optString("token") else body.optString("token").trim()
        val reused=previous!=null&&token.isEmpty()
        if(reused) {
            require(previous!!.getString("url")==url&&previous.optString("username")==username&&previous.optString("kind")==kind) {"서버·계정을 변경할 때 로그인 정보를 입력하세요."}
            val oldUser=previous.optJSONObject("source")?.optString("userId").orEmpty();val nextUser=suppliedSource.optString("userId")
            require(nextUser.isBlank()||oldUser.isBlank()||nextUser==oldUser) {"계정을 변경할 때 로그인 정보를 입력하세요."}
            token=credential(previous.getString("id"))
        }
        require(name.isNotBlank()&&name.length<=100&&token.length<=16384) {"이름과 접속 토큰을 확인하세요."}
        val sameEndpoint=previous!=null&&previous.getString("url")==url&&previous.optString("kind")==kind
        val previousId=previous?.getString("id")
        val newId=UUID.randomUUID().toString()
        val old=if(sameEndpoint&&previousId!=null)transport(previousId) else JSONObject()
        val supplied=body.optJSONObject("advanced") ?: old
        if(supplied.optJSONObject("certificate")?.optString("alias")=="")
            supplied.put("certificate",old.optJSONObject("certificate") ?: error("이 서버에 사용할 인증서를 다시 선택하세요."))
        val config=ConnectionTransport.options(supplied)
        val oldHeaders=old.optJSONArray("headers")
        if(oldHeaders!=null) {
            val saved=(0 until oldHeaders.length()).associate {val header=oldHeaders.getJSONObject(it);header.getString("name") to header.getString("value")}
            val headers=config.getJSONArray("headers")
            for(i in 0 until headers.length()) {
                val header=headers.getJSONObject(i)
                if(header.optString("value").isEmpty())saved[header.getString("name")]?.let {header.put("value",it)}
            }
        }
        config.optJSONObject("basic")?.let {b->if(b.optBoolean("enabled")&&!b.optBoolean("sameCredentials",true)&&b.optString("password").isBlank()&&old.optJSONObject("basic")?.optString("username")==b.optString("username"))b.put("password",old.getJSONObject("basic").optString("password"))}
        require(!config.optBoolean("legacy")||auth=="password") {"레거시 인증은 사용자 이름·비밀번호 방식에서 사용하세요."}
        val row=JSONObject().put("id",if(sameEndpoint)previousId else newId).put("name",name).put("url",url).put("kind",kind).put("username",username).put("auth",if(reused&&kind in SourceTransport.kinds)previous!!.optString("auth",auth) else auth)
        if(kind=="subsonic"){require(token.isNotBlank()&&auth in setOf("password","apiKey")&&(auth=="apiKey"||username.isNotBlank()));SubsonicTransport.json(JSONObject(row.toString()).put("transport",config),token,"ping")}
        else if(kind in SourceTransport.kinds){
            val source=if(body.has("source"))suppliedSource else SourceTransport.source(previous?.optJSONObject("source"));row.put("source",source)
            require(!config.optBoolean("legacy")) {"이 소스는 OpenSubsonic 레거시 인증을 사용하지 않습니다."}
            require(auth in setOf("password","apiKey","token")&&(token.isNotBlank()||kind in setOf("webdav","kodi"))) {"소스 로그인 정보를 입력하세요."}
            require(auth!="password"||kind in setOf("emby","jellyfin","audiobookshelf","webdav","kodi")) {"이 소스에는 API 또는 OAuth 토큰을 입력하세요."}
            val privateRow=JSONObject(row.toString()).put("transport",config)
            token=sourceProbe(privateRow,token,!reused&&auth=="password")
            row.put("source",SourceTransport.source(privateRow.optJSONObject("source"))).put("auth",privateRow.optString("auth",auth))
        }
        else {
            require(!config.optBoolean("legacy"));require(!config.optJSONObject("basic")!!.optBoolean("enabled")&&!config.has("certificate")&&config.getJSONArray("headers").length()==0) {"Android Core 연결의 고급 인증은 아직 지원하지 않습니다. OpenSubsonic 직접 연결을 선택하세요."}
            val (status,text)=CoreHttp.shared.exchange(url+"/api/status","/status","GET",null,token)
            require(status in 200..299&&text.length<=65536) {"Core 연결 실패 ($status)."}
            val response=JSONObject(text);require(response.opt("user_id") is String&&response.opt("file_count") is Number) {"Music Core 서버 주소인지 확인하세요."}
        }
        val id=if(previous!=null&&previousId!=null&&sameScope(previous,row,old,config,token))previousId else newId
        row.put("id",id)
        val remember=body.optBoolean("remember",true)
        if(remember){if(token.isNotEmpty())encrypt(row,"secret","iv",token);encrypt(row,"transportSecret","transportIv",config.toString())}
        val next=JSONArray();for(i in 0 until all.length())if(all.getJSONObject(i).getString("id")!=id)next.put(all.getJSONObject(i));next.put(row);save(next)
        sessionTokens.remove(id);sessionTokens.remove("transport:$id");if(!remember){sessionTokens[id]=token;sessionTokens["transport:$id"]=config.toString()}
        return JSONObject().put("id",id)
    }
    fun select(id:String) {val row=item(id);val token=credential(id);val direct=row.optString("kind")=="subsonic"||row.optString("kind") in SourceTransport.kinds
        val url=java.net.URI(row.getString("url"));val origin="${url.scheme}://${url.rawAuthority}"
        api.configure(if(direct)origin else row.getString("url"),resetIdentity=direct || token!=CoreApi.token);CoreApi.token=if(direct)"" else token;save(items(),id)}
    fun remove(id:String) {require(id!=current()) {"사용 중인 연결은 삭제할 수 없습니다."};val all=items();val next=JSONArray();for(i in 0 until all.length())if(all.getJSONObject(i).getString("id")!=id)next.put(all.getJSONObject(i));save(next);sessionTokens.remove(id);sessionTokens.remove("transport:$id")}
}
