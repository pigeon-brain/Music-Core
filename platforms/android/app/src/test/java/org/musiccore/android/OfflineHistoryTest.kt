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
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflineHistoryTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun api()=CoreApi(context).apply {configure("https://history-fixture.invalid");userId="test_"+UUID.randomUUID()}
    private fun saved(store:OfflineStore):SavedPlayback {
        val asset=UUID.randomUUID().toString();val hash=OfflineStore.sha256("audio".toByteArray());store.file(hash).writeText("audio")
        val track=JSONObject().put("id",asset).put("sha256",hash).put("bytes",5).put("metadata",JSONObject().put("duration",120)).also(store::remember)
        val plan=store.savePlan(JSONObject().put("name","history").put("source",JSONObject().put("asset_ids",JSONArray().put(asset))))
        store.complete(plan,JSONObject().put("items",JSONArray().put(track)).put("order",JSONArray().put(asset).put(asset)))
        return SavedPlayback(UUID.randomUUID().toString(),plan,listOf(track,track),listOf(0,1),0,3000,0,false).also(store::savePlayback)
    }
    private fun body(store:OfflineStore,saved:SavedPlayback,seconds:Double=20.0)=OfflineHistory.fresh(store.user,saved.tracks[0].getString("id")).put("listened_seconds",seconds)
    private fun put(store:OfflineStore,saved:SavedPlayback,body:JSONObject)=store.history.checkpoint(saved.id,saved.index,saved.tracks[saved.index].getString("sha256"),body)

    @Test fun actualPositionAndMonotonicTimeExcludeSeeksStallsPausesWithoutTwoSecondCap() {
        val progress=ListenProgress(JSONObject().put("listened_seconds",2.0),1000,1000,true)
        progress.sample(11000,11000,true);assertEquals(12000,progress.millis)
        progress.sample(12000,11000,true);assertEquals(12000,progress.millis) // stalled position
        progress.sample(13000,90000,true);assertEquals(12000,progress.millis) // forward seek
        progress.sample(14000,1000,true);assertEquals(12000,progress.millis) // backward seek
        progress.sample(15000,2000,false);assertEquals(13000,progress.millis) // tail before pause
        progress.sample(95000,2000,true);assertEquals(13000,progress.millis)
        progress.sample(96000,3000,true);assertEquals(14000,progress.millis)
        progress.reset(96000,10000,true);progress.sample(97000,11000,true);assertEquals(15000,progress.millis)
        assertEquals(15.0,progress.snapshot().getDouble("listened_seconds"),0.0)
    }

    @Test fun partialListenReopensRebindsAtomicallyAndPreservesEventAcrossAcknowledgement() {
        val api=api();lateinit var value:SavedPlayback;lateinit var original:JSONObject
        OfflineStore(context,api).use {store->value=saved(store);original=body(store,value);put(store,value,original);store.outboxAcknowledge(original.getString("event_id"),original)}
        OfflineStore(context,api).use {store->
            assertTrue(store.outbox().isEmpty());val resumed=store.history.resume(value)!!
            assertEquals(original.toString(),resumed.toString())
            val newQueue=value.copy(id=UUID.randomUUID().toString());store.savePlayback(newQueue,resumed)
            assertEquals(original.getString("event_id"),store.history.resume(newQueue)!!.getString("event_id"))
            assertNull(store.history.resume(value));assertNull(store.history.resume(newQueue.copy(index=1)))
            val changed=newQueue.copy(tracks=newQueue.tracks.map {JSONObject(it.toString()).put("sha256","f".repeat(64))})
            assertNull(store.history.resume(changed))
            put(store,value,JSONObject(original.toString()).put("listened_seconds",500)) // stale service
            assertEquals(20.0,store.history.resume(newQueue)!!.getDouble("listened_seconds"),0.0)
        }
    }

    @Test fun inFlightAckCannotEraseNewProgressAndRetriesUseExactBody()=runBlocking {
        OfflineStore(context,api()).use {store->
            val value=saved(store);val first=body(store,value);put(store,value,first)
            val newer=JSONObject(first.toString()).put("listened_seconds",65.0)
            OfflineSync.send(store) {path,method,sent->assertEquals("/offline/history",path);assertEquals("POST",method);assertEquals(first.toString(),sent.toString());put(store,value,newer);JSONObject()}
            assertEquals(65.0,store.outbox().single().getJSONObject("body").getDouble("listened_seconds"),0.0)
            var sent=""
            try {OfflineSync.send(store) {_,_,body->sent=body.toString();throw CoreApi.Failure(503,"retry")};fail()} catch(_:CoreApi.Failure) {}
            assertEquals(newer.toString(),sent)
            OfflineSync.send(store) {_,_,body->assertEquals(sent,body.toString());JSONObject().put("counted",true)}
            assertTrue(store.outbox().isEmpty())
            assertEquals(65.0,store.history.resume(value)!!.getDouble("listened_seconds"),0.0)
        }
    }

    @Test fun changedAccountAfterResponseDoesNotAcknowledgeAndCannotSendNextOperation()=runBlocking {
        val api=api();val user=api.userId
        OfflineStore(context,api).use {store->
            val value=saved(store);put(store,value,body(store,value))
            try {OfflineSync.send(store) {_,_,_->api.userId="other";JSONObject()};fail()} catch(_:IllegalArgumentException) {}
            assertEquals(1,store.outbox().size)
            try {OfflineSync.send(store) {_,_,_->fail("Must not send to changed account");JSONObject()};fail()} catch(_:IllegalArgumentException) {}
            api.userId=user;OfflineSync.send(store) {_,_,_->JSONObject()};assertTrue(store.outbox().isEmpty())
        }
    }

    @Test fun oldFailedResponseDoesNotMarkNewCheckpointAsConflict()=runBlocking {
        OfflineStore(context,api()).use {store->
            val value=saved(store);val first=body(store,value);put(store,value,first)
            OfflineSync.send(store) {_,_,_->put(store,value,JSONObject(first.toString()).put("listened_seconds",40));throw CoreApi.Failure(409,"old conflict")}
            assertEquals("pending",store.outbox().single().getString("status"))
            OfflineSync.send(store) {_,_,_->throw CoreApi.Failure(409,"identity mismatch")}
            assertEquals("conflict",store.outbox().single().getString("status"))
        }
    }

    @Test fun legacyFrozenHistoryUsesOldEndpointAndMigrationPreservesIt()=runBlocking {
        val api=api();lateinit var value:SavedPlayback;lateinit var scope:String
        val legacyId=UUID.randomUUID().toString()
        OfflineStore(context,api).use {store->
            value=saved(store);scope=store.scope
            store.enqueue(legacyId,value.tracks[0].getString("id"),"history",JSONObject().put("event_id",legacyId).put("listened_seconds",60))
        }
        SQLiteDatabase.openDatabase(context.getDatabasePath("offline-$scope.db").path,null,SQLiteDatabase.OPEN_READWRITE).use {db->
            db.execSQL("DROP TABLE listening")
            db.execSQL("ALTER TABLE playlist_drafts RENAME TO newer_drafts")
            db.execSQL("CREATE TABLE playlist_drafts(plan_id TEXT PRIMARY KEY,playlist_id TEXT NOT NULL UNIQUE,base TEXT NOT NULL,draft TEXT NOT NULL,version INTEGER NOT NULL,dirty INTEGER NOT NULL,operation TEXT,status TEXT NOT NULL,error TEXT)")
            db.execSQL("INSERT INTO playlist_drafts SELECT plan_id,playlist_id,base,draft,version,dirty,operation,status,error FROM newer_drafts")
            db.execSQL("DROP TABLE newer_drafts");db.version=6
        }
        OfflineStore(context,api).use {store->
            assertEquals(value.id,store.savedPlayback()!!.id);assertNull(store.history.resume(value))
            OfflineSync.send(store) {path,_,body->assertEquals("/history",path);assertEquals(legacyId,body!!.getString("event_id"));JSONObject()}
            assertTrue(store.outbox().isEmpty());put(store,value,body(store,value));assertNotNull(store.history.resume(value))
        }
    }
    @Test fun backlogUsesBoundedBatchesAndKeepsFollowingWork()=runBlocking {
        OfflineStore(context,api()).use {store->
            val value=saved(store)
            repeat(105) {val body=body(store,value);store.enqueue(body.getString("event_id"),body.getString("asset_id"),"history-progress",body)}
            var sent=0
            assertTrue(OfflineSync.send(store) {_,_,_->sent++;JSONObject()});assertEquals(100,sent)
            assertFalse(OfflineSync.send(store) {_,_,_->sent++;JSONObject()});assertEquals(105,sent)
        }
    }
    @Test fun olderCoreDefersNewProtocolWithoutDroppingItOrBlockingLegacyWrites()=runBlocking {
        OfflineStore(context,api()).use {store->
            val value=saved(store);put(store,value,body(store,value))
            val old=UUID.randomUUID().toString();store.enqueue(old,value.tracks[0].getString("id"),"history",JSONObject().put("event_id",old))
            assertFalse(OfflineSync.send(store,false) {path,_,_->assertEquals("/history",path);JSONObject()})
            assertEquals("history-progress",store.outbox().single().getString("kind"))
            assertFalse(OfflineSync.send(store,true) {path,_,_->assertEquals("/offline/history",path);JSONObject()})
            assertTrue(store.outbox().isEmpty())
        }
    }
}
