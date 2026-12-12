package org.musiccore.android

import android.content.Context
import android.database.sqlite.SQLiteDatabase
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflineSnapshotTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun api()=CoreApi(context).apply {configure("https://snapshot.invalid");userId="test_"+UUID.randomUUID()}
    private fun track(text:String,id:String=UUID.randomUUID().toString())=JSONObject().put("id",id)
        .put("sha256",OfflineStore.sha256(text.toByteArray())).put("bytes",text.toByteArray().size)
        .put("metadata",JSONObject().put("title",text)).put("preferences",JSONObject().put("version",1).put("favorite",false).put("rating",0))
    private fun download(store:OfflineStore,t:JSONObject) {
        store.file(t.getString("sha256")).writeText(t.getJSONObject("metadata").getString("title"));store.remember(t)
    }
    private fun plan(store:OfflineStore)=store.savePlan(JSONObject().put("name","List").put("automatic",true).put("source",JSONObject().put("playlist_id",UUID.randomUUID().toString())))
    private fun manifest(store:OfflineStore,plan:String,version:Int,tracks:List<JSONObject>,order:List<String> = tracks.map {it.getString("id")},smart:Boolean=false):JSONObject {
        val source=JSONObject().put("id",store.plans().first {it.getString("id")==plan}.getJSONObject("source").getString("playlist_id"))
            .put("kind",if(smart) "SMART" else "STATIC").put("name","List $version").put("version",version).put("entries",JSONArray(if(smart) emptyList<String>() else order))
        if(smart) source.put("rule",JSONObject().put("kind","all").put("children",JSONArray())).put("limit",100).put("sort_by","title")
        return JSONObject().put("source",source).put("items",JSONArray(tracks)).put("order",JSONArray(order)).put("unavailable",JSONArray())
    }
    private fun rows(a:JSONArray)=(0 until a.length()).map {a.getJSONObject(it)}
    private fun hashes(store:OfflineStore,plan:String)=rows(store.planTracks(plan)).map {it.getString("sha256")}
    private fun state(store:OfflineStore,plan:String)=rows(store.snapshot().getJSONArray("plans")).first {it.getString("id")==plan}

    @Test fun artistRolePlansKeepTheirSourceAndCompletedSnapshotAcrossReopen() {
        val api=api();val artist=UUID.randomUUID().toString()
        val source=JSONObject().put("artist_id",artist).put("artist_role","composer")
        fun request(value:JSONObject)=JSONObject().put("name","Artist · composer").put("source",value).put("automatic",true)
        fun artistManifest(item:JSONObject)=JSONObject().put("source",JSONObject(source.toString()).put("kind","ARTIST"))
            .put("items",JSONArray().put(item)).put("order",JSONArray().put(item.getString("id"))).put("unavailable",JSONArray())
        val original=track("old artist recording");val replacement=track("new artist recording")
        lateinit var id:String
        OfflineStore(context,api).use {store->
            id=store.savePlan(request(source))
            val reversed=JSONObject().put("artist_role","composer").put("artist_id",artist.uppercase())
            assertEquals(id,store.savePlan(request(reversed)))
            assertNotEquals(id,store.savePlan(request(JSONObject().put("artist_id",artist))))
            assertThrows(IllegalArgumentException::class.java){store.savePlan(request(JSONObject(source.toString()).put("artist_role","invalid")))}
            assertThrows(IllegalArgumentException::class.java){store.savePlan(request(JSONObject(source.toString()).put("playlist_id",artist)))}
            download(store,original);assertTrue(store.complete(id,artistManifest(original)))
            assertFalse(state(store,id).optBoolean("editable"))
            store.reserve(id,artistManifest(replacement))
            assertEquals(listOf(original.getString("sha256")),hashes(store,id))
        }
        OfflineStore(context,api).use {store->
            val plan=store.plans().first {it.getString("id")==id}
            assertEquals(source.toString(),plan.getJSONObject("source").toString())
            assertTrue(plan.getBoolean("automatic"))
            assertEquals(listOf(original.getString("sha256")),hashes(store,id))
            download(store,replacement);assertTrue(store.complete(id,artistManifest(replacement)))
            assertEquals(listOf(replacement.getString("sha256")),hashes(store,id))
        }
    }

    @Test fun staticRefreshKeepsCompleteOrderAndRevisionsAcrossReopenUntilEveryFileIsPresent() {
        val api=api();lateinit var id:String;lateinit var next:JSONObject;lateinit var a:JSONObject;lateinit var b:JSONObject;lateinit var replacement:JSONObject;lateinit var c:JSONObject;lateinit var reference:OfflineMediaId
        OfflineStore(context,api).use {store->
            id=plan(store);a=track("old-a");b=track("old-b");download(store,a);download(store,b)
            store.complete(id,manifest(store,id,1,listOf(a,b),listOf(a.getString("id"),b.getString("id"),a.getString("id"))))
            reference=OfflineMediaId.parse(store.controllerTracks(id).getJSONObject(2).getString("offline_media_id"))
            replacement=track("new-a",a.getString("id"));c=track("new-c")
            next=manifest(store,id,2,listOf(replacement,b,c),listOf(c.getString("id"),a.getString("id"),b.getString("id")))
            store.reserve(id,next);download(store,replacement);store.trim()
            assertEquals(listOf(a,b,a).map {it.getString("sha256")},hashes(store,id))
            reference.validate(store,rows(store.planTracks(id)))
            assertEquals(2,state(store,id).getInt("downloaded"));assertEquals(3,state(store,id).getInt("playable_count"))
            assertEquals(2,store.playlists.open(id).getJSONObject("base").getInt("version"))
            assertThrows(IllegalArgumentException::class.java) {store.complete(id,next)}
        }
        OfflineStore(context,api).use {store->
            assertEquals(listOf(a,b,a).map {it.getString("sha256")},hashes(store,id))
            download(store,c);store.complete(id,next)
            assertEquals(listOf(c,replacement,b).map {it.getString("sha256")},hashes(store,id))
            assertThrows(IllegalArgumentException::class.java) {reference.validate(store,rows(store.planTracks(id)))}
            store.trim();assertFalse(store.file(a.getString("sha256")).exists());assertEquals(3,state(store,id).getInt("downloaded"))
        }
    }

    @Test fun genrePlanKeepsTheFullSelectionAndLastCompleteSnapshot() {
        val api=api()
        val genre="Café Synth 🎵"
        fun request(source:JSONObject)=JSONObject().put("name","장르 · Café Synth").put("source",source).put("automatic",true)
        fun selection(value:Any)=JSONObject().put("genre",value)
        fun genreManifest(item:JSONObject)=JSONObject().put("source",selection(genre).put("kind","GENRE"))
            .put("items",JSONArray().put(item)).put("order",JSONArray().put(item.getString("id"))).put("unavailable",JSONArray())
        val original=track("old genre recording")
        val replacement=track("new genre recording")
        lateinit var id:String
        OfflineStore(context,api).use {store->
            id=store.savePlan(request(selection(genre)))
            assertEquals(id,store.savePlan(request(selection(genre))))
            assertNotEquals(id,store.savePlan(request(selection("Electronic"))))
            assertThrows(IllegalArgumentException::class.java){store.savePlan(request(selection(genre).put("asset_ids",JSONArray())))}
            assertThrows(IllegalArgumentException::class.java){store.savePlan(request(selection(20)))}
            assertThrows(IllegalArgumentException::class.java){store.savePlan(request(selection(" ")))}
            assertThrows(IllegalArgumentException::class.java){store.savePlan(request(selection("🎵".repeat(501))))}
            download(store,original)
            assertTrue(store.complete(id,genreManifest(original)))
            store.reserve(id,genreManifest(replacement))
            assertFalse(state(store,id).optBoolean("editable"))
        }
        OfflineStore(context,api).use {store->
            val saved=store.plans().first {it.getString("id")==id}
            assertEquals(selection(genre).toString(),saved.getJSONObject("source").toString())
            assertTrue(saved.getBoolean("automatic"))
            assertEquals(listOf(original.getString("sha256")),hashes(store,id))
            download(store,replacement)
            assertTrue(store.complete(id,genreManifest(replacement)))
            assertEquals(listOf(replacement.getString("sha256")),hashes(store,id))
        }
    }
    @Test fun smartRefreshAndTwoPlansKeepIndependentRevisionsAndConfirmedPreferences() {
        OfflineStore(context,api()).use {store->
            val a=track("first revision");download(store,a);val first=plan(store);val second=plan(store)
            store.complete(first,manifest(store,first,1,listOf(a),smart=true));store.complete(second,manifest(store,second,1,listOf(a)))
            val b=track("replacement",a.getString("id"));val next=manifest(store,first,2,listOf(b),smart=true)
            store.reserve(first,next)
            assertEquals(0,state(store,first).getInt("downloaded"));assertEquals(1,state(store,first).getInt("playable_count"))
            download(store,b);store.complete(first,next)
            b.getJSONObject("preferences").put("version",2).put("rating",5);store.remember(b);store.trim()
            assertEquals(listOf(b.getString("sha256")),hashes(store,first));assertEquals(listOf(a.getString("sha256")),hashes(store,second))
            assertEquals(5,store.planTracks(second).getJSONObject(0).getJSONObject("preferences").getInt("rating"))
            assertEquals("first revision",store.playlists.open(second).getJSONArray("items").getJSONObject(0).getJSONObject("metadata").getString("title"))
        }
    }
    @Test fun missingTruncatedAndPartialFilesNeverCountOrSubstituteAnotherRevision() {
        OfflineStore(context,api()).use {store->
            val a=track("old");download(store,a);val id=plan(store);store.complete(id,manifest(store,id,1,listOf(a)))
            val b=track("new revision",a.getString("id"));store.reserve(id,manifest(store,id,2,listOf(b)));download(store,b)
            assertTrue(store.file(a.getString("sha256")).delete())
            assertEquals(0,store.planTracks(id).length());assertEquals(0,state(store,id).getInt("playable_count"))
            store.file(b.getString("sha256")).writeText("bad")
            java.io.File(store.directory,b.getString("sha256")+".part").writeText("new revision")
            assertEquals(0,state(store,id).getInt("downloaded"));assertEquals(0,store.snapshot().getInt("cached_tracks"));assertNull(store.cached(a.getString("id")))
            assertTrue(store.file(b.getString("sha256")).delete());assertTrue(store.file(b.getString("sha256")).mkdir())
            assertEquals(0,state(store,id).getInt("downloaded"))
        }
    }
    @Test fun localDuplicateEditAndAcknowledgementSurviveRefreshAndReopen() {
        val api=api();lateinit var id:String;lateinit var old:JSONObject;lateinit var updated:JSONObject;lateinit var other:JSONObject
        OfflineStore(context,api).use {store->
            id=plan(store);old=track("saved");other=track("locally added");download(store,old);download(store,other)
            store.complete(id,manifest(store,id,1,listOf(old)))
            updated=track("changed",old.getString("id"));store.reserve(id,manifest(store,id,2,listOf(updated)));download(store,updated)
            val row=store.playlists.open(id);val order=listOf(other.getString("id"),old.getString("id"),other.getString("id"))
            store.playlists.save(id,row.getInt("version"),JSONObject().put("name","Local").put("entries",JSONArray(order)))
            val op=store.playlists.begin(id)!!
            store.playlists.acknowledge(id,op.getString("operation_id"),JSONObject(op.toString()).put("id",row.getString("id")).put("kind","STATIC").put("version",3))
            assertFalse(store.complete(id,store.plans().single().getJSONObject("pending_manifest")))
            assertEquals(listOf(other,old,other).map {it.getString("sha256")},hashes(store,id))
        }
        OfflineStore(context,api).use {store->
            assertEquals(listOf(other,old,other).map {it.getString("sha256")},hashes(store,id))
            val next=manifest(store,id,3,listOf(updated,other),listOf(other.getString("id"),old.getString("id"),other.getString("id")))
            store.reserve(id,next);store.complete(id,next)
            assertNull(store.playlists.order(id));assertEquals(listOf(other,updated,other).map {it.getString("sha256")},hashes(store,id))
        }
    }
    @Test fun firstDownloadOffersOnlyVerifiedPendingRevisionAndStaleCommitCannotReplaceReservation() {
        OfflineStore(context,api()).use {store->
            val id=plan(store);val a=track("new");val b=track("second");val old=track("unrelated old",a.getString("id"));download(store,old)
            val first=manifest(store,id,1,listOf(a,b));store.reserve(id,first)
            assertEquals(0,store.planTracks(id).length());download(store,a);assertEquals(1,store.planTracks(id).length())
            val second=manifest(store,id,2,listOf(a));store.reserve(id,second);download(store,b)
            assertThrows(IllegalArgumentException::class.java) {store.complete(id,first)}
            assertTrue(store.plans().single().isNull("manifest"));store.complete(id,second);assertEquals(1,store.planTracks(id).length())
        }
    }
    @Test fun versionSevenMigrationPreservesDirtyDocumentAndImmutableRequest() {
        val api=api();lateinit var plan:String;lateinit var op:String;lateinit var scope:String;lateinit var id:String;lateinit var clean:String;lateinit var originalHash:String
        OfflineStore(context,api).use {store->
            val t=track("local");download(store,t);id=t.getString("id")
            val row=store.playlists.newPlaylist(JSONObject().put("name","Legacy").put("entries",JSONArray().put(id).put(id)))
            plan=row.getString("plan_id");op=store.playlists.begin(plan).toString();scope=store.scope
            clean=this.plan(store);store.complete(clean,manifest(store,clean,1,listOf(t)));originalHash=t.getString("sha256")
            val replacement=track("new remote revision",id);store.reserve(clean,manifest(store,clean,2,listOf(replacement)));download(store,replacement)
        }
        SQLiteDatabase.openDatabase(context.getDatabasePath("offline-$scope.db").path,null,SQLiteDatabase.OPEN_READWRITE).use {db->
            db.execSQL("ALTER TABLE playlist_drafts RENAME TO newer_drafts")
            db.execSQL("CREATE TABLE playlist_drafts(plan_id TEXT PRIMARY KEY,playlist_id TEXT NOT NULL UNIQUE,base TEXT NOT NULL,draft TEXT NOT NULL,version INTEGER NOT NULL,dirty INTEGER NOT NULL,operation TEXT,status TEXT NOT NULL,error TEXT)")
            db.execSQL("INSERT INTO playlist_drafts SELECT plan_id,playlist_id,base,draft,version,dirty,operation,status,error FROM newer_drafts")
            db.execSQL("DROP TABLE newer_drafts");db.version=7
        }
        OfflineStore(context,api).use {store->
            assertEquals(op,store.playlists.begin(plan).toString());assertEquals(listOf(id,id),rows(store.planTracks(plan)).map {it.getString("id")})
            assertEquals(2,state(store,plan).getInt("playable_count"))
            assertEquals(listOf(originalHash),hashes(store,clean));assertEquals(2,store.playlists.open(clean).getJSONObject("base").getInt("version"))
        }
    }
    @Test fun fiveThousandOccurrencesValidateDistinctFilesAndKeepDownloadAndPlaybackCountsSeparate() {
        OfflineStore(context,api()).use {store->
            val id=plan(store);val tracks=(0..9).map {track("original-$it").also {t->download(store,t)}}
            val order=List(5000) {tracks[it%10].getString("id")};store.complete(id,manifest(store,id,1,tracks,order))
            val next=tracks.map {track("next-"+it.getJSONObject("metadata").getString("title"),it.getString("id"))}
            store.reserve(id,manifest(store,id,2,next,order.reversed()));next.take(4).forEach {download(store,it)}
            val began=System.nanoTime();val s=state(store,id);val loaded=store.controllerTracks(id)
            println("OFFLINE_SNAPSHOT_5000 state_and_tracks_ms=${(System.nanoTime()-began)/1e6}")
            assertEquals(2000,s.getInt("downloaded"));assertEquals(5000,s.getInt("playable_count"));assertEquals(5000,loaded.length())
            assertEquals(order,rows(loaded).map {it.getString("id")})
            assertTrue(store.file(tracks[0].getString("sha256")).delete())
            assertEquals(4500,state(store,id).getInt("playable_count"));assertEquals(4500,store.planTracks(id).length())
        }
    }
    @Test fun unavailableOriginalStaysExcludedAndAnEditDuringDownloadDefersPublication() {
        OfflineStore(context,api()).use {store->
            val id=plan(store);val a=track("saved");download(store,a)
            val unavailable=manifest(store,id,1,emptyList()).put("unavailable",JSONArray().put(a.getString("id")))
            unavailable.getJSONObject("source").put("entries",JSONArray().put(a.getString("id")))
            store.complete(id,unavailable)
            assertEquals(1,state(store,id).getInt("unavailable"))
            val next=manifest(store,id,2,listOf(a));store.reserve(id,next)
            val row=store.playlists.open(id)
            store.playlists.save(id,row.getInt("version"),JSONObject().put("name","Local edit").put("entries",JSONArray().put(a.getString("id"))))
            assertFalse(store.complete(id,next));assertEquals(0,store.planTracks(id).length())
            assertEquals(1,state(store,id).getInt("unavailable"));assertEquals("pending",store.plans().single().getString("status"))
        }
    }
}
