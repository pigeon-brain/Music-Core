package org.musiccore.android

import android.content.Context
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
class OfflineSmartPlaylistTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun api()=CoreApi(context).apply {configure("https://smart-playlist.invalid");userId="test_"+UUID.randomUUID()}
    private fun definition(name:String="Smart",limit:Int=20)=JSONObject().put("name",name).put("kind","SMART").put("entries",JSONArray())
        .put("sort_by","year").put("limit",limit).put("rule",JSONObject("""{"kind":"all","children":[{"kind":"condition","field":"genre","op":"eq","value":"Jazz"},{"kind":"not","children":[{"kind":"condition","field":"title","op":"contains","value":"skip"}]}]}"""))
    private fun server(row:JSONObject,op:JSONObject)=JSONObject(op.toString()).put("id",row.getString("id")).put("version",op.getInt("expected_version")+1)
    private fun stored(store:OfflineStore):Pair<String,JSONObject> {
        val asset=UUID.randomUUID().toString();val content=asset.toByteArray();val hash=OfflineStore.sha256(content)
        val track=JSONObject().put("id",asset).put("sha256",hash).put("bytes",content.size).put("metadata",JSONObject().put("title","Cached Jazz"))
        store.file(hash).writeBytes(content);store.remember(track)
        val id=UUID.randomUUID().toString();val source=definition().put("id",id).put("version",7)
        val plan=store.savePlan(JSONObject().put("name","Smart").put("source",JSONObject().put("playlist_id",id)).put("automatic",true))
        val manifest=JSONObject().put("source",source).put("order",JSONArray().put(asset).put(asset)).put("items",JSONArray().put(track))
            .put("total_bytes",content.size).put("unavailable",JSONArray())
        store.complete(plan,manifest);store.playlists.observe(plan,source)
        return plan to manifest
    }
    @Test fun editedRulesPersistWhilePreviousDownloadedResultRemainsPlayableAndPinned() {
        val api=api();lateinit var plan:String;lateinit var original:JSONObject
        OfflineStore(context,api).use {store->
            val pair=stored(store);plan=pair.first;original=pair.second
            val before=store.playlists.open(plan)
            val changed=definition("Offline rules",40).put("sort_by","title")
            store.playlists.save(plan,before.getInt("version"),changed)
            store.playlists.observe(plan,JSONObject(original.getJSONObject("source").toString()).put("version",8).put("name","Remote"))
            assertNull(store.playlists.order(plan));assertEquals(2,store.planTracks(plan).length())
            store.trim();assertNotNull(store.cached(original.getJSONArray("order").getString(0)))
            assertEquals(7,store.playlists.open(plan).getJSONObject("base").getInt("version"))
            assertThrows(IllegalArgumentException::class.java) {store.deletePlan(plan)}
        }
        OfflineStore(context,api).use {store->
            val restored=store.playlists.open(plan)
            assertEquals("Offline rules",restored.getJSONObject("draft").getString("name"));assertEquals(40,restored.getJSONObject("draft").getInt("limit"))
            assertEquals(2,store.planTracks(plan).length());assertTrue(store.snapshot().getJSONArray("plans").getJSONObject(0).getBoolean("editable"))
        }
    }
    @Test fun smartCreationLostResponseAndEditsInFlightUseImmutableOperation()=runBlocking {
        val api=api();lateinit var plan:String;lateinit var original:String
        OfflineStore(context,api).use {store->
            var row=store.playlists.newPlaylist(definition());plan=row.getString("plan_id")
            assertEquals(0,store.planTracks(plan).length())
            val first=store.playlists.begin(plan)!!;assertEquals("SMART",first.getString("kind"));assertEquals(0,first.getInt("expected_version"))
            row=store.playlists.save(plan,row.getInt("version"),definition("While sending",45))
            assertEquals(first.toString(),store.playlists.begin(plan).toString())
            store.playlists.acknowledge(plan,first.getString("operation_id"),server(row,first))
            assertEquals(45,store.playlists.open(plan).getJSONObject("draft").getInt("limit"))
            val next=store.playlists.begin(plan)!!;assertEquals(1,next.getInt("expected_version"));original=next.toString()
            try {store.playlists.sync {_,_,_->throw IOException("lost")};fail()} catch(_:IOException) {}
        }
        OfflineStore(context,api).use {store->
            assertEquals(original,store.playlists.begin(plan).toString())
            assertFalse(store.playlists.sync {_,_,op->server(store.playlists.open(plan),op!!)})
            assertEquals("clean",store.playlists.open(plan).getString("status"));assertEquals(0,store.planTracks(plan).length())
        }
    }
    @Test fun jsonObjectKeyOrderDoesNotCreateDirtyEditButRuleArrayOrderIsRetained() {
        OfflineStore(context,api()).use {store->
            val (plan,_)=stored(store);val row=store.playlists.open(plan);val draft=row.getJSONObject("draft")
            val rule=draft.getJSONObject("rule");draft.put("rule",JSONObject().put("children",rule.getJSONArray("children")).put("kind","all"))
            val after=store.playlists.save(plan,row.getInt("version"),draft)
            assertEquals(row.getInt("version"),after.getInt("version"));assertFalse(store.playlists.pending(plan))
            val children=rule.getJSONArray("children");draft.getJSONObject("rule").put("children",JSONArray().put(children.getJSONObject(1)).put(children.getJSONObject(0)))
            assertEquals("pending",store.playlists.save(plan,after.getInt("version"),draft).getString("status"))
        }
    }
    @Test fun smartConflictChoicesRequireReviewedVersionAndPreserveDefinitionsOnCopy()=runBlocking {
        OfflineStore(context,api()).use {store->
            val row=store.playlists.newPlaylist(definition("Local",17));val plan=row.getString("plan_id")
            store.playlists.sync {_,_,_->throw CoreApi.Failure(409,"changed")}
            val old=store.playlists.open(plan);val remote=definition("Remote",88).put("id",old.getString("id")).put("version",3).put("sort_by","artist")
            try {store.playlists.resolve(plan,old.getInt("version"),"local",2){remote};fail()} catch(_:IllegalArgumentException) {}
            try {store.playlists.resolve(plan,old.getInt("version"),"local",3){JSONObject(remote.toString()).put("kind","STATIC")};fail()} catch(_:IllegalArgumentException) {}
            val copy=store.playlists.newPlaylist(old.getJSONObject("draft"));assertEquals("SMART",copy.getJSONObject("draft").getString("kind"))
            val rebased=store.playlists.resolve(plan,old.getInt("version"),"local",3){remote}
            assertEquals(17,rebased.getJSONObject("draft").getInt("limit"));assertEquals(3,store.playlists.begin(plan)!!.getInt("expected_version"))
            store.playlists.sync {_,_,_->throw CoreApi.Failure(409,"changed again")}
            val fresh=store.playlists.open(plan)
            val accepted=store.playlists.resolve(plan,fresh.getInt("version"),"server",3){remote}
            assertEquals(88,accepted.getJSONObject("draft").getInt("limit"));assertEquals("artist",accepted.getJSONObject("draft").getString("sort_by"))
            assertFalse(store.playlists.pending(plan));assertNull(store.playlists.order(plan))
        }
    }
    @Test fun accountChangeAfterCommitResponseCannotAcknowledgeWrongScope()=runBlocking {
        val api=api()
        OfflineStore(context,api).use {store->
            val row=store.playlists.newPlaylist(definition());val plan=row.getString("plan_id")
            try {store.playlists.sync {_,_,op->api.userId="other";server(row,op!!)};fail()} catch(_:IllegalArgumentException) {}
            assertTrue(store.playlists.pending(plan));assertEquals(0,store.playlists.open(plan).getJSONObject("base").getInt("version"))
        }
    }
    @Test fun legacyStaticOperationKeepsExactPayloadAfterReopenAndSmartRefreshIsAdditive() {
        val api=api();lateinit var plan:String;lateinit var op:String
        OfflineStore(context,api).use {store->
            val row=store.playlists.newPlaylist(JSONObject().put("name","Legacy").put("entries",JSONArray()));plan=row.getString("plan_id")
            op=store.playlists.begin(plan).toString();assertFalse(JSONObject(op).has("kind"))
        }
        OfflineStore(context,api).use {store->
            assertEquals(op,store.playlists.begin(plan).toString())
            val row=store.playlists.open(plan);store.playlists.acknowledge(plan,JSONObject(op).getString("operation_id"),server(row,JSONObject(op)).put("kind","STATIC"))
            store.playlists.observe(plan,definition().put("id",row.getString("id")).put("version",2))
            assertEquals("SMART",store.playlists.open(plan).getJSONObject("draft").getString("kind"));assertNull(store.playlists.order(plan))
        }
    }
}
