package org.musiccore.android

import android.content.Context
import android.content.Intent
import android.net.ConnectivityManager
import android.net.NetworkInfo
import android.net.Uri
import android.os.Looper
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.*
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.audio.ForwardingAudioSink
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import kotlinx.coroutines.delay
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
import org.robolectric.shadows.ShadowNetworkInfo
import org.robolectric.util.ReflectionHelpers
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.UUID

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
class PreparedPlaybackTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private var diagnostic:()->String={""}
    private inner class Server:CoreApi(context) {
        val id=UUID.randomUUID().toString()
        val asset=UUID.randomUUID().toString()
        // Same asset twice: occurrence identity must survive a prepared boundary.
        fun entry()=JSONObject().put("id",UUID.randomUUID().toString()).put("asset_id",asset).put("track",JSONObject().put("id",asset)
            .put("metadata",JSONObject().put("title","continuous fixture").put("duration",20).put("artist",JSONArray().put("test"))))
        val first=entry();val second=entry()
        val nextId=UUID.randomUUID().toString()
        val state=JSONObject().put("id",id).put("version",1).put("queue_version",1).put("transport_revision",1).put("seek_revision",1).put("prepared_transitions",true)
            .put("queue",JSONArray().put(first).put(second)).put("current",first).put("current_entry_id",first.getString("id"))
            .put("playback_id",UUID.randomUUID().toString()).put("desired_state","playing").put("desired_position",0)
        val next=JSONObject().put("token","signed-fixture").put("command_id",UUID.randomUUID().toString()).put("expected_version",1)
            .put("transport_revision",1).put("from_playback_id",state.getString("playback_id")).put("playback_id",nextId)
            .put("entry_id",second.getString("id")).put("track",second.getJSONObject("track")).put("expires_in",90)
            .put("url","/api/media/$asset?ticket=next").put("sha256","b".repeat(64))
        var tickets=0;var preparations=0;var commits=0
        var beforeLost=false;var afterLost=false
        var rejectNext=false
        var onPrepare:suspend ()->Unit={}
        val reports=mutableListOf<JSONObject>()
        val transitions=mutableListOf<String>()
        val ticketTrace=mutableListOf<String>()
        init {
            configure("https://prepared.invalid");userId="prepared";sessionId=id
            state.put("output",JSONObject().put("id",clientId).put("generation",1).put("connected",true))
        }
        override suspend fun request(path:String,method:String,body:JSONObject?,expectedOrigin:String?):JSONObject {
            check(expectedOrigin==null || expectedOrigin==base)
            val result = when {
                path.substringBefore("?").endsWith("/output/ticket")-> {
                    ticketTrace.add("version=${state.optInt("version")}:"+Throwable().stackTrace.take(8).joinToString {it.methodName})
                    tickets++;JSONObject().put("playback_id",state.getString("playback_id")).put("url","/api/media/$asset?ticket=current")
                }
                path.substringBefore("?").endsWith("/output/prepare-next")-> {
                    preparations++;onPrepare()
                    JSONObject().put("next",if(state.optString("playback_id")==nextId) JSONObject.NULL else JSONObject(next.toString()))
                }
                path.substringBefore("?").endsWith("/output/transition")-> {
                    transitions.add(body.toString())
                    if(beforeLost) {beforeLost=false;throw IOException("request lost")}
                    if(commits==0) {
                        check(state.getInt("version")==1);commits++
                        state.put("version",2).put("transport_revision",2).put("seek_revision",2).put("playback_id",nextId)
                            .put("current",second).put("current_entry_id",second.getString("id")).put("desired_position",body!!.getDouble("position"))
                    }
                    if(afterLost) {afterLost=false;throw IOException("response lost")}
                    JSONObject().put("session",JSONObject(state.toString())).put("lease_seconds",15)
                }
                path.contains("/output/report")-> {
                    val sent=checkNotNull(body)
                    check(sent.getInt("transport_revision")==state.getInt("transport_revision"))
                    check(sent.getString("entry_id")==state.getString("current_entry_id"))
                    reports.add(JSONObject(sent.toString()))
                    JSONObject().put("session",JSONObject(state.toString())).put("lease_seconds",15)
                }
                path.startsWith("/playback/sessions/$id")->JSONObject(state.toString())
                else->error("Unexpected request: $path")
            }
            val session=result.optJSONObject("session") ?: result
            if(path.contains("known_queue_version=1") && session.has("queue")) session.put("queue",JSONObject.NULL)
            return result
        }
    }
    private fun pump(done:()->Boolean) {
        val until=System.nanoTime()+30_000_000_000
        // Give the real decoder thread time to run before advancing the virtual
        // output clock. Rushing that clock can skip an entire short fixture.
        while(!done() && System.nanoTime()<until) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(20));Thread.sleep(10)}
        assertTrue("Prepared playback timed out: ${diagnostic()}",done())
    }
    private class Capture {
        val pcm=ByteArrayOutputStream()
        @Volatile var flushes=0
        val flushTrace=mutableListOf<String>()
        @Synchronized fun flushed() {flushes++;flushTrace.add(Throwable().stackTrace.take(16).joinToString {it.methodName})}
        @Synchronized fun add(bytes:ByteArray)=pcm.write(bytes)
        @Synchronized fun bytes()=pcm.toByteArray()
    }
    private fun withOutput(enabled:Boolean=true,metered:Boolean=false,work:(Server,ExoPlayer,CorePlaybackService,Capture)->Unit) {
        val server=Server()
        val network=ShadowNetworkInfo.newInstance(NetworkInfo.DetailedState.CONNECTED,
            if(metered) ConnectivityManager.TYPE_MOBILE else ConnectivityManager.TYPE_WIFI,0,true,true)
        shadowOf(context.getSystemService(ConnectivityManager::class.java)).setActiveNetworkInfo(network)
        PlaybackCache.settings(context,JSONObject().put("max_bytes",128L*1024*1024).put("prefetch",enabled))
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get()
        val capture=Capture()
        val bytes=ByteBuffer.allocate(320044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(320036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(320000)
            repeat(160000) {putShort((it%2000-1000).toShort())}
        }.array()
        val factory=DataSource.Factory {object:DataSource {
            val source=ByteArrayDataSource(bytes)
            override fun addTransferListener(listener:TransferListener) {}
            override fun open(spec:DataSpec):Long {
                if(server.rejectNext && spec.uri.getQueryParameter("ticket")=="next")
                    throw HttpDataSource.InvalidResponseCodeException(409,"stale preparation",null,emptyMap(),spec,ByteArray(0))
                return source.open(spec)
            }
            override fun read(buffer:ByteArray,offset:Int,length:Int)=source.read(buffer,offset,length)
            override fun getUri():Uri?=source.uri
            override fun close()=source.close()
        }}
        val renderers=object:DefaultRenderersFactory(context) {
            override fun buildAudioSink(context:Context,floatOutput:Boolean,playbackParams:Boolean):AudioSink {
                return object:ForwardingAudioSink(checkNotNull(super.buildAudioSink(context,floatOutput,playbackParams))) {
                    override fun handleBuffer(buffer:ByteBuffer,timeUs:Long,accessUnits:Int):Boolean {
                        val duplicate=buffer.duplicate();val before=buffer.position()
                        val result=super.handleBuffer(buffer,timeUs,accessUnits)
                        val accepted=buffer.position()-before
                        if(accepted>0) capture.add(ByteArray(accepted).also {duplicate.get(it)})
                        return result
                    }
                    override fun flush() {capture.flushed();super.flush()}
                }
            }
        }
        val player=ExoPlayer.Builder(context,renderers).setMediaSourceFactory(DefaultMediaSourceFactory(factory)).build()
        diagnostic={"tickets=${server.tickets}, preparations=${server.preparations}, commits=${server.commits}, transitions=${server.transitions.size}, items=${player.mediaItemCount}, index=${player.currentMediaItemIndex}, state=${player.playbackState}, position=${player.currentPosition}, wants=${player.playWhenReady}, error=${player.playerError?.cause}, reports=${server.reports.takeLast(3)}, allowed=${StreamPrefetch.allowed(context)}"}
        ReflectionHelpers.getField<ExoPlayer>(service,"decoder").release()
        ReflectionHelpers.setField(service,"decoder",player);ReflectionHelpers.setField(service,"api",server)
        ReflectionHelpers.callInstanceMethod<Unit>(service,"attachDecoderListeners")
        val claim=JSONObject().put("session",JSONObject(server.state.toString())).put("lease_token","a".repeat(64)).put("lease_seconds",15)
        service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("claim",JSONObject().put("result",claim).put("elapsedMs",0))),0,1)
        try {work(server,player,service,capture)} finally {controller.destroy();PlaybackCache.resetForTest()}
    }
    @Test fun realMedia3CrossesDuplicateOccurrencesWithoutReprepareOrPcmLoss()=withOutput {server,player,_,capture->
        // Record the boundary baseline after initial sink configuration and PCM
        // output, rather than racing startup flushes on the decoder thread.
        pump {player.mediaItemCount==2 && player.isPlaying && player.currentPosition>=1000 && capture.bytes().isNotEmpty()}
        val flushes=capture.flushes
        val discontinuities=mutableListOf<Int>()
        player.addListener(object:Player.Listener {override fun onPositionDiscontinuity(old:Player.PositionInfo,new:Player.PositionInfo,reason:Int) {discontinuities.add(reason)}})
        pump {server.commits==1 && player.currentPosition>=2000 && player.currentMediaItem?.mediaId==server.nextId}
        assertEquals(1,server.tickets);assertEquals(1,player.mediaItemCount)
        assertEquals("${diagnostic()}; audio flushes=${capture.flushTrace}",flushes,capture.flushes)
        assertFalse(discontinuities.contains(Player.DISCONTINUITY_REASON_SEEK))
        assertEquals(1,discontinuities.count {it==Player.DISCONTINUITY_REASON_AUTO_TRANSITION})
        pump {capture.bytes().size>=640000}
        val actual=capture.bytes()
        assertEquals(640000,actual.size)
        val expected=ByteBuffer.allocate(640000).order(ByteOrder.LITTLE_ENDIAN).apply {repeat(2) {repeat(160000) {putShort((it%2000-1000).toShort())}}}.array()
        assertArrayEquals(expected,actual)
        pump {server.reports.any {it.getInt("transport_revision")==2 && it.getString("entry_id")==server.second.getString("id")}}
    }
    @Test fun lostRequestRetriesExactBodyAndNeverReportsNewPositionAgainstOldEntry()=withOutput {server,player,_,_->
        server.beforeLost=true
        pump {server.transitions.size>=2 && server.commits==1 && player.mediaItemCount==1}
        assertEquals(server.transitions[0],server.transitions[1]);assertEquals(1,server.tickets)
        assertTrue(player.playWhenReady)
    }
    @Test fun lostResponseAdoptsCommittedStateFromPollWithoutReload()=withOutput {server,player,_,_->
        server.afterLost=true
        pump {server.commits==1 && player.mediaItemCount==1 && server.reports.any {it.optInt("transport_revision")==2}}
        assertEquals(diagnostic(),1,server.transitions.size);assertEquals(diagnostic(),1,server.tickets);assertTrue(player.playWhenReady)
    }
    @Test fun remotePauseRemovesStagedNextBeforeBoundary()=withOutput {server,player,_,_->
        pump {player.mediaItemCount==2}
        server.state.put("version",2).put("transport_revision",2).put("desired_state","paused")
        pump {!player.playWhenReady && player.mediaItemCount==1}
        assertEquals(0,server.commits);assertEquals(server.ticketTrace.toString(),1,server.tickets)
    }
    @Test fun transferredOutputStopsWithoutCommittingStagedNext()=withOutput {server,player,_,_->
        pump {player.mediaItemCount==2}
        server.state.getJSONObject("output").put("id","other").put("generation",2)
        pump {player.mediaItemCount==0}
        assertEquals(0,server.commits);assertFalse(player.playWhenReady)
    }
    @Test fun seekInvalidatesPreparedNextAndUsesAuthoritativePosition()=withOutput {server,player,_,_->
        pump {player.mediaItemCount==2}
        server.state.put("version",2).put("transport_revision",2).put("seek_revision",2).put("desired_position",3.0)
        pump {player.mediaItemCount==1 && server.reports.any {it.optInt("transport_revision")==2}}
        assertEquals(0,server.commits);assertTrue(player.currentPosition>=3000)
    }
    @Test fun disablingPrefetchDiscardsPreparedItemWithoutStoppingCurrentAudio()=withOutput {server,player,_,_->
        pump {player.mediaItemCount==2}
        PlaybackCache.settings(context,JSONObject().put("max_bytes",128L*1024*1024).put("prefetch",false))
        pump {player.mediaItemCount==1}
        assertTrue(player.playWhenReady);assertEquals(0,server.commits)
    }
    @Test fun delayedPreparationAfterLeaseExpiryCannotAddAnItem()=withOutput {server,player,_,_->
        server.onPrepare={delay(16000)}
        pump {server.preparations==1 && player.mediaItemCount==0}
        shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(20))
        assertEquals(0,player.mediaItemCount);assertEquals(0,server.commits)
    }
    @Test fun failedFutureLoadReportsErrorAtBoundaryWithoutRepeatedPreparation()=withOutput {server,player,_,_->
        server.rejectNext=true
        // Media3 defers a following source error while the current period can play.
        pump {server.reports.any {it.optInt("transport_revision")==2 && it.optString("state")=="error"}}
        assertEquals(1,server.preparations);assertEquals(1,server.commits);assertEquals(1,server.tickets)
        assertNotNull(player.playerError)
    }
    @Test fun settingAndMeteredNetworkKeepSingleItemFallback() {
        for(metered in listOf(false,true)) withOutput(enabled=metered,metered=metered) {server,player,_,_->
            pump {server.reports.size>=2}
            assertEquals(0,server.preparations);assertEquals(1,player.mediaItemCount)
        }
    }
}
