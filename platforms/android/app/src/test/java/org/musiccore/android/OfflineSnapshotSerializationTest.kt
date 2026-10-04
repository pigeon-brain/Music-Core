package org.musiccore.android

import android.content.Intent
import android.os.Looper
import androidx.media3.common.Player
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

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
class OfflineSnapshotSerializationTest {
    private class EncodedValue {
        var serializations=0
        override fun toString():String {serializations++;return "quoted\"\\\n가나다😃"}
    }
    @Test fun cachedTrackKeepsFreshState()=runBlocking {
        val context=RuntimeEnvironment.getApplication()
        val api=CoreApi(context).apply {configure("https://snapshot-serialization.invalid");userId="snapshot_"+UUID.randomUUID()}
        val audio=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
        }.array()
        val hash=OfflineStore.sha256(audio)
        lateinit var plan:String;lateinit var scope:String;lateinit var directory:File
        OfflineStore(context,api).use {store->
            scope=store.scope;directory=store.directory;store.file(hash).writeBytes(audio)
            val tracks=(0..1).map {i->JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",audio.size)
                .put("metadata",JSONObject().put("title","song $i \"\\\n가나다😃").put("duration",10)
                    .put("artist",JSONArray().put("a\"b").put("가나다"))).also(store::remember)}
            val order=JSONArray(tracks.map {it.getString("id")})
            plan=store.savePlan(JSONObject().put("name","snapshot").put("source",JSONObject().put("asset_ids",order)))
            store.complete(plan,JSONObject().put("items",JSONArray(tracks)).put("order",order))
        }
        PlaybackCache.settings(context,JSONObject().put("max_bytes",0).put("prefetch",false))
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get()
        ReflectionHelpers.setField(service,"api",api)
        val decoder=ReflectionHelpers.getField<ExoPlayer>(service,"decoder")
        fun pump(done:()->Boolean) {
            val deadline=System.nanoTime()+15_000_000_000L
            while(!done() && System.nanoTime()<deadline) {shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(20));Thread.sleep(5)}
            assertTrue("Offline fixture did not finish",done())
        }
        fun state()=JSONObject(CorePlaybackService.offlineState)
        try {
            service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("offline-play",JSONObject().put("plan_id",plan))),0,1)
            pump {decoder.playbackState==Player.STATE_READY}
            val adapter=ReflectionHelpers.getField<OfflinePlayback>(service,"offline")
            adapter.command("pause",JSONObject())
            val rows=ReflectionHelpers.getField<List<JSONObject>>(adapter,"rows")
            val encoded=EncodedValue()
            // A value's escaping invokes toString during real JSON traversal.
            // Install it before this occurrence is ever published; no product
            // metadata is mutated after its first snapshot.
            rows[1].getJSONObject("metadata").put("serialization_probe",encoded)
            adapter.command("select",JSONObject().put("index",1).put("play_when_ready",false))
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(500))
            assertEquals(1,state().getInt("index"))
            repeat(100) {shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(500))}
            assertEquals("100 background updates must not traverse unchanged track metadata",1,encoded.serializations)
            assertEquals("quoted\"\\\n가나다😃",state().getJSONObject("track").getJSONObject("metadata").getString("serialization_probe"))
            fun command(action:String,body:JSONObject=JSONObject()) {
                service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("offline-command",body.put("action",action))),0,2)
                shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(500))
            }
            command("play");pump {decoder.isPlaying}
            val began=decoder.currentPosition
            pump {decoder.isPlaying && decoder.currentPosition>began+250}
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(500))
            assertTrue(state().getBoolean("playing"));assertTrue(state().getDouble("position")>began/1000.0)
            assertEquals(1,encoded.serializations)
            command("pause")
            command("seek",JSONObject().put("position",4.25));command("repeat",JSONObject().put("repeat_mode","all"));command("shuffle",JSONObject().put("shuffled",true))
            val current=state()
            assertEquals(4.25,current.getDouble("position"),0.0);assertEquals("all",current.getString("repeat_mode"))
            assertTrue(current.getBoolean("shuffled"));assertFalse(current.getBoolean("playing"));assertTrue(current.isNull("error"))
            val metadata=current.getJSONObject("track").getJSONObject("metadata")
            assertEquals(rows[1].getJSONObject("metadata").getString("title"),metadata.getString("title"))
            assertEquals(rows[1].getJSONObject("metadata").getJSONArray("artist").toString(),metadata.getJSONArray("artist").toString())
            // The existing WebView bridge parses the service's immutable string
            // and serializes it inside a larger response. Keep that wire shape.
            val bridged=JSONObject(JSONObject().put("playback",current).put("plans",JSONArray()).toString()).getJSONObject("playback")
            assertEquals(4.25,bridged.getDouble("position"),0.0)
            assertEquals(metadata.getString("serialization_probe"),bridged.getJSONObject("track").getJSONObject("metadata").getString("serialization_probe"))
            assertEquals(1,encoded.serializations)
            command("select",JSONObject().put("index",0).put("play_when_ready",false))
            assertEquals(rows[0].getString("id"),state().getJSONObject("track").getString("id"))
            command("select",JSONObject().put("index",1).put("play_when_ready",false))
            assertEquals(rows[1].getString("id"),state().getJSONObject("track").getString("id"));assertEquals(2,encoded.serializations)
            ReflectionHelpers.setField(adapter,"journalFailed",true)
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(500))
            assertTrue(state().getString("error").contains("저장 공간"));assertEquals(2,encoded.serializations)
            assertArrayEquals(audio,OfflineStore(context,api).use {it.file(hash).readBytes()})
        } finally {
            val old=ReflectionHelpers.getField<OfflinePlayback?>(service,"offline")
            controller.destroy();OfflineWrites.read {};PlaybackCache.resetForTest()
            old?.let {assertEquals("null",ReflectionHelpers.getField<String>(it,"snapshotTrackJson"));assertNull(ReflectionHelpers.getField<Any?>(it,"snapshotTrack"))}
            assertFalse(hash in OfflineStore.inUse)
            check(directory.canonicalFile.parentFile==File(context.filesDir,"offline").canonicalFile && directory.name==scope)
            directory.deleteRecursively();context.deleteDatabase("offline-$scope.db")
        }
    }
}
