package org.musiccore.android

import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class QueueSyncTest {
    private fun state(version:Int=1, queueVersion:Int=2) = JSONObject()
        .put("id","session").put("version",version).put("queue_version",queueVersion).put("queue",org.json.JSONArray())

    @Test fun transportUpdatesKeepMediaItemsAndQueueHint() {
        val before=state();val after=state(version=3)
        assertEquals(QueueSync.revision(before),QueueSync.revision(after))
        assertEquals("known_queue_version=2",QueueSync.hint(before))
        assertTrue(QueueSync.reusable(before,after.put("queue",JSONObject.NULL)))
    }
    @Test fun missingOrDifferentQueueRequiresFetch() {
        val before=state();val changed=state(queueVersion=3).put("queue",JSONObject.NULL)
        assertFalse(QueueSync.reusable(before,changed))
        assertEquals("",QueueSync.hint(changed))
        assertFalse(QueueSync.reusable(null,changed))
        assertFalse(QueueSync.reusable(before,state().put("id","other")))
    }
    @Test fun legacyServerFallsBackToSessionVersion() {
        val old=state();old.remove("queue_version")
        assertEquals("",QueueSync.hint(old))
        assertEquals("legacy:1",QueueSync.revision(old))
        assertTrue(QueueSync.reusable(old,JSONObject(old.toString()).put("queue",JSONObject.NULL)))
    }
    @Test fun nativeTransportReusesOnlyMatchingCompleteQueue() {
        val old=state();val next=state(version=3).put("queue",JSONObject.NULL)
        assertSame(old.getJSONArray("queue"),QueueSync.attachNativeQueue(old,next))
        for(incoming in listOf(state(queueVersion=4),state().put("id","other"))){
            try{QueueSync.attachNativeQueue(old,incoming.put("queue",JSONObject.NULL));fail("must reject stale queue")}
            catch(_:IllegalStateException){}
        }
        try{QueueSync.attachNativeQueue(null,state().put("queue",JSONObject.NULL));fail("must resend full queue")}
        catch(_:IllegalStateException){}
    }
}
