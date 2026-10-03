package org.musiccore.android

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Color
import android.os.Looper
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.UUID

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class OfflinePlayerRetentionTest {
    @Test fun realDecoderKeepsOnlyCurrentThumbnailAndCloseReleasesAdapterGraphAndPins()=runBlocking {
        val context=RuntimeEnvironment.getApplication()
        val api=CoreApi(context).apply {configure("https://retention-fixture.invalid");userId="retention_"+UUID.randomUUID()}
        val audio=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
        }.array().also {it[it.lastIndex]=71}
        val hash=OfflineStore.sha256(audio)
        lateinit var plan:String
        OfflineStore(context,api).use {store->
            store.file(hash).writeBytes(audio)
            val tracks=(0..2).map {i->
                JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",audio.size)
                    .put("metadata",JSONObject().put("title","track $i").put("duration",10)).also {track->
                        store.remember(track)
                        val bitmap=Bitmap.createBitmap(2048,1024,Bitmap.Config.ARGB_8888)
                        bitmap.eraseColor(listOf(Color.RED,Color.GREEN,Color.BLUE)[i])
                        val encoded=java.io.ByteArrayOutputStream().use {out->bitmap.compress(Bitmap.CompressFormat.PNG,100,out);out.toByteArray()};bitmap.recycle()
                        store.extras.put(track.getString("id"),hash,"artwork",encoded,"image/png",OfflineStore.sha256(encoded))
                    }
            }
            val order=JSONArray((0 until 5000).map {tracks[it%3].getString("id")})
            plan=store.savePlan(JSONObject().put("name","retention").put("source",JSONObject().put("asset_ids",order)))
            store.complete(plan,JSONObject().put("items",JSONArray(tracks)).put("order",order))
        }
        val player=ExoPlayer.Builder(context).setLoadControl(AudioBufferPolicy.create()).build()
        val adapter=OfflinePlayback(context,api,player) {MediaMetadata.Builder().setTitle(it.getJSONObject("metadata").getString("title")).build()}
        fun pump(done:()->Boolean) {
            val until=System.nanoTime()+15_000_000_000L
            while(!done() && System.nanoTime()<until) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(20));Thread.sleep(5)}
            assertTrue("Native decoder/artwork work did not finish",done())
        }
        fun artwork(index:Int)=adapter.playlist.getOrNull(index)?.mediaItem?.mediaMetadata?.artworkData
        val field=OfflinePlayback::class.java.getDeclaredField("artworkJob").apply {isAccessible=true}
        var jobAfterPosition:Any?=null;var pairedCallbacks=0
        try {
            adapter.start(plan,playWhenReady=false)
            pump {artwork(0)!=null && player.playbackState==Player.STATE_READY}
            player.addListener(object:Player.Listener {
                override fun onPositionDiscontinuity(old:Player.PositionInfo,new:Player.PositionInfo,reason:Int) {
                    if(old.mediaItemIndex!=new.mediaItemIndex)jobAfterPosition=field.get(adapter)
                }
                override fun onMediaItemTransition(item:MediaItem?,reason:Int) {
                    jobAfterPosition?.let {assertSame("Both Media3 callbacks must share one pending decode",it,field.get(adapter));pairedCallbacks++}
                    jobAfterPosition=null
                }
            })
            for(index in listOf(1,2,0,2500,4999,1234,6,100,201)) {
                adapter.command("select",JSONObject().put("index",index).put("play_when_ready",false))
                pump {artwork(index)!=null && player.currentMediaItemIndex==index}
                val images=adapter.playlist.mapNotNull {it.mediaItem.mediaMetadata.artworkData}
                assertEquals(5000,adapter.playlist.size);assertEquals(1,images.size);assertTrue(images.single().size<=256*1024)
                val bitmap=BitmapFactory.decodeByteArray(images.single(),0,images.single().size)
                assertTrue(bitmap.width<=512 && bitmap.height<=512);bitmap.recycle()
                assertNull(player.currentMediaItem!!.mediaMetadata.artworkData)
            }
            assertTrue(pairedCallbacks>0)
            adapter.command("play",JSONObject());pump {player.isPlaying}
            val began=player.currentPosition;pump {player.currentPosition>began+250 && player.isPlaying}
            adapter.command("pause",JSONObject())
            assertTrue(hash in OfflineStore.inUse)
            // Hold the real ordered writer so checkpoint/position closures run
            // only after close has cleared rows and history on the main thread.
            val entered=java.util.concurrent.CountDownLatch(1);val release=java.util.concurrent.CountDownLatch(1)
            OfflineWrites.submit({},{entered.countDown();check(release.await(10,java.util.concurrent.TimeUnit.SECONDS))})
            assertTrue(entered.await(5,java.util.concurrent.TimeUnit.SECONDS))
            try {
                adapter.command("select",JSONObject().put("index",4999).put("play_when_ready",false))
                adapter.close()
                assertTrue(adapter.playlist.isEmpty());assertEquals(0,adapter.snapshot().getInt("count"));assertTrue(adapter.snapshot().isNull("track"))
                assertEquals(5000,player.mediaItemCount) // Decoder ownership is unchanged by adapter cleanup.
                assertTrue(hash in OfflineStore.inUse) // Pins survive until journal work and close drain.
                try {adapter.start(null,playWhenReady=false);fail("Closed adapters must reject reuse before acquiring pins")}
                catch(_:IllegalStateException) {}
            } finally {release.countDown()}
            OfflineWrites.read {}
            pump {adapter.playlist.isEmpty()}
            assertFalse(hash in OfflineStore.inUse)
            OfflineStore(context,api).use {store->
                val saved=store.savedPlayback()!!
                assertEquals(5000,saved.tracks.size);assertEquals(4999,saved.index)
                assertArrayEquals(audio,store.file(hash).readBytes())
            }
            // A new adapter restores after the old graph and pins have been released.
            val resumed=OfflinePlayback(context,api,player) {MediaMetadata.Builder().setTitle("resumed").build()}
            try {resumed.start(null,playWhenReady=false);assertEquals(4999,player.currentMediaItemIndex);assertEquals(5000,player.mediaItemCount)}
            finally {resumed.close();OfflineWrites.read {}}
        } finally {adapter.close();player.release();OfflineWrites.read {}}
    }
}
