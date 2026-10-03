package org.musiccore.android

import android.content.Context
import android.database.sqlite.SQLiteDatabase
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.io.IOException
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflinePlaylistTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun api()=CoreApi(context).apply {configure("https://playlist-test.invalid");userId="test_"+UUID.randomUUID()}
    private fun track(store:OfflineStore):String {
        val id=UUID.randomUUID().toString();val bytes=id.toByteArray();val hash=OfflineStore.sha256(bytes)
        store.file(hash).writeBytes(bytes);store.remember(JSONObject().put("id",id).put("sha256",hash).put("bytes",bytes.size).put("metadata",JSONObject().put("title",id)))
        return id
    }
    private fun draft(name:String,ids:List<String>)=JSONObject().put("name",name).put("entries",JSONArray(ids))
    private fun server(row:JSONObject,op:JSONObject)=JSONObject(op.toString()).put("id",row.getString("id")).put("kind","STATIC").put("version",op.getInt("expected_version")+1)
    @Test fun queueAndDuplicateEntriesPersistWithoutCoreAndStayPinned() {
        val api=api();lateinit var plan:String;lateinit var ids:List<String>
        OfflineStore(context,api).use {store->
            val a=track(store);val b=track(store);ids=listOf(a,b,a)
            val row=store.playlists.newPlaylist(draft("기기 목록",ids));plan=row.getString("plan_id")
            assertEquals(ids,store.planTracks(plan).let {t->(0 until t.length()).map {t.getJSONObject(it).getString("id")}})
            store.trim();assertNotNull(store.cached(a));assertNotNull(store.cached(b))
            assertThrows(IllegalArgumentException::class.java) {store.deletePlan(plan)}
        }
        OfflineStore(context,api).use {store->assertEquals(JSONArray(ids).toString(),store.playlists.open(plan).getJSONObject("draft").getJSONArray("entries").toString())}
    }
    @Test fun responseLossUsesSameOperationAndEditsDuringFlightCreateNextVersion()=runBlocking {
        val api=api();lateinit var plan:String;lateinit var original:String
        OfflineStore(context,api).use {store->
            val ids=listOf(track(store));var row=store.playlists.newPlaylist(draft("first",ids));plan=row.getString("plan_id")
            val first=store.playlists.begin(plan)!!;original=first.toString()
            row=store.playlists.save(plan,row.getInt("version"),draft("while sending",ids+ids))
            assertEquals(original,store.playlists.begin(plan).toString())
            store.playlists.acknowledge(plan,first.getString("operation_id"),server(row,first))
            assertEquals("while sending",store.playlists.open(plan).getJSONObject("draft").getString("name"))
            val next=store.playlists.begin(plan)!!;assertEquals(1,next.getInt("expected_version"));assertNotEquals(first.getString("operation_id"),next.getString("operation_id"))
            original=next.toString()
            try {store.playlists.sync {_,_,_->throw IOException("response lost")};fail()} catch(_:IOException) {}
        }
        OfflineStore(context,api).use {store->
            assertEquals(original,store.playlists.begin(plan).toString())
            val pending=store.playlists.sync {_,_,op->assertEquals(original,op.toString());server(store.playlists.open(plan),op!!)}
            assertFalse(pending);assertEquals("clean",store.playlists.open(plan).getString("status"));assertEquals(2,store.planTracks(plan).length())
        }
    }
    @Test fun conflictPreservesDraftAllowsOtherListsAndRequiresExplicitDiscard()=runBlocking {
        OfflineStore(context,api()).use {store->
            val ids=listOf(track(store));val first=store.playlists.newPlaylist(draft("conflict",ids));val second=store.playlists.newPlaylist(draft("normal",ids))
            store.playlists.sync {path,_,op->if(path.contains(first.getString("id")))throw CoreApi.Failure(409,"changed") else server(second,op!!)}
            val conflict=store.playlists.open(first.getString("plan_id"));assertEquals("conflict",conflict.getString("status"))
            assertEquals("clean",store.playlists.open(second.getString("plan_id")).getString("status"))
            assertNull(store.playlists.begin(first.getString("plan_id")))
            val copy=store.playlists.newPlaylist(conflict.getJSONObject("draft"));assertNotEquals(first.getString("id"),copy.getString("id"))
            store.playlists.discardConflict(first.getString("plan_id"),conflict.getInt("version"));store.deletePlan(first.getString("plan_id"))
            assertTrue(store.hasPlan(copy.getString("plan_id")))
        }
    }
    @Test fun manifestRefreshCannotOverwriteDraftAndMissingEntriesAreNeverDropped() {
        OfflineStore(context,api()).use {store->
            val a=track(store);val missing=UUID.randomUUID().toString();val playlist=UUID.randomUUID().toString()
            val plan=store.savePlan(JSONObject().put("name","original").put("source",JSONObject().put("playlist_id",playlist)))
            val base=draft("original",listOf(a,missing,a)).put("id",playlist).put("version",4).put("kind","STATIC")
            store.playlists.observe(plan,base)
            val row=store.playlists.open(plan)
            store.playlists.save(plan,row.getInt("version"),draft("offline",listOf(missing,a,missing)))
            store.playlists.observe(plan,JSONObject(base.toString()).put("version",5).put("entries",JSONArray()))
            val now=store.playlists.open(plan);assertEquals(3,now.getJSONObject("draft").getJSONArray("entries").length());assertEquals(4,now.getJSONObject("base").getInt("version"))
            assertEquals(1,store.planTracks(plan).length())
            assertThrows(IllegalArgumentException::class.java) {store.playlists.save(plan,row.getInt("version"),draft("stale",listOf(a)))}
        }
    }
    @Test fun fiveThousandDuplicatesAndEmptyCreationRemainBounded() {
        OfflineStore(context,api()).use {store->
            val id=track(store);val row=store.playlists.newPlaylist(draft("5000",List(5000){id}))
            assertEquals(5000,store.planTracks(row.getString("plan_id")).length());assertEquals(1,store.playlists.pinnedHashes().size)
            assertEquals(1,store.playlists.catalog("",0).length());assertEquals(0,store.playlists.catalog("%",0).length())
            assertThrows(IllegalArgumentException::class.java) {store.playlists.save(row.getString("plan_id"),row.getInt("version"),draft("5001",List(5001){id}))}
            val empty=store.playlists.newPlaylist(draft("empty",emptyList()));assertNotNull(store.playlists.begin(empty.getString("plan_id")))
        }
    }
    @Test fun versionFiveMigrationPreservesExistingDataAndScopes() {
        val api=api();lateinit var path:String;lateinit var id:String
        OfflineStore(context,api).use {store->id=track(store);path=context.getDatabasePath("offline-${store.scope}.db").path}
        SQLiteDatabase.openDatabase(path,null,SQLiteDatabase.OPEN_READWRITE).use {db->db.execSQL("DROP TABLE playlist_drafts");db.execSQL("DROP TABLE listening");db.version=5}
        OfflineStore(context,api).use {store->assertNotNull(store.cached(id));assertEquals(0,store.playlists.summaries().length());store.playlists.newPlaylist(draft("new",listOf(id)))}
        SQLiteDatabase.openDatabase(path,null,SQLiteDatabase.OPEN_READONLY).use {assertEquals(8,it.version)}
        api.userId="another_"+UUID.randomUUID()
        OfflineStore(context,api).use {assertEquals(0,it.playlists.summaries().length())}
    }
    @Test fun conflictChoicesCheckBothVersionsAndNeverConvertSmartOrDeletedLists()=runBlocking {
        OfflineStore(context,api()).use {store->
            val ids=listOf(track(store));val created=store.playlists.newPlaylist(draft("local",ids));val plan=created.getString("plan_id")
            store.playlists.sync {_,_,_->throw CoreApi.Failure(409,"changed")}
            val old=store.playlists.open(plan);val remote=draft("remote",ids+ids).put("id",old.getString("id")).put("kind","STATIC").put("version",3)
            try {store.playlists.resolve(plan,old.getInt("version"),"local",2){remote};fail()} catch(_:IllegalArgumentException) {}
            try {store.playlists.resolve(plan,old.getInt("version"),"local",3){throw CoreApi.Failure(404,"deleted")};fail()} catch(_:IllegalArgumentException) {}
            try {store.playlists.resolve(plan,old.getInt("version"),"local",3){JSONObject(remote.toString()).put("kind","SMART")};fail()} catch(_:IllegalArgumentException) {}
            val rebased=store.playlists.resolve(plan,old.getInt("version"),"local",3){remote}
            assertEquals("local",rebased.getJSONObject("draft").getString("name"));assertEquals(3,store.playlists.begin(plan)!!.getInt("expected_version"))
            store.playlists.sync {_,_,_->throw CoreApi.Failure(409,"changed again")}
            val conflict=store.playlists.open(plan)
            val accepted=store.playlists.resolve(plan,conflict.getInt("version"),"server",3){remote}
            assertEquals("remote",accepted.getJSONObject("draft").getString("name"));assertFalse(store.playlists.pending(plan));assertEquals(2,store.planTracks(plan).length())
            store.playlists.observe(plan,JSONObject(remote.toString()).put("kind","SMART").put("version",4))
            assertNull(store.playlists.order(plan))
        }
    }
}
