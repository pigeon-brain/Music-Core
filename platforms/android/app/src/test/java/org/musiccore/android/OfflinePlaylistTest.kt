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
import java.io.ByteArrayInputStream
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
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
    @Test fun favoritesCanBecomeEmptyWithoutDeletingAnotherPlansOriginal() {
        OfflineStore(context,api()).use {store->
            val shared=track(store);val exclusive=track(store)
            val source=JSONObject().put("favorites",true)
            fun save(selection:JSONObject)=store.savePlan(JSONObject().put("name","Favorites").put("source",selection).put("automatic",true))
            val plan=save(source)
            assertEquals(plan,save(source))
            assertThrows(IllegalArgumentException::class.java){save(JSONObject().put("favorites","true"))}
            fun manifest(ids:List<String>)=JSONObject().put("items",JSONArray(ids.map {store.cached(it)!!}))
                .put("order",JSONArray(ids)).put("unavailable",JSONArray())
            val other=save(JSONObject().put("asset_ids",JSONArray().put(shared)))
            assertTrue(store.complete(other,manifest(listOf(shared))))
            val selection=JSONObject().put("kind","FAVORITES").put("favorites",true)
            val initial=manifest(listOf(shared,exclusive)).put("source",selection)
            store.reserve(plan,initial);assertTrue(store.complete(plan,initial))
            val empty=manifest(emptyList())
            assertThrows(IllegalArgumentException::class.java){store.reserve(plan,empty)}
            assertEquals(2,store.planTracks(plan).length())
            empty.put("source",selection)
            store.reserve(plan,empty);assertTrue(store.complete(plan,empty))
            store.trim()
            assertEquals(0,store.planTracks(plan).length())
            assertNotNull(store.cached(shared));assertNull(store.cached(exclusive))
        }
    }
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
    @Test fun storageEstimatesMatchTrimAndPlanRemovalWithSharedAndProtectedAudio() {
        OfflineStore(context,api()).use {store->
            fun audio(size:Int,partial:Int?=null):JSONObject {
                val data=ByteArray(size){size.toByte()}
                val hash=OfflineStore.sha256(data)
                val row=JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",size)
                    .put("metadata",JSONObject().put("title","synthetic"))
                if(partial==null) {
                    store.file(hash).writeBytes(data);store.remember(row)
                } else File(store.directory,"$hash.part").writeBytes(data.copyOf(partial))
                return row
            }
            fun manifest(vararg rows:JSONObject)=JSONObject().put("items",JSONArray(rows.distinctBy {it.getString("id")}))
                .put("order",JSONArray(rows.map {it.getString("id")}))
            fun add(name:String,vararg rows:JSONObject):String {
                val value=manifest(*rows)
                val id=store.savePlan(JSONObject().put("name",name).put("source",JSONObject().put("asset_ids",value.getJSONArray("order"))))
                assertTrue(store.complete(id,value));return id
            }
            fun plan(snapshot:JSONObject,id:String):JSONObject {
                val rows=snapshot.getJSONArray("plans")
                return (0 until rows.length()).map(rows::getJSONObject).single {it.getString("id")==id}
            }
            val shared=audio(2);val exclusive=audio(3);val active=audio(5);val draftShared=audio(7)
            val draftOnly=audio(11);val staged=audio(23,13);val queueOnly=audio(17);val orphan=audio(19)
            val first=add("first",shared,exclusive,exclusive,active,draftShared)
            val second=add("second",shared)
            store.reserve(second,manifest(shared,staged))
            val draft=store.playlists.newPlaylist(draft("edited",listOf(draftShared.getString("id"),draftOnly.getString("id"))))
                .getString("plan_id")
            store.savePlayback(SavedPlayback(UUID.randomUUID().toString(),first,listOf(queueOnly),listOf(0),0,0,0,false))
            val activeHash=active.getString("sha256")
            OfflineStore.retain(activeHash)
            try {
                val before=store.snapshot();val usage=plan(before,first).getJSONObject("storage")
                assertEquals(77L,before.getLong("used_bytes"));assertEquals(19L,before.getLong("trim_audio_bytes"))
                assertEquals(34L,usage.getLong("stored_bytes"));assertEquals(9L,usage.getLong("shared_bytes"))
                assertEquals(20L,usage.getLong("reclaimable_bytes"));assertTrue(usage.getBoolean("clears_resume"))
                assertEquals(15L,plan(before,second).getJSONObject("storage").getLong("stored_bytes"))
                assertTrue(plan(before,draft).getBoolean("remove_blocked"))
                store.trim()
                assertNull(store.cached(orphan.getString("id")))
                assertEquals(58L,store.usedBytes())
                assertNotNull(store.cached(queueOnly.getString("id")))
                store.deletePlan(first);store.trim()
                assertEquals(38L,store.usedBytes());assertNull(store.savedPlayback())
                assertNull(store.cached(exclusive.getString("id")))
                for(row in listOf(shared,active,draftShared,draftOnly)) assertNotNull(store.cached(row.getString("id")))
                assertTrue(File(store.directory,staged.getString("sha256")+".part").isFile)
            } finally {OfflineStore.release(activeHash)}
            assertEquals(5L,store.snapshot().getLong("trim_audio_bytes"))
            store.trim();assertEquals(33L,store.usedBytes())
        }
    }
    @Test fun scopedRetryStateKeepsPublishedSharedFilesAndResumesPartialOriginal()=runBlocking {
        OfflineStore(context,api()).use {store->
            val shared=track(store)
            val sharedFile=store.cached(shared)!!
            val next=UUID.randomUUID().toString()
            val nextBytes="download in progress".toByteArray()
            val nextHash=OfflineStore.sha256(nextBytes)
            val nextFile=JSONObject().put("id",next).put("sha256",nextHash).put("bytes",nextBytes.size)
                .put("content_url","/api/offline/assets/$next/content?revision=$nextHash")
                .put("metadata",JSONObject().put("title","synthetic"))
            fun manifest(vararg rows:JSONObject)=JSONObject().put("items",JSONArray(rows.toList()))
                .put("order",JSONArray(rows.map {it.getString("id")}))
            fun plan(name:String,vararg ids:String)=store.savePlan(JSONObject().put("name",name)
                .put("source",JSONObject().put("asset_ids",JSONArray(ids.toList()))))
            fun summary(id:String):JSONObject {
                val rows=store.snapshot().getJSONArray("plans")
                return (0 until rows.length()).map(rows::getJSONObject).single {it.getString("id")==id}
            }
            val target=plan("Partial",shared,next)
            val other=plan("Other",shared)
            val draft=store.playlists.newPlaylist(draft("Draft",listOf(shared))).getString("plan_id")
            assertTrue(store.complete(target,manifest(sharedFile)))
            assertTrue(store.complete(other,manifest(sharedFile)))
            val reserved=manifest(sharedFile,nextFile)
            store.reserve(target,reserved)
            val partial=File(store.directory,"$nextHash.part").apply {writeBytes(nextBytes.copyOf(5))}
            store.retry(target,2,"synthetic connection failure")
            val capabilities=store.snapshot().getJSONObject("capabilities")
            assertTrue(capabilities.getBoolean("offline_plan_retry"))
            assertTrue(capabilities.getBoolean("offline_track_retention"))
            val selected=store.trackRetention(next,target).getJSONArray("files").getJSONObject(0)
            assertEquals("partial",selected.getString("state"))
            assertEquals(5L,selected.getLong("stored_bytes"))
            assertEquals("partial_download",selected.getJSONArray("reasons").getString(0))
            val sharedHash=sharedFile.getString("sha256")
            OfflineStore.retain(sharedHash,store.scope,shared,queue=true)
            OfflineStore.retain(nextHash,"different-synthetic-scope",next)
            try {
                val owners=store.trackRetention(shared,other).getJSONArray("files").getJSONObject(0)
                assertEquals(3, owners.getJSONArray("owners").length()) // Two published plans and a draft.
                assertTrue(owners.getJSONArray("reasons").toString().contains("current_queue"))
                assertTrue(owners.getJSONArray("reasons").toString().contains("shared_plans"))
                assertFalse(store.trackRetention(next,target).toString().contains("active_use"))
                assertFalse(store.trackRetention(shared).toString().contains(sharedHash))
                assertThrows(NoSuchElementException::class.java){store.trackRetention(next,other)}
                assertThrows(IllegalArgumentException::class.java){store.trim(store.maxBytes)}
                assertEquals(5L,partial.length())
                assertNotNull(store.cached(shared))
            } finally {
                OfflineStore.release(sharedHash,store.scope,shared,queue=true)
                OfflineStore.release(nextHash,"different-synthetic-scope",next)
            }
            assertTrue(summary(target).getBoolean("retry_available"))
            assertFalse(summary(other).getBoolean("retry_available"))
            assertFalse(summary(draft).getBoolean("retry_available"))
            assertNull(store.retryAttempt(other));assertNull(store.retryAttempt(draft))

            store.config(JSONObject().put("max_bytes",50L*1024*1024).put("wifi_only",true).put("downloads_paused",true))
            assertThrows(IllegalArgumentException::class.java){OfflineWorker.retryPlan(context,store,target)}
            assertEquals("retry_wait",summary(target).getString("status"))
            assertEquals(2,summary(target).getInt("attempts"))

            val beforeAttempt=store.retryAttempt(target)
            assertNotNull(beforeAttempt)
            store.attempt(target,force=true)
            assertFalse(summary(target).getBoolean("retry_available"))
            assertNull(store.retryAttempt(target))
            assertNotNull(store.retryAttempt(target,allowInterrupted=true))
            assertEquals(0,summary(target).getInt("attempts"))
            assertTrue(summary(target).getLong("last_attempt_at")>beforeAttempt!!)
            assertEquals("ready",summary(other).getString("status"))
            store.trim()
            assertEquals(5L,partial.length())
            assertNotNull(store.cached(shared))
            assertEquals(1,store.planTracks(target).length())

            VerifiedDownload.fetch(store,nextFile,credential="fixture") { uri->
                assertEquals(store.origin+nextFile.getString("content_url"),uri.toString())
                object:HttpURLConnection(uri.toURL()) {
                    override fun connect() {}
                    override fun disconnect() {}
                    override fun usingProxy()=false
                    override fun getResponseCode():Int {
                        assertEquals("bytes=5-",getRequestProperty("Range"))
                        assertEquals("Bearer fixture",getRequestProperty("Authorization"))
                        return 206
                    }
                    override fun getHeaderField(name:String):String? = when(name) {
                        "X-Content-SHA256"->nextHash
                        "Content-Range"->"bytes 5-${nextBytes.size-1}/${nextBytes.size}"
                        else->null
                    }
                    override fun getInputStream()=ByteArrayInputStream(nextBytes.copyOfRange(5,nextBytes.size))
                }
            }
            assertArrayEquals(nextBytes,store.file(nextHash).readBytes())
            assertFalse(partial.exists())
            assertTrue(store.complete(target,reserved))
            assertEquals(2,store.planTracks(target).length())
            assertEquals("ready",summary(other).getString("status"))
            assertNotNull(store.cached(shared))
            store.file(sharedFile.getString("sha256")).delete()
            assertTrue(summary(other).getBoolean("retry_available"))
            assertNotNull(store.retryAttempt(other))
        }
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
