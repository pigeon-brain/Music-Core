package org.musiccore.android

import android.content.Intent
import android.os.Looper
import androidx.media3.common.Player
import androidx.media3.common.SimpleBasePlayer
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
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
import org.robolectric.util.ReflectionHelpers
import java.io.File
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.time.Duration
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
class CoreOfflineReleaseTest {
    @Test fun destroyedServiceDropsDecoderQueueAfterCheckpointAndPublicResumptionRestoresIt()=runBlocking {
        val context=RuntimeEnvironment.getApplication()
        var requests=0
        val api=object:CoreApi(context) {
            override suspend fun request(path:String,method:String,body:JSONObject?,expectedOrigin:String?):JSONObject {
                requests++;error("Offline fixture must not contact Core: $path")
            }
        }.apply {configure("https://offline-release.invalid");userId="release_"+UUID.randomUUID()}
        val audio=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
            repeat(80000) {putShort((it%2000-1000).toShort())}
        }.array()
        val hash=OfflineStore.sha256(audio)
        lateinit var plan:String
        lateinit var scope:String
        lateinit var directory:File
        OfflineStore(context,api).use {store->
            scope=store.scope;directory=store.directory
            store.file(hash).writeBytes(audio)
            val track=JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",audio.size)
                .put("metadata",JSONObject().put("title","release fixture").put("duration",10)).also(store::remember)
            val order=JSONArray((0 until 5000).map {track.getString("id")})
            plan=store.savePlan(JSONObject().put("name","release").put("source",JSONObject().put("asset_ids",order)))
            store.complete(plan,JSONObject().put("items",JSONArray().put(track)).put("order",order))
        }
        PlaybackCache.settings(context,JSONObject().put("max_bytes",0).put("prefetch",false))
        var controller=Robolectric.buildService(CorePlaybackService::class.java).create()
        var service=controller.get()
        var destroyed=false
        ReflectionHelpers.setField(service,"api",api)
        fun decoder()=ReflectionHelpers.getField<ExoPlayer>(service,"decoder")
        fun adapter()=ReflectionHelpers.getField<OfflinePlayback>(service,"offline")
        fun controls()=ReflectionHelpers.getField<SimpleBasePlayer>(service,"controls")
        fun pump(done:()->Boolean) {
            val deadline=System.nanoTime()+15_000_000_000L
            while(!done() && System.nanoTime()<deadline) {
                shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(20));Thread.sleep(5)
            }
            assertTrue("Real offline service work did not finish",done())
        }
        val release=CountDownLatch(1)
        try {
            service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("offline-play",
                JSONObject().put("plan_id",plan).put("index",4999))),0,1)
            pump {decoder().mediaItemCount==5000 && decoder().isPlaying}
            assertEquals(4999,decoder().currentMediaItemIndex)
            val began=decoder().currentPosition
            pump {decoder().isPlaying && decoder().currentPosition>began+250}
            adapter().command("pause",JSONObject())
            adapter().command("repeat",JSONObject().put("repeat_mode","one"))
            adapter().command("shuffle",JSONObject().put("shuffled",true))
            val history=ReflectionHelpers.getField<ListenProgress>(adapter(),"history")
            val event=history.body.getString("event_id");val listened=history.millis/1000.0
            assertTrue(listened>0)
            OfflineWrites.read {}
            val entered=CountDownLatch(1)
            OfflineWrites.submit({},{entered.countDown();check(release.await(10,TimeUnit.SECONDS))})
            assertTrue(entered.await(5,TimeUnit.SECONDS))
            // The durable queue is complete, and late writes must use captured
            // position/history even after both service and decoder are cleared.
            adapter().command("seek",JSONObject().put("position",4.25))
            val heldDecoder=decoder();val heldAdapter=adapter();val heldControls=controls()
            assertEquals(5000,heldDecoder.currentTimeline.windowCount)
            assertEquals(5000,ReflectionHelpers.getField<List<*>>(heldDecoder,"mediaSourceHolderSnapshots").size)
            controller.destroy();destroyed=true
            assertTrue(heldDecoder.isReleased)
            assertTrue(heldAdapter.playlist.isEmpty())
            assertNull(ReflectionHelpers.getField<Any?>(service,"offline"))
            assertNull(ReflectionHelpers.getField<Any?>(service,"mediaSession"))
            assertEquals("Released decoder must drop its complete offline playlist",0,heldDecoder.mediaItemCount)
            assertTrue(heldDecoder.currentTimeline.isEmpty)
            assertTrue(ReflectionHelpers.getField<List<*>>(heldDecoder,"mediaSourceHolderSnapshots").isEmpty())
            assertEquals(0,heldControls.mediaItemCount)
            assertTrue(hash in OfflineStore.inUse)
            release.countDown();OfflineWrites.read {}
            assertFalse(hash in OfflineStore.inUse)
            OfflineStore(context,api).use {store->
                val saved=store.savedPlayback()!!
                assertEquals(5000,saved.tracks.size);assertEquals(4999,saved.index);assertEquals(4250L,saved.positionMs)
                assertEquals(Player.REPEAT_MODE_ONE,saved.repeat);assertTrue(saved.shuffled)
                val progress=store.history.resume(saved)!!
                assertEquals(event,progress.getString("event_id"));assertEquals(listened,progress.getDouble("listened_seconds"),0.0)
                assertArrayEquals(audio,store.file(hash).readBytes())
            }
            // Exercise the public Media3 resumption path on a new service. Its
            // single resume item restores all duplicate queue occurrences.
            controller=Robolectric.buildService(CorePlaybackService::class.java).create();service=controller.get();destroyed=false
            ReflectionHelpers.setField(service,"api",api)
            val resume=OfflineResumption.describe(context,api)
            controls().setMediaItems(resume.mediaItems,resume.startIndex,resume.startPositionMs)
            pump {decoder().mediaItemCount==5000 && decoder().playbackState==Player.STATE_READY}
            assertEquals(4999,decoder().currentMediaItemIndex);assertEquals(4250L,decoder().currentPosition)
            assertFalse(decoder().playWhenReady);assertEquals(Player.REPEAT_MODE_ONE,decoder().repeatMode);assertTrue(decoder().shuffleModeEnabled)
            assertEquals(event,ReflectionHelpers.getField<ListenProgress>(adapter(),"history").body.getString("event_id"))
            assertEquals(0,requests)
        } finally {
            release.countDown()
            if(!destroyed)controller.destroy()
            OfflineWrites.read {}
            PlaybackCache.resetForTest()
            check(directory.canonicalFile.parentFile==File(context.filesDir,"offline").canonicalFile && directory.name==scope)
            directory.deleteRecursively();context.deleteDatabase("offline-$scope.db")
            context.getSharedPreferences("offline-$scope",0).edit().clear().commit()
        }
    }
}
