package org.musiccore.android

import android.content.Context
import android.os.Looper
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.*
import androidx.media3.session.MediaLibraryService.LibraryParams
import com.google.common.util.concurrent.ListenableFuture
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.util.UUID
import java.util.concurrent.TimeUnit
import java.nio.ByteBuffer
import java.nio.ByteOrder

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflineMediaLibraryTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun fixture():Pair<CoreApi,String> {
        val api=CoreApi(context).apply {configure("https://offline-only.invalid");userId="test_"+UUID.randomUUID();sessionId="server-queue-untouched"}
        val plan=OfflineStore(context,api).use {store->
            val rows=(0..1).map {i->
                val bytes=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
                    put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
                    putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
                }.array().also {it[it.lastIndex]=i.toByte()}
                val hash=OfflineStore.sha256(bytes);store.file(hash).writeBytes(bytes)
                JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",bytes.size)
                    .put("metadata",JSONObject().put("title","곡 $i").put("artist",JSONArray().put("가수")).put("album","앨범").put("duration",10))
                    .put("preferences",JSONObject().put("version",1)).also(store::remember)
            }
            val order=JSONArray().put(rows[0].getString("id")).put(rows[1].getString("id")).put(rows[0].getString("id"))
            val id=store.savePlan(JSONObject().put("name","저장 예제").put("source",JSONObject().put("asset_ids",order)))
            store.complete(id,JSONObject().put("items",JSONArray(rows)).put("order",order));id
        }
        return api to plan
    }
    private fun pumpUntil(done:()->Boolean) {
        val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(8)
        while(!done() && System.nanoTime()<deadline) {shadowOf(Looper.getMainLooper()).idle();Thread.sleep(5)}
        assertTrue("Media3 callback timed out",done())
    }
    private fun <T> await(future:ListenableFuture<T>):T {pumpUntil {future.isDone};return future.get(1,TimeUnit.SECONDS)}
    private fun withBrowser(listener:MediaBrowser.Listener=object:MediaBrowser.Listener {},work:(MediaBrowser)->Unit) {
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create()
        val service=controller.get()
        val browser=await(MediaBrowser.Builder(context,service.sessions.single().token).setListener(listener).buildAsync())
        try {work(browser)} finally {browser.release();controller.destroy();runBlocking {OfflineWrites.read {}}}
    }

    @Test fun browserCanBrowseResolveAndSearchSavedMusicWithoutCore() {
        fixture()
        withBrowser {browser->
            val root=await(browser.getLibraryRoot(null));assertEquals("root",root.value!!.mediaId)
            assertEquals(listOf("albums","playlists","offline"),await(browser.getChildren("root",0,10,null)).value!!.map {it.mediaId})
            assertTrue(await(browser.getChildren("root",Int.MAX_VALUE,100,null)).value!!.isEmpty())
            val folder=await(browser.getChildren("offline",0,10,null)).value!!.single()
            assertEquals("저장 예제",folder.mediaMetadata.title.toString())
            val rows=await(browser.getChildren(folder.mediaId,0,100,null));assertTrue(rows.params!!.isOffline);assertEquals(3,rows.value!!.size)
            val first=rows.value!![0];val duplicate=rows.value!![2]
            assertNotEquals(first.mediaId,duplicate.mediaId)
            assertEquals(OfflineMediaId.parse(first.mediaId).asset,OfflineMediaId.parse(duplicate.mediaId).asset)
            assertNull(first.localConfiguration)
            assertEquals(duplicate.mediaId,await(browser.getItem(duplicate.mediaId)).value!!.mediaId)
            val offline=LibraryParams.Builder().setOffline(true).build()
            assertEquals(listOf("offline"),await(browser.getChildren("root",0,10,offline)).value!!.map {it.mediaId})
            assertEquals(LibraryResult.RESULT_SUCCESS,await(browser.search("가수",offline)).resultCode)
            val found=await(browser.getSearchResult("가수",0,100,offline))
            assertEquals(2,found.value!!.size);assertTrue(found.params!!.isOffline)
        }
    }
    @Test fun selectedDuplicateBuildsWholeLocalQueueAndPrepareDoesNotAutoplay() {
        val (api,_)=fixture()
        withBrowser {browser->
            val folder=await(browser.getChildren("offline",0,10,null)).value!!.single()
            val selected=await(browser.getChildren(folder.mediaId,0,100,null)).value!![2]
            browser.setMediaItem(selected);browser.prepare()
            pumpUntil {browser.mediaItemCount==3 && browser.currentMediaItemIndex==2}
            assertNull(browser.playerError)
            assertFalse(browser.playWhenReady)
            assertEquals(2,OfflineMediaId.parse(browser.currentMediaItem!!.mediaId).index)
            assertEquals("server-queue-untouched",api.sessionId)
            browser.seekTo(0,0);pumpUntil {browser.currentMediaItemIndex==0};assertFalse(browser.playWhenReady)
            browser.seekTo(2,0);pumpUntil {browser.currentMediaItemIndex==2};assertFalse(browser.playWhenReady)
            browser.repeatMode=Player.REPEAT_MODE_ALL;browser.shuffleModeEnabled=true
            pumpUntil {browser.repeatMode==Player.REPEAT_MODE_ALL && browser.shuffleModeEnabled}
            // No audible output is attempted: use media-session control against a paused local queue.
            browser.seekToPreviousMediaItem();pumpUntil {browser.currentMediaItemIndex!=2}
            val search=MediaItem.Builder().setRequestMetadata(MediaItem.RequestMetadata.Builder().setSearchQuery("곡 1").build()).build()
            browser.setMediaItem(search);browser.prepare()
            pumpUntil {browser.currentMediaItem?.mediaMetadata?.title?.toString()=="곡 1" && browser.mediaItemCount==3}
            assertFalse(browser.playWhenReady);assertEquals(1,OfflineMediaId.parse(browser.currentMediaItem!!.mediaId).index)
            assertNull(browser.playerError)
        }
    }
    @Test fun staleOrForeignAccountIdsFailInsteadOfPlayingAnotherSong()=runBlocking {
        val (api,plan)=fixture();val library=OfflineMediaLibrary(context,api)
        val folder=library.children("offline",0,100).single().mediaId
        val original=library.children(folder,0,100)[2].mediaId
        OfflineStore(context,api).use {store->
            val tracks=store.planTracks(plan);store.complete(plan,JSONObject().put("items",tracks).put("order",JSONArray().put(tracks.getJSONObject(1).getString("id"))))
        }
        try {library.item(original);fail("stale selection accepted")} catch(_:IllegalArgumentException) {}
        api.userId="other_"+UUID.randomUUID()
        assertTrue(library.children("offline",0,100).isEmpty())
        try {library.children(folder,0,100);fail("foreign account accepted")} catch(_:IllegalArgumentException) {}
    }
    @Test fun malformedAndOverflowingPagesAreBounded() {
        assertEquals(Int.MAX_VALUE,OfflineMediaLibrary.pageOffset(Int.MAX_VALUE,Int.MAX_VALUE))
        assertThrows(IllegalArgumentException::class.java) {OfflineMediaLibrary.pageOffset(-1,100)}
        assertThrows(IllegalArgumentException::class.java) {OfflineMediaLibrary.pageOffset(0,0)}
        assertThrows(IllegalArgumentException::class.java) {OfflineMediaId.parse("offline-track:../../private")}
    }
    @Test fun batchedCatalogLoadPreservesOrderAndExcludesUnavailableFile()=runBlocking {
        val (api,plan)=fixture()
        OfflineStore(context,api).use {store->
            val base=store.planTracks(plan).getJSONObject(0)
            val removedBytes="missing after publication".toByteArray();val removedHash=OfflineStore.sha256(removedBytes)
            store.file(removedHash).writeBytes(removedBytes)
            val tracks=(0 until 1001).map {i->JSONObject(base.toString()).put("id",UUID.randomUUID().toString()).apply {
                getJSONObject("metadata").put("title","곡 $i")
                if(i==500) put("sha256",removedHash).put("bytes",removedBytes.size)
            }.also(store::remember)}
            val order=JSONArray(tracks.map {it.getString("id")}+tracks[0].getString("id"))
            store.complete(plan,JSONObject().put("items",JSONArray(tracks)).put("order",order))
            assertTrue(store.file(removedHash).delete())
            val began=System.nanoTime();val loaded=store.planTracks(plan);val elapsed=(System.nanoTime()-began)/1e6
            assertEquals(1001,loaded.length());assertEquals(loaded.getJSONObject(0).getString("id"),loaded.getJSONObject(1000).getString("id"))
            assertEquals("곡 501",loaded.getJSONObject(500).getJSONObject("metadata").getString("title"))
            println("OFFLINE_BROWSER_1001 catalog_ms=$elapsed")
        }
    }
    @Test fun downloadedPlanChangesNotifySubscribedBrowser() {
        val (api,plan)=fixture();val notifications=mutableListOf<String>()
        val listener=object:MediaBrowser.Listener {
            override fun onChildrenChanged(browser:MediaBrowser,parentId:String,itemCount:Int,params:LibraryParams?) {notifications.add(parentId)}
        }
        withBrowser(listener) {browser->
            assertEquals(LibraryResult.RESULT_SUCCESS,await(browser.subscribe("offline",null)).resultCode)
            pumpUntil {notifications.contains("offline")};notifications.clear()
            OfflineStore(context,api).use {store->
                val original=store.plans().first {it.getString("id")==plan}
                store.savePlan(JSONObject().put("name","변경된 저장 목록").put("source",original.getJSONObject("source")))
            }
            shadowOf(Looper.getMainLooper()).idle();shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(600))
            pumpUntil {notifications.contains("offline")}
            assertEquals("변경된 저장 목록",await(browser.getChildren("offline",0,10,null)).value!!.single().mediaMetadata.title.toString())
        }
    }
}
