package org.musiccore.android

import android.app.PendingIntent
import android.content.Intent
import android.os.Looper
import android.os.SystemClock
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.session.*
import androidx.media3.session.MediaLibraryService.MediaLibrarySession
import com.google.common.collect.ImmutableList
import com.google.common.util.concurrent.Futures
import com.google.common.util.concurrent.ListenableFuture
import com.google.common.util.concurrent.SettableFuture
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.flow.sample
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID
import java.lang.ref.WeakReference

/** A native output adapter for Core's queue and lease protocol. */
@UnstableApi
@OptIn(FlowPreview::class)
class CorePlaybackService: MediaLibraryService() {
    companion object {
        fun playbackOptions(body:JSONObject?):JSONObject {val service=active.get() ?: error("이 기기에서 먼저 재생하세요.");return if(body==null)service.tools.snapshot() else service.tools.update(body)}
        fun refreshGain(){active.get()?.tools?.refreshGain()}
        @Volatile var offlineState:String="{\"active\":false}"; private set
        private var active=WeakReference<CorePlaybackService>(null)
        internal fun disconnectForServerChange() {
            active.get()?.let {service->service.stopOutput();service.scope.cancel()}
            active.clear()
        }
        /** Called on the WebView/main looper before its HTTP request is launched. */
        internal fun controllerCommand(path:String,method:String,body:JSONObject?):((JSONObject?)->Unit)? {
            val service=active.get() ?: return null
            val held=service.lease ?: return null
            if(method!="POST" || path.substringBefore("?")!="/playback/sessions/${held.session}/commands" || body==null || !service.validLease(held))return null
            val marker=service.beginImmediate(body.optString("action"),body.optString("command_id"))
            return {incoming->service.scope.launch {service.gate.withLock {
                if(service.validLease(held)) {
                    val fresh=incoming ?: runCatching {service.api.request("/playback/sessions/${held.session}",expectedOrigin=held.origin)}.getOrNull()
                    if(marker!=null && service.localIntent?.id==marker) {
                        service.localIntent=null
                        service.appliedRevision=-1
                    }
                    if(fresh!=null) {
                        val current=service.state
                        service.apply(if(current!=null && current.optInt("version")>fresh.optInt("version"))current else fresh)
                    }
                    service.controls.refresh()
                }
            }}}
        }
    }
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val gate = Mutex()
    private lateinit var api: CoreApi
    private lateinit var decoder: ExoPlayer
    private lateinit var tools:PlaybackTools
    private var sleepRevision:Int?=null
    private lateinit var controls: CorePlayer
    private lateinit var prefetch:StreamPrefetch
    private lateinit var route:PlaybackRoute
    private var streamOffsetMs=0L
    private var converted=false
    private var qualityVersion=-1
    private var routeKey=""
    private var policyContext:JSONObject?=null
    private var profileKey="original"
    private data class LocalIntent(val id:String,val wasPlaying:Boolean)
    private var localIntent:LocalIntent?=null
    private val recovery=StreamRecovery()
    private var mediaSession: MediaLibrarySession? = null
    private var state: JSONObject? = null
    private var queue = JSONArray()
    private var playlist = emptyList<SimpleBasePlayer.MediaItemData>()
    private var playlistVersion = ""
    private var loadedKey = ""
    private var appliedRevision = -1
    private var appliedSeek = -1
    private var prepared:PreparedPlayback?=null
    private var prepareKey=""
    private var prepareRetryAt=0L
    private var reloadPosition:Pair<String,Long>?=null
    private data class Lease(val token: String, val generation: Int, val session: String, val origin:String,val user:String,@Volatile var deadline: Long, var sequence: Int = 0)
    @Volatile private var lease: Lease? = null
    private var offline:OfflinePlayback?=null
    private lateinit var offlineLibrary:OfflineMediaLibrary
    private lateinit var coreLibrary:CoreMediaLibrary
    private val localSearch=linkedMapOf<String,Pair<Long,List<MediaItem>>>()
    private var searchExpiry:Job?=null
    private val offlineSubscriptions=linkedSetOf<String>()
    private var mediaButtonStart=false
    private var resumeFailurePending=false

    override fun onCreate() {
        super.onCreate()
        active=WeakReference(this)
        api = CoreApi(this)
        if(CoreApi.token.isBlank())runCatching {CoreApi.token=ConnectionProfiles(this,api).credential()}
        route=PlaybackRoute(this)
        prefetch=StreamPrefetch(this,scope,api)
        offlineLibrary=OfflineMediaLibrary(this,api)
        coreLibrary=CoreMediaLibrary(api)
        decoder = ExoPlayer.Builder(this,route.renderers).setLoadControl(AudioBufferPolicy.create()).setMediaSourceFactory(androidx.media3.exoplayer.source.DefaultMediaSourceFactory(PlaybackCache.factory(this))
            .setLoadErrorHandlingPolicy(CoreLoadErrorPolicy())).build().apply {
            setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MUSIC).build(), true)
            setHandleAudioBecomingNoisy(true)
            setWakeMode(C.WAKE_MODE_NETWORK)
        }
        controls = CorePlayer()
        tools=PlaybackTools(this,decoder){
            sleepRevision=state?.optInt("transport_revision")
            scope.launch {gate.withLock {runCatching {command("pause")};controls.refresh()}}
        }
        attachDecoderListeners()
        mediaSession = MediaLibrarySession.Builder(this, controls, LibraryCallback())
            .setSessionActivity(PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .build()
        // The WebView uses our bridge, not a MediaController connection. Register eagerly so
        // Media3 owns the foreground notification even before any external controller connects.
        addSession(mediaSession!!)
        scope.launch {
            OfflineStore.libraryChanges.sample(500).collect {changed->
                val current=OfflineStore.sha256((api.base+"\n"+api.userId).toByteArray()).take(32)
                if(changed==current) {
                    localSearch.clear()
                    for(parent in offlineSubscriptions.toList()) {
                        if((parent!="offline" && !parent.startsWith("offline-plan:$current:")) || mediaSession?.getSubscribedControllers(parent).isNullOrEmpty()) {
                            offlineSubscriptions.remove(parent);continue
                        }
                        mediaSession?.notifyChildrenChanged(parent,Int.MAX_VALUE,LibraryParams.Builder().setOffline(true).build())
                    }
                }
            }
        }
        scope.launch {
            while (isActive) {
                gate.withLock {
                    if (lease != null) {
                        try {
                            val current = state ?: return@withLock
                            val held=lease ?: return@withLock
                            if(!validLease(held)) {stopOutput();return@withLock}
                            apply(api.request("/playback/sessions/${current.getString("id")}?known_version=${current.getInt("version")}&${QueueSync.hint(current)}",expectedOrigin=held.origin))
                            report()
                        } catch (failure: CoreApi.Failure) {
                            if (failure.status in listOf(401, 403, 404)) stopOutput()
                            // A conflicting command is reconciled by the next poll. The watchdog is independent.
                        } catch (_: Exception) { /* Watchdog stops playback if the lease cannot be renewed. */ }
                    }
                }
                delay(2000)
            }
        }
        scope.launch {
            while (isActive) {
                if (lease?.let { !validLease(it) } == true) stopOutput()
                prepared?.let {if(!it.pending && (!it.valid() || !StreamPrefetch.allowed(this@CorePlaybackService))) discardPrepared()}
                offline?.let {it.tick();offlineState=it.snapshotJson()}
                delay(500)
            }
        }
    }

    private fun attachDecoderListeners() {
        decoder.addListener(object: Player.Listener {
            override fun onEvents(player: Player, events: Player.Events) { controls.refresh() }
            override fun onIsPlayingChanged(isPlaying:Boolean) {
                if(isPlaying && offline==null) scope.launch {gate.withLock {
                    val current=state;val held=lease
                    if(current!=null && held!=null && validLease(held)) runCatching {prepareNext(current,held)}
                }}
            }
            override fun onPositionDiscontinuity(oldPosition:Player.PositionInfo,newPosition:Player.PositionInfo,reason:Int) {
                val next=prepared ?: return
                if(offline==null && next.crossed(oldPosition,newPosition,reason)) {
                    // Mark synchronously: a polling report must never attribute new audio to the old entry.
                    if(lease?.let {validLease(it)}!=true || !next.valid()) {discardPrepared();return}
                    scope.launch {gate.withLock {runCatching {commitPrepared()}}}
                }
            }
            override fun onPlaybackStateChanged(playbackState: Int) {
                if (playbackState == Player.STATE_ENDED && offline==null && !tools.blocked) scope.launch { gate.withLock { runCatching { report() } } }
            }
            override fun onPlayWhenReadyChanged(playWhenReady: Boolean, reason: Int) {
                if (!playWhenReady && reason in listOf(Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_FOCUS_LOSS, Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_BECOMING_NOISY))
                    scope.launch { gate.withLock { runCatching { command("pause") } } }
            }
        })
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if(intent?.action==Intent.ACTION_MEDIA_BUTTON && playlist.isEmpty()) mediaButtonStart=true
        val internal = ServiceCommands.take(intent?.getStringExtra("command_key"))
        when (internal?.first) {
            "claim" -> {
                val payload = internal.second
                if (payload != null) scope.launch { gate.withLock {
                    try { acceptClaim(payload.getJSONObject("result"), SystemClock.elapsedRealtime() - payload.optLong("elapsedMs")) }
                    catch (_: Exception) { stopOutput() }
                } }
            }
            "stop" -> stopOutput()
            "offline-play", "offline-resume" -> scope.launch {gate.withLock {
                try {
                    val body=checkNotNull(internal.second)
                    val reference=body.optString("media_id").takeIf {it.isNotBlank()}?.let(OfflineMediaId::parse)
                    startOffline(if(internal.first=="offline-resume") null else UUID.fromString(body.getString("plan_id")).toString(),body.optInt("index",0),reference)
                } catch(failure:Exception) {offlineState=JSONObject(offlineState).put("error",failure.message ?: "저장곡 재생 실패").toString()}
            }}
            "offline-command" -> scope.launch {gate.withLock {
                try {val body=checkNotNull(internal.second);require(offline!=null);if(body.optString("action") in setOf("play","next","previous","select"))tools.resume();command(body.getString("action"),body);offline?.let {offlineState=it.snapshotJson()};controls.refresh()}
                catch(failure:Exception) {offlineState=JSONObject(offlineState).put("error",failure.message ?: "재생 명령 실패").toString()}
            }}
        }
        super.onStartCommand(intent, flags, startId)
        return START_NOT_STICKY
    }

    private suspend fun startOffline(planId:String?,index:Int,reference:OfflineMediaId?=null,playWhenReady:Boolean=true,resumeId:String?=null) {
        // Fail a stale browse selection before interrupting current playback.
        reference?.let {require(it.plan==planId && it.index==index);offlineLibrary.item(it.toString())}
        resumeId?.let {OfflineWrites.read {OfflineStore(this,api).use {store->
            OfflineResumption.validate(store,it,store.resumeSummary()?.getString("queue_id") ?: error("복원 기록이 없습니다."))
        }}}
        if(lease!=null) runCatching {command("release_output")}
        stopOutput()
        try {
            val adapter=OfflinePlayback(this,api,decoder,::metadata);offline=adapter
            adapter.start(planId,index,reference,playWhenReady,resumeId)
            resumeFailurePending=false
            if(playWhenReady) mediaButtonStart=false
            playlist=adapter.playlist;offlineState=adapter.snapshotJson();controls.refresh()
        } catch(failure:Exception) {stopOutput();throw failure}
    }

    private fun stopOutput() {
        tools.cancel();tools.resume();sleepRevision=null
        localIntent=null
        streamOffsetMs=0;converted=false;qualityVersion=-1;routeKey="";policyContext=null;profileKey="original"
        prepared=null;prepareKey="";prepareRetryAt=0;reloadPosition=null
        prefetch.cancel()
        recovery.reset()
        lease = null
        offline?.close();offline=null;offlineState="{\"active\":false}"
        loadedKey = ""; appliedRevision = -1; appliedSeek = -1
        decoder.pause();decoder.stop(); decoder.clearMediaItems()
        decoder.repeatMode=Player.REPEAT_MODE_OFF;decoder.shuffleModeEnabled=false
        // The server owns the queue. With no output lease, the next command
        // reloads its authoritative snapshot instead of retaining a stopped one.
        state=null;playlist=emptyList();queue=JSONArray();playlistVersion=""
        controls.refresh()
    }

    private suspend fun acceptClaim(result: JSONObject, started: Long) {
        stopOutput()
        val incoming = result.getJSONObject("session")
        val output = incoming.getJSONObject("output")
        require(output.getString("id") == api.clientId)
        val token = result.getString("lease_token")
        require(token.length >= 32)
        withContext(Dispatchers.IO) {api.resumeScope=""}
        resumeFailurePending=false
        lease = Lease(token, output.getInt("generation"), incoming.getString("id"), api.base,api.userId,started + (result.getDouble("lease_seconds") * 1000).toLong())
        api.sessionId = incoming.getString("id")
        playlistVersion = ""
        apply(if (incoming.has("queue")) incoming else api.request("/playback/sessions/${UUID.fromString(incoming.getString("id"))}"))
    }

    private fun metadata(item: JSONObject): MediaMetadata {
        val data = item.optJSONObject("metadata") ?: item
        fun values(key: String): String = data.optJSONArray(key)?.let { (0 until it.length()).joinToString(" · ") { i -> it.optString(i) } } ?: data.optString(key, "")
        return MediaMetadata.Builder().setTitle(data.optString("title")).setArtist(values("artist")).setAlbumTitle(data.optString("album"))
            .setIsBrowsable(false).setIsPlayable(true).setMediaType(MediaMetadata.MEDIA_TYPE_MUSIC)
            .setExtras(PlaybackGain.extras(data)).setArtworkUri(android.net.Uri.parse(api.base + "/api/assets/" + item.optString("id") + "/artwork?size=384")).build()
    }

    private fun discardPrepared() {
        val old=prepared;prepared=null
        val failed=old!=null && decoder.playerError!=null
        if(failed) prepareRetryAt=Long.MAX_VALUE // Retry that future item only after an authoritative change.
        if(failed && old?.pending!=true && decoder.currentMediaItemIndex==0)
            reloadPosition=loadedKey to decoder.currentPosition.coerceAtLeast(0)
        if(old?.pending==true || decoder.currentMediaItemIndex>0 || failed) {
            decoder.pause();decoder.stop();decoder.clearMediaItems();loadedKey=""
        } else if(decoder.mediaItemCount>1) decoder.removeMediaItems(1,decoder.mediaItemCount)
    }

    private suspend fun prepareNext(incoming:JSONObject,held:Lease) {
        if(converted || prepared!=null || !incoming.optBoolean("prepared_transitions") || !StreamPrefetch.allowed(this) ||
            incoming.optString("desired_state")!="playing" || !decoder.isPlaying || decoder.playerError!=null ||
            decoder.currentMediaItemIndex!=0) return
        val duration=incoming.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")?.optDouble("duration",0.0) ?: 0.0
        if(duration<=0 || duration-decoder.currentPosition/1000.0>60) return
        val key="${held.generation}:${incoming.getString("playback_id")}:${incoming.getInt("version")}:${PlaybackCache.generation}"
        if(prepareKey==key && SystemClock.elapsedRealtime()<prepareRetryAt) return
        prepareKey=key;prepareRetryAt=SystemClock.elapsedRealtime()+10000
        val started=SystemClock.elapsedRealtime()
        prefetch.cancel()
        try {
            val result=api.request("/playback/sessions/${held.session}/output/prepare-next","POST",
                leaseBody(held).put("expected_version",incoming.getInt("version")),held.origin)
            if(!validLease(held)) return
            val data=result.optJSONObject("next") ?: run {prepareRetryAt=Long.MAX_VALUE;return}
            val next=PreparedPlayback(data,held.generation,incoming.getInt("seek_revision"),started)
            if(!next.matches(checkNotNull(state)) || !next.valid() || !StreamPrefetch.allowed(this) ||
                decoder.currentMediaItemIndex!=0 || decoder.playbackState==Player.STATE_ENDED || !decoder.playWhenReady) return
            val url=data.getString("url")
            require(url.startsWith("/api/media/") && !url.startsWith("//"))
            val item=MediaItem.Builder().setMediaId(next.playbackId).setUri(held.origin+url)
                .setCustomCacheKey(PlaybackCache.key(api,data.getString("sha256"))).setMediaMetadata(metadata(data.getJSONObject("track"))).build()
            prefetch.cancel();prepared=next
            decoder.addMediaItem(item)
        } catch(failure:CoreApi.Failure) {
            if(failure.status in listOf(401,403)) {stopOutput();throw failure}
            // Optional preparation must not interrupt a valid current stream.
        } catch(cancelled:CancellationException) {throw cancelled}
          catch(_:Exception) { /* Normal ended/report path remains available. */ }
    }

    private suspend fun commitPrepared() {
        val next=prepared?.takeIf {it.pending} ?: return
        val held=lease ?: return
        if(!validLease(held)) {stopOutput();return}
        val body=next.body(leaseBody(held)) {++held.sequence}
        val started=SystemClock.elapsedRealtime()
        try {
            val result=api.request("/playback/sessions/${held.session}/output/transition?${state?.let {QueueSync.hint(it)} ?: ""}","POST",body,held.origin)
            if(!validLease(held) || prepared!==next) return
            held.deadline=started+(result.getDouble("lease_seconds")*1000).toLong()
            apply(result.getJSONObject("session"))
        } catch(failure:CoreApi.Failure) {
            if(failure.status==409 || failure.status==400) {
                // The command may have won remotely. Read before discarding already playing audio.
                decoder.pause()
                val fresh=api.request("/playback/sessions/${held.session}",expectedOrigin=held.origin)
                if(validLease(held) && prepared===next) {
                    if(!next.adopted(fresh)) discardPrepared()
                    apply(fresh)
                    if(validLease(held) && loadedKey=="${held.generation}:${fresh.optString("playback_id")}")
                        decoder.playWhenReady=localIntent==null && fresh.optString("desired_state")=="playing"
                }
            } else {if(failure.status in listOf(401,403,404)) stopOutput();throw failure}
        }
        // On a lost response keep the exact request/command ID. Polling retries it;
        // the independent lease watchdog still bounds disconnected playback.
    }

    /** Native presentation keeps the complete occurrence order, not catalog metadata.
     * A command response can also belong to the WebView, so never attach or prune
     * its queue in place. Current/lease/transport fields retain their wire values.
     */
    private fun holdState(wire:JSONObject):JSONObject {
        val received=wire.optJSONArray("queue")
        val heldQueue=when {
            received===queue -> queue
            received!=null -> JSONArray().apply {
                for(i in 0 until received.length()) {
                    val entry=received.getJSONObject(i);val track=entry.getJSONObject("track");val data=track.getJSONObject("metadata")
                    val display=JSONObject()
                    for(key in listOf("title","artist","album","duration","replaygain_track_gain","replaygain_album_gain","replaygain_track_peak","replaygain_album_peak")) if(data.has(key)) {
                        val value=data.get(key)
                        // Artist arrays are small but mutable. A later caller edit
                        // must not alter a retained queue when a wire hint reuses it.
                        display.put(key,if(value is JSONArray)JSONArray(value.toString()) else value)
                    }
                    put(JSONObject().put("id",entry.getString("id")).put("asset_id",entry.getString("asset_id"))
                        .put("track",JSONObject().put("id",track.optString("id")).put("metadata",display)))
                }
            }
            QueueSync.reusable(state,wire) -> queue
            else -> null
        }
        queue=heldQueue ?: JSONArray()
        return JSONObject().apply {
            wire.keys().forEach {key->if(key!="queue")put(key,wire.get(key))}
            put("queue",heldQueue ?: JSONObject.NULL)
        }.also {state=it}
    }

    private suspend fun apply(wire: JSONObject) {
        val held = lease ?: return
        if(!validLease(held)) {stopOutput();return}
        val output = wire.getJSONObject("output")
        if (wire.getString("id") != held.session || output.optString("id") != api.clientId || output.optInt("generation") != held.generation || !output.optBoolean("connected")) {
            stopOutput(); return
        }
        if (state?.optString("id") == wire.optString("id") && wire.getInt("version") < (state?.optInt("version") ?: 0)) return
        if (wire.isNull("queue") && !QueueSync.reusable(state, wire)) {
            // A Controller and its native service can have different queue snapshots.
            // Fetch the missing snapshot instead of combining new state with an old queue.
            apply(api.request("/playback/sessions/${held.session}", expectedOrigin=held.origin))
            return
        }
        val receivedQueue = wire.optJSONArray("queue")
        val fullQueue = receivedQueue != null && receivedQueue !== queue
        val incoming=holdState(wire)
        if(sleepRevision!=null && sleepRevision!=incoming.optInt("transport_revision")){sleepRevision=null;tools.resume()}
        if (fullQueue || playlistVersion != QueueSync.revision(incoming)) {
            playlistVersion = QueueSync.revision(incoming)
            playlist = (0 until queue.length()).map { i ->
                val entry = queue.getJSONObject(i); val track = entry.getJSONObject("track")
                SimpleBasePlayer.MediaItemData.Builder(entry.getString("id"))
                    .setMediaItem(MediaItem.Builder().setMediaId(entry.getString("asset_id")).setMediaMetadata(metadata(track)).build())
                    .setDurationUs((track.getJSONObject("metadata").optDouble("duration", 0.0) * 1_000_000).toLong())
                    .setIsSeekable(true).build()
            }
        }
        controls.refresh()
        if(localIntent!=null || tools.blocked)return // Keep local silence across stale polls, timer expiry and in-flight commands.
        prepared?.let {next->
            if(next.pending && next.adopted(incoming) && decoder.currentMediaItem?.mediaId==next.playbackId) {
                // Media3 already changed periods. Acknowledgement must not prepare or seek it again.
                prepared=null;loadedKey="${held.generation}:${next.playbackId}"
                appliedRevision=next.transport+1;appliedSeek=next.seekRevision+1;recovery.reset()
                if(decoder.currentMediaItemIndex>0) decoder.removeMediaItems(0,decoder.currentMediaItemIndex)
            } else if(next.pending && next.matches(incoming)) {
                return
            } else if(!next.matches(incoming) || !next.valid() || !StreamPrefetch.allowed(this) || decoder.playerError!=null) discardPrepared()
        }
        val current=incoming.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")
        val playbackId=incoming.optString("playback_id")
        val prefetchOrigin=api.base
        val transportChanged=appliedRevision != incoming.getInt("transport_revision")
        if (incoming.isNull("current")) {
            decoder.pause();decoder.stop(); decoder.clearMediaItems(); loadedKey = ""
            recovery.reset()
            appliedRevision = incoming.getInt("transport_revision")
            return
        }
        val key = "${held.generation}:${incoming.getString("playback_id")}";
        val context=route.snapshot(api.clientId)
        val nextQuality=output.optJSONObject("quality")?.optInt("version",0) ?: 0
        val nextRoute=PlaybackRoute.policyKey(context,policyContext)
        var qualityChanged=qualityVersion!=nextQuality || routeKey!=nextRoute
        val seekChanged=appliedSeek!=incoming.getInt("seek_revision")
        if(qualityChanged && loadedKey==key && !seekChanged && decoder.playerError==null) {
            // Negotiate while playback continues. Same encoded bytes mean no pause,
            // ticket request, cache eviction or decoder prepare.
            val proposal=api.request("/playback/sessions/${held.session}/output/quality","POST",
                leaseBody(held).put("context",context),held.origin)
            if(!validLease(held) || proposal.getString("playback_id")!=playbackId) return
            qualityChanged=PlaybackRoute.streamProfileKey(proposal.optJSONObject("stream"))!=profileKey
            if(!qualityChanged) {
                qualityVersion=proposal.getInt("quality_version");routeKey=nextRoute
                if(context.optBoolean("route_verified") || policyContext==null) policyContext=JSONObject(context.toString())
            }
        }
        if (loadedKey != key || qualityChanged || converted && seekChanged) {
            val position=if(loadedKey==key && !seekChanged) absolutePosition() else
                reloadPosition?.takeIf {it.first==key && !seekChanged}?.second ?: (incoming.getDouble("desired_position")*1000).toLong()
            discardPrepared();prefetch.cancel()
            recovery.reset()
            decoder.pause()
            val ticket = api.request("/playback/sessions/${held.session}/output/ticket", "POST",
                leaseBody(held).put("context",context).put("start",position/1000.0),held.origin)
            if (!validLease(held)) return
            if (ticket.getString("playback_id") != incoming.getString("playback_id")) return
            val url = ticket.getString("url")
            require(url.startsWith("/api/media/") && !url.startsWith("//"))
            val selection=ticket.optJSONObject("stream")
            converted=selection?.optJSONObject("profile")!=null
            streamOffsetMs=if(converted) ((selection?.optDouble("start",0.0) ?: 0.0)*1000).toLong() else 0
            qualityVersion=ticket.optInt("quality_version",nextQuality);routeKey=nextRoute
            if(context.optBoolean("route_verified") || policyContext==null) policyContext=JSONObject(context.toString())
            profileKey=PlaybackRoute.streamProfileKey(selection)
            reloadPosition=null
            loadedKey = key
            appliedSeek = incoming.getInt("seek_revision")
            decoder.setMediaItem(MediaItem.Builder().setMediaId(incoming.getJSONObject("current").getString("asset_id"))
                .setCustomCacheKey(ticket.optJSONObject("cache_current")?.let {PlaybackCache.key(api,it.getString("sha256"))})
                .setUri(held.origin + url).setMediaMetadata(metadata(incoming.getJSONObject("current").getJSONObject("track"))).build(),
                if(converted) 0 else position)
            decoder.prepare()
            decoder.playWhenReady=localIntent==null && incoming.getString("desired_state")=="playing"
        }
        if (appliedSeek != incoming.getInt("seek_revision")) {
            decoder.seekTo((incoming.getDouble("desired_position") * 1000).toLong())
            appliedSeek = incoming.getInt("seek_revision")
        }
        appliedRevision = incoming.getInt("transport_revision")
        if(transportChanged) decoder.playWhenReady = localIntent==null && incoming.getString("desired_state") == "playing"
        var latest:JSONObject?=null
        recovery.recover(decoder,transportChanged,{
            localIntent==null && validLease(held) && loadedKey==key && state?.optInt("transport_revision")==incoming.getInt("transport_revision") && incoming.getString("desired_state")=="playing"
        },{converted}) {
            val ticket=api.request("/playback/sessions/${held.session}/output/ticket","POST",
                leaseBody(held).put("context",context).put("start",absolutePosition()/1000.0),held.origin)
            if(!validLease(held)) return@recover null
            latest=api.request("/playback/sessions/${held.session}?known_version=${incoming.getInt("version")}&${QueueSync.hint(incoming)}",expectedOrigin=held.origin)
            val fresh=checkNotNull(latest)
            val output=fresh.getJSONObject("output")
            if(!validLease(held) || fresh.getInt("transport_revision")!=incoming.getInt("transport_revision") ||
                fresh.optString("playback_id")!=incoming.getString("playback_id") || fresh.optString("desired_state")!="playing" ||
                output.optString("id")!=api.clientId || output.optInt("generation")!=held.generation || !output.optBoolean("connected") ||
                ticket.getString("playback_id")!=incoming.getString("playback_id")) return@recover null
            val url=ticket.getString("url")
            require(url.startsWith("/api/media/") && !url.startsWith("//"))
            val selection=ticket.optJSONObject("stream")
            profileKey=PlaybackRoute.streamProfileKey(selection)
            converted=selection?.optJSONObject("profile")!=null
            streamOffsetMs=if(converted) ((selection?.optDouble("start",0.0) ?: 0.0)*1000).toLong() else 0
            decoder.currentMediaItem!!.buildUpon().setUri(held.origin+url)
                .setCustomCacheKey(ticket.optJSONObject("cache_current")?.let {PlaybackCache.key(api,it.getString("sha256"))}).build()
        }
        // A pause/seek/track change received during authorization wins over the old recovery.
        latest?.let {
            val output=it.getJSONObject("output")
            if(validLease(held) && (it.getInt("version")!=incoming.getInt("version") || output.optString("id")!=api.clientId ||
                output.optInt("generation")!=held.generation || !output.optBoolean("connected"))) {apply(it);return}
        }
        if(validLease(held)) prepareNext(incoming,held)
        prefetch.update("${held.generation}:$playbackId:${incoming.getInt("version")}",decoder.currentPosition.coerceAtLeast(0)/1000.0,
            current?.optDouble("duration",0.0) ?: 0.0,!incoming.optBoolean("prepared_transitions") && incoming.optString("desired_state")=="playing" && loadedKey=="${held.generation}:$playbackId" && decoder.isPlaying,
            {lease===held && SystemClock.elapsedRealtime()<held.deadline}) {
                api.request("/playback/sessions/${held.session}/output/ticket","POST",leaseBody(held),prefetchOrigin).also {
                    require(it.getString("playback_id")==playbackId)
                }
            }
        controls.refresh()
    }

    private fun validLease(held:Lease)=lease===held && api.base==held.origin && api.userId==held.user && SystemClock.elapsedRealtime()<held.deadline
    private fun leaseBody(held: Lease) = JSONObject().put("generation", held.generation).put("lease_token", held.token)
    private fun absolutePosition()=streamOffsetMs+decoder.currentPosition.coerceAtLeast(0)
    private suspend fun report() {
        if(prepared?.pending==true) {commitPrepared();return}
        val held = lease ?: return
        val current = state ?: return
        if (appliedRevision != current.getInt("transport_revision")) return
        val started = SystemClock.elapsedRealtime()
        if (!validLease(held)) { stopOutput(); return }
        val observed = when {
            tools.blocked -> "paused"
            recovery.pending -> "loading"
            decoder.playerError != null -> "error"
            current.isNull("current") || current.optString("desired_state") == "stopped" -> "stopped"
            decoder.playbackState == Player.STATE_ENDED && current.optString("desired_state") == "playing" -> "ended"
            !decoder.playWhenReady -> "paused"
            decoder.playbackState != Player.STATE_READY -> "loading"
            else -> "playing"
        }
        val body = leaseBody(held).put("sequence", ++held.sequence).put("transport_revision", appliedRevision)
            .put("entry_id", current.opt("current_entry_id")).put("state", observed)
            .put("position",(absolutePosition()/1000.0).coerceAtMost(current.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")?.optDouble("duration",Double.MAX_VALUE) ?: Double.MAX_VALUE))
            .put("context",route.snapshot(api.clientId))
        if (!recovery.pending) decoder.playerError?.let {body.put("error",StreamFailure.category(it))}
        val result = api.request("/playback/sessions/${held.session}/output/report?known_version=${current.getInt("version")}&${QueueSync.hint(current)}", "POST", body,held.origin)
        if (!validLease(held)) return
        held.deadline = started + (result.getDouble("lease_seconds") * 1000).toLong()
        apply(result.getJSONObject("session"))
    }

    private suspend fun ensureState() {
        if (state == null) {
            val initial = if (api.sessionId.isNotBlank()) api.request("/playback/sessions/${api.sessionId}") else api.request("/playback/current", "PUT")
            initial.getJSONArray("queue") // Bootstrap requires an authoritative complete queue.
            holdState(initial)
        }
    }
    private suspend fun command(action: String, values: JSONObject = JSONObject()) {
        offline?.let {if(action=="stop") stopOutput() else it.command(action,values);controls.refresh();return}
        if(prepared?.pending==true) commitPrepared()
        ensureState()
        val current = state ?: return
        val body = JSONObject(values.toString()).put("action", action).put("command_id", UUID.randomUUID().toString()).put("expected_version", current.getInt("version"))
        val path = "/playback/sessions/${current.getString("id")}/commands?${QueueSync.hint(current)}"
        val result = try { api.request(path, "POST", body) } catch (failure: CoreApi.Failure) {
            if (failure.status == 409) {
                val fresh = api.request("/playback/sessions/${current.getString("id")}")
                fresh.getJSONArray("queue")
                holdState(fresh)
                if (lease != null) apply(fresh)
            }
            throw failure
        }
            catch (_: java.io.IOException) { api.request(path, "POST", body) } // Retry the same idempotent command.
        val updated = result.getJSONObject("session")
        if (lease == null && action in listOf("play", "replace", "select")) {
            holdState(updated)
            val started = SystemClock.elapsedRealtime()
            val claim = api.request("/playback/sessions/${updated.getString("id")}/output/claim", "POST", JSONObject()
                .put("command_id", UUID.randomUUID().toString()).put("expected_version", updated.getInt("version"))
                .put("client_id", api.clientId).put("label", "Android 네이티브").put("takeover", true))
            acceptClaim(claim, started)
        } else apply(updated)
    }

    private fun beginImmediate(action:String,id:String=UUID.randomUUID().toString()):String? {
        if(action !in setOf("pause","stop","next","previous","select","replace","clear","release_output") ||
            lease?.let {validLease(it)}!=true || id.isBlank())return null
        localIntent=LocalIntent(id,localIntent?.wasPlaying ?: decoder.playWhenReady)
        decoder.pause() // Must precede the network mutex, not only the HTTP call.
        controls.refresh()
        return id
    }

    private suspend fun finishImmediate(marker:String?) {
        if(marker==null || localIntent?.id!=marker)return
        localIntent=null
        val current=state
        if(current!=null && lease?.let {validLease(it)}==true) {
            appliedRevision=-1
            apply(current)
        }
        controls.refresh()
    }

    private fun future(action:String?=null,work: suspend () -> Unit): ListenableFuture<*> {
        val result = SettableFuture.create<Void>()
        val marker=action?.let {beginImmediate(it)}
        scope.launch {
            try { gate.withLock { try {work()} finally {finishImmediate(marker)} }; result.set(null) }
            catch (failure: Exception) { result.setException(failure) }
        }
        return result
    }

    private inner class CorePlayer: SimpleBasePlayer(Looper.getMainLooper()) {
        private val timeline=PlayerTimeline()
        private val commands = Player.Commands.Builder().addAll(Player.COMMAND_PLAY_PAUSE, Player.COMMAND_PREPARE, Player.COMMAND_STOP,
            Player.COMMAND_GET_CURRENT_MEDIA_ITEM, Player.COMMAND_GET_TIMELINE, Player.COMMAND_GET_METADATA,
            Player.COMMAND_SEEK_IN_CURRENT_MEDIA_ITEM, Player.COMMAND_SEEK_TO_MEDIA_ITEM, Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM,
            Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM, Player.COMMAND_SEEK_TO_NEXT, Player.COMMAND_SEEK_TO_PREVIOUS,
            Player.COMMAND_SET_REPEAT_MODE, Player.COMMAND_SET_SHUFFLE_MODE, Player.COMMAND_SET_MEDIA_ITEM).build()
        fun refresh() { invalidateState() }
        override fun getState(): State {
            val current = this@CorePlaybackService.state
            val audibleEntry=prepared?.takeIf {it.pending}?.entryId ?: current?.optString("current_entry_id")
            val items=offline?.playlist ?: playlist
            val builder=timeline.builder(items)
            val index = if(offline!=null) decoder.currentMediaItemIndex else timeline.index(audibleEntry)
            return builder.setAvailableCommands(commands).setCurrentMediaItemIndex(if (items.isEmpty()) C.INDEX_UNSET else index)
                .setPlaybackState(if (playlist.isEmpty()) Player.STATE_IDLE else if(recovery.pending) Player.STATE_BUFFERING else decoder.playbackState)
                .setPlayWhenReady(decoder.playWhenReady, Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST)
                .setContentPositionMs { absolutePosition() }.setContentBufferedPositionMs { streamOffsetMs+decoder.bufferedPosition.coerceAtLeast(0) }
                .setTotalBufferedDurationMs { decoder.totalBufferedDuration.coerceAtLeast(0) }.setIsLoading(decoder.isLoading)
                .setPlayerError(if(recovery.pending) null else decoder.playerError)
                .setAudioAttributes(decoder.audioAttributes).setAudioSessionId(decoder.audioSessionId)
                .setRepeatMode(if(offline!=null) decoder.repeatMode else when (current?.optString("repeat_mode")) { "one" -> Player.REPEAT_MODE_ONE; "all" -> Player.REPEAT_MODE_ALL; else -> Player.REPEAT_MODE_OFF })
                .setShuffleModeEnabled(if(offline!=null) decoder.shuffleModeEnabled else current?.optBoolean("shuffled") == true).build()
        }
        override fun handleSetPlayWhenReady(playWhenReady: Boolean) = future(if(playWhenReady) null else "pause") {
            if(playWhenReady && resumeFailurePending) {resumeFailurePending=false;error("저장곡 재개가 취소됐습니다. 다시 선택하세요.")}
            // Media3 calls play even after a failed resumption callback. Do not claim an unrelated Core queue.
            require(!playWhenReady || playlist.isNotEmpty()) {"재생할 저장곡이나 선택한 곡이 없습니다."}
            command(if (playWhenReady) "play" else "pause")
            if(playWhenReady) mediaButtonStart=false
        }
        override fun handlePrepare() = future {
            if(decoder.playerError!=null) {
                if(offline!=null) {decoder.prepare();controls.refresh()}
                else if(lease!=null && this@CorePlaybackService.state?.optString("desired_state")=="playing") command("play")
            }
        }
        override fun handleStop() = future("stop") { command("stop") }
        override fun handleSetRepeatMode(repeatMode: Int) = future { command("repeat", JSONObject().put("repeat_mode", when(repeatMode) { Player.REPEAT_MODE_ONE -> "one"; Player.REPEAT_MODE_ALL -> "all"; else -> "off" })) }
        override fun handleSetShuffleModeEnabled(shuffleModeEnabled: Boolean) = future { command("shuffle", JSONObject().put("shuffled", shuffleModeEnabled)) }
        override fun handleSeek(mediaItemIndex: Int, positionMs: Long, seekCommand: Int) = future(when(seekCommand) {
            Player.COMMAND_SEEK_TO_NEXT,Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM->"next"
            Player.COMMAND_SEEK_TO_PREVIOUS,Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM->"previous"
            else->if(mediaItemIndex!=currentMediaItemIndex) "select" else null
        }) {
            when(seekCommand) {
                Player.COMMAND_SEEK_TO_NEXT, Player.COMMAND_SEEK_TO_NEXT_MEDIA_ITEM -> command("next")
                Player.COMMAND_SEEK_TO_PREVIOUS, Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM -> {
                    if(PreviousTrackPolicy(this@CorePlaybackService).restart(absolutePosition()))command("seek",JSONObject().put("position",0))
                    else command("previous",JSONObject().put("previous_item",true))
                }
                else -> {
                    if(offline!=null) {
                        if(mediaItemIndex!=decoder.currentMediaItemIndex) command("select",JSONObject().put("index",mediaItemIndex).put("play_when_ready",decoder.playWhenReady))
                        if(positionMs!=C.TIME_UNSET) command("seek",JSONObject().put("position",positionMs.coerceAtLeast(0)/1000.0))
                        return@future
                    }
                    val entry = queue.optJSONObject(mediaItemIndex)
                    if (entry != null && entry.optString("id") != this@CorePlaybackService.state?.optString("current_entry_id")) command("select", JSONObject().put("entry_id", entry.getString("id")).put("play_when_ready",localIntent?.wasPlaying ?: decoder.playWhenReady))
                    if (positionMs != C.TIME_UNSET) command("seek", JSONObject().put("position", positionMs.coerceAtLeast(0) / 1000.0))
                }
            }
        }
        override fun handleSetMediaItems(mediaItems: MutableList<MediaItem>, startIndex: Int, startPositionMs: Long) = future {
            if(mediaItems.any {OfflineResumption.owns(it.mediaId)}) {
                require(mediaItems.size==1)
                try {startOffline(null,0,playWhenReady=false,resumeId=mediaItems.single().mediaId)}
                catch(failure:Exception) {failedResumption(failure);throw failure}
                return@future
            }
            if(mediaItems.any {OfflineMediaLibrary.owns(it.mediaId)}) {
                require(mediaItems.size==1) {"저장 목록에서 한 곡을 선택하세요."}
                val ref=OfflineMediaId.parse(mediaItems.single().mediaId)
                startOffline(ref.plan,ref.index,ref,decoder.playWhenReady)
                if(startPositionMs>0) command("seek",JSONObject().put("position",startPositionMs/1000.0))
                return@future
            }
            if(mediaItems.any {CoreMediaLibrary.owns(it.mediaId)}) {
                require(mediaItems.size==1) {"앨범이나 목록에서 한 곡을 선택하세요."}
                val selection=coreLibrary.selection(mediaItems.single().mediaId).put("play_when_ready",decoder.playWhenReady)
                if(offline!=null) stopOutput()
                command("replace",selection)
                if(startPositionMs>0) command("seek",JSONObject().put("position",startPositionMs/1000.0))
                return@future
            }
            val playWhenReady=decoder.playWhenReady
            if(offline!=null) stopOutput()
            val ids = JSONArray(mediaItems.map { UUID.fromString(it.mediaId).toString() })
            command("replace", JSONObject().put("source", JSONObject().put("asset_ids", ids)).put("start_index", startIndex.coerceAtLeast(0)).put("play_when_ready",playWhenReady))
            if (startPositionMs > 0) command("seek", JSONObject().put("position", startPositionMs / 1000.0))
        }
    }

    private fun folder(id: String, name: String) = MediaItem.Builder().setMediaId(id).setMediaMetadata(MediaMetadata.Builder()
        .setTitle(name).setIsBrowsable(true).setIsPlayable(false).setMediaType(MediaMetadata.MEDIA_TYPE_FOLDER_MIXED).build()).build()
    private inner class LibraryCallback: MediaLibrarySession.Callback {
        override fun onPlaybackResumption(session:MediaSession,controller:MediaSession.ControllerInfo,isForPlayback:Boolean):ListenableFuture<MediaSession.MediaItemsWithStartPosition> {
            val result=SettableFuture.create<MediaSession.MediaItemsWithStartPosition>()
            scope.launch {
                try {
                    if(isForPlayback) require(withContext(Dispatchers.IO) {OfflineResumption.available(this@CorePlaybackService,api,true)}) {"저장곡 재개 설정·파일을 확인하세요."}
                    result.set(OfflineResumption.describe(this@CorePlaybackService,api))
                } catch(failure:Exception) {
                    if(isForPlayback) failedResumption(failure)
                    result.setException(failure)
                }
            }
            return result
        }
        override fun onConnect(session: MediaSession, controller: MediaSession.ControllerInfo): MediaSession.ConnectionResult =
            if (controller.isTrusted || controller.packageName == packageName) super.onConnect(session, controller) else MediaSession.ConnectionResult.reject()
        override fun onGetLibraryRoot(session: MediaLibrarySession, browser: MediaSession.ControllerInfo, params: LibraryParams?) =
            Futures.immediateFuture(LibraryResult.ofItem(folder("root", "Music Core"), params))
        override fun onSubscribe(session:MediaLibrarySession,browser:MediaSession.ControllerInfo,parentId:String,params:LibraryParams?):ListenableFuture<LibraryResult<Void>> {
            // Default callback validates the item. Only registered saved folders are remembered.
            val result=super.onSubscribe(session,browser,parentId,params)
            if(OfflineMediaLibrary.owns(parentId)) result.addListener({
                if(runCatching {result.get().resultCode==LibraryResult.RESULT_SUCCESS}.getOrDefault(false)) {
                    if(offlineSubscriptions.size>=100) offlineSubscriptions.remove(offlineSubscriptions.first())
                    offlineSubscriptions.add(parentId)
                }
            },androidx.core.content.ContextCompat.getMainExecutor(this@CorePlaybackService))
            return result
        }
        override fun onGetChildren(session: MediaLibrarySession, browser: MediaSession.ControllerInfo, parentId: String, page: Int, pageSize: Int, params: LibraryParams?): ListenableFuture<LibraryResult<ImmutableList<MediaItem>>> {
            val result = SettableFuture.create<LibraryResult<ImmutableList<MediaItem>>>()
            scope.launch {
                try {
                    val offset=OfflineMediaLibrary.pageOffset(page,pageSize)
                    val count = pageSize.coerceAtMost(100)
                    val items = when {
                        parentId == "root" -> (if(params?.isOffline==true) listOf(folder("offline","저장된 음악")) else listOf(folder("albums", "앨범"), folder("playlists", "재생목록"),folder("offline","저장된 음악"))).drop(offset).take(count)
                        OfflineMediaLibrary.owns(parentId) -> offlineLibrary.children(parentId,page,pageSize)
                        params?.isOffline==true -> emptyList()
                        parentId in listOf("albums","playlists") || CoreMediaLibrary.owns(parentId) -> coreLibrary.children(parentId,page,pageSize)
                        else -> emptyList()
                    }
                    result.set(LibraryResult.ofItemList(items, if(OfflineMediaLibrary.owns(parentId)) LibraryParams.Builder().setOffline(true).build() else params))
                } catch (_: Exception) { result.set(LibraryResult.ofError(LibraryResult.RESULT_ERROR_IO)) }
            }
            return result
        }
        override fun onGetItem(session: MediaLibrarySession, browser: MediaSession.ControllerInfo, mediaId: String): ListenableFuture<LibraryResult<MediaItem>> {
            val result = SettableFuture.create<LibraryResult<MediaItem>>()
            scope.launch {
                try {
                    val item = when (mediaId) {
                        "root" -> folder("root", "Music Core")
                        "albums" -> folder("albums", "앨범")
                        "playlists" -> folder("playlists", "재생목록")
                        else -> {
                            if(OfflineMediaLibrary.owns(mediaId)) {
                                result.set(LibraryResult.ofItem(offlineLibrary.item(mediaId),LibraryParams.Builder().setOffline(true).build()));return@launch
                            }
                            if(CoreMediaLibrary.owns(mediaId)) {
                                result.set(LibraryResult.ofItem(coreLibrary.item(mediaId),null));return@launch
                            }
                            val id = UUID.fromString(mediaId).toString()
                            val rows = api.request("/catalog/query", "POST", JSONObject().put("asset_ids", JSONArray().put(id)).put("include_unavailable", false)).getJSONArray("items")
                            if (rows.length() != 1) throw IllegalArgumentException("Track unavailable")
                            playable(rows.getJSONObject(0))
                        }
                    }
                    result.set(LibraryResult.ofItem(item, null))
                } catch (_: Exception) { result.set(LibraryResult.ofError(LibraryResult.RESULT_ERROR_BAD_VALUE)) }
            }
            return result
        }
        override fun onSearch(session: MediaLibrarySession, browser: MediaSession.ControllerInfo, query: String, params: LibraryParams?): ListenableFuture<LibraryResult<Void>> {
            val result = SettableFuture.create<LibraryResult<Void>>()
            scope.launch {
                try {
                    require(query.length<=500)
                    val key=searchKey(browser,query);localSearch.remove(key)
                    val count=try {
                        if(params?.isOffline==true) throw java.io.IOException("Offline search")
                        api.request("/catalog/query", "POST", JSONObject().put("query", query).put("include_unavailable", false).put("limit", 1)).getInt("total")
                    } catch(cancelled:CancellationException) {throw cancelled}
                      catch(_:Exception) {rememberSearch(key,offlineLibrary.search(query)).size}
                    session.notifySearchResultChanged(browser, query, count, params)
                    result.set(LibraryResult.ofVoid(params))
                } catch (_: Exception) { result.set(LibraryResult.ofError(LibraryResult.RESULT_ERROR_IO)) }
            }
            return result
        }
        override fun onGetSearchResult(session: MediaLibrarySession, browser: MediaSession.ControllerInfo, query: String, page: Int, pageSize: Int, params: LibraryParams?): ListenableFuture<LibraryResult<ImmutableList<MediaItem>>> {
            val result = SettableFuture.create<LibraryResult<ImmutableList<MediaItem>>>()
            scope.launch {
                try {
                    require(query.length<=500)
                    val offset=OfflineMediaLibrary.pageOffset(page,pageSize);val count=pageSize.coerceAtMost(100)
                    val key=searchKey(browser,query)
                    expireSearch()
                    var local=localSearch[key]?.second
                    if(local==null && params?.isOffline==true) local=rememberSearch(key,offlineLibrary.search(query))
                    val items=if(local!=null) local.drop(offset).take(count) else try {
                        val rows=api.request("/catalog/query", "POST", JSONObject().put("query", query).put("include_unavailable",false).put("limit",count).put("offset",offset)).getJSONArray("items")
                        (0 until rows.length()).map {playable(rows.getJSONObject(it))}
                    } catch(cancelled:CancellationException) {throw cancelled}
                      catch(_:Exception) {local=rememberSearch(key,offlineLibrary.search(query));local!!.drop(offset).take(count)}
                    result.set(LibraryResult.ofItemList(items,if(local!=null) LibraryParams.Builder().setOffline(true).build() else params))
                } catch (_: Exception) { result.set(LibraryResult.ofError(LibraryResult.RESULT_ERROR_IO)) }
            }
            return result
        }
        override fun onAddMediaItems(session: MediaSession, controller: MediaSession.ControllerInfo, mediaItems: MutableList<MediaItem>): ListenableFuture<MutableList<MediaItem>> {
            val result=SettableFuture.create<MutableList<MediaItem>>()
            scope.launch {
                try {
                    require(mediaItems.size in 1..5000)
                    val resolved=mediaItems.map {item->
                        val query=item.requestMetadata.searchQuery
                        when {
                            OfflineResumption.owns(item.mediaId) -> {
                                val resume=OfflineResumption.describe(this@CorePlaybackService,api).mediaItems.single()
                                require(item.mediaId==resume.mediaId) {"복원 기록이 변경됐습니다."};resume
                            }
                            OfflineMediaLibrary.owns(item.mediaId) -> offlineLibrary.item(item.mediaId)
                            CoreMediaLibrary.owns(item.mediaId) -> coreLibrary.item(item.mediaId)
                            query!=null -> {
                                require(query.isNotBlank() && query.length<=500) {"검색할 곡을 지정하세요."}
                                val found=if(offline!=null) offlineLibrary.search(query).firstOrNull() else try {
                                    val rows=api.request("/catalog/query","POST",JSONObject().put("query",query).put("include_unavailable",false).put("limit",1)).getJSONArray("items")
                                    if(rows.length()==0) null else playable(rows.getJSONObject(0))
                                } catch(cancelled:CancellationException) {throw cancelled}
                                  catch(_:Exception) {offlineLibrary.search(query).firstOrNull()}
                                requireNotNull(found) {"검색 결과가 없습니다."}
                            }
                            else -> MediaItem.Builder().setMediaId(UUID.fromString(item.mediaId).toString()).build()
                        }
                    }.toMutableList()
                    require(resolved.none {OfflineMediaLibrary.owns(it.mediaId) || OfflineResumption.owns(it.mediaId) || CoreMediaLibrary.owns(it.mediaId)} || resolved.size==1) {"목록에서 한 곡을 선택하세요."}
                    result.set(resolved)
                } catch(failure:Exception) {result.setException(failure)}
            }
            return result
        }
    }
    private fun failedResumption(failure:Exception) {
        resumeFailurePending=true
        if(playlist.isNotEmpty()) return
        offlineState=JSONObject().put("active",false).put("error",failure.message ?: "저장곡 재개 실패").toString()
        if(!mediaButtonStart) return
        mediaButtonStart=false
        // A foreground start must be acknowledged even if its saved file disappears during startup.
        // This mirrors the platform lifecycle obligation also handled by Media3's private stopSelfSafely.
        val manager=getSystemService(android.app.NotificationManager::class.java)
        val channel="resume-status"
        manager.createNotificationChannel(android.app.NotificationChannel(channel,"저장곡 재개",android.app.NotificationManager.IMPORTANCE_LOW))
        val notice=android.app.Notification.Builder(this,channel).setSmallIcon(R.drawable.ic_music_core)
            .setContentTitle("저장곡을 재개하지 못했습니다").setContentText("앱에서 저장 파일과 재개 설정을 확인하세요.").build()
        try {runCatching {startForeground(4208,notice);stopForeground(STOP_FOREGROUND_REMOVE)}} finally {stopSelf()}
    }
    private fun searchKey(browser:MediaSession.ControllerInfo,query:String)="${api.base}\n${api.userId}\n${browser.uid}\n${browser.packageName}\n$query"
    private fun rememberSearch(key:String,items:List<MediaItem>):List<MediaItem> {
        expireSearch()
        localSearch.remove(key)
        while(localSearch.size>=4) localSearch.remove(localSearch.keys.first())
        localSearch[key]=SystemClock.elapsedRealtime() to items
        // Expire even if the browser never requests another page. The same
        // 30-second contract previously expired only on a later search read.
        if(searchExpiry?.isActive!=true) searchExpiry=scope.launch {
            while(localSearch.isNotEmpty()) {
                val expires=localSearch.values.minOf {it.first}+30001
                delay((expires-SystemClock.elapsedRealtime()).coerceAtLeast(1))
                expireSearch()
            }
        }
        return items
    }
    private fun expireSearch() {localSearch.entries.removeAll {SystemClock.elapsedRealtime()-it.value.first>30000}}
    private fun playable(track: JSONObject) = MediaItem.Builder().setMediaId(track.getString("id")).setMediaMetadata(metadata(track)).build()
    override fun onGetSession(controllerInfo: MediaSession.ControllerInfo): MediaLibrarySession? = mediaSession
    override fun onDestroy() {
        if(active.get()===this)active.clear()
        tools.close();prefetch.cancel();scope.cancel();offline?.close();offline=null;offlineState="{\"active\":false}"
        state=null;queue=JSONArray();playlist=emptyList();prepared=null;policyContext=null;lease=null
        localSearch.clear();searchExpiry=null;offlineSubscriptions.clear()
        // Offline close captured final history/position above. Media3 release
        // keeps its timeline/holder snapshots, so clear the decoder playlist
        // while it still accepts commands instead of retaining 5,000 items.
        decoder.pause();decoder.clearMediaItems()
        // Invalidate while the session still listens: SimpleBasePlayer and
        // PlayerTimeline must replace their cached playlist before release.
        controls.refresh();mediaSession?.release();mediaSession=null;controls.release();decoder.release();route.clear()
        super.onDestroy()
    }
}
