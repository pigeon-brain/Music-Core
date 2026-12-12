package org.musiccore.android

import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import java.util.UUID

class CoreOfflineSelectionTest {
    private fun track(id:String,hash:String="a".repeat(64))=JSONObject().put("id",id).put("sha256",hash).put("bytes",400)
        .put("metadata",JSONObject().put("title","fixture").put("duration",180))
    @Test fun duplicateOccurrencesAndAbsolutePositionArePreserved() {
        val asset=UUID.randomUUID().toString();val a=UUID.randomUUID().toString();val b=UUID.randomUUID().toString()
        val state=JSONObject().put("current_entry_id",b).put("repeat_mode","all").put("shuffled",true)
            .put("queue",JSONArray().put(JSONObject().put("id",a).put("asset_id",asset).put("origin",JSONObject().put("kind","album")))
                .put(JSONObject().put("id",b).put("asset_id",asset).put("origin",JSONObject().put("kind","playlist"))))
        val resource=JSONObject().put("asset_id",asset).put("sha256","a".repeat(64)).put("bytes",400)
        val selected=CoreOfflineSelection.create(state,37250,resource){track(it)}!!
        assertEquals(37250L,selected.positionMs);assertEquals(1,selected.index);assertEquals(2,selected.repeat);assertTrue(selected.shuffled)
        assertEquals(listOf(a,b),selected.tracks.map {it.getString("core_entry_id")});assertEquals(listOf(0,1),selected.order)
        assertEquals("album",selected.tracks[0].getJSONObject("origin").getString("kind"))
        assertFalse(selected.tracks[1].has("origin"))
        assertNull(CoreOfflineSelection.create(state,37250,resource){track(it,"b".repeat(64))})
    }
    @Test fun missingNextIsNotSkippedAndPartialQueueDoesNotWrapAcrossTheMissingSong() {
        val first=UUID.randomUUID().toString();val missing=UUID.randomUUID().toString();val last=UUID.randomUUID().toString();val entry=UUID.randomUUID().toString()
        val state=JSONObject().put("current_entry_id",entry).put("repeat_mode","all").put("queue",JSONArray()
            .put(JSONObject().put("id",entry).put("asset_id",first)).put(JSONObject().put("id",UUID.randomUUID().toString()).put("asset_id",missing))
            .put(JSONObject().put("id",UUID.randomUUID().toString()).put("asset_id",last)))
        val resource=JSONObject().put("asset_id",first).put("sha256","a".repeat(64)).put("bytes",400)
        val selected=CoreOfflineSelection.create(state,1000,resource){if(it==missing)null else track(it)}!!
        assertEquals(listOf(first),selected.tracks.map {it.getString("id")});assertEquals(0,selected.repeat)
    }
}
