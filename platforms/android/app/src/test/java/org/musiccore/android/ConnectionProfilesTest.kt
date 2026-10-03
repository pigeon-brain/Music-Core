package org.musiccore.android

import android.content.Context
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class ConnectionProfilesTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    @Before fun reset(){context.getSharedPreferences("connection",0).edit().clear().commit();context.getSharedPreferences("core_profiles",0).edit().clear().commit();CoreApi.token=""}
    @Test fun freshInstallHasNoPersonalServer(){assertEquals("",BuildConfig.DEFAULT_CORE_URL);assertEquals("",CoreApi(context).base);assertEquals(0,ConnectionProfiles(context,CoreApi(context)).list().getJSONArray("items").length())}
    @Test fun existingConfiguredServerMigratesWithoutBundledAddress(){val api=CoreApi(context);api.configure("https://example.test");val profiles=ConnectionProfiles(context,api);val rows=profiles.list().getJSONArray("items");assertEquals(1,rows.length());assertEquals("https://example.test",rows.getJSONObject(0).getString("url"));assertEquals(rows.getJSONObject(0).getString("id"),profiles.current())}
    @Test fun switchingClearsIdentityAndInvalidatesOldBackgroundClients()=runBlocking {
        val api=CoreApi(context);api.configure("https://first.test");api.userId="first_user";api.sessionId="first_session";api.resumeScope="first_scope"
        val stale=CoreApi(context)
        val rows=JSONArray().put(JSONObject().put("id","second").put("name","Second").put("url","https://second.test").put("kind","core"))
        context.getSharedPreferences("core_profiles",0).edit().putString("items",rows.toString()).commit()
        ConnectionProfiles(context,api).select("second")
        assertEquals("https://second.test",api.base);assertEquals("",api.userId);assertEquals("",api.sessionId);assertEquals("",api.resumeScope)
        try{stale.request("/status");fail("Old background client must never contact the next server")}catch(_:CancellationException){}
    }
    @Test fun publicConnectionListNeverIncludesCiphertext(){
        val row=JSONObject().put("id","a").put("name","A").put("url","https://a.test").put("kind","core").put("secret","ciphertext").put("iv","ivvalue")
        context.getSharedPreferences("core_profiles",0).edit().putString("items",JSONArray().put(row).toString()).commit()
        val text=ConnectionProfiles(context,CoreApi(context)).list().toString();assertFalse(text.contains("ciphertext"));assertFalse(text.contains("ivvalue"))
    }
}
