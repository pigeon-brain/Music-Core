package org.musiccore.android

import android.content.Context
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
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.UUID

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
class OfflinePlaybackTest {
    @Test fun realPlayerPartialListenSurvivesResumeAndDuplicateQueueItemsHaveDifferentEvents()=runBlocking {
        val context:Context=RuntimeEnvironment.getApplication()
        val api=CoreApi(context).apply {configure("https://listen-real-player.invalid");userId="listen_"+UUID.randomUUID()}
        val bytes=ByteBuffer.allocate(640044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(640036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(640000)
        }.array()
        lateinit var plan:String
        OfflineStore(context,api).use {store->
            val hash=OfflineStore.sha256(bytes);store.file(hash).writeBytes(bytes)
            val track=JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",bytes.size)
                .put("metadata",JSONObject().put("title","listen fixture").put("duration",40.0)).also(store::remember)
            val order=JSONArray().put(track.getString("id")).put(track.getString("id"))
            plan=store.savePlan(JSONObject().put("name","listen").put("source",JSONObject().put("asset_ids",order)))
            store.complete(plan,JSONObject().put("items",JSONArray().put(track)).put("order",order))
        }
        fun player()=ExoPlayer.Builder(context).build()
        fun adapter(p:ExoPlayer)=OfflinePlayback(context,api,p) {MediaMetadata.Builder().setTitle("listen").build()}
        fun pump(p:ExoPlayer,a:OfflinePlayback,done:()->Boolean) {
            val until=System.nanoTime()+15_000_000_000
            while(!done() && System.nanoTime()<until) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(20));a.tick();Thread.sleep(10)}
            assertTrue("Player did not reach expected position: ${p.currentPosition}",done())
        }
        suspend fun journal():JSONObject=OfflineWrites.read {OfflineStore(context,api).use {it.history.resume(it.savedPlayback()!!)!!}}
        var p=player();var a=adapter(p)
        lateinit var paused:JSONObject
        try {
            val began=android.os.SystemClock.elapsedRealtime()
            a.start(plan);pump(p,a) {p.isPlaying}
            val firstSample=p.currentPosition
            pump(p,a) {p.currentPosition>=firstSample+3500 && p.isPlaying}
            a.command("pause",JSONObject());paused=journal()
            val actual=paused.getDouble("listened_seconds")
            assertTrue("A playing sample must be persisted: $paused",actual>0)
            assertTrue(actual<=(android.os.SystemClock.elapsedRealtime()-began)/1000.0+.1)
            assertTrue(paused.getDouble("listened_seconds")<20.0) // below count threshold, still durable
            shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10));a.tick()
            a.command("seek",JSONObject().put("position",30.0))
            assertEquals(paused.getDouble("listened_seconds"),journal().getDouble("listened_seconds"),.1)
        } finally {a.close();p.release();OfflineWrites.read {}}
        p=player();a=adapter(p)
        try {
            a.start(null,playWhenReady=false)
            val resumed=journal();assertEquals(paused.getString("event_id"),resumed.getString("event_id"))
            assertEquals(paused.getDouble("listened_seconds"),resumed.getDouble("listened_seconds"),.1)
            assertEquals(30000L,p.currentPosition)
            a.command("play",JSONObject());pump(p,a) {p.currentPosition>=33000 && p.isPlaying}
            a.command("pause",JSONObject())
            assertEquals(resumed.getString("event_id"),journal().getString("event_id"))
            assertTrue("Resumed listen must accumulate",journal().getDouble("listened_seconds")>resumed.getDouble("listened_seconds"))
            a.command("select",JSONObject().put("index",1).put("play_when_ready",false))
            val next=journal();assertNotEquals(resumed.getString("event_id"),next.getString("event_id"))
            assertEquals(0.0,next.getDouble("listened_seconds"),0.0)
            assertEquals(1,p.currentMediaItemIndex)
            a.command("repeat",JSONObject().put("repeat_mode","one"))
            a.command("seek",JSONObject().put("position",39.8));a.command("play",JSONObject())
            pump(p,a) {p.currentPosition<3000 && p.isPlaying}
            val repeated=journal();assertNotEquals(next.getString("event_id"),repeated.getString("event_id"))
            assertEquals(1,p.currentMediaItemIndex)
        } finally {a.close();p.release();OfflineWrites.read {}}
    }

    @Test fun actualAdapterRestoresLocalUrisDuplicateIndexPositionAndShuffleWithoutCoreQueue()=runBlocking {
        val context:Context=RuntimeEnvironment.getApplication()
        val api=CoreApi(context).apply {configure("https://offline-only.invalid");userId="test_"+UUID.randomUUID();sessionId="unchanged-core-session"}
        val bytes=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
        }.array()
        lateinit var plan:String
        OfflineStore(context,api).use {store->
            val hash=OfflineStore.sha256(bytes);store.file(hash).writeBytes(bytes)
            val tracks=(0..1).map {JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",bytes.size)
                .put("metadata",JSONObject().put("title","track$it").put("duration",10.0)).put("preferences",JSONObject().put("version",1)).also(store::remember)}
            val order=JSONArray().put(tracks[0].getString("id")).put(tracks[1].getString("id")).put(tracks[0].getString("id"))
            plan=store.savePlan(JSONObject().put("name","test").put("source",JSONObject().put("asset_ids",order)))
            store.complete(plan,JSONObject().put("items",JSONArray(tracks)).put("order",order))
            store.savePlayback(SavedPlayback(UUID.randomUUID().toString(),plan,listOf(tracks[0],tracks[1],tracks[0]),listOf(1,2,0),2,3456,Player.REPEAT_MODE_ALL,true))
        }
        val decoder=ExoPlayer.Builder(context).build()
        val adapter=OfflinePlayback(context,api,decoder) {MediaMetadata.Builder().setTitle(it.getJSONObject("metadata").getString("title")).build()}
        try {
            adapter.start(null)
            assertEquals(3,decoder.mediaItemCount);assertEquals(2,decoder.currentMediaItemIndex);assertEquals(3456L,decoder.currentPosition)
            assertEquals(Player.REPEAT_MODE_ALL,decoder.repeatMode);assertTrue(decoder.shuffleModeEnabled)
            assertEquals("file",decoder.currentMediaItem!!.localConfiguration!!.uri.scheme)
            assertEquals(1,decoder.currentTimeline.getFirstWindowIndex(true))
            assertEquals(2,decoder.currentTimeline.getNextWindowIndex(1,Player.REPEAT_MODE_OFF,true))
            assertEquals(0,decoder.currentTimeline.getNextWindowIndex(2,Player.REPEAT_MODE_OFF,true))
            assertEquals("unchanged-core-session",api.sessionId)
            adapter.command("pause",JSONObject());adapter.command("seek",JSONObject().put("position",6.0))
        } finally {adapter.close();decoder.release();OfflineWrites.read {}}
        OfflineStore(context,api).use {store->
            assertEquals(6000L,store.savedPlayback()!!.positionMs)
            assertEquals(2,store.savedPlayback()!!.index);assertTrue(store.outbox().isEmpty()) // Seek/pause is not a qualified listen.
        }
    }

    @Test fun journalFailureDoesNotCancelLaterWritesAndReadsWaitForPriorWrites()=runBlocking {
        val events=mutableListOf<String>()
        OfflineWrites.submit({events.add("failed")}) {events.add("first");error("disk full fixture")}
        OfflineWrites.submit({fail("second write failed")}) {events.add("second")}
        val observed=OfflineWrites.read {events.toList()}
        assertEquals(listOf("first","failed","second"),observed)
    }
}
