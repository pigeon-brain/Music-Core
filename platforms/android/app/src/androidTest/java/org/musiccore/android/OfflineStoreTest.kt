package org.musiccore.android

import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

@RunWith(AndroidJUnit4::class)
class OfflineStoreTest {
    @Test fun savedOrderConflictAndSharedFileProtection() {
        // Test APK's private data, never the user's installed app storage.
        val context=InstrumentationRegistry.getInstrumentation().context
        val api=CoreApi(context);api.configure("https://offline-test.invalid");api.userId="test_"+UUID.randomUUID().toString()
        OfflineStore(context,api).use {store->
            val asset=UUID.randomUUID().toString();val hash=OfflineStore.sha256("original".toByteArray())
            val track=JSONObject().put("id",asset).put("sha256",hash).put("bytes",8)
                .put("metadata",JSONObject().put("title","fixture")).put("preferences",JSONObject().put("version",4).put("favorite",false).put("rating",0))
            store.file(hash).writeText("original");store.remember(track)
            val plan=store.savePlan(JSONObject().put("name","fixture").put("source",JSONObject().put("asset_ids",JSONArray().put(asset).put(asset))))
            val manifest=JSONObject().put("items",JSONArray().put(track)).put("order",JSONArray().put(asset).put(asset)).put("total_bytes",8)
            store.reserve(plan,manifest);store.trim();assertTrue(store.file(hash).exists())
            store.complete(plan,manifest);assertEquals(2,store.planTracks(plan).length());assertEquals(8L,store.usedBytes())
            store.editPreferences(asset,JSONObject().put("favorite",true))
            assertEquals(4,store.outbox().single().getJSONObject("body").getInt("expected_version"))
            assertThrows(IllegalArgumentException::class.java) {store.editPreferences(asset,JSONObject().put("rating",5))}
            OfflineStore.retain(hash);OfflineStore.retain(hash)
            store.deletePlan(plan);OfflineStore.release(hash);store.trim();assertTrue(store.file(hash).exists())
            OfflineStore.release(hash);store.trim();assertFalse(store.file(hash).exists())
        }
    }

    @Test fun changedSmartListCannotEvictTheLastCompleteRevisionToMakeRoom() {
        val context=InstrumentationRegistry.getInstrumentation().context
        val api=CoreApi(context);api.configure("https://offline-test.invalid");api.userId="test_"+UUID.randomUUID().toString()
        OfflineStore(context,api).use {store->
            store.config(JSONObject().put("max_bytes",50L*1024*1024).put("wifi_only",true))
            val plan=store.savePlan(JSONObject().put("name","smart fixture").put("source",JSONObject().put("playlist_id",UUID.randomUUID().toString())).put("automatic",true))
            fun manifest(hash:String)=JSONObject().put("items",JSONArray().put(JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",30L*1024*1024))).put("order",JSONArray())
            java.io.RandomAccessFile(store.file("a".repeat(64)),"rw").use {it.setLength(30L*1024*1024)}
            val first=manifest("a".repeat(64));store.complete(plan,first)
            assertThrows(IllegalArgumentException::class.java) {store.reserve(plan,manifest("b".repeat(64)))}
            assertEquals(first.toString(),store.plans().single().getJSONObject("manifest").toString())
            assertTrue(store.plans().single().isNull("pending_manifest"))
        }
    }
}
