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
