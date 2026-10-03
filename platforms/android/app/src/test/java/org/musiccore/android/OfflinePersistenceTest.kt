package org.musiccore.android

import android.content.Context
import android.database.sqlite.SQLiteDatabase
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.json.JSONArray
import org.json.JSONObject
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflinePersistenceTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun api():CoreApi=CoreApi(context).apply {configure("https://offline-test.invalid");userId="test_"+UUID.randomUUID()}
    private fun track(store:OfflineStore,id:String=UUID.randomUUID().toString(),text:String="original"):JSONObject {
        val hash=OfflineStore.sha256(text.toByteArray());store.file(hash).writeText(text)
        return JSONObject().put("id",id).put("sha256",hash).put("bytes",text.length)
            .put("metadata",JSONObject().put("title","fixture").put("duration",120.0))
            .put("preferences",JSONObject().put("version",4).put("favorite",false).put("rating",0)).also(store::remember)
    }
    private fun plan(store:OfflineStore,tracks:List<JSONObject>):String {
        val order=JSONArray(tracks.map {it.getString("id")})
        val id=store.savePlan(JSONObject().put("name","fixture").put("source",JSONObject().put("asset_ids",order)))
        store.complete(id,JSONObject().put("items",JSONArray(tracks)).put("order",order));return id
    }
    private fun saved(plan:String,tracks:List<JSONObject>)=SavedPlayback(UUID.randomUUID().toString(),plan,tracks,tracks.indices.reversed().toList(),tracks.lastIndex,34567,2,true)

    @Test fun halfRatingSurvivesOutboxReopenAndQuarterStepsAreRejected() {
        val api=api();lateinit var asset:String
        OfflineStore(context,api).use {store->
            asset=track(store).getString("id")
            assertThrows(IllegalArgumentException::class.java){store.editPreferences(asset,JSONObject().put("rating",1.25))}
            assertTrue(store.outbox().isEmpty())
            store.editPreferences(asset,JSONObject().put("rating",4.5))
        }
        OfflineStore(context,api).use {store->
            assertEquals(4.5,store.outbox().single().getJSONObject("body").getDouble("rating"),0.0)
            assertEquals(4,store.outbox().single().getJSONObject("body").getInt("expected_version"))
        }
    }

    @Test fun reopenedDatabaseKeepsDuplicatesPositionShuffleAndOldFileRevision() {
        val api=api();lateinit var expected:SavedPlayback
        OfflineStore(context,api).use {store->
            val first=track(store);val second=track(store,text="second")
            val tracks=listOf(first,second,first);expected=saved(plan(store,tracks),tracks);store.savePlayback(expected)
            // A refreshed download with the same asset identity must not replace the resume revision.
            track(store,first.getString("id"),"replacement")
        }
        OfflineStore(context,api).use {store->
            val loaded=store.savedPlayback()!!
            assertEquals(expected.tracksJson(),loaded.tracksJson());assertEquals(listOf(2,1,0),loaded.order)
            assertEquals(2,loaded.index);assertEquals(34567L,loaded.positionMs);assertEquals(2,loaded.repeat);assertTrue(loaded.shuffled)
            assertFalse(store.missingPlaybackFiles(loaded));assertEquals(3,loaded.tracks.size)
        }
    }
    @Test fun staleWriterCannotOverwriteNewQueueAndDeleteCannotBeUndone() {
        OfflineStore(context,api()).use {store->
            val tracks=listOf(track(store));val id=plan(store,tracks)
            val old=saved(id,tracks);store.savePlayback(old);val next=old.copy(id=UUID.randomUUID().toString(),positionMs=7654)
            store.savePlayback(next);store.position(old.id,0,99,0,false)
            assertEquals(7654L,store.savedPlayback()!!.positionMs)
            store.deletePlan(id);store.position(next.id,0,200,0,false);assertNull(store.savedPlayback())
            assertThrows(IllegalArgumentException::class.java) {store.savePlayback(next)}
        }
    }
    @Test fun resumeRevisionRemainsPinnedAfterPlanRefreshAndCanBeReleased() {
        OfflineStore(context,api()).use {store->
            val original=track(store);val id=plan(store,listOf(original));store.savePlayback(saved(id,listOf(original)))
            val updated=track(store,original.getString("id"),"changed audio")
            store.complete(id,JSONObject().put("items",JSONArray().put(updated)).put("order",JSONArray().put(updated.getString("id"))))
            store.trim();assertTrue(store.file(original.getString("sha256")).exists())
            store.clearPlayback();store.trim();assertFalse(store.file(original.getString("sha256")).exists());assertTrue(store.file(updated.getString("sha256")).exists())
        }
    }
    @Test fun missingOrTruncatedFilesBlockResumeAndAccountsStaySeparate() {
        val api=api()
        OfflineStore(context,api).use {store->
            val tracks=listOf(track(store));store.savePlayback(saved(plan(store,tracks),tracks))
            store.file(tracks[0].getString("sha256")).writeText("bad")
            assertFalse(store.snapshot().getJSONObject("resume").getBoolean("available"))
        }
        api.userId="other_"+UUID.randomUUID()
        OfflineStore(context,api).use {assertNull(it.savedPlayback());assertTrue(it.outbox().isEmpty())}
    }
    @Test fun orphanHistoryRecoversWithoutPlaybackButActiveWriterIsNotFinalized() {
        val api=api()
        OfflineStore(context,api).use {store->
            val active=UUID.randomUUID().toString();val dead=UUID.randomUUID().toString();val asset=UUID.randomUUID().toString()
            store.checkpointHistory(active,asset,JSONObject().put("listened_seconds",60))
            store.checkpointHistory(dead,asset,JSONObject().put("listened_seconds",70))
            SQLiteDatabase.openDatabase(context.getDatabasePath("offline-${store.scope}.db").path,null,SQLiteDatabase.OPEN_READWRITE).use {db->
                db.execSQL("UPDATE outbox SET owner_epoch='previous-process' WHERE id=?",arrayOf(dead))
            }
            val values=store.outbox().associateBy {it.getString("id")}
            assertEquals("pending",values.getValue(dead).getString("status"));assertEquals("recording",values.getValue(active).getString("status"))
            store.finishHistory(active);store.checkpointHistory(active,asset,JSONObject().put("listened_seconds",500))
            val finished=store.outbox().first {it.getString("id")==active}
            assertEquals("pending",finished.getString("status"));assertEquals(60,finished.getJSONObject("body").getInt("listened_seconds"))
        }
    }
    @Test fun versionsOneTwoAndThreeUpgradeWithoutLosingPlanOrPendingEdit() {
        for(version in 1..3) {
            val api=api();val scope=OfflineStore(context,api).use {it.scope};val path=context.getDatabasePath("offline-$scope.db");path.parentFile!!.mkdirs()
            val plan=UUID.randomUUID().toString();val asset=UUID.randomUUID().toString();val edit=UUID.randomUUID().toString()
            SQLiteDatabase.openOrCreateDatabase(path,null).use {db->
                db.execSQL("CREATE TABLE plans(id TEXT PRIMARY KEY,name TEXT NOT NULL,source TEXT NOT NULL,manifest TEXT,status TEXT NOT NULL,error TEXT,automatic INTEGER NOT NULL${if(version>=2) ",pending_manifest TEXT" else ""}${if(version>=3) ",attempts INTEGER NOT NULL DEFAULT 0,next_retry_at INTEGER NOT NULL DEFAULT 0,last_attempt_at INTEGER NOT NULL DEFAULT 0" else ""})")
                db.execSQL("CREATE TABLE files(asset_id TEXT PRIMARY KEY,hash TEXT NOT NULL,size INTEGER NOT NULL,metadata TEXT NOT NULL,accessed INTEGER NOT NULL)")
                db.execSQL("CREATE TABLE outbox(id TEXT PRIMARY KEY,asset_id TEXT NOT NULL,kind TEXT NOT NULL,body TEXT NOT NULL,status TEXT NOT NULL,error TEXT)")
                db.execSQL("INSERT INTO plans(id,name,source,status,automatic) VALUES(?,?,?,?,?)",arrayOf(plan,"kept",JSONObject().put("asset_ids",JSONArray().put(asset)).toString(),"pending",1))
                db.execSQL("INSERT INTO outbox(id,asset_id,kind,body,status) VALUES(?,?,?,?,?)",arrayOf(edit,asset,"preferences","{\"rating\":5,\"expected_version\":8}","pending"))
                db.execSQL("INSERT INTO outbox(id,asset_id,kind,body,status) VALUES(?,?,?,?,?)",arrayOf(UUID.randomUUID().toString(),asset,"history","{\"listened_seconds\":70}","recording"))
                db.version=version
            }
            OfflineStore(context,api).use {store->
                assertEquals("kept",store.plans().single().getString("name"));assertNull(store.savedPlayback())
                assertEquals(2,store.outbox().size);assertTrue(store.outbox().all {it.getString("status")=="pending"})
                assertEquals(8,store.outbox().first {it.getString("id")==edit}.getJSONObject("body").getInt("expected_version"))
                val tracks=listOf(track(store,asset));store.savePlayback(saved(plan,tracks));assertNotNull(store.savedPlayback())
            }
        }
    }
    @Test fun maximumQueueKeepsStableRowsDuringPositionUpdates() {
        OfflineStore(context,api()).use {store->
            val item=track(store);val tracks=List(5000) {item};val value=saved(plan(store,tracks),tracks)
            val began=System.nanoTime();store.savePlayback(value);val written=System.nanoTime()
            repeat(20) {store.position(value.id,4999,it*1000L,1,true)}
            val positioned=System.nanoTime();val summary=store.snapshot().getJSONObject("resume");val ended=System.nanoTime()
            assertEquals(5000,summary.getInt("count"));assertEquals(4999,summary.getInt("index"));assertEquals(19.0,summary.getDouble("position"),0.0)
            assertEquals(5000,store.savedPlayback()!!.tracks.size);assertEquals(8L,store.usedBytes())
            println("OFFLINE_5000 save_ms=${(written-began)/1e6} twenty_positions_ms=${(positioned-written)/1e6} snapshot_ms=${(ended-positioned)/1e6}")
        }
    }
}
