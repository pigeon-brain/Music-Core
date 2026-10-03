package org.musiccore.android

import org.junit.Test
import org.junit.Assert.*
import org.json.JSONObject
import java.security.MessageDigest
import android.content.Context
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class DirectConnectionsTest {
    @Test fun passwordsNeverEnterPublicUrlsOrConnectionContext() {
        val row=JSONObject().put("url","https://example.test/music").put("username","listener").put("auth","password")
        val u=SubsonicTransport.url(row,"secret-value","stream",JSONObject().put("id","a/b"))
        assertEquals("/music/rest/stream.view",u.encodedPath)
        assertEquals("a/b",u.queryParameter("id"));assertFalse(u.toString().contains("secret-value"))
        val digest=MessageDigest.getInstance("MD5").digest(("secret-value"+u.queryParameter("s")).toByteArray()).joinToString(""){"%02x".format(it)}
        assertEquals(digest,u.queryParameter("t"));assertNull(u.queryParameter("p"))
    }
    @Test fun apiKeysUseOneAuthenticationMechanismAndCannotOverrideIdentity() {
        val row=JSONObject().put("url","https://example.test").put("auth","apiKey")
        val u=SubsonicTransport.url(row,"key","ping")
        assertEquals("key",u.queryParameter("apiKey"));assertNull(u.queryParameter("u"));assertNull(u.queryParameter("t"))
        try{SubsonicTransport.url(row,"key","ping",JSONObject().put("apiKey","other"));fail()}catch(_:IllegalArgumentException){}
        try{SubsonicTransport.url(row,"key","../stream");fail()}catch(_:IllegalArgumentException){}
    }
    @Test fun directAccountSelectionPersistsWithoutCoreIdentityOrCredentials() {
        val context:Context=RuntimeEnvironment.getApplication()
        context.getSharedPreferences("connection",0).edit().clear().commit()
        val row=JSONObject().put("id","direct-one").put("name","External").put("url","https://example.test/music").put("kind","subsonic").put("username","listener")
        context.getSharedPreferences("core_profiles",0).edit().clear().putString("items",org.json.JSONArray().put(row).toString()).commit()
        val api=CoreApi(context);CoreApi.token="old-Core-token"
        val profiles=ConnectionProfiles(context,api);profiles.select("direct-one")
        assertEquals("",CoreApi.token);assertEquals("https://example.test",api.base)
        val restored=ConnectionProfiles(context,CoreApi(context));assertTrue(restored.direct());assertEquals("direct-one",restored.current())
        assertEquals("https://example.test/music",restored.context()?.getString("url"))
        assertFalse(restored.list().toString().contains("old-Core-token"))
    }
}
