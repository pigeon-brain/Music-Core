package org.musiccore.android

import android.content.Context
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
class SourceConnectionsTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    @Before fun reset(){context.getSharedPreferences("connection",0).edit().clear().commit();context.getSharedPreferences("core_profiles",0).edit().clear().commit();CoreApi.token=""}
    @Test fun sessionLoginSaveEditFailureAndSelectionPreserveExistingProfilesWithoutSecrets()=runBlocking {
        val api=CoreApi(context);api.configure("https://existing.test")
        var failProbe=false;val probes=mutableListOf<Boolean>()
        val profiles=ConnectionProfiles(context,api){row,secret,login->
            if(failProbe)throw CoreApi.Failure(401,"인증 실패")
            probes.add(login);assertEquals(if(login)"user-password" else "session-token",secret)
            row.put("auth","token");row.put("source",JSONObject().put("userId","verified-user").put("libraryId","music-library"));"session-token"
        }
        val old=profiles.list().getJSONArray("items").getJSONObject(0).getString("id")
        val body=JSONObject().put("kind","jellyfin").put("url","https://media.test/music").put("name","Music").put("username","listener").put("auth","password").put("token","user-password").put("remember",false).put("source",JSONObject().put("rootPath","/Music").put("password","must-not-persist"))
        val id=profiles.add(body).getString("id");assertEquals("session-token",profiles.credential(id));assertEquals(2,profiles.list().getJSONArray("items").length())
        assertFalse(context.getSharedPreferences("core_profiles",0).getString("items","")!!.contains("session-token"));assertFalse(profiles.list().toString().contains("user-password"));assertFalse(profiles.list().toString().contains("must-not-persist"))
        assertEquals("verified-user",profiles.configuration(id).getJSONObject("source").getString("userId"));assertEquals("token",profiles.configuration(id).getString("auth"))
        val updated=JSONObject(body.toString()).put("id",id).put("token","").put("name","Renamed").also {it.remove("source")}
        profiles.add(updated);assertEquals(listOf(true,false),probes);assertEquals("Renamed",profiles.item(id).getString("name"))
        val before=profiles.list().toString();failProbe=true
        try{profiles.add(JSONObject(updated.toString()).put("name","Failed edit"));fail()}catch(e:CoreApi.Failure){assertEquals(401,e.status)}
        assertEquals(before,profiles.list().toString());assertEquals("session-token",profiles.credential(id))
        profiles.select(id);assertTrue(profiles.direct());assertTrue(profiles.source());assertFalse(profiles.subsonic());assertEquals("",CoreApi.token);assertEquals("https://media.test",api.base)
        assertEquals(old,profiles.list().getJSONArray("items").getJSONObject(0).getString("id"))
    }
    @Test fun unsupportedSmbKindCannotSilentlyBecomeCore()=runBlocking {
        val profiles=ConnectionProfiles(context,CoreApi(context)){_,_,_->error("Must not probe")}
        try{profiles.add(JSONObject().put("kind","smb").put("url","https://server.test").put("name","SMB"));fail()}catch(_:IllegalArgumentException){}
        assertEquals(0,profiles.list().getJSONArray("items").length())
    }
    @Test fun cloudAccountsAndRootsOnSameCanonicalHostNeverOverwriteWithoutExplicitId()=runBlocking {
        val profiles=ConnectionProfiles(context,CoreApi(context)){_,secret,_->secret}
        fun body(user:String,root:String,token:String)=JSONObject().put("kind","box").put("url","").put("name",user+root).put("username","").put("auth","token").put("token",token).put("remember",false).put("source",JSONObject().put("userId",user).put("rootPath",root))
        val first=profiles.add(body("account-one","/Music","first-token")).getString("id")
        val second=profiles.add(body("account-two","/Music","second-token")).getString("id")
        val third=profiles.add(body("account-one","/OtherMusic","first-token")).getString("id")
        assertEquals(3,setOf(first,second,third).size);assertEquals(3,profiles.list().getJSONArray("items").length())
        assertEquals("first-token",profiles.credential(first));assertEquals("second-token",profiles.credential(second));assertEquals("/OtherMusic",profiles.item(third).getJSONObject("source").getString("rootPath"))
        profiles.add(body("account-one","/Music","").put("id",first).put("name","Edited"));assertEquals(3,profiles.list().getJSONArray("items").length());assertEquals("Edited",profiles.item(first).getString("name"));assertEquals("second-token",profiles.credential(second))
    }
}
