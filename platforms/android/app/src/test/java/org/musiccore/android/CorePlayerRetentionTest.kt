package org.musiccore.android

import android.content.Intent
import android.os.Looper
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.SimpleBasePlayer
import androidx.media3.common.util.UnstableApi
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
import java.time.Duration
import java.util.UUID

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class CorePlayerRetentionTest {
    @Test fun stoppedOutputDrops5000ItemGraphAndNewClaimReloadsAuthoritativeQueue()=runBlocking {
        val context=RuntimeEnvironment.getApplication()
        PlaybackCache.settings(context,JSONObject().put("max_bytes",0).put("prefetch",false))
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get()
        val id=UUID.randomUUID().toString();var reloads=0
        val api=object:CoreApi(context) {
            lateinit var fresh:JSONObject
            override suspend fun request(path:String,method:String,body:JSONObject?,expectedOrigin:String?):JSONObject {
                check(path=="/playback/sessions/$id");reloads++;return fresh
            }
        }.apply {configure("https://retention-fixture.invalid");userId="fixture";sessionId=id}
        ReflectionHelpers.setField(service,"api",api)
        fun snapshot(title:String)=JSONObject().put("id",id).put("version",1).put("transport_revision",1).put("seek_revision",1)
            .put("queue",JSONArray((0 until 5000).map {i->val asset=UUID.randomUUID().toString()
                JSONObject().put("id",UUID.randomUUID().toString()).put("asset_id",asset)
                    .put("track",JSONObject().put("id",asset).put("metadata",JSONObject().put("title","$title $i").put("duration",180))) }))
            .put("current",JSONObject.NULL).put("current_entry_id",JSONObject.NULL).put("desired_state","paused")
            .put("output",JSONObject().put("id",api.clientId).put("generation",1).put("connected",true))
        fun claim(state:JSONObject) {
            val result=JSONObject().put("session",state).put("lease_token","x".repeat(64)).put("lease_seconds",15)
            service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("claim",JSONObject().put("result",result).put("elapsedMs",0))),0,1)
            val deadline=System.nanoTime()+8_000_000_000L
            while(ReflectionHelpers.getField<List<*>>(service,"playlist").isEmpty() && System.nanoTime()<deadline) {
                shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(20));Thread.sleep(5)
            }
        }
        try {
            claim(snapshot("old"))
            assertEquals(5000,ReflectionHelpers.getField<List<SimpleBasePlayer.MediaItemData>>(service,"playlist").size)
            service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("stop",null)),0,2)
            assertNull(ReflectionHelpers.getField<JSONObject?>(service,"state"))
            assertEquals(0,ReflectionHelpers.getField<JSONArray>(service,"queue").length())
            assertTrue(ReflectionHelpers.getField<List<*>>(service,"playlist").isEmpty())
            api.fresh=snapshot("fresh")
            claim(JSONObject(api.fresh.toString()).apply {remove("queue")})
            assertEquals(1,reloads)
            val items=ReflectionHelpers.getField<List<SimpleBasePlayer.MediaItemData>>(service,"playlist")
            assertEquals(5000,items.size);assertEquals("fresh 4999",items.last().mediaItem.mediaMetadata.title.toString())
            controller.destroy()
            assertNull(ReflectionHelpers.getField<JSONObject?>(service,"state"))
            assertEquals(0,ReflectionHelpers.getField<JSONArray>(service,"queue").length())
            assertTrue(ReflectionHelpers.getField<List<*>>(service,"playlist").isEmpty())
            assertNull(ReflectionHelpers.getField<Any?>(service,"mediaSession"))
            val controls=ReflectionHelpers.getField<SimpleBasePlayer>(service,"controls")
            assertEquals(0,controls.mediaItemCount)
            val timeline=ReflectionHelpers.getField<Any>(controls,"timeline")
            assertTrue(ReflectionHelpers.getField<List<*>>(timeline,"items").isEmpty())
        } finally {if(ReflectionHelpers.getField<Any?>(service,"mediaSession")!=null)controller.destroy();PlaybackCache.resetForTest()}
    }
    @Test fun four5000ItemSearchPagesExpireDuringQuietBackgroundAndFreshSearchSurvives() {
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get()
        fun remember(key:String) {
            val items=(0 until 5000).map {MediaItem.Builder().setMediaId("$key:$it").setMediaMetadata(MediaMetadata.Builder().setTitle("$key $it").build()).build()}
            val method=CorePlaybackService::class.java.getDeclaredMethod("rememberSearch",String::class.java,List::class.java).apply {isAccessible=true}
            method.invoke(service,key,items)
        }
        fun cache()=ReflectionHelpers.getField<Map<String,Pair<Long,List<MediaItem>>>>(service,"localSearch")
        try {
            repeat(4) {remember("old-$it")};assertEquals(20000,cache().values.sumOf {it.second.size})
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(29));assertEquals(4,cache().size)
            remember("fresh");assertEquals(4,cache().size)
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(2))
            assertEquals(setOf("fresh"),cache().keys);assertEquals(5000,cache().getValue("fresh").second.size)
            shadowOf(Looper.getMainLooper()).idleFor(Duration.ofSeconds(29));assertTrue(cache().isEmpty())
            remember("after-expiry");assertEquals(1,cache().size)
            controller.destroy();assertTrue(cache().isEmpty())
        } finally {if(ReflectionHelpers.getField<Any?>(service,"mediaSession")!=null)controller.destroy();PlaybackCache.resetForTest()}
    }
}
