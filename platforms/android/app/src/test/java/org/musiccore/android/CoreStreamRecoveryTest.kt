package org.musiccore.android

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Looper
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.*
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.upstream.DefaultLoadErrorHandlingPolicy
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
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
import java.util.UUID
import java.util.concurrent.TimeUnit

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34],shadows=[ClockedAudioTrack::class])
class CoreStreamRecoveryTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private inner class Server:CoreApi(context) {
        val id=UUID.randomUUID().toString()
        val asset=UUID.randomUUID().toString()
        val entry=JSONObject().put("id",UUID.randomUUID().toString()).put("asset_id",asset).put("track",JSONObject().put("id",asset)
            .put("metadata",JSONObject().put("title","fixture").put("duration",20).put("artist",JSONArray().put("test"))))
        val state:JSONObject
        var tickets=0
        var negotiations=0
        var profile:JSONObject?=null
        var onRefresh:suspend ()->Unit={}
        var onReport:(JSONObject)->Unit={}
        var onCommand:suspend ()->Unit={}
        var commands=0
        var networkDown=false
        var denial=0
        var claims=0
        var ticketFailure=0
        var releases=0
        lateinit var fixtureBytes:ByteArray
        val offlineResource get()=JSONObject().put("asset_id",asset).put("sha256",OfflineStore.sha256(fixtureBytes)).put("bytes",fixtureBytes.size)
        val reports=mutableListOf<JSONObject>()
        init {
            configure("https://stream-recovery.invalid");userId="recovery";sessionId=id
            state=JSONObject().put("id",id).put("version",1).put("transport_revision",1).put("seek_revision",1)
                .put("queue",JSONArray().put(entry)).put("current",entry).put("current_entry_id",entry.getString("id"))
                .put("playback_id",UUID.randomUUID().toString()).put("desired_state","playing").put("desired_position",4.5)
                .put("output",JSONObject().put("id",clientId).put("generation",1).put("connected",true))
        }
        override suspend fun request(path:String,method:String,body:JSONObject?,expectedOrigin:String?):JSONObject {
            check(expectedOrigin==null || expectedOrigin==base)
            if(denial!=0)throw Failure(denial,"fixture authorization denied")
            if(networkDown)throw Failure(503,"fixture disconnected")
            return when {
                path.substringBefore("?").endsWith("/output/claim")-> {
                    claims++;assertFalse(body!!.optBoolean("takeover"));assertFalse(state.getJSONObject("output").optBoolean("connected"))
                    assertEquals(state.getInt("version"),body.getInt("expected_version"))
                    state.put("version",state.getInt("version")+1)
                    state.getJSONObject("output").put("id",clientId).put("generation",state.getJSONObject("output").getInt("generation")+1).put("connected",true)
                    JSONObject().put("session",JSONObject(state.toString())).put("lease_token","a".repeat(64)).put("lease_seconds",15)
                }
                path.substringBefore("?").endsWith("/commands")-> {
                    commands++;onCommand()
                    val action=body!!.getString("action")
                    state.put("version",state.getInt("version")+1).put("transport_revision",state.getInt("transport_revision")+1)
                        .put("desired_state",when(action){"pause"->"paused";"stop"->"stopped";"select"->if(body.optBoolean("play_when_ready",true))"playing" else "paused";"seek"->state.getString("desired_state");else->"playing"})
                    if(action=="seek")state.put("desired_position",body.getDouble("position")).put("seek_revision",state.getInt("seek_revision")+1)
                    if(action in listOf("next","previous"))state.put("playback_id",UUID.randomUUID().toString())
                        .put("seek_revision",state.getInt("seek_revision")+1).put("desired_position",0)
                    if(action=="release_output") {
                        releases++
                        state.put("desired_state","paused").getJSONObject("output").put("connected",false)
                    }
                    JSONObject().put("session",JSONObject(state.toString()))
                }
                path.substringBefore("?").endsWith("/output/ticket")-> {
                    tickets++;if(tickets>1) onRefresh()
                    if(ticketFailure!=0)throw Failure(ticketFailure,"fixture missing ticket")
                    JSONObject().put("playback_id",state.getString("playback_id")).put("entry_id",state.getString("current_entry_id")).put("url","/api/media/$asset?ticket=$tickets")
                        .put("offline_current",offlineResource)
                        .put("stream",JSONObject().put("profile",profile ?: JSONObject.NULL).put("start",body?.optDouble("start",0.0) ?: 0.0))
                }
                path.substringBefore("?").endsWith("/output/quality")-> {
                    negotiations++
                    JSONObject().put("playback_id",state.getString("playback_id")).put("quality_version",0)
                        .put("stream",JSONObject().put("profile",profile ?: JSONObject.NULL))
                }
                path.contains("/output/report")-> {
                    reports.add(JSONObject(body.toString()))
                    onReport(body!!)
                    JSONObject().put("lease_seconds",15).put("session",JSONObject(state.toString()))
                }
                path.substringBefore("?")=="/playback/sessions/$id"->JSONObject(state.toString())
                else->error("Unexpected request: $path") // No command, queue change or output takeover is allowed.
            }
        }
    }
    private fun pump(done:()->Boolean) {
        val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(30)
        // Media3 decodes on a real thread while Robolectric advances virtual
        // time. Match the prepared-playback fixture's clock and give decoding
        // time to run instead of consuming the 20-second WAV before READY.
        while(!done() && System.nanoTime()<deadline) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(20));Thread.sleep(10)}
        assertTrue("Service recovery timed out",done())
    }
    private fun withOutput(status:Int=503,work:(Server,ExoPlayer,CorePlaybackService)->Unit) {
        val server=Server()
        PreviousTrackPolicy(context).update(JSONObject().put("restartPrevious",false).put("restartPreviousSeconds",3))
        PlaybackCache.settings(context,JSONObject().put("max_bytes",0).put("prefetch",false))
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get()
        val bytes=ByteBuffer.allocate(320044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(320036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(320000)
        }.array()
        server.fixtureBytes=bytes
        val factory=DataSource.Factory {object:DataSource {
            private var source:DataSource=ByteArrayDataSource(bytes)
            override fun addTransferListener(listener:TransferListener) {}
            override fun open(spec:DataSpec):Long {
                source=if(spec.uri.scheme=="file")FileDataSource() else ByteArrayDataSource(bytes)
                if(status!=0 && spec.uri.getQueryParameter("ticket")=="1") throw HttpDataSource.InvalidResponseCodeException(status,"unavailable",null,emptyMap(),spec,ByteArray(0))
                return source.open(spec)
            }
            override fun read(buffer:ByteArray,offset:Int,length:Int)=source.read(buffer,offset,length)
            override fun getUri():Uri?=source.uri
            override fun close()=source.close()
        }}
        // Fail promptly here to exercise service recovery; the production loader policy is tested separately.
        val player=ExoPlayer.Builder(context).setMediaSourceFactory(DefaultMediaSourceFactory(factory).setLoadErrorHandlingPolicy(DefaultLoadErrorHandlingPolicy(0))).build()
        ReflectionHelpers.getField<ExoPlayer>(service,"decoder").release()
        ReflectionHelpers.setField(service,"decoder",player);ReflectionHelpers.setField(service,"api",server)
        val claim=JSONObject().put("session",JSONObject(server.state.toString())).put("lease_token","a".repeat(64)).put("lease_seconds",15)
        service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("claim",JSONObject().put("result",claim).put("elapsedMs",0))),0,1)
        try {work(server,player,service)} finally {controller.destroy();PlaybackCache.resetForTest()}
    }
    private fun saveCurrent(server:Server,corrupt:Boolean=false) {
        OfflineStore(context,server).use {store->
            val resource=server.offlineResource
            store.file(resource.getString("sha256")).writeBytes(if(corrupt)ByteArray(server.fixtureBytes.size) else server.fixtureBytes)
            store.remember(JSONObject().put("id",server.asset).put("sha256",resource.getString("sha256")).put("bytes",server.fixtureBytes.size)
                .put("metadata",server.entry.getJSONObject("track").getJSONObject("metadata")))
        }
    }
    private fun disconnect(server:Server,service:CorePlaybackService) {
        server.networkDown=true
        pump {ReflectionHelpers.getField<Boolean>(service,"networkLost")}
        val held=ReflectionHelpers.getField<Any>(service,"lease")
        ReflectionHelpers.setField(held,"deadline",android.os.SystemClock.elapsedRealtime()-1)
    }
    @Test fun networkDisconnectionUsesRealSavedOriginalAtTheSamePositionAndReturnsPaused()=withOutput(0) {server,player,service->
        saveCurrent(server);pump {player.playbackState==Player.STATE_READY}
        player.seekTo(9000);disconnect(server,service)
        pump {JSONObject(CorePlaybackService.offlineState).optBoolean("active")&&player.playbackState==Player.STATE_READY}
        assertEquals("file",player.currentMediaItem!!.localConfiguration!!.uri.scheme);assertTrue(player.currentPosition>=9000)
        service.sessions.single().player.pause();pump {!player.playWhenReady}
        server.state.getJSONObject("output").put("connected",false);server.networkDown=false
        pump {server.claims==1 && player.currentMediaItem?.localConfiguration?.uri?.scheme=="https" && player.playbackState==Player.STATE_READY}
        assertFalse(player.playWhenReady);assertTrue(player.currentPosition>=9000)
        assertFalse(JSONObject(CorePlaybackService.offlineState).optBoolean("active"))
    }
    @Test fun missingTicketAfterReconnectReleasesCoreOutputAndKeepsSavedAudio()=withOutput(0) {server,player,service->
        saveCurrent(server);pump {player.playbackState==Player.STATE_READY};player.seekTo(9000);disconnect(server,service)
        pump {JSONObject(CorePlaybackService.offlineState).optBoolean("active")&&player.playbackState==Player.STATE_READY}
        server.ticketFailure=404;server.state.getJSONObject("output").put("connected",false);server.networkDown=false
        pump {server.releases==1}
        assertEquals("file",player.currentMediaItem!!.localConfiguration!!.uri.scheme)
        assertTrue(player.playWhenReady);assertTrue(player.currentPosition>=9000)
        assertTrue(JSONObject(CorePlaybackService.offlineState).optBoolean("active"))
        assertFalse(server.state.getJSONObject("output").getBoolean("connected"))
        assertEquals(1,server.claims)
    }
    @Test fun viewingCoreWhileDisconnectedKeepsSavedAudioUntilTheSessionIsRead()=withOutput(0) {server,player,service->
        saveCurrent(server);pump {player.playbackState==Player.STATE_READY};disconnect(server,service)
        pump {JSONObject(CorePlaybackService.offlineState).optBoolean("active")&&player.playbackState==Player.STATE_READY}
        fun openCore():Result<JSONObject> {
            var result:Result<JSONObject>?=null
            ReflectionHelpers.getField<CoroutineScope>(service,"scope").launch {result=runCatching {CorePlaybackService.exitContinuity()}}
            pump {result!=null}
            return checkNotNull(result)
        }
        assertEquals(503,(openCore().exceptionOrNull() as CoreApi.Failure).status)
        assertEquals("file",player.currentMediaItem!!.localConfiguration!!.uri.scheme);assertTrue(player.playWhenReady)
        server.state.getJSONObject("output").put("id","other-player").put("generation",3).put("connected",true)
        server.networkDown=false
        val session=openCore().getOrThrow().getJSONObject("session")
        assertEquals("other-player",session.getJSONObject("output").getString("id"))
        assertEquals(0,server.claims);assertEquals(0,server.commands);assertEquals(0,player.mediaItemCount)
    }
    @Test fun anotherOutputAfterDisconnectionDoesNotGetClaimedOrChanged()=withOutput(0) {server,player,service->
        saveCurrent(server);pump {player.playbackState==Player.STATE_READY};disconnect(server,service)
        pump {JSONObject(CorePlaybackService.offlineState).optBoolean("active")}
        server.state.getJSONObject("output").put("id","other-player").put("generation",3).put("connected",true);server.networkDown=false
        shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(8))
        assertEquals(0,server.claims);assertEquals(0,server.commands);assertEquals("file",player.currentMediaItem!!.localConfiguration!!.uri.scheme)
        assertTrue(JSONObject(CorePlaybackService.offlineState).optBoolean("active"))
    }
    @Test fun sameSizeCorruptSavedFileCannotBecomeAutomaticPlayback()=withOutput(0) {server,player,service->
        saveCurrent(server,true);pump {player.playbackState==Player.STATE_READY};disconnect(server,service)
        pump {JSONObject(CorePlaybackService.offlineState).has("error")}
        assertFalse(JSONObject(CorePlaybackService.offlineState).optBoolean("active"));assertEquals(0,player.mediaItemCount)
    }
    @Test fun knownAuthorizationDenialStopsWithoutAutomaticSavedPlayback()=withOutput(0) {server,player,_->
        saveCurrent(server);pump {player.playbackState==Player.STATE_READY};server.denial=401
        pump {player.mediaItemCount==0}
        assertFalse(JSONObject(CorePlaybackService.offlineState).optBoolean("active"));assertEquals(0,server.claims)
    }
    @Test fun serviceRefreshesTicketKeepsPositionAndReportsLoadingBeforeRecovery()=withOutput {server,player,_->
        val original=server.state.toString()
        pump {server.tickets==2 && player.playbackState==Player.STATE_READY}
        assertTrue(player.currentPosition>=4500);assertNull(player.playerError)
        assertTrue(server.reports.any {it.getString("state")=="loading" && !it.has("error")})
        assertEquals(original,server.state.toString());assertEquals(2,server.tickets);assertEquals(0,server.commands)
    }
    @Test fun remotePauseDuringNewTicketWinsAndDoesNotPrepareOldTrack()=withOutput {server,player,_->
        server.onRefresh={server.state.put("version",2).put("transport_revision",2).put("desired_state","paused")}
        pump {server.tickets==2 && !player.playWhenReady}
        assertNotNull(player.playerError)
        assertEquals("1",player.currentMediaItem!!.localConfiguration!!.uri.getQueryParameter("ticket"))
        shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(10));assertEquals(2,server.tickets)
    }
    @Test fun outputTransferDuringRefreshClearsDecoderWithoutClaimingAgain()=withOutput {server,player,_->
        server.onRefresh={server.state.put("version",2);server.state.getJSONObject("output").put("id","different-output").put("generation",2)}
        pump {server.tickets==2 && player.mediaItemCount==0}
        assertFalse(player.playWhenReady);assertEquals(2,server.tickets)
    }
    @Test fun accountChangeDuringRefreshCannotStartOldAudio()=withOutput {server,player,_->
        server.onRefresh={server.userId="another-account"}
        pump {server.tickets==2 && player.mediaItemCount==0}
        assertFalse(player.playWhenReady);assertEquals(2,server.tickets)
    }
    @Test fun leaseExpiresWhileNewTicketIsDelayedAndLateResponseCannotRestart()=withOutput {server,player,_->
        server.onRefresh={delay(16000)}
        pump {server.tickets==2 && player.mediaItemCount==0}
        shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(20))
        assertFalse(player.playWhenReady);assertEquals(0,player.mediaItemCount);assertEquals(2,server.tickets);assertEquals(0,server.commands)
    }
    @Test fun remoteSeekDuringRetryUsesNewPositionAndNeverRestartsAtOldPosition()=withOutput {server,player,_->
        server.onRefresh={if(server.tickets==2) server.state.put("version",2).put("transport_revision",2).put("seek_revision",2).put("desired_position",9.0)}
        pump {server.tickets==3 && player.playbackState==Player.STATE_READY}
        assertTrue(player.currentPosition>=9000);assertEquals(0,server.commands)
    }
    @Test fun explicitMediaPrepareCanRetryFatalHttpErrorWithoutChangingQueue()=withOutput(403) {server,player,service->
        pump {server.reports.any {it.optString("error")=="file_unavailable"}}
        assertEquals(1,server.tickets)
        val queue=server.state.getJSONArray("queue").toString()
        service.sessions.single().player.prepare()
        pump {server.tickets==2 && player.playbackState==Player.STATE_READY}
        assertEquals(1,server.commands);assertEquals(queue,server.state.getJSONArray("queue").toString());assertTrue(player.currentPosition>=4500)
    }
    @Test fun naturalEndKeepsLeaseWhileStoppedAndAppliesDelayedCoreContinuation()=withOutput(0) {server,player,_->
        server.onReport={body->
            if(body.getString("state")=="ended" && body.getInt("transport_revision")==1) {
                server.state.put("version",2).put("transport_revision",2).put("seek_revision",2)
                    .put("desired_state","stopped").put("desired_position",0)
            }
        }
        pump {player.playbackState==Player.STATE_READY}
        player.seekTo(20000)
        pump {server.reports.count {it.getString("state")=="stopped"}>=3}
        assertFalse(player.playWhenReady);assertEquals(1,server.reports.count {it.getString("state")=="ended"})
        assertEquals(1,server.tickets)
        val continuationStarts=mutableListOf<Long>()
        player.addListener(object:Player.Listener {
            override fun onPositionDiscontinuity(oldPosition:Player.PositionInfo,newPosition:Player.PositionInfo,reason:Int) {
                if(newPosition.mediaItem?.localConfiguration?.uri?.getQueryParameter("ticket")=="2")
                    continuationStarts.add(newPosition.positionMs)
            }
        })
        val next=JSONObject(server.entry.toString()).put("id",UUID.randomUUID().toString())
        server.state.put("version",3).put("transport_revision",3).put("seek_revision",3).put("playback_id",UUID.randomUUID().toString())
            .put("queue",JSONArray().put(server.entry).put(next)).put("current",next).put("current_entry_id",next.getString("id"))
            .put("desired_state","playing").put("desired_position",0)
        pump {server.tickets==2 && player.playbackState==Player.STATE_READY && player.playWhenReady}
        assertEquals(0,server.commands)
        assertEquals("2",player.currentMediaItem!!.localConfiguration!!.uri.getQueryParameter("ticket"))
        // Robolectric's virtual clock can advance during decoder readiness; inspect
        // the actual media replacement position, not later wall-clock playback.
        assertTrue("Continuation must start at zero: $continuationStarts",continuationStarts.contains(0L))
    }
    @Test fun startupRouteDiscoveryAndThirtyPollsDoNotReopenThePlayingStream()=withOutput(0) {server,player,service->
        pump {player.playbackState==Player.STATE_READY && server.reports.isNotEmpty()}
        var verified=true
        var rate=48000
        ReflectionHelpers.setField(service,"route",object:PlaybackRoute(context) {
            override fun snapshot(profileId:String)=JSONObject().put("profile_id",profileId).put("network","unknown")
                .put("route",if(verified) "bluetooth" else "unknown").put("route_verified",verified)
                .also {if(verified) it.put("max_sample_rate",rate)}
        })
        pump {server.negotiations==1}
        assertEquals(1,server.tickets)
        val uri=player.currentMediaItem!!.localConfiguration!!.uri
        repeat(30) {poll->
            verified=poll%2==0
            val reports=server.reports.size
            pump {server.reports.size>reports}
            assertEquals(1,server.tickets)
            assertEquals(uri,player.currentMediaItem!!.localConfiguration!!.uri)
            assertTrue(player.playWhenReady);assertNull(player.playerError)
        }
        // A genuinely different encoding still switches once. Losing the route
        // during that decoder replacement must not switch back to original.
        verified=true;rate=44100
        server.profile=JSONObject().put("codec","mp3").put("kbps",192).put("sample_rate",44100).put("channels",2)
        pump {server.tickets==2 && player.playbackState==Player.STATE_READY}
        repeat(5) {poll->
            verified=poll%2==0
            val reports=server.reports.size
            pump {server.reports.size>reports}
            assertEquals(2,server.tickets)
        }
    }
    @Test fun mediaSessionPauseSilencesBeforeLockedPollingGateAndHttpResponse()=withOutput(0) {server,player,service->
        pump {player.playbackState==Player.STATE_READY && player.playWhenReady && server.reports.isNotEmpty()}
        val gate=ReflectionHelpers.getField<Mutex>(service,"gate")
        assertTrue(gate.tryLock())
        try {
            service.sessions.single().player.pause()
            assertFalse("Local decoder must pause synchronously before waiting for the gate",player.playWhenReady)
            assertEquals(0,server.commands)
        } finally {gate.unlock()}
        server.onCommand={assertFalse(player.playWhenReady);delay(800)}
        pump {server.state.getString("desired_state")=="paused" && server.reports.any {it.getString("state")=="paused"}}
        assertFalse(player.playWhenReady);assertEquals(1,server.commands)
    }
    @Test fun mediaSessionStopAndSkipSilenceBeforeServerAcknowledgement() {
        for(action in listOf("stop","next","previous"))withOutput(0) {server,player,service->
            pump {player.playbackState==Player.STATE_READY && player.playWhenReady}
            server.onCommand={assertFalse("$action was still playing while sending HTTP",player.playWhenReady);delay(500)}
            val controls=service.sessions.single().player
            when(action){"stop"->controls.stop();"next"->controls.seekToNextMediaItem();else->controls.seekToPreviousMediaItem()}
            assertFalse(player.playWhenReady)
            pump {server.commands==1 && server.state.getInt("version")==2}
            if(action=="stop")assertFalse(player.playWhenReady)
            else pump {server.tickets==2 && player.playWhenReady}
        }
    }
    @Test fun controllerAckAppliesDirectlyAndStalePollCannotUndoLocalPause()=withOutput(0) {server,player,service->
        pump {player.playbackState==Player.STATE_READY && player.playWhenReady}
        val complete=CorePlaybackService.controllerCommand("/playback/sessions/${server.id}/commands","POST",
            JSONObject().put("command_id",UUID.randomUUID().toString()).put("action","pause"))!!
        assertFalse(player.playWhenReady)
        val count=server.reports.size
        pump {server.reports.size>count}
        assertFalse("Old playing poll must not resume the locally paused decoder",player.playWhenReady)
        server.state.put("version",2).put("transport_revision",2).put("desired_state","paused")
        complete(JSONObject(server.state.toString()))
        pump {ReflectionHelpers.getField<Any?>(service,"localIntent")==null}
        assertFalse(player.playWhenReady)
        val play=CorePlaybackService.controllerCommand("/playback/sessions/${server.id}/commands","POST",
            JSONObject().put("command_id",UUID.randomUUID().toString()).put("action","play"))!!
        server.state.put("version",3).put("transport_revision",3).put("desired_state","playing")
        play(JSONObject(server.state.toString()))
        // CoroutineStart default on Main.immediate completes without advancing the 2s poll clock.
        shadowOf(Looper.getMainLooper()).idle()
        assertTrue(player.playWhenReady)
    }
    @Test fun controllerFailureAndSupersededRepliesReconcileWithoutRevivingAnOldOutput()=withOutput(0) {server,player,service->
        pump {player.playbackState==Player.STATE_READY && player.playWhenReady}
        fun pending(action:String)=CorePlaybackService.controllerCommand("/playback/sessions/${server.id}/commands","POST",
            JSONObject().put("command_id",UUID.randomUUID().toString()).put("action",action))!!
        val old=pending("next");val pause=pending("pause")
        old(JSONObject(server.state.toString()));shadowOf(Looper.getMainLooper()).idle();assertFalse(player.playWhenReady)
        pause(null) // Rejected/lost response: reconcile with Core's unchanged playing state.
        pump {ReflectionHelpers.getField<Any?>(service,"localIntent")==null && player.playWhenReady}
        val stale=pending("next")
        service.onStartCommand(Intent().putExtra("command_key",ServiceCommands.put("stop",null)),0,1)
        stale(JSONObject(server.state.toString()));shadowOf(Looper.getMainLooper()).idle()
        assertFalse(player.playWhenReady);assertEquals(0,player.mediaItemCount)
    }
}
