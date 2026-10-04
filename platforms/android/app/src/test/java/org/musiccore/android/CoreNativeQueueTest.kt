package org.musiccore.android

import android.content.Intent
import android.os.Looper
import androidx.media3.common.MediaItem
import androidx.media3.common.Player
import androidx.media3.common.SimpleBasePlayer
import androidx.media3.common.Timeline
import androidx.media3.common.util.UnstableApi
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
class CoreNativeQueueTest {
    private inner class Server:CoreApi(RuntimeEnvironment.getApplication()) {
        val id=UUID.randomUUID().toString()
        var latest=JSONObject()
        val requests=mutableListOf<Pair<String,JSONObject?>>()
        var conflict=false
        var rejectClaim=false
        var retryOnce=false
        var onRequest:(String)->Unit={}
        init {configure("https://native-queue-fixture.invalid");userId="fixture";sessionId=id}
        override suspend fun request(path:String,method:String,body:JSONObject?,expectedOrigin:String?):JSONObject {
            requests.add(path to body);onRequest(path)
            return when {
                path.substringBefore("?").endsWith("/commands")-> {
                    if(conflict){conflict=false;throw Failure(409,"fixture conflict")}
                    if(retryOnce){retryOnce=false;throw java.io.IOException("lost reply")}
                    JSONObject().put("session",latest)
                }
                path.endsWith("/output/claim")-> {
                    if(rejectClaim)throw Failure(403,"fixture claim rejected")
                    claim(latest)
                }
                path.endsWith("/output/ticket")->JSONObject().put("playback_id","superseded")
                path.contains("/output/report")->JSONObject().put("lease_seconds",15).put("session",latest)
                path.startsWith("/playback/sessions/$id")->latest
                else->error("Unexpected request: $path")
            }
        }
        fun snapshot(count:Int=3,version:Int=1,queueVersion:Int?=1,current:Boolean=true):JSONObject {
            val rows=JSONArray((0 until count).map {index->
                val asset="00000000-0000-0000-0000-${(index/2).toString().padStart(12,'0')}"
                JSONObject().put("id","entry-$index").put("asset_id",asset)
                    .put("origin",JSONObject().put("recipe_name","fixture origin"))
                    .put("track",JSONObject().put("id",asset).put("available",true)
                        .put("metadata",JSONObject().put("title","song $index").put("artist",JSONArray().put("artist").put("guest"))
                            .put("album","album $index").put("duration",180+index)
                            .put("genre",JSONArray().put("fixture genre")).put("rating",4.5).put("favorite",true)
                            .put("user_tags",JSONArray().put("fixture tag")).put("codec","FLAC")))
            })
            return JSONObject().put("id",id).put("version",version).put("transport_revision",version).put("seek_revision",version)
                .put("queue",rows).put("current",if(current)rows.getJSONObject(count-1) else JSONObject.NULL)
                .put("current_entry_id",if(current)"entry-${count-1}" else JSONObject.NULL)
                .put("playback_id","fixture-playback").put("desired_state","paused").put("desired_position",3.456)
                .put("repeat_mode","all").put("shuffled",true)
                .put("output",JSONObject().put("id",clientId).put("generation",1).put("connected",true))
                .apply {queueVersion?.let {put("queue_version",it)}}
        }
        fun claim(snapshot:JSONObject)=JSONObject().put("session",snapshot).put("lease_token","x".repeat(64)).put("lease_seconds",15)
    }
    private fun pump(done:()->Boolean) {
        val deadline=System.nanoTime()+8_000_000_000L
        while(!done()&&System.nanoTime()<deadline){shadowOf(Looper.getMainLooper()).idleFor(Duration.ofMillis(20));Thread.sleep(5)}
        assertTrue("Native queue work did not complete",done())
    }
    private fun native(service:CorePlaybackService)=ReflectionHelpers.getField<JSONObject?>(service,"state")
    private fun controls(service:CorePlaybackService)=ReflectionHelpers.getField<SimpleBasePlayer>(service,"controls")
    private fun withService(work:(Server,CorePlaybackService)->Unit) {
        val context=RuntimeEnvironment.getApplication()
        PlaybackCache.settings(context,JSONObject().put("max_bytes",0).put("prefetch",false))
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get();val server=Server()
        ReflectionHelpers.setField(service,"api",server)
        try {work(server,service)} finally {controller.destroy();PlaybackCache.resetForTest()}
    }
    private fun claim(server:Server,service:CorePlaybackService,value:JSONObject) {
        server.latest=value
        service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("claim",JSONObject().put("result",server.claim(value)).put("elapsedMs",0))),0,1)
        pump {native(service)!=null&&controls(service).mediaItemCount==value.getJSONArray("queue").length()}
    }
    private fun update(server:Server,service:CorePlaybackService,value:JSONObject) {
        server.latest=value
        val complete=CorePlaybackService.controllerCommand("/playback/sessions/${server.id}/commands","POST",JSONObject().put("action","pause").put("command_id",UUID.randomUUID().toString()))!!
        complete(value)
        pump {native(service)?.optInt("version")==value.getInt("version")}
    }
    private fun assertDisplay(service:CorePlaybackService,index:Int,title:String="song $index",artist:String="artist · guest") {
        val player=controls(service);val item=player.getMediaItemAt(index)
        assertEquals(title,item.mediaMetadata.title.toString());assertEquals(artist,item.mediaMetadata.artist.toString())
        assertEquals("album $index",item.mediaMetadata.albumTitle.toString())
        assertTrue(item.mediaMetadata.artworkUri!!.toString().endsWith("/api/assets/${item.mediaId}/artwork?size=384"))
        val window=player.currentTimeline.getWindow(index,Timeline.Window())
        assertEquals((180L+index)*1000,window.durationMs)
    }
    private fun assertSmallQueue(service:CorePlaybackService) {
        assertSmallQueue(native(service)!!)
    }
    private fun assertSmallQueue(snapshot:JSONObject) {
        val queue=snapshot.getJSONArray("queue")
        for(index in 0 until queue.length()) {
            val entry=queue.getJSONObject(index);val metadata=entry.getJSONObject("track").getJSONObject("metadata")
            assertFalse("Whole native queue must not retain unused metadata",metadata.has("user_tags"))
            assertFalse(metadata.has("genre"));assertFalse(metadata.has("codec"))
            assertFalse(entry.has("origin"))
        }
    }
    @Test fun full5000QueueKeepsOsDisplayAndOccurrenceSelectionWithoutHoldingWireMetadata()=withService {server,service->
        val original=server.snapshot(5000);val wire=original.toString();claim(server,service,original)
        val player=controls(service)
        assertEquals(5000,player.mediaItemCount);assertEquals(4999,player.currentMediaItemIndex)
        assertDisplay(service,0);assertDisplay(service,4999)
        assertEquals(player.getMediaItemAt(4998).mediaId,player.getMediaItemAt(4999).mediaId)
        assertNotEquals(player.currentTimeline.getWindow(4998,Timeline.Window()).uid,player.currentTimeline.getWindow(4999,Timeline.Window()).uid)
        assertEquals(Player.REPEAT_MODE_ALL,player.repeatMode);assertTrue(player.shuffleModeEnabled)
        assertEquals(wire,original.toString())
        assertEquals(original.getJSONObject("current").toString(),native(service)!!.getJSONObject("current").toString())
        assertEquals(4.5,native(service)!!.getJSONObject("current").getJSONObject("track").getJSONObject("metadata").getDouble("rating"),0.0)
        assertSmallQueue(service)
        player.seekTo(4998,1234)
        pump {server.requests.any {it.second?.optString("action")=="select"}}
        val select=server.requests.first {it.second?.optString("action")=="select"}.second!!
        assertEquals("entry-4998",select.getString("entry_id"))
        assertEquals(wire,original.toString())
    }
    @Test fun hintedUpdatesAndNewMetadataKeepWireResponseDetachedAndLegacyRebuildsDisplay()=withService {server,service->
        val initial=server.snapshot(current=false);claim(server,service,initial)
        val hint=server.snapshot(version=2,current=false).put("queue",JSONObject.NULL);val wire=hint.toString()
        update(server,service,hint);assertEquals(wire,hint.toString());assertDisplay(service,2);assertSmallQueue(service)
        controls(service).seekTo(1,0);pump {server.requests.any {it.first.contains("/commands?known_queue_version=1")}}
        val fresh=server.snapshot(version=3,queueVersion=2,current=false)
        fresh.getJSONArray("queue").getJSONObject(2).getJSONObject("track").getJSONObject("metadata").put("title","changed title")
        update(server,service,fresh);assertDisplay(service,2,"changed title")
        // The caller can change its old wire object after apply without changing OS queue data.
        val metadata=fresh.getJSONArray("queue").getJSONObject(2).getJSONObject("track").getJSONObject("metadata")
        metadata.put("title","caller changed");metadata.getJSONArray("artist").put(0,"caller artist")
        val sameRevision=server.snapshot(version=4,queueVersion=2,current=false).put("queue",JSONObject.NULL)
        update(server,service,sameRevision);assertDisplay(service,2,"changed title");assertSmallQueue(service)
        val metadataRefresh=server.snapshot(version=5,queueVersion=2,current=false)
        metadataRefresh.getJSONArray("queue").getJSONObject(2).getJSONObject("track").getJSONObject("metadata").put("title","metadata refresh")
        update(server,service,metadataRefresh);assertDisplay(service,2,"metadata refresh")
        val legacy=server.snapshot(version=6,queueVersion=null,current=false);update(server,service,legacy)
        val legacyHint=server.snapshot(version=7,queueVersion=null,current=false).put("queue",JSONObject.NULL)
        val legacyWire=legacyHint.toString();update(server,service,legacyHint)
        assertDisplay(service,2);assertSmallQueue(service);assertEquals(legacyWire,legacyHint.toString())
        val missing=server.snapshot(version=8,queueVersion=8,current=false).put("queue",JSONObject.NULL)
        val complete=CorePlaybackService.controllerCommand("/playback/sessions/${server.id}/commands","POST",JSONObject().put("action","pause").put("command_id","reload"))!!
        server.latest=server.snapshot(version=8,queueVersion=8,current=false);complete(missing)
        pump {native(service)?.optInt("version")==8};assertDisplay(service,2)
        assertTrue(server.requests.any {it.first=="/playback/sessions/${server.id}"})
    }
    @Test fun bootstrapConflictAndRejectedClaimDoNotRetainFullQueueAndRetryUsesSameCommand()=withService {server,service->
        val initial=server.snapshot(current=false);val wire=initial.toString();server.latest=initial
        server.conflict=true
        var bootstrap:JSONObject?=null
        server.onRequest={path->if(path.contains("/commands"))bootstrap=native(service)}
        // OS stop obtains authoritative state and reconciles a conflict without a lease.
        controls(service).stop()
        pump {bootstrap!=null&&server.requests.count {it.first=="/playback/sessions/${server.id}"}==2}
        assertSmallQueue(bootstrap!!);assertSmallQueue(service);assertEquals(wire,initial.toString())
        server.onRequest={};server.retryOnce=true;server.rejectClaim=true
        server.latest=server.snapshot(version=2,queueVersion=2,current=false)
        var beforeClaim:JSONObject?=null
        server.onRequest={path->if(path.endsWith("/output/claim"))beforeClaim=native(service)}
        controls(service).setMediaItem(MediaItem.Builder().setMediaId(server.latest.getJSONArray("queue").getJSONObject(0).getString("asset_id")).build())
        pump {beforeClaim!=null}
        assertSmallQueue(beforeClaim!!);assertSmallQueue(service)
        val retries=server.requests.filter {it.first.contains("/commands")}.takeLast(2)
        assertEquals(2,retries.size);assertSame(retries[0].second,retries[1].second)
        assertEquals(retries[0].second!!.getString("command_id"),retries[1].second!!.getString("command_id"))
        assertTrue(server.latest.getJSONArray("queue").getJSONObject(0).getJSONObject("track").getJSONObject("metadata").has("user_tags"))
    }
}
