package org.musiccore.android
import org.junit.Test
import org.junit.Assert.*
import org.json.JSONObject
import org.json.JSONArray

class ConnectionAuthTest {
    @Test fun subsonicErrorsPreserveAuthenticationAndPermissionStatus() {
        for ((code,status) in mapOf(41 to 401,44 to 401,50 to 403,70 to 502)) {
            val response="""{"subsonic-response":{"status":"failed","error":{"code":$code}}}"""
            val error=assertThrows(CoreApi.Failure::class.java) {
                SubsonicTransport.decode(response)
            }
            assertEquals(status,error.status)
        }
    }

    @Test fun legacyAndProxyAuthRemainSeparateForEveryEndpoint() {
        val config=ConnectionTransport.options(JSONObject().put("legacy",true).put("headers",JSONArray().put(JSONObject().put("name","X-Gateway").put("value","gate"))).put("basic",JSONObject().put("enabled",true).put("sameCredentials",false).put("username","proxy").put("password","proxy-pass")))
        val row=JSONObject().put("url","https://example.test/music").put("username","listener").put("auth","password").put("transport",config)
        for(endpoint in listOf("ping","getCoverArt","stream","download","scrobble")) {
            val req=SubsonicTransport.request(row,"p&雪",endpoint).build()
            assertEquals("enc:7026e99baa",req.url.queryParameter("p"));assertNull(req.url.queryParameter("t"));assertEquals("gate",req.header("x-gateway"))
            assertEquals(okhttp3.Credentials.basic("proxy","proxy-pass"),req.header("Authorization"))
        }
    }
    @Test fun unsafeDuplicateAndAmbiguousHeadersAreRejected() {
        for(name in listOf("Host","Cookie","Range","Content-Length"))try {
            ConnectionTransport.options(JSONObject().put("headers",JSONArray().put(JSONObject().put("name",name).put("value","a"))));fail(name)
        }catch(_:IllegalArgumentException){}
        try {ConnectionTransport.options(JSONObject().put("headers",JSONArray().put(JSONObject().put("name","X-A").put("value","a")).put(JSONObject().put("name","x-a").put("value","b"))));fail()}catch(_:IllegalArgumentException){}
        try {ConnectionTransport.options(JSONObject().put("headers",JSONArray().put(JSONObject().put("name","Authorization").put("value","Bearer x"))).put("basic",JSONObject().put("enabled",true)));fail()}catch(_:IllegalArgumentException){}
    }
}
