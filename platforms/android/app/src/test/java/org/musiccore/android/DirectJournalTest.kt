package org.musiccore.android

import org.junit.Test
import org.junit.Assert.*
import org.json.JSONObject
import org.json.JSONArray
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class DirectJournalTest {
    private class Snapshot:JSONObject() {
        var serializations=0
        override fun toString():String {serializations++;return super.toString()}
    }
    @Test fun transportUpdatesDoNotRewrite5000ItemsAndRestartRestoresLatestControl() {
        val context=RuntimeEnvironment.getApplication();context.deleteDatabase("direct-player.sqlite")
        val state=Snapshot().apply {
            put("id","A");put("queue_version",1);put("transport_revision",1);put("seek_revision",1)
            put("queue",JSONArray((0 until 5000).map {JSONObject().put("id","entry-$it").put("track",JSONObject().put("metadata",JSONObject().put("title","track $it").put("duration",180))) }))
            put("current_entry_id","entry-0");put("repeat_mode","off");put("desired_state","paused");put("desired_position",0.0)
        }
        DirectJournal(context).use {j->
            j.save("A",state)
            val original=j.readableDatabase.rawQuery("SELECT body FROM queues WHERE scope='A'",null).use {it.moveToFirst();it.getString(0)}
            repeat(200) {step->
                state.put("transport_revision",step+50).put("seek_revision",step).put("current_entry_id","entry-$step").put("repeat_mode","all").put("desired_state","playing").put("desired_position",step/4.0)
                state.put("version",step+2).put("playback_id","playback-$step").put("reported_sequence",step+1)
                j.save("A",state,rewriteQueue=false)
            }
            assertEquals(1,state.serializations)
            j.readableDatabase.rawQuery("SELECT body FROM queues WHERE scope='A'",null).use {it.moveToFirst();assertEquals(original,it.getString(0))}
            j.position("A","entry-4999",98.5,"one","playing")
        }
        DirectJournal(context).use {j->
            val restored=j.queue("A")!!
            assertEquals(5000,restored.getJSONArray("queue").length())
            assertEquals("entry-4999",restored.getJSONObject("current").getString("id"))
            assertEquals(249,restored.getInt("transport_revision"));assertEquals(199,restored.getInt("seek_revision"))
            assertEquals(201,restored.getInt("version"));assertEquals("playback-199",restored.getString("playback_id"));assertEquals(200,restored.getInt("reported_sequence"))
            assertEquals(98.5,restored.getDouble("desired_position"),0.0);assertEquals("one",restored.getString("repeat_mode"));assertEquals("paused",restored.getString("desired_state"))
            state.put("queue_version",2).put("native_limit_kbps",320)
            j.save("A",state,rewriteQueue=true);assertEquals(2,state.serializations)
            assertEquals(320,j.queue("A")!!.getInt("native_limit_kbps"))
            // A missing durable row must be rebuilt, even if the caller reused its native queue.
            j.save("B",state,rewriteQueue=false);assertEquals(3,state.serializations);assertEquals(5000,j.queue("B")!!.getJSONArray("queue").length())
        }
        context.deleteDatabase("direct-player.sqlite")
    }
    @Test fun versionOneUpgradePreservesQueueProgressAndPendingEvents() {
        val context=RuntimeEnvironment.getApplication();context.deleteDatabase("direct-player.sqlite")
        val legacy=object:android.database.sqlite.SQLiteOpenHelper(context,"direct-player.sqlite",null,1) {
            override fun onCreate(db:android.database.sqlite.SQLiteDatabase) {
                db.execSQL("CREATE TABLE queues(scope TEXT PRIMARY KEY,body TEXT,current TEXT,position REAL,mode TEXT,desired TEXT)")
                db.execSQL("CREATE TABLE progress(scope TEXT PRIMARY KEY,entry TEXT,body TEXT)")
                db.execSQL("CREATE TABLE counts(scope TEXT,asset TEXT,count INTEGER,last INTEGER,PRIMARY KEY(scope,asset))")
                db.execSQL("CREATE TABLE events(id TEXT PRIMARY KEY,scope TEXT,asset TEXT,time INTEGER,count INTEGER,sent INTEGER DEFAULT 0,shown INTEGER DEFAULT 0)")
            }
            override fun onUpgrade(db:android.database.sqlite.SQLiteDatabase,old:Int,new:Int) {}
        }
        val queue=JSONObject().put("id","A").put("queue_version",7).put("transport_revision",12).put("seek_revision",3)
            .put("queue",JSONArray().put(JSONObject().put("id","entry")))
        legacy.use {h->
            h.writableDatabase.execSQL("INSERT INTO queues VALUES(?,?,?,?,?,?)",arrayOf<Any>("A",queue.toString(),"entry",42.25,"all","playing"))
            h.writableDatabase.execSQL("INSERT INTO progress VALUES('A','entry','{\"listened_seconds\":12.5}')")
            h.writableDatabase.execSQL("INSERT INTO events(id,scope,asset,time,count) VALUES('pending','A','song',1700000000000,2)")
        }
        DirectJournal(context).use {j->
            assertEquals(2,j.readableDatabase.version)
            val restored=j.queue("A")!!;assertEquals(12,restored.getInt("transport_revision"));assertEquals(3,restored.getInt("seek_revision"))
            assertEquals(42.25,restored.getDouble("desired_position"),0.0);assertEquals("paused",restored.getString("desired_state"));assertEquals(12.5,j.resume("A","entry")!!.getDouble("listened_seconds"),0.0)
            assertEquals(1,j.pending("A"));assertEquals(1700000000000,j.events("A").getJSONObject(0).getLong("time"))
            restored.put("transport_revision",13).put("seek_revision",4);j.save("A",restored,rewriteQueue=false)
        }
        DirectJournal(context).use {j->assertEquals(13,j.queue("A")!!.getInt("transport_revision"));assertEquals(1,j.pending("A"))}
        context.deleteDatabase("direct-player.sqlite")
    }
    @Test fun retryAndUiDeliveryKeepOneListenAfterRestartAndPruning() {
        val context=RuntimeEnvironment.getApplication();context.deleteDatabase("direct-player.sqlite")
        val body=JSONObject().put("event_id","one-listen").put("asset_id","same-song-id").put("entry","queue-entry").put("time",1700000000000L)
        DirectJournal(context).use {j->assertTrue(j.record("A",body,25));assertFalse(j.record("A",body,25));assertEquals(1,j.pending("A"));assertEquals(0,j.pending("B"));assertEquals(26,j.events("A").getJSONObject(0).getInt("count"))}
        DirectJournal(context).use {j->assertEquals(1700000000000L,j.events("A").getJSONObject(0).getLong("time"));j.ack("A",JSONArray().put("one-listen"));assertEquals(0,j.pending("A"));assertEquals(1,j.events("A",true).length());j.ack("A",JSONArray().put("one-listen"),true);assertEquals(0,j.events("A",true).length());assertFalse(j.record("A",JSONObject(body.toString()).put("submitted",false),25));
            assertTrue(j.record("B",JSONObject(body.toString()).put("event_id","B-listen").put("submitted",false),2));assertEquals(3,j.events("B").getJSONObject(0).getInt("count"));}
        context.deleteDatabase("direct-player.sqlite")
    }
    @Test fun savedQueueRestoresPositionPausedWithoutChangingQueueOrRepeat() {
        val context=RuntimeEnvironment.getApplication();context.deleteDatabase("direct-player.sqlite")
        DirectJournal(context).use {j->val q=JSONObject().put("id","A").put("queue",JSONArray().put(JSONObject().put("id","first")).put(JSONObject().put("id","second"))).put("current_entry_id","first").put("repeat_mode","off").put("desired_state","playing").put("desired_position",0.0)
            j.save("A",q);j.position("A","second",41.25,"all","playing")}
        DirectJournal(context).use {j->val s=j.queue("A")!!;assertEquals("second",s.getString("current_entry_id"));assertEquals(41.25,s.getDouble("desired_position"),0.001);assertEquals("paused",s.getString("desired_state"));assertEquals("all",s.getString("repeat_mode"));assertEquals(2,s.getJSONArray("queue").length());assertNull(j.queue("B"))}
        context.deleteDatabase("direct-player.sqlite")
    }
}
