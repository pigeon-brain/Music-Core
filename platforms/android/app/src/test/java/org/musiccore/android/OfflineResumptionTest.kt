package org.musiccore.android

import android.app.Application
import android.content.Context
import android.content.Intent
import android.os.Looper
import android.view.KeyEvent
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.MediaBrowser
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
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.UUID
import java.util.concurrent.TimeUnit

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflineResumptionTest {
    private var liveService:CorePlaybackService?=null
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun fixture():CoreApi {
        val api=CoreApi(context).apply {configure("https://resume-offline.invalid");userId="test_"+UUID.randomUUID();sessionId="do-not-claim-core"}
        OfflineStore(context,api).use {store->
            val tracks=(0..1).map {i->
                val bytes=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
                    put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
                    putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
                }.array().also {it[it.lastIndex]=i.toByte()}
                val hash=OfflineStore.sha256(bytes);store.file(hash).writeBytes(bytes)
                JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",bytes.size)
                    .put("metadata",JSONObject().put("title","saved $i").put("artist",JSONArray().put("artist")).put("duration",10)).put("preferences",JSONObject().put("version",0)).also(store::remember)
            }
            val order=JSONArray(listOf(tracks[0].getString("id"),tracks[1].getString("id"),tracks[0].getString("id")))
            val plan=store.savePlan(JSONObject().put("name","resume fixture").put("source",JSONObject().put("asset_ids",order)))
            store.complete(plan,JSONObject().put("items",JSONArray(tracks)).put("order",order))
            store.savePlayback(SavedPlayback(UUID.randomUUID().toString(),plan,listOf(tracks[0],tracks[1],tracks[0]),listOf(1,2,0),2,3456,Player.REPEAT_MODE_ALL,true))
            api.resumeScope=store.scope
        }
        return api
    }
    private fun pump(done:()->Boolean) {
        val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(8)
        while(!done() && System.nanoTime()<deadline) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(10));Thread.sleep(5)}
        assertTrue("Media3 resumption timed out",done())
    }
    private fun <T> await(future:ListenableFuture<T>):T {pump {future.isDone};return future.get(1,TimeUnit.SECONDS)}
    private fun mediaKey(code:Int=KeyEvent.KEYCODE_MEDIA_PLAY,action:Int=KeyEvent.ACTION_DOWN)=Intent(Intent.ACTION_MEDIA_BUTTON).putExtra(Intent.EXTRA_KEY_EVENT,KeyEvent(action,code))
    private fun withBrowser(work:(MediaBrowser)->Unit) {
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create()
        liveService=controller.get()
        val browser=await(MediaBrowser.Builder(context,controller.get().sessions.single().token).buildAsync())
        try {work(browser)} finally {browser.release();controller.destroy();runBlocking {OfflineWrites.read {}}}
    }
    @Test fun metadataPreviewNeverChangesPlaybackAndUsesOnlyLocalQueue()=runBlocking {
        val api=fixture()
        val before=OfflineStore(context,api).use {it.savedPlayback()!!}
        val item=OfflineResumption.describe(context,api)
        assertEquals(1,item.mediaItems.size);assertEquals("saved 0",item.mediaItems.single().mediaMetadata.title.toString())
        assertEquals(3456L,item.startPositionMs);assertNull(item.mediaItems.single().localConfiguration)
        OfflineStore(context,api).use {store->
            assertEquals(before.id,store.savedPlayback()!!.id);assertEquals(before.positionMs,store.savedPlayback()!!.positionMs)
            assertTrue(store.outbox().isEmpty())
        }
        assertEquals("do-not-claim-core",api.sessionId)
    }
    @Test fun coldBrowserPlayRestoresEntireQueueDuplicatePositionAndModes() {
        val api=fixture()
        withBrowser {browser->
            assertEquals(0,browser.mediaItemCount);assertFalse(browser.playWhenReady)
            browser.play()
            pump {browser.mediaItemCount==3 && browser.currentMediaItemIndex==2 && browser.playWhenReady}
            browser.pause();pump {!browser.playWhenReady}
            assertEquals("saved 0",browser.mediaMetadata.title.toString())
            // Controller commands expose optimistic state before the asynchronous adapter acknowledges them.
            try {pump {browser.currentPosition in 3400L..5000L}}
            catch(failure:AssertionError) {error("browser=${browser.currentPosition} player=${liveService!!.sessions.single().player.currentPosition} state=${CorePlaybackService.offlineState}")}
            assertTrue("position=${browser.currentPosition}; state=${CorePlaybackService.offlineState}",browser.currentPosition in 3400L..5000L)
            assertEquals(Player.REPEAT_MODE_ALL,browser.repeatMode);assertTrue(browser.shuffleModeEnabled);assertNull(browser.playerError)
            assertEquals("do-not-claim-core",api.sessionId)
        }
        OfflineStore(context,api).use {assertEquals(listOf(1,2,0),it.savedPlayback()!!.order)}
    }
    @Test fun receiverStartsOnlyForPlayableResumeAndFiltersUpAndPauseKeys() {
        val api=fixture();val application=shadowOf(context as Application);val receiver=CoreMediaButtonReceiver()
        receiver.onReceive(context,mediaKey(action=KeyEvent.ACTION_UP));assertNull(application.nextStartedService)
        receiver.onReceive(context,mediaKey(KeyEvent.KEYCODE_MEDIA_PAUSE));assertNull(application.nextStartedService)
        receiver.onReceive(context,mediaKey());assertEquals(CorePlaybackService::class.java.name,application.nextStartedService.component!!.className)
        OfflineStore(context,api).use {store->store.config(JSONObject().put("max_bytes",store.maxBytes).put("wifi_only",true).put("system_resume_enabled",false))}
        receiver.onReceive(context,mediaKey());assertNull(application.nextStartedService)
        assertFalse(OfflineResumption.available(context,api))
    }
    @Test fun changedQueueAccountOrLastOutputCannotResumeOldSelection()=runBlocking {
        val api=fixture();val old=OfflineResumption.describe(context,api).mediaItems.single().mediaId
        OfflineStore(context,api).use {store->
            val saved=store.savedPlayback()!!;store.savePlayback(saved.copy(id=UUID.randomUUID().toString()))
            assertThrows(IllegalArgumentException::class.java) {OfflineResumption.validate(store,old,store.savedPlayback()!!.id)}
        }
        api.resumeScope="";assertFalse(OfflineResumption.available(context,api))
        try {OfflineResumption.describe(context,api);fail("Streaming must not revive old local queue")} catch(_:IllegalArgumentException) {}
        api.userId="other_"+UUID.randomUUID();assertFalse(OfflineResumption.available(context,api))
    }
    @Test fun missingNonCurrentFileFailsPlayWithoutFallingBackToCore() {
        val api=fixture()
        OfflineStore(context,api).use {store->store.file(store.savedPlayback()!!.tracks[1].getString("sha256")).delete()}
        assertTrue(OfflineResumption.available(context,api)) // Small receiver preview; full validation is asynchronous.
        assertFalse(OfflineResumption.available(context,api,true))
        withBrowser {browser->
            browser.play()
            pump {JSONObject(CorePlaybackService.offlineState).has("error")}
            shadowOf(Looper.getMainLooper()).idle()
            assertEquals(0,browser.mediaItemCount);assertFalse(browser.playWhenReady);assertEquals("do-not-claim-core",api.sessionId)
        }
    }
    @Test fun media3RecentItemQueryIsReadOnlyAndDisabledSettingRejectsIt() {
        val api=fixture()
        withBrowser {browser->
            val recent="androidx.media3.session.recent.root" // Media3 1.10.1's System UI recent-items root.
            val params=androidx.media3.session.MediaLibraryService.LibraryParams.Builder().setRecent(true).build()
            val result=await(browser.getChildren(recent,0,1,params))
            assertEquals(androidx.media3.session.LibraryResult.RESULT_SUCCESS,result.resultCode)
            assertEquals("saved 0",result.value!!.single().mediaMetadata.title.toString())
            assertEquals(0,browser.mediaItemCount);assertFalse(browser.playWhenReady)
            OfflineStore(context,api).use {store->
                assertEquals(3456L,store.savedPlayback()!!.positionMs)
                store.config(JSONObject().put("max_bytes",store.maxBytes).put("wifi_only",true).put("system_resume_enabled",false))
            }
            assertNotEquals(androidx.media3.session.LibraryResult.RESULT_SUCCESS,await(browser.getChildren(recent,0,1,params)).resultCode)
            assertEquals(0,browser.mediaItemCount)
        }
    }
    @Test fun receiverStartedServiceClosesForegroundStartWhenFileDisappears() {
        val api=fixture();val receiver=CoreMediaButtonReceiver();receiver.onReceive(context,mediaKey())
        val intent=shadowOf(context as Application).nextStartedService
        assertNotNull(intent)
        OfflineStore(context,api).use {store->store.file(store.savedPlayback()!!.tracks[1].getString("sha256")).delete()}
        val controller=Robolectric.buildService(CorePlaybackService::class.java,intent).create()
        try {
            controller.startCommand(0,1)
            pump {shadowOf(controller.get()).isStoppedBySelf}
            assertFalse(JSONObject(CorePlaybackService.offlineState).getBoolean("active"))
            assertEquals("do-not-claim-core",api.sessionId)
        } finally {controller.destroy();runBlocking {OfflineWrites.read {}}}
    }
}
