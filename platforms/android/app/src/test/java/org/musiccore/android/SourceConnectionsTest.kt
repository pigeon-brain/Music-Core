package org.musiccore.android

import android.content.Context
import android.net.ConnectivityManager
import android.net.Uri
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSpec
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.IOException

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class SourceConnectionsTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    @Before fun reset(){context.getSharedPreferences("connection",0).edit().clear().commit();context.getSharedPreferences("core_profiles",0).edit().clear().commit();CoreApi.token=""}
    @Test fun automaticOriginalRequiresTheSelectedScopeAndKnownUnmeteredNetwork() {
        val row=JSONObject().put("id","automatic-fixture").put("kind","subsonic").put("url","https://media.test")
        context.getSharedPreferences("core_profiles",0).edit()
            .putString("items",JSONArray().put(row).toString()).putString("active",row.getString("id")).commit()
        shadowOf(context.getSystemService(ConnectivityManager::class.java)).setActiveNetworkInfo(null)
        val profiles=ConnectionProfiles(context,CoreApi(context))
        val media=DirectMediaFiles(context,profiles)
        val cached=media.file("song")
        check(cached.parentFile!!.mkdirs()||cached.parentFile!!.isDirectory)
        cached.writeBytes(byteArrayOf(1,2,3))
        assertEquals(3L,media.download("song",1024).getLong("bytes"))
        assertTrue(assertThrows(IllegalArgumentException::class.java) {
            media.download("song",1024,expectedScope="other-account")
        }.message!!.contains("연결이 변경"))
        assertTrue(assertThrows(IllegalArgumentException::class.java) {
            media.download("song",1024,unmetered=true,expectedScope=profiles.current())
        }.message!!.contains("비종량제"))
        assertArrayEquals(byteArrayOf(1,2,3),cached.readBytes())
    }
    @Test fun targetedPruningProtectsTheNativeQueueAndLeavesUnlistedFiles() {
        val scope="retention-fixture"
        val row=JSONObject().put("id",scope).put("kind","subsonic").put("url","https://media.test")
        context.getSharedPreferences("core_profiles",0).edit()
            .putString("items",JSONArray().put(row).toString()).putString("active",scope).commit()
        val media=DirectMediaFiles(context,ConnectionProfiles(context,CoreApi(context)))
        for(id in listOf("queued","retired","unlisted")){
            val file=media.file(id)
            check(file.parentFile!!.mkdirs()||file.parentFile!!.isDirectory)
            file.writeBytes(byteArrayOf(1,2,3))
        }
        val queuedFile=media.file("queued")
        val abandoned=queuedFile.resolveSibling(queuedFile.nameWithoutExtension+".partial").apply {writeText("interrupted")}
        val unrelated=queuedFile.resolveSibling("unrecognized.partial").apply {writeText("keep")}
        DirectJournal(context).use {journal->
            val queue=JSONArray().put(JSONObject().put("id","first").put("asset_id","queued"))
            journal.save(scope,JSONObject().put("queue",queue).put("current_entry_id","first").put("desired_position",0.0))
        }
        val ids=JSONArray().put("queued").put("retired")
        assertThrows(IllegalArgumentException::class.java){media.prune(ids,"other-account")}
        assertThrows(IllegalArgumentException::class.java){media.trim(JSONArray(),"other-account")}
        assertTrue(abandoned.isFile)
        assertEquals("[\"retired\"]",media.prune(ids,scope).toString())
        assertEquals("[\"retired\"]",media.prune(ids,scope).toString())
        assertTrue(media.file("queued").isFile)
        assertTrue(media.file("unlisted").isFile)
        assertFalse(media.file("retired").exists())
        assertFalse(abandoned.exists())
        abandoned.writeText("interrupted again")
        media.trim(JSONArray().put("unlisted"))
        assertFalse(abandoned.exists())
        assertTrue(queuedFile.isFile)
        assertTrue(media.file("unlisted").isFile)
        assertEquals("keep",unrelated.readText())
    }
    @UnstableApi
    @Test fun directPlaybackUsesTheSelectedOriginalVersionWithoutFallingBackToAnotherFile() {
        val scope="revision-fixture"
        val row=JSONObject().put("id",scope).put("kind","subsonic").put("url","https://media.test")
        context.getSharedPreferences("core_profiles",0).edit()
            .putString("items",JSONArray().put(row).toString()).putString("active",scope).commit()
        val profiles=ConnectionProfiles(context,CoreApi(context))
        val media=DirectMediaFiles(context,profiles)
        val key="direct-original:"+"a".repeat(64)
        val old=media.file("song")
        check(old.parentFile!!.mkdirs()||old.parentFile!!.isDirectory)
        old.writeBytes(byteArrayOf(1,2,3));media.file(key).writeBytes(byteArrayOf(4,5,6,7))
        fun spec(cache:String?=null):DataSpec {
            val uri=Uri.Builder().scheme("musiccore-direct").authority(scope).appendQueryParameter("asset","song")
            if(cache!=null)uri.appendQueryParameter("cache",cache).appendQueryParameter("saved","1")
            return DataSpec.Builder().setUri(uri.build()).build()
        }
        fun read(spec:DataSpec):ByteArray {
            val source=DirectDataSource(context,profiles)
            try {
                val bytes=ByteArray(source.open(spec).toInt())
                assertEquals(bytes.size,source.read(bytes,0,bytes.size))
                return bytes
            }finally {source.close()}
        }
        assertArrayEquals(byteArrayOf(1,2,3),read(spec()))
        assertArrayEquals(byteArrayOf(4,5,6,7),read(spec(key)))
        val queue=JSONArray().put(JSONObject().put("id","first").put("asset_id","song").put("track",
            JSONObject().put("metadata",JSONObject().put("direct_media",JSONObject().put("key",key).put("required",true)))))
        DirectJournal(context).use {it.save(scope,JSONObject().put("queue",queue).put("current_entry_id","first").put("desired_position",0.0))}
        assertEquals("[\"song\"]",media.prune(JSONArray().put("song").put(key),scope).toString())
        assertTrue(media.file(key).isFile)
        assertTrue(assertThrows(IOException::class.java){read(spec("direct-original:"+"b".repeat(64)))}
            .message!!.contains("저장 파일이 없습니다."))
    }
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

    @Test fun changingAnExistingDirectScopePreservesTheOldConnection()=runBlocking {
        val profiles=ConnectionProfiles(context,CoreApi(context)){row,secret,_->
            if(row.getString("kind")=="jellyfin") {
                assertTrue(row.getString("id").isNotBlank())
                row.getJSONObject("source").put("userId",if(secret=="other-token")"other-user" else "verified-user")
            }
            secret
        }
        val body=JSONObject().put("kind","jellyfin").put("url","https://media.test/music").put("name","Music")
            .put("auth","token").put("token","first-token").put("remember",false).put("source",JSONObject().put("libraryId","library-a"))
        val first=profiles.add(body).getString("id")
        profiles.select(first)
        fun edit()=JSONObject(body.toString()).put("id",first)
        assertEquals(first,profiles.add(edit().put("token","rotated-token")).getString("id"))
        val other=profiles.add(edit().put("token","other-token")).getString("id")
        val library=profiles.add(edit().put("token","").put("source",JSONObject().put("libraryId","library-b"))).getString("id")
        val endpoint=profiles.add(edit().put("url","https://other.test/music")).getString("id")
        assertEquals(4,setOf(first,other,library,endpoint).size)
        assertEquals(first,profiles.current())
        assertEquals("rotated-token",profiles.credential(first))
        assertEquals("library-a",profiles.item(first).getJSONObject("source").getString("libraryId"))
        val cloud=JSONObject().put("kind","box").put("url","").put("name","Box").put("auth","token").put("token","opaque-token").put("remember",false)
        val opaque=profiles.add(cloud).getString("id")
        assertNotEquals(opaque,profiles.add(cloud.put("id",opaque).put("token","second-opaque-token")).getString("id"))
        assertEquals("opaque-token",profiles.credential(opaque))
    }

    @Test fun advancedHeadersStayPrivateAndAreNotReusedAtAnEditedEndpoint()=runBlocking {
        val captured=mutableListOf<String>()
        val profiles=ConnectionProfiles(context,CoreApi(context)){row,secret,_->
            val headers=row.getJSONObject("transport").getJSONArray("headers")
            captured.add(headers.optJSONObject(0)?.optString("value").orEmpty())
            secret
        }
        val body=JSONObject().put("kind","webdav").put("url","https://first.test").put("name","WebDAV").put("remember",false)
            .put("advanced",JSONObject().put("headers",JSONArray().put(JSONObject().put("name","X-Auth-Token").put("value","fixture-proxy-token"))))
        val first=profiles.add(body).getString("id")
        val editable=profiles.configuration(first).getJSONObject("advanced")
        assertFalse(editable.toString().contains("fixture-proxy-token"))
        body.put("id",first).put("advanced",editable)
        assertEquals(first,profiles.add(body).getString("id"))
        assertNotEquals(first,profiles.add(body.put("url","https://other.test").put("token","explicit-login")).getString("id"))
        assertEquals(listOf("fixture-proxy-token","fixture-proxy-token",""),captured)
    }
}
