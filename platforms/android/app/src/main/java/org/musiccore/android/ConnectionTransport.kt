package org.musiccore.android

import android.content.Context
import android.security.KeyChain
import okhttp3.OkHttpClient
import org.json.JSONObject
import org.json.JSONArray
import java.net.Socket
import java.security.Principal
import java.security.SecureRandom
import java.security.KeyStore
import javax.net.ssl.*

internal object ConnectionTransport {
    fun options(input:JSONObject):JSONObject {
        val rows=input.optJSONArray("headers") ?: JSONArray();require(rows.length()<=20)
        val names=mutableSetOf<String>();val headers=JSONArray()
        val forbidden=setOf("host","connection","content-length","transfer-encoding","upgrade","cookie","proxy-authorization","accept-encoding","range")
        for(i in 0 until rows.length()) {val row=rows.getJSONObject(i);val name=row.optString("name").trim().lowercase();val value=row.optString("value")
            require(Regex("^[!#$%&'*+.^_`|~0-9a-z-]+$").matches(name)&&name !in forbidden&&!name.startsWith("sec-")&&names.add(name)&&value.length<=4096&&value.none {it=='\r'||it=='\n'||it=='\u0000'}) {"헤더 이름·값 또는 중복을 확인하세요."}
            headers.put(JSONObject().put("name",name).put("value",value))
        }
        val basic=input.optJSONObject("basic") ?: JSONObject();val username=basic.optString("username")
        require(!basic.optBoolean("enabled")||"authorization" !in names) {"Authorization 헤더와 기본 인증을 동시에 설정할 수 없습니다."}
        require(!basic.optBoolean("enabled")||basic.optBoolean("sameCredentials",true)||username.isNotBlank()&&!username.contains(':'))
        return JSONObject().put("legacy",input.optBoolean("legacy")).put("headers",headers).put("basic",JSONObject().put("enabled",basic.optBoolean("enabled")).put("sameCredentials",basic.optBoolean("sameCredentials",true)).put("username",username).put("password",basic.optString("password"))).apply {
            input.optJSONObject("certificate")?.let {require(it.optString("alias").isNotBlank()) {"기기 인증서를 선택하세요."};put("certificate",JSONObject().put("alias",it.getString("alias")).put("name",it.optString("name")))}
        }
    }
    fun headers(row:JSONObject,secret:String):Map<String,String> {
        val config=row.optJSONObject("transport") ?: return emptyMap();val result=mutableMapOf<String,String>();val headers=config.optJSONArray("headers") ?: JSONArray()
        for(i in 0 until headers.length()) {val h=headers.getJSONObject(i);result[h.getString("name")]=h.getString("value")}
        config.optJSONObject("basic")?.takeIf {it.optBoolean("enabled")}?.let {b->
            val same=b.optBoolean("sameCredentials",true);val user=if(same)row.optString("username") else b.optString("username");val password=if(same)secret else b.optString("password")
            require(user.isNotBlank()&&!user.contains(':'));result["Authorization"]=okhttp3.Credentials.basic(user,password,Charsets.UTF_8)
        };return result
    }
    fun client(base:OkHttpClient,row:JSONObject,context:Context):OkHttpClient {
        val alias=row.optJSONObject("transport")?.optJSONObject("certificate")?.optString("alias")?.takeIf {it.isNotBlank()} ?: return base
        val privateKey=KeyChain.getPrivateKey(context,alias) ?: error("클라이언트 인증서 접근 권한을 확인하세요.")
        val chain=KeyChain.getCertificateChain(context,alias) ?: error("클라이언트 인증서를 찾지 못했습니다.")
        val manager=object:X509KeyManager {
            override fun getClientAliases(type:String?,issuers:Array<out Principal>?)=arrayOf(alias)
            override fun chooseClientAlias(types:Array<out String>?,issuers:Array<out Principal>?,socket:Socket?)=alias
            override fun getServerAliases(type:String?,issuers:Array<out Principal>?)=null
            override fun chooseServerAlias(type:String?,issuers:Array<out Principal>?,socket:Socket?)=null
            override fun getCertificateChain(name:String?)=if(name==alias)chain else null
            override fun getPrivateKey(name:String?)=if(name==alias)privateKey else null
        }
        val trusts=TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply {init(null as KeyStore?)}
        val trust=trusts.trustManagers.filterIsInstance<X509TrustManager>().single()
        val ssl=SSLContext.getInstance("TLS").apply {init(arrayOf(manager),arrayOf(trust),SecureRandom())}
        return base.newBuilder().sslSocketFactory(ssl.socketFactory,trust).build()
    }
}
