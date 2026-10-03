package org.musiccore.android

import android.os.Looper
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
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
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.time.Duration

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
class DirectPlayerRetentionTest {
    @Test fun disconnectAndDestroyDrop5000ItemGraphsWithoutLosingQueuePositionOrListen() {
        val context=RuntimeEnvironment.getApplication()
        context.deleteDatabase("direct-player.sqlite")
        context.getSharedPreferences("connection",0).edit().clear().commit()
        val row=JSONObject().put("id","direct-retention").put("name","Fixture").put("kind","subsonic")
            .put("url","https://direct-retention.invalid").put("username","fixture")
        context.getSharedPreferences("core_profiles",0).edit().clear().putString("items",JSONArray().put(row).toString()).putString("active",row.getString("id")).commit()
        val profiles=ConnectionProfiles(context,CoreApi(context))
        val file=DirectMediaFiles(context,profiles).file("same-audio")
        check(file.parentFile!!.mkdirs() || file.parentFile!!.isDirectory)
        val audio=ByteBuffer.allocate(160044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(160036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(160000)
        }.array()
        file.writeBytes(audio)
        val snapshot=JSONObject().put("id",profiles.current()).put("queue_version",7).put("transport_revision",12).put("seek_revision",3)
            .put("queue",JSONArray((0 until 5000).map {i->JSONObject().put("id","entry-$i").put("asset_id","same-audio")
                .put("track",JSONObject().put("id","same-audio").put("metadata",JSONObject().put("title","track $i").put("duration",10))) }))
            .put("current_entry_id","entry-4999").put("desired_position",2.5).put("desired_state","paused").put("repeat_mode","all")
        var controller=Robolectric.buildService(DirectPlaybackService::class.java).create()
        var service=controller.get()
        var destroyed=false
        fun player()=ReflectionHelpers.getField<ExoPlayer>(service,"player")
        fun assertDropped() {
            assertNull(ReflectionHelpers.getField<JSONObject?>(service,"state"))
            assertNull(ReflectionHelpers.getField<Any?>(service,"listen"))
            assertNull(ReflectionHelpers.getField<String?>(service,"listeningEntry"))
            assertEquals(0,player().mediaItemCount)
            assertTrue(ReflectionHelpers.getField<List<*>>(player(),"mediaSourceHolderSnapshots").isEmpty())
        }
        fun restored()=DirectJournal(context).use {it.queue(profiles.current())!!}
        fun pump(done:()->Boolean) {
            val deadline=System.nanoTime()+15_000_000_000L
            while(!done() && System.nanoTime()<deadline) {
                shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(20));Thread.sleep(5)
            }
            assertTrue("Real decoder work did not finish",done())
        }
        try {
            assertTrue(DirectPlaybackService.updateIfRunning(snapshot))
            assertEquals(5000,player().mediaItemCount)
            pump {player().playbackState==Player.STATE_READY}
            player().play();pump {player().isPlaying}
            val began=player().currentPosition
            pump {player().currentPosition>began+250 && player().isPlaying}
            player().pause()
            player().seekTo(4999,3750)
            player().repeatMode=Player.REPEAT_MODE_ONE
            val listen=ReflectionHelpers.getField<ListenProgress>(service,"listen")
            val event=listen.body.getString("event_id")
            // Existing progress must survive clearing callbacks as well as service restart.
            val listened=listen.millis/1000.0
            assertTrue(listened>0)
            DirectPlaybackService.disconnect()
            assertDropped()
            val saved=restored()
            assertEquals(5000,saved.getJSONArray("queue").length())
            assertEquals("entry-4999",saved.getString("current_entry_id"))
            assertEquals(3.75,saved.getDouble("desired_position"),0.0)
            assertEquals("one",saved.getString("repeat_mode"))
            DirectJournal(context).use {j->val progress=j.resume(profiles.current(),"entry-4999")!!
                assertEquals(event,progress.getString("event_id"));assertEquals(listened,progress.getDouble("listened_seconds"),0.0)}
            // Reuse the running service with the same queue revision after disconnect.
            assertTrue(DirectPlaybackService.updateIfRunning(saved))
            assertEquals(5000,player().mediaItemCount);assertEquals(4999,player().currentMediaItemIndex)
            player().seekTo(4999,4250)
            controller.destroy();destroyed=true
            assertDropped();assertTrue(player().isReleased)
            assertNull(ReflectionHelpers.getField<Any?>(service,"session"))
            assertFalse(DirectPlaybackService.updateIfRunning(saved))
            assertEquals(4.25,restored().getDouble("desired_position"),0.0)
            controller=Robolectric.buildService(DirectPlaybackService::class.java).create();service=controller.get();destroyed=false
            assertEquals(5000,player().mediaItemCount);assertEquals(4999,player().currentMediaItemIndex)
            assertEquals(4250,player().currentPosition);assertFalse(player().playWhenReady)
            assertEquals(Player.REPEAT_MODE_ONE,player().repeatMode)
            assertEquals(event,ReflectionHelpers.getField<ListenProgress>(service,"listen").body.getString("event_id"))
            assertArrayEquals(audio,file.readBytes())
        } finally {
            if(!destroyed)controller.destroy()
            file.delete();file.parentFile?.delete();context.deleteDatabase("direct-player.sqlite")
        }
    }
}
