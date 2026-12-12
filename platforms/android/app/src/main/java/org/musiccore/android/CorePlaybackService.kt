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
import kotlinx.coroutines.channels.Channel
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID
import java.lang.ref.WeakReference

/** A native output adapter for Core's queue and lease protocol. */
@UnstableApi
@OptIn(FlowPreview::class)
class CorePlaybackService: MediaLibraryService() {
    companion object {
        private val queueMetadataKeys = listOf("title", "artist", "album", "duration") + PlaybackGain.tagKeys
        fun playbackOptions(body:JSONObject?):JSONObject {val service=active.get() ?: error("이 기기에서 먼저 재생하세요.");return if(body==null)service.tools.snapshot() else service.tools.update(body)}
        fun refreshAutoVolume(){active.get()?.onTrackLevelSettingChanged()}
        fun refreshGain(){active.get()?.tools?.refreshGain()}
        fun gainOutput()=active.get()?.route?.gainOutput?.json()
        @Volatile var offlineState:String="{\"active\":false}"; private set
        private var active=WeakReference<CorePlaybackService>(null)
        internal fun disconnectForServerChange() {
            active.get()?.let {service->service.stopOutput();service.scope.cancel()}
            active.clear()
        }
        internal suspend fun continuityRequest(path:String,method:String,body:JSONObject?):JSONObject? {
            val service=active.get() ?: return null
            if(!path.startsWith("/playback/") || service.continuityBase==null && service.continuityAlias.isEmpty())return null
            return service.gate.withLock {service.localContinuity(path,method,body)}
        }
        internal suspend fun exitContinuity():JSONObject {
            val service=active.get() ?: return JSONObject()
            return service.gate.withLock {
                val base=service.continuityBase ?: return@withLock JSONObject()
                val epoch=service.operationEpoch
                if(!service.continuityAccount())throw CoreApi.Failure(401,"Core 연결 계정이 변경됐습니다.")
                val id=base.getString("id")
                val fresh=service.api.request("/playback/sessions/$id",expectedOrigin=service.continuityOrigin)
                if(!service.continuityAccount()||service.operationEpoch!=epoch||fresh.optString("id")!=id)
                    throw CoreApi.Failure(409,"Core 재생 상태가 변경됐습니다. 다시 확인하세요.")
                service.stopOutput()
                JSONObject().put("session_id",id).put("session",fresh)
            }
        }
        /** Called on the WebView/main looper before its HTTP request is launched. */
        internal fun controllerCommand(path:String,method:String,body:JSONObject?):((JSONObject?)->Unit)? {
            val service=active.get() ?: return null
            if(service.offline!=null&&method=="POST"&&path.substringBefore("?").endsWith("/commands")&&body!=null)service.beginImmediate(body.optString("action"))
            val held=service.lease ?: run {
                if(method=="POST" && path.substringBefore("?")==service.interrupted?.let {"/playback/sessions/${it.lease.session}/commands"})
                    service.interrupted=null
                return null
            }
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
    private var routePause:String?=null
    private val recovery=StreamRecovery()
    private data class TicketFailure(val revision:Int,val position:Long,val attempts:Int,val reason:String,val retryAt:Long?)
    private var ticketFailure:TicketFailure?=null
    private var mediaSession: MediaLibrarySession? = null
    private var state: JSONObject? = null
    private var queue = JSONArray()
    private var playlist = emptyList<SimpleBasePlayer.MediaItemData>()
    private var playlistVersion = ""
    private var loadedKey = ""
    private val trackLevelGate = TrackLevelGate()
    private var trackLevelJob:Job?=null
    private var trackLevelAttempts=0
    private var trackLevelRetryAt=0L
    private var awaitingPlay = false
    private var outputEvents:Job? = null
    private var volumeRevision:String? = null
    private var registryAvailable = true
    private var appliedRevision = -1
    private var appliedSeek = -1
    private var prepared:PreparedPlayback?=null
    private var prepareKey=""
    private var prepareRetryAt=0L
    private var reloadPosition:Pair<String,Long>?=null
    private data class Lease(val token: String, val generation: Int, val session: String, val origin:String,val user:String,@Volatile var deadline: Long, val credential:String, var sequence: Int = 0)
    @Volatile private var lease: Lease? = null
    private var offline:OfflinePlayback?=null
    private lateinit var offlineLibrary:OfflineMediaLibrary
    private lateinit var coreLibrary:CoreMediaLibrary
    private val localSearch=linkedMapOf<String,Pair<Long,List<MediaItem>>>()
    private var searchExpiry:Job?=null
    private val offlineSubscriptions=linkedSetOf<String>()
    private var mediaButtonStart=false
    private var resumeFailurePending=false
    private var networkLost=false
    private data class InterruptedOutput(val lease:Lease,val state:JSONObject,val position:Double,val paused:Boolean)
    private var interrupted:InterruptedOutput?=null
    private var operationEpoch=0L
    private val offlineResources=linkedMapOf<String,JSONObject>()
    private var continuityBase:JSONObject?=null
    private var continuityId=""
    private var continuityVersion=0
    private var continuityBlocked=false
    private var continuityAlias=""
    private var continuityOrigin=""
    private var continuityUser=""
    private var continuityCredential=""
    private val continuityReceipts=linkedMapOf<String,JSONObject>()
    private val continuityBodies=linkedMapOf<String,String>()
    private var continuityEntries=JSONArray()
    private var continuityTemplate=JSONObject()
    private var returnTicket:JSONObject?=null
    private var continuityRepeatChanged=false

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
        tools=PlaybackTools(this,decoder,route){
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
                            if(!validLease(held)) {expireOutput(held);return@withLock}
                            syncRoutePause()
                            apply(api.request("/playback/sessions/${current.getString("id")}?known_version=${current.getInt("version")}&${QueueSync.hint(current)}",expectedOrigin=held.origin))
                            report()
                            if(validLease(held))syncOutputVolume(held)
                        } catch (failure: CoreApi.Failure) {
                            if (failure.status in listOf(401, 403, 404)) stopOutput()
                            else if(failure.status>=500 || failure.status in listOf(408,429))networkLost=true
                            // A conflicting command is reconciled by the next poll. The watchdog is independent.
                        } catch (_: Exception) {networkLost=true}
                    }
                    else if(offline!=null && continuityBase!=null) returnOnline()
                    else if(interrupted!=null) reconnectOutput()
                }
                delay(2000)
            }
        }
        scope.launch {
            while (isActive) {
                lease?.let {held->if(!validLease(held))expireOutput(held)}
                prepared?.let {if(!it.pending && (!it.valid() || !StreamPrefetch.allowed(this@CorePlaybackService))) discardPrepared()}
                offline?.let {it.tick();offlineState=it.snapshotJson()}
                if(continuityBase!=null&&!continuityAccount())stopOutput()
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
                if(offline!=null)++continuityVersion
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
                if (!playWhenReady && (reason==Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_FOCUS_LOSS ||
                        reason==Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_BECOMING_NOISY)) {
                    val marker=beginImmediate("pause")
                    if(marker!=null)routePause=marker
                    scope.launch {gate.withLock {
                        if(marker==null && offline!=null)command("pause")
                        else if(routePause==marker)runCatching {syncRoutePause()}
                    }}
                }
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
                    try { acceptClaim(payload.getJSONObject("result"), SystemClock.elapsedRealtime() - payload.optLong("elapsedMs"),awaitingPlay=payload.optBoolean("awaitingPlay")) }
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
            "offline-command" -> {beginImmediate(internal.second?.optString("action") ?: "");scope.launch {gate.withLock {
                try {
                    val body=checkNotNull(internal.second);require(offline!=null)
                    val action=body.getString("action")
                    if(action in setOf("play","next","previous","select"))tools.resume()
                    if(action=="previous")previousButton() else command(action,body)
                    offline?.let {offlineState=it.snapshotJson()};controls.refresh()
                }
                catch(failure:Exception) {offlineState=JSONObject(offlineState).put("error",failure.message ?: "재생 명령 실패").toString()}
            }}}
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
            val adapter=OfflinePlayback(this,api,decoder){metadata(it)};offline=adapter
            adapter.start(planId,index,reference,playWhenReady,resumeId)
            resumeFailurePending=false
            if(playWhenReady) mediaButtonStart=false
            playlist=adapter.playlist;offlineState=adapter.snapshotJson();controls.refresh()
        } catch(failure:Exception) {stopOutput();throw failure}
    }

    private fun stopOutput(preserveTools:Boolean=false) {
        ++operationEpoch
        outputEvents?.cancel(); outputEvents=null
        awaitingPlay=false; volumeRevision=null; registryAvailable=true
        if(!preserveTools){tools.cancel();tools.resume();sleepRevision=null}
        localIntent=null;routePause=null
        streamOffsetMs=0;converted=false;qualityVersion=-1;routeKey="";policyContext=null;profileKey="original"
        prepared=null;prepareKey="";prepareRetryAt=0;reloadPosition=null
        prefetch.cancel()
        recovery.reset();ticketFailure=null
        lease = null
        networkLost=false;interrupted=null;offlineResources.clear();continuityBase=null;continuityId="";continuityBlocked=false;continuityAlias="";continuityReceipts.clear()
        continuityBodies.clear();continuityEntries=JSONArray();continuityTemplate=JSONObject();returnTicket=null
        continuityRepeatChanged=false
        continuityOrigin="";continuityUser="";continuityCredential=""
        offline?.close();offline=null;offlineState="{\"active\":false}"
        loadedKey = ""; appliedRevision = -1; appliedSeek = -1
        cancelTrackLevelRequest()
        trackLevelGate.reset()
        decoder.pause();decoder.stop(); decoder.clearMediaItems()
        tools.trackLevel(null)
        route.clearGainOutput()
        tools.queueShuffled(false)
        decoder.repeatMode=Player.REPEAT_MODE_OFF;decoder.shuffleModeEnabled=false
        // The server owns the queue. With no output lease, the next command
        // reloads its authoritative snapshot instead of retaining a stopped one.
        state=null;playlist=emptyList();queue=JSONArray();playlistVersion=""
        controls.refresh()
    }

    private fun expireOutput(held:Lease) {
        if(lease!==held)return
        val base=state?.takeIf {networkLost && api.base==held.origin && api.userId==held.user && CoreApi.token==held.credential &&
            (localIntent==null || routePause!=null&&localIntent?.id==routePause) && prepared?.pending!=true &&
            loadedKey=="${held.generation}:${it.optString("playback_id")}" && appliedSeek==it.optInt("seek_revision") &&
            it.optString("desired_state")!="stopped" && decoder.playbackState!=Player.STATE_ENDED}
        val resource=base?.takeIf {trackLevelGate.decision==TrackLevelDecision.Original}
            ?.optJSONObject("current")?.optString("asset_id")?.let(offlineResources::get)
        val duration=base?.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")?.optDouble("duration",0.0) ?: 0.0
        val rawPosition=absolutePosition()/1000.0
        val position=if(duration>0)rawPosition.coerceIn(0.0,duration) else rawPosition.coerceAtLeast(0.0)
        val playing=base?.optString("desired_state")=="playing"&&decoder.playWhenReady&&!tools.blocked&&routePause==null
        val credential=CoreApi.token
        val recoverable=base?.takeIf {it.optBoolean("output_reconnect")}
        stopOutput(preserveTools=recoverable!=null||base!=null&&resource!=null)
        if(recoverable!=null)interrupted=InterruptedOutput(held,recoverable,position,!playing)
        if(base!=null&&resource!=null) {
            val epoch=operationEpoch
            scope.launch {gate.withLock {
                if(CoreApi.token==credential)startContinuation(base,held.origin,held.user,credential,resource,(position*1000).toLong(),playing,epoch)
            }}
        }
    }

    private suspend fun reconnectOutput() {
        val checkpoint=interrupted ?: return
        val base=checkpoint.state
        val held=checkpoint.lease
        fun currentAccount()=api.base==held.origin && api.userId==held.user && CoreApi.token==held.credential
        fun unchanged()=interrupted===checkpoint && currentAccount() && lease==null && offline==null
        if(!unchanged()){interrupted=null;return}
        val path="/playback/sessions/${held.session}"
        var claimed:JSONObject?=null
        try {
            val fresh=api.request(path,expectedOrigin=held.origin)
            if(!unchanged())return
            val output=fresh.getJSONObject("output")
            val sameTransport=listOf("version","queue_version","current_entry_id","playback_id","transport_revision")
                .all {fresh.opt(it)==base.opt(it)}
            if(!fresh.optBoolean("output_reconnect")||!sameTransport||output.optBoolean("connected")||
                output.optString("id")!=api.clientId||output.optInt("generation")!=held.generation) {
                interrupted=null;return
            }
            val started=SystemClock.elapsedRealtime()
            val paused=checkpoint.paused||tools.blocked
            val result=api.request("$path/output/claim","POST",JSONObject()
                .put("command_id",UUID.randomUUID().toString()).put("expected_version",fresh.getLong("version"))
                .put("client_id",api.clientId).put("label","Android 네이티브")
                .put("reconnect",JSONObject().put("position",checkpoint.position).put("paused",paused)),held.origin)
            claimed=result
            if(unchanged()&&!paused&&tools.blocked) {
                val session=result.getJSONObject("session")
                val parked=api.request("$path/commands","POST",JSONObject()
                    .put("command_id",UUID.randomUUID().toString()).put("expected_version",session.getLong("version"))
                    .put("action","pause"),held.origin)
                result.put("session",parked.getJSONObject("session"))
            }
            if(!unchanged())return
            acceptClaim(result,started,preserveTools=true)
            claimed=null
        } catch(cancelled:CancellationException){throw cancelled}
          catch(failure:Exception) {
            val status=(failure as? CoreApi.Failure)?.status
            if(unchanged()&&status!=null&&status<500&&status !in listOf(408,429))interrupted=null
        } finally {
            val unused=claimed
            if(unused!=null&&currentAccount())runCatching {
                api.request("$path/commands","POST",JSONObject().put("command_id",UUID.randomUUID().toString())
                    .put("expected_version",unused.getJSONObject("session").getLong("version")).put("action","release_output"),held.origin)
            }
        }
    }

    private suspend fun startContinuation(base:JSONObject,origin:String,user:String,credential:String,resource:JSONObject,position:Long,playing:Boolean,epoch:Long) {
        fun unchanged()=operationEpoch==epoch && api.base==origin && api.userId==user && CoreApi.token==credential && lease==null && offline==null
        if(!unchanged())return
        try {
            val saved=withContext(Dispatchers.IO) {OfflineStore(this@CorePlaybackService,api).use {store->
                val selected=CoreOfflineSelection.create(base,position,resource,store::cached) ?: return@use null
                // Completed downloads already verified every original. Recheck the
                // current file before switching, rather than hashing a whole library
                // before the user can hear the first song.
                val row=selected.tracks[selected.index]
                require(VerifiedDownload.digest(store.file(row.getString("sha256")))==row.getString("sha256")) {"저장 음악이 손상됐습니다. 다시 보관하세요."}
                selected
            }} ?: return
            if(!unchanged())return
            val adapter=OfflinePlayback(this,api,decoder){metadata(it)};offline=adapter
            adapter.start(null,playWhenReady=playing&&!tools.blocked,continuation=saved)
            interrupted=null
            continuityBase=base;continuityId="offline:${UUID.randomUUID()}";continuityVersion=base.optInt("version")+1
            continuityTemplate=JSONObject().apply {base.keys().forEach {key->if(key!="queue"&&key!="current")put(key,base.get(key))}}
            continuityEntries=JSONArray(adapter.tracks().map {row->JSONObject().put("id",row.getString("core_entry_id")).put("asset_id",row.getString("id"))
                .put("origin",JSONObject().put("kind",if(PlaybackGain.isAlbum(row))"album" else "offline").put("evaluated_at",base.optString("updated_at")))
                .put("track",JSONObject().put("id",row.getString("id")).put("library_id",row.optString("library_id"))
                    .put("available",true).put("metadata",row.getJSONObject("metadata")))})
            continuityOrigin=origin;continuityUser=user;continuityCredential=credential
            continuityBlocked=false;playlist=adapter.playlist;offlineState=adapter.snapshotJson();controls.refresh()
        } catch(failure:Exception) {
            if(operationEpoch==epoch) {stopOutput(preserveTools=true);offlineState=JSONObject().put("active",false).put("error",failure.message ?: "저장곡 이어 듣기 실패").toString()}
        }
    }

    private fun continuationState():JSONObject? {
        val adapter=offline ?: return null
        val base=continuityBase ?: return null
        val snapshot=adapter.snapshot();val entries=continuityEntries
        val index=snapshot.getInt("index");val current=entries.optJSONObject(index)
        return JSONObject(continuityTemplate.toString()).put("id",continuityId).put("name","저장 음악 · ${base.optString("name")}")
            .put("device_offline",true).put("prepared_transitions",false).put("version",continuityVersion).put("transport_revision",continuityVersion)
            .put("seek_revision",continuityVersion).put("queue_version",1).put("queue",entries).put("queue_count",entries.length())
            .put("current",current ?: JSONObject.NULL).put("current_entry_id",current?.optString("id") ?: JSONObject.NULL)
            .put("playback_id",adapter.playbackId()).put("desired_state",if(decoder.playbackState==Player.STATE_ENDED)"stopped" else if(decoder.playWhenReady&&!tools.blocked)"playing" else "paused")
            .put("observed_state",if(decoder.playbackState==Player.STATE_ENDED)"ended" else if(decoder.isPlaying)"playing" else if(decoder.playbackState==Player.STATE_BUFFERING)"loading" else "paused")
            .put("desired_position",snapshot.getDouble("position")).put("position",snapshot.getDouble("position"))
            .put("repeat_mode",snapshot.getString("repeat_mode")).put("shuffled",snapshot.getBoolean("shuffled")).put("auto_dj",JSONObject.NULL)
            .put("reported_at",System.currentTimeMillis()/1000.0).put("reported_error",snapshot.opt("error")).put("server_time",System.currentTimeMillis()/1000.0)
            .put("output",JSONObject().put("id",api.clientId).put("label","Android · 저장 음악").put("generation",1).put("connected",true).put("expires_at",JSONObject.NULL))
    }

    private suspend fun localContinuity(path:String,method:String,body:JSONObject?):JSONObject? {
        val route=path.substringBefore("?")
        if(continuityBase==null&&continuityAlias.isNotEmpty()&&route=="/playback/sessions/$continuityAlias"&&method=="GET")return api.request("/playback/sessions/${api.sessionId}")
        val base=continuityBase ?: return null
        if(!continuityAccount()){stopOutput();throw CoreApi.Failure(401,"Core 연결 계정이 변경됐습니다.")}
        if(route=="/playback/sessions"&&method=="GET")return JSONObject().put("items",JSONArray().put(JSONObject().put("id",continuityId).put("name","저장 음악").put("version",continuityVersion)))
        val sessions=setOf("/playback/sessions/$continuityId","/playback/sessions/${base.getString("id")}","/playback/current")
        if(route in sessions)return continuationState()?.also {
            if(route=="/playback/sessions/$continuityId"&&android.net.Uri.parse("https://device.invalid$path").getQueryParameter("known_queue_version")=="1")it.put("queue",JSONObject.NULL)
        }
        if(route !in sessions.map {"$it/commands"})return null
        require(method=="POST"&&body!=null)
        val commandId=body.getString("command_id")
        continuityReceipts[commandId]?.let {
            if(continuityBodies[commandId]!=body.toString())throw CoreApi.Failure(409,"같은 명령 ID의 내용이 다릅니다.")
            return JSONObject(it.toString()).put("duplicate",true)
        }
        if(body.getInt("expected_version")!=continuityVersion)throw CoreApi.Failure(409,"저장곡 재생 상태가 변경됐습니다.")
        val action=body.getString("action")
        if(action=="repeat")continuityRepeatChanged=true
        if(action=="shuffle")continuityBlocked=true
        if(action !in setOf("play","pause","stop","release_output","next","previous","select","seek","repeat","shuffle"))throw CoreApi.Failure(409,"저장곡 이어 듣기에서는 재생·곡 선택을 사용하세요.")
        val values=JSONObject(body.toString())
        if(action=="select") {
            val index=offline!!.tracks().indexOfFirst {it.optString("core_entry_id")==body.optString("entry_id")}
            require(index>=0);values.put("index",index)
        }
        ++continuityVersion
        if(action in setOf("stop","release_output")) {
            val alias=continuityId;val stopped=checkNotNull(continuationState()).put("desired_state","stopped").put("observed_state","stopped")
            stopped.getJSONObject("output").put("connected",false)
            stopOutput();continuityAlias=alias
            return JSONObject().put("session",stopped).put("duplicate",false)
                .put("receipt",JSONObject().put("command_id",commandId).put("action",action).put("applied_version",continuityVersion))
        }
        if(action in setOf("play","next","previous","select"))tools.resume()
        offline!!.command(action,values);controls.refresh()
        val result=JSONObject().put("session",continuationState()).put("duplicate",false)
            .put("receipt",JSONObject().put("command_id",commandId).put("action",action).put("applied_version",continuityVersion))
        continuityReceipts[commandId]=result
        continuityBodies[commandId]=body.toString()
        while(continuityReceipts.size>64){val old=continuityReceipts.keys.first();continuityReceipts.remove(old);continuityBodies.remove(old)}
        return result
    }

    private suspend fun returnOnline() {
        val adapter=offline ?: return
        val base=continuityBase ?: return
        if(!continuityAccount()){stopOutput();return}
        if(continuityBlocked)return
        // A locally reordered queue remains device-owned until explicitly returned.
        if(decoder.shuffleModeEnabled!=base.optBoolean("shuffled"))return
        val epoch=operationEpoch;val version=continuityVersion;val index=decoder.currentMediaItemIndex
        fun sameContinuation()=continuityAccount() && operationEpoch==epoch && offline===adapter
        fun unchanged()=sameContinuation() && continuityVersion==version && decoder.currentMediaItemIndex==index
        var claimed:JSONObject?=null;var last:JSONObject?=null
        var requestingTicket=false
        try {
            val fresh=api.request("/playback/sessions/${base.getString("id")}")
            val output=fresh.getJSONObject("output")
            val restarted=fresh.optInt("version")==base.optInt("version")+1 && fresh.optInt("transport_revision")==base.optInt("transport_revision")+1 &&
                fresh.optInt("seek_revision")==base.optInt("seek_revision")+1 && output.optInt("generation")==base.getJSONObject("output").optInt("generation")+1 &&
                output.optString("id")==base.getJSONObject("output").optString("id") && fresh.optString("desired_state")=="paused" && fresh.optString("observed_state")=="offline"
            if(fresh.optString("playback_id")!=base.optString("playback_id") || fresh.optString("current_entry_id")!=base.optString("current_entry_id") || fresh.optInt("queue_version")!=base.optInt("queue_version") ||
                output.optBoolean("connected") || !restarted&&(fresh.optInt("version")!=base.optInt("version") || fresh.optInt("transport_revision")!=base.optInt("transport_revision") ||
                output.optInt("generation")!=base.getJSONObject("output").optInt("generation"))) {if(sameContinuation())continuityBlocked=true;return}
            if(!unchanged())return
            val started=SystemClock.elapsedRealtime()
            claimed=api.request("/playback/sessions/${base.getString("id")}/output/claim","POST",JSONObject()
                .put("command_id",UUID.randomUUID().toString()).put("expected_version",fresh.getInt("version"))
                .put("client_id",api.clientId).put("label","Android 네이티브").put("takeover",false))
            last=claimed.getJSONObject("session")
            suspend fun send(action:String,values:JSONObject=JSONObject()) {
                check(unchanged())
                val body=JSONObject(values.toString()).put("action",action).put("command_id",UUID.randomUUID().toString()).put("expected_version",last!!.getInt("version"))
                last=api.request("/playback/sessions/${base.getString("id")}/commands","POST",body).getJSONObject("session")
            }
            val entry=adapter.tracks()[index].getString("core_entry_id")
            if(last!!.optString("current_entry_id")!=entry)
                send("select",JSONObject().put("entry_id",entry).put("play_when_ready",false))
            else if(last!!.optString("desired_state")=="playing")send("pause")
            val repeat=when(decoder.repeatMode){Player.REPEAT_MODE_ONE->"one";Player.REPEAT_MODE_ALL->"all";else->"off"}
            if(continuityRepeatChanged&&repeat!=base.optString("repeat_mode"))send("repeat",JSONObject().put("repeat_mode",repeat))
            val cursor=decoder.currentPosition.coerceAtLeast(0)/1000.0
            send("seek",JSONObject().put("position",cursor))
            check(unchanged())
            val incoming=checkNotNull(last)
            requestingTicket=true
            val ticket=api.request("/playback/sessions/${base.getString("id")}/output/ticket","POST",JSONObject()
                .put("generation",incoming.getJSONObject("output").getInt("generation")).put("lease_token",claimed.getString("lease_token"))
                .put("context",route.snapshot(api.clientId)).put("start",cursor))
            check(unchanged()&&ticket.getString("playback_id")==incoming.getString("playback_id")&&ticket.getString("entry_id")==incoming.getString("current_entry_id"))
            val deadline=started+(claimed.getDouble("lease_seconds")*1000).toLong()
            check(SystemClock.elapsedRealtime()<deadline)
            fun shouldPlay()=decoder.playbackState!=Player.STATE_ENDED && decoder.playWhenReady && !tools.blocked
            if(shouldPlay()) {
                send("play")
                if(!shouldPlay())send("pause")
            }
            check(unchanged()&&SystemClock.elapsedRealtime()<deadline)
            val alias=continuityId
            claimed.put("session",last);acceptClaim(claimed,started,preserveTools=true,ticket=ticket);continuityAlias=alias
        } catch(failure:Exception) {
            val status=(failure as? CoreApi.Failure)?.status
            // A missing source ticket does not revoke the authenticated session.
            if(sameContinuation()&&(status==401||status==403||(status==404&&!requestingTicket))) {stopOutput();return}
            if(claimed!=null) {
                runCatching {api.request("/playback/sessions/${base.getString("id")}/commands","POST",JSONObject()
                    .put("command_id",UUID.randomUUID().toString()).put("expected_version",last!!.getInt("version")).put("action","release_output"))}
                if(sameContinuation())continuityBlocked=true
            }
        }
    }

    private suspend fun acceptClaim(result: JSONObject, started: Long,preserveTools:Boolean=false,ticket:JSONObject?=null,awaitingPlay:Boolean=false) {
        stopOutput(preserveTools)
        val incoming = result.getJSONObject("session")
        if(preserveTools&&tools.blocked)sleepRevision=incoming.optInt("transport_revision")
        val output = incoming.getJSONObject("output")
        require(output.getString("id") == api.clientId)
        val token = result.getString("lease_token")
        require(token.length >= 32)
        withContext(Dispatchers.IO) {api.resumeScope=""}
        resumeFailurePending=false
        val held=Lease(token, output.getInt("generation"), incoming.getString("id"), api.base,api.userId,started + (result.getDouble("lease_seconds") * 1000).toLong(),CoreApi.token)
        lease=held
        this.awaitingPlay=awaitingPlay
        returnTicket=ticket
        api.sessionId = incoming.getString("id")
        playlistVersion = ""
        apply(if (incoming.has("queue")) incoming else api.request("/playback/sessions/${UUID.fromString(incoming.getString("id"))}"))
        if(validLease(held))observeOutput(held)
    }

    private fun observeOutput(held:Lease) {
        outputEvents=scope.launch {
            val changes=Channel<JSONObject>(Channel.CONFLATED)
            launch {
                for(event in changes) gate.withLock {
                    val current=state ?: return@withLock
                    if(!validLease(held))return@withLock
                    if(event.optBoolean("outputs_changed"))syncOutputVolume(held)
                    else if(event.optInt("version",-1)>current.optInt("version")) {
                        runCatching {
                            apply(api.request("/playback/sessions/${held.session}?known_version=${current.getInt("version")}&${QueueSync.hint(current)}",expectedOrigin=held.origin))
                            report()
                        }
                    }
                }
            }
            try {
                while(isActive && validLease(held)) {
                    runCatching {api.playbackEvents(held.origin,held.credential) {event->
                        if(event.optString("session_id")==held.session)changes.trySend(event)
                    }}
                    delay(1500)
                }
            } finally {changes.close()}
        }
    }

    private suspend fun syncOutputVolume(held:Lease) {
        if(!registryAvailable || !validLease(held))return
        try {
            val body=JSONObject().put("deviceId",api.clientId).put("deviceName","Android 앱").put("deviceKind","android")
                .put("volume",PlaybackGain.appVolume(this)/100.0).put("volumeRevision",volumeRevision)
            val reply=api.request("/playback/sessions/${held.session}/outputs/poll","POST",body,held.origin)
            if(!validLease(held))return
            val requested=reply.optDouble("requestedVolume",Double.NaN)
            val revision=reply.optString("volumeRevision")
            if(requested.isFinite() && requested in 0.0..1.0 && revision.isNotBlank() && revision!=volumeRevision) {
                PlaybackGain.setAppVolume(this,requested*100)
                tools.refreshGain()
                volumeRevision=revision
            }
        } catch(failure:CoreApi.Failure) {
            if(failure.status in listOf(404,405))registryAvailable=false
        } catch(cancelled:CancellationException) {throw cancelled}
        catch(_:Exception) { /* The fallback loop can retry while the lease remains valid. */ }
    }

    private fun metadata(item: JSONObject, albumOrigin:Boolean=PlaybackGain.isAlbum(item)): MediaMetadata {
        val data = item.optJSONObject("metadata") ?: item
        fun values(key: String): String = data.optJSONArray(key)?.let { (0 until it.length()).joinToString(" · ") { i -> it.optString(i) } } ?: data.optString(key, "")
        return MediaMetadata.Builder().setTitle(data.optString("title")).setArtist(values("artist")).setAlbumTitle(data.optString("album"))
            .setIsBrowsable(false).setIsPlayable(true).setMediaType(MediaMetadata.MEDIA_TYPE_MUSIC)
            .setExtras(PlaybackGain.extras(data,albumOrigin)).setArtworkUri(android.net.Uri.parse(api.base + "/api/assets/" + item.optString("id") + "/artwork?size=384")).build()
    }

    private fun entryMetadata(entry:JSONObject)=metadata(entry.getJSONObject("track"),PlaybackGain.isAlbum(entry))

    private fun cancelTrackLevelRequest() {
        trackLevelJob?.cancel()
        trackLevelJob=null
        trackLevelAttempts=0
        trackLevelRetryAt=0L
    }

    private fun onTrackLevelSettingChanged() {
        if(PlaybackAutoVolume.enabled(this) && prepared?.pending==false && decoder.currentMediaItemIndex==0) {
            discardPrepared()
        }
        scope.launch {
            gate.withLock {
                if(!PlaybackAutoVolume.enabled(this@CorePlaybackService) && trackLevelGate.isBlocked()) {
                    cancelTrackLevelRequest()
                    trackLevelGate.cancelPending()
                    controls.refresh()
                }
            }
        }
    }

    private fun selectTrackLevel(key:String,assetId:String,held:Lease,playing:Boolean):TrackLevelDecision {
        if(trackLevelGate.occurrence!=key) cancelTrackLevelRequest()
        val decision=trackLevelGate.select(key,PlaybackAutoVolume.enabled(this))
        if(decision!=TrackLevelDecision.Pending || !playing || trackLevelJob!=null ||
            SystemClock.elapsedRealtime()<trackLevelRetryAt)return decision
        trackLevelAttempts++
        trackLevelJob=scope.launch {
            var retry=false
            val multiplier=try {
                api.request("/assets/"+android.net.Uri.encode(assetId)+"/track-level",expectedOrigin=held.origin).opt("multiplier")
            } catch(cancelled:CancellationException){throw cancelled}
              catch(failure:CoreApi.Failure){retry=failure.status in setOf(408,429,500,502,503,504);null}
              catch(_:java.io.IOException){retry=true;null}
              catch(_:Exception){null}
            gate.withLock {
                if(!validLease(held) || trackLevelGate.occurrence!=key ||
                    "${held.generation}:${state?.optString("playback_id")}"!=key)return@withLock
                trackLevelJob=null
                if(retry && trackLevelAttempts<3){
                    trackLevelRetryAt=SystemClock.elapsedRealtime()+3000L*trackLevelAttempts
                    return@withLock
                }
                trackLevelGate.accept(key,multiplier)
                controls.refresh()
            }
        }
        return decision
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
        val warmLevel=PlaybackAutoVolume.enabled(this)
        val canPrepare=if(warmLevel) incoming.optBoolean("track_level_preparation") && trackLevelGate.decision is TrackLevelDecision.Fixed
            else !converted && trackLevelGate.permitsPreparedNext(false)
        if(!canPrepare || prepared!=null || !incoming.optBoolean("prepared_transitions") || !StreamPrefetch.allowed(this) ||
            incoming.optString("desired_state")!="playing" || !decoder.isPlaying || decoder.playerError!=null ||
            decoder.currentMediaItemIndex!=0) return
        val duration=incoming.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")?.optDouble("duration",0.0) ?: 0.0
        if(duration<=0 || duration-absolutePosition()/1000.0>60) return
        val key="${held.generation}:${incoming.getString("playback_id")}:${incoming.getInt("version")}:${PlaybackCache.generation}"
        if(prepareKey==key && SystemClock.elapsedRealtime()<prepareRetryAt) return
        prepareKey=key;prepareRetryAt=SystemClock.elapsedRealtime()+10000
        val started=SystemClock.elapsedRealtime()
        prefetch.cancel()
        try {
            val body=leaseBody(held).put("expected_version",incoming.getInt("version"))
            if(warmLevel) body.put("track_level_only",true)
            val result=api.request("/playback/sessions/${held.session}/output/prepare-next","POST",body,held.origin)
            if(!validLease(held)) return
            if(warmLevel) {
                if(result.optBoolean("track_level_accepted")) prepareRetryAt=Long.MAX_VALUE
                return
            }
            val data=result.optJSONObject("next") ?: run {prepareRetryAt=Long.MAX_VALUE;return}
            val next=PreparedPlayback(data,held.generation,incoming.getInt("seek_revision"),started)
            if(!trackLevelGate.permitsPreparedNext(PlaybackAutoVolume.enabled(this)) || !next.matches(checkNotNull(state)) || !next.valid() || !StreamPrefetch.allowed(this) ||
                decoder.currentMediaItemIndex!=0 || decoder.playbackState==Player.STATE_ENDED || !decoder.playWhenReady) return
            val url=data.getString("url")
            require(url.startsWith("/api/media/") && !url.startsWith("//"))
            val nextIndex=(0 until queue.length()).firstOrNull {queue.getJSONObject(it).optString("id")==next.entryId}
            val albumOrigin=nextIndex?.let {PlaybackGain.isAlbum(queue.getJSONObject(it))} ?: false
            val item=MediaItem.Builder().setMediaId(next.playbackId).setUri(held.origin+url)
                .setCustomCacheKey(PlaybackCache.key(api,data.getString("sha256")))
                .setMediaMetadata(metadata(data.getJSONObject("track"),albumOrigin)).build()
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
                    for(key in queueMetadataKeys) if(data.has(key)) {
                        val value=data.get(key)
                        // Artist arrays are small but mutable. A later caller edit
                        // must not alter a retained queue when a wire hint reuses it.
                        display.put(key,if(value is JSONArray)JSONArray(value.toString()) else value)
                    }
                    put(JSONObject().put("id",entry.getString("id")).put("asset_id",entry.getString("asset_id"))
                        .put("track",JSONObject().put("id",track.optString("id")).put("metadata",display)).apply {
                            if(PlaybackGain.isAlbum(entry))put("origin",JSONObject().put("kind","album"))
                        })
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
        tools.queueShuffled(incoming.optBoolean("shuffled"))
        if(sleepRevision!=null && sleepRevision!=incoming.optInt("transport_revision")){sleepRevision=null;tools.resume()}
        if (fullQueue || playlistVersion != QueueSync.revision(incoming)) {
            playlistVersion = QueueSync.revision(incoming)
            playlist = (0 until queue.length()).map { i ->
                val entry = queue.getJSONObject(i); val track = entry.getJSONObject("track")
                SimpleBasePlayer.MediaItemData.Builder(entry.getString("id"))
                    .setMediaItem(MediaItem.Builder().setMediaId(entry.getString("asset_id")).setMediaMetadata(entryMetadata(entry)).build())
                    .setDurationUs((track.getJSONObject("metadata").optDouble("duration", 0.0) * 1_000_000).toLong())
                    .setIsSeekable(true).build()
            }
        }
        controls.refresh()
        if(localIntent!=null || tools.blocked)return // Keep local silence across stale polls, timer expiry and in-flight commands.
        if(awaitingPlay && incoming.optString("desired_state")!="playing") {
            appliedRevision=incoming.getInt("transport_revision")
            return
        }
        awaitingPlay=false
        prepared?.let {next->
            if(next.pending && next.adopted(incoming) && decoder.currentMediaItem?.mediaId==next.playbackId) {
                // Media3 already changed periods. Acknowledgement must not prepare or seek it again.
                prepared=null;loadedKey="${held.generation}:${next.playbackId}"
                cancelTrackLevelRequest()
                trackLevelGate.select(loadedKey,false)
                tools.trackLevel(null)
                appliedRevision=next.transport+1;appliedSeek=next.seekRevision+1;recovery.reset()
                if(decoder.currentMediaItemIndex>0) decoder.removeMediaItems(0,decoder.currentMediaItemIndex)
            } else if(next.pending && next.matches(incoming)) {
                return
            } else if(!next.matches(incoming) || !next.valid() || !StreamPrefetch.allowed(this) || decoder.playerError!=null) discardPrepared()
        }
        val current=incoming.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")
        val playbackId=incoming.optString("playback_id")
        val prefetchOrigin=api.base
        val revision=incoming.getInt("transport_revision")
        val transportChanged=appliedRevision!=revision
        val previousTicketFailure=ticketFailure?.takeIf {it.revision==revision}
        ticketFailure=previousTicketFailure
        if (incoming.isNull("current")) {
            decoder.pause();decoder.stop(); decoder.clearMediaItems(); loadedKey = ""
            cancelTrackLevelRequest();trackLevelGate.reset();tools.trackLevel(null)
            recovery.reset()
            appliedRevision = incoming.getInt("transport_revision")
            return
        }
        val key = "${held.generation}:${incoming.getString("playback_id")}";
        val desiredPlaying=incoming.optString("desired_state")=="playing"
        if (desiredPlaying && transportChanged && appliedSeek!=incoming.getInt("seek_revision") &&
            trackLevelGate.decision==TrackLevelDecision.Unavailable) trackLevelGate.reset()
        val level=selectTrackLevel(key,incoming.getJSONObject("current").getString("asset_id"),held,desiredPlaying)
        if(trackLevelGate.isBlocked()) {
            if(loadedKey.isNotEmpty()) {
                discardPrepared();prefetch.cancel();recovery.reset()
                decoder.pause();decoder.stop();decoder.clearMediaItems();loadedKey=""
            }
            appliedRevision=incoming.getInt("transport_revision")
            appliedSeek=incoming.getInt("seek_revision")
            controls.refresh()
            return
        }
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
        if (loadedKey != key || qualityChanged || converted && seekChanged || previousTicketFailure!=null) {
            if(previousTicketFailure!=null && (previousTicketFailure.retryAt==null ||
                SystemClock.elapsedRealtime()<previousTicketFailure.retryAt)) return
            val position=previousTicketFailure?.position ?: if(loadedKey==key && !seekChanged) absolutePosition() else
                reloadPosition?.takeIf {it.first==key && !seekChanged}?.second ?: (incoming.getDouble("desired_position")*1000).toLong()
            discardPrepared();prefetch.cancel()
            recovery.reset()
            decoder.pause()
            val ticket = try {
                returnTicket?.takeIf {it.optString("playback_id")==playbackId} ?: api.request("/playback/sessions/${held.session}/output/ticket", "POST",
                    leaseBody(held).put("context",context).put("start",position/1000.0),held.origin)
            } catch(cancelled:CancellationException) {throw cancelled}
              catch(failure:Exception) {
                if (failure is CoreApi.Failure && failure.status in listOf(401,403)) throw failure
                if (!validLease(held)) return
                val transient=when(failure) {
                    is CoreApi.Failure -> failure.status in listOf(408,409,429,500,502,503,504)
                    is javax.net.ssl.SSLException -> false
                    is java.io.IOException -> true
                    else -> false
                }
                val attempts=(previousTicketFailure?.attempts ?: 0)+1
                val retryAt=if(transient && attempts<=3 && desiredPlaying)
                    SystemClock.elapsedRealtime()+(1000L shl (attempts-1)) else null
                val reason=when {
                    transient || failure is javax.net.ssl.SSLException -> "network"
                    failure is CoreApi.Failure && failure.status in listOf(404,410,422) -> "file_unavailable"
                    else -> "unknown"
                }
                ticketFailure=TicketFailure(revision,position,attempts,reason,retryAt)
                appliedRevision=revision
                controls.refresh()
                return
            }
            returnTicket=null
            if (!validLease(held)) return
            ticketFailure=null
            if (ticket.getString("playback_id") != incoming.getString("playback_id")) return
            rememberOfflineResources(ticket)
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
            tools.trackLevel((level as? TrackLevelDecision.Fixed)?.multiplier)
            decoder.setMediaItem(MediaItem.Builder().setMediaId(incoming.getJSONObject("current").getString("asset_id"))
                .setCustomCacheKey(ticket.optJSONObject("cache_current")?.let {PlaybackCache.key(api,it.getString("sha256"))})
                .setUri(held.origin + url).setMediaMetadata(entryMetadata(incoming.getJSONObject("current"))).build(),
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
            rememberOfflineResources(ticket)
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

    private fun validLease(held:Lease)=lease===held && api.base==held.origin && api.userId==held.user && CoreApi.token==held.credential && SystemClock.elapsedRealtime()<held.deadline
    private fun continuityAccount()=api.base==continuityOrigin&&api.userId==continuityUser&&CoreApi.token==continuityCredential
    private fun leaseBody(held: Lease) = JSONObject().put("generation", held.generation).put("lease_token", held.token)
    private fun rememberOfflineResources(ticket:JSONObject) {
        val items=mutableListOf<JSONObject>()
        (ticket.optJSONObject("offline_current") ?: ticket.optJSONObject("cache_current"))?.let(items::add)
        ticket.optJSONArray("cache_next")?.let {array->for(i in 0 until array.length())items.add(array.getJSONObject(i))}
        for(item in items)if(item.optString("sha256").matches(Regex("^[a-f0-9]{64}$"))) {
            val asset=item.getString("asset_id");offlineResources.remove(asset);offlineResources[asset]=item
            while(offlineResources.size>512)offlineResources.remove(offlineResources.keys.first())
        }
    }
    private fun absolutePosition()=streamOffsetMs+decoder.currentPosition.coerceAtLeast(0)
    private suspend fun report() {
        if(prepared?.pending==true) {commitPrepared();return}
        val held = lease ?: return
        val current = state ?: return
        if (appliedRevision != current.getInt("transport_revision")) return
        val started = SystemClock.elapsedRealtime()
        if (!validLease(held)) { stopOutput(); return }
        val checkingLevel = current.optString("desired_state") == "playing" && !tools.blocked
        val failedTicket=ticketFailure?.takeIf {it.revision==appliedRevision}
        val observed = when {
            tools.blocked -> "paused"
            trackLevelGate.decision==TrackLevelDecision.Pending && checkingLevel -> "loading"
            trackLevelGate.decision==TrackLevelDecision.Unavailable && checkingLevel -> "error"
            failedTicket!=null -> if(failedTicket.retryAt!=null) "loading" else "error"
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
            .put("position",(if(awaitingPlay || trackLevelGate.isBlocked())current.optDouble("desired_position",0.0) else (failedTicket?.position ?: absolutePosition())/1000.0).coerceAtMost(current.optJSONObject("current")?.optJSONObject("track")?.optJSONObject("metadata")?.optDouble("duration",Double.MAX_VALUE) ?: Double.MAX_VALUE))
            .put("context",route.snapshot(api.clientId))
        val levelReason = if (checkingLevel && current.optBoolean("track_level_reporting")) when (trackLevelGate.decision) {
            TrackLevelDecision.Pending -> "track_level_pending"
            TrackLevelDecision.Unavailable -> "track_level_failed"
            else -> null
        } else null
        val reason = levelReason ?: failedTicket?.takeIf {it.retryAt==null}?.reason ?: decoder.playerError?.takeUnless { recovery.pending }?.let { StreamFailure.category(it) }
        if (reason != null) body.put("error", reason)
        val result = api.request("/playback/sessions/${held.session}/output/report?known_version=${current.getInt("version")}&${QueueSync.hint(current)}", "POST", body,held.origin)
        if (!validLease(held)) return
        held.deadline = started + (result.getDouble("lease_seconds") * 1000).toLong()
        networkLost=false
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
        offline?.let {
            ++continuityVersion
            if(action=="repeat")continuityRepeatChanged=true
            if(action=="shuffle")continuityBlocked=true
            if(action in setOf("stop","release_output")){val alias=continuityId;stopOutput();continuityAlias=alias}
            else it.command(action,values)
            controls.refresh();return
        }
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

    private suspend fun previousButton() {
        val snapshot=state
        val position=if(offline!=null)decoder.currentPosition
            else if(snapshot!=null && appliedSeek!=snapshot.optInt("seek_revision"))
                (snapshot.optDouble("desired_position",0.0)*1000).toLong()
            else absolutePosition()
        if(PreviousTrackPolicy(this).restart(position))command("seek",JSONObject().put("position",0))
        else command("previous")
    }

    private suspend fun syncRoutePause() {
        val marker=routePause ?: return
        if(marker==localIntent?.id) {
            // Keep the decoder silent until Core has acknowledged the route pause.
            command("pause")
            finishImmediate(marker)
        }
        if(routePause==marker)routePause=null
    }

    private fun beginImmediate(action:String,id:String=UUID.randomUUID().toString()):String? {
        interrupted=null
        if(action=="play" && routePause!=null && localIntent?.id==routePause) {
            localIntent=null;routePause=null
        }
        if(offline!=null) {
            ++operationEpoch
            if(action in setOf("pause","stop","release_output"))decoder.pause()
            return null
        }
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
        val marker=if(offline!=null)beginImmediate(action ?: "playback") else action?.let {beginImmediate(it)}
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
            val failedTicket=ticketFailure?.takeIf {it.revision==current?.optInt("transport_revision")}
            val index = if(offline!=null) decoder.currentMediaItemIndex else timeline.index(audibleEntry)
            return builder.setAvailableCommands(commands).setCurrentMediaItemIndex(if (items.isEmpty()) C.INDEX_UNSET else index)
                .setPlaybackState(if (playlist.isEmpty()) Player.STATE_IDLE else if(recovery.pending || failedTicket?.retryAt!=null ||
                    trackLevelGate.decision==TrackLevelDecision.Pending && current?.optString("desired_state")=="playing") Player.STATE_BUFFERING else decoder.playbackState)
                .setPlayWhenReady(decoder.playWhenReady, Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST)
                .setContentPositionMs { absolutePosition() }.setContentBufferedPositionMs { streamOffsetMs+decoder.bufferedPosition.coerceAtLeast(0) }
                .setTotalBufferedDurationMs { decoder.totalBufferedDuration.coerceAtLeast(0) }.setIsLoading(decoder.isLoading)
                .setPlayerError(if(trackLevelGate.decision==TrackLevelDecision.Unavailable)
                    androidx.media3.common.PlaybackException("곡 음량을 확인하지 못했습니다. 연결을 확인하고 다시 시도하세요.",null,androidx.media3.common.PlaybackException.ERROR_CODE_IO_UNSPECIFIED)
                    else if(failedTicket!=null && failedTicket.retryAt==null)
                        PlaybackException("음원 연결을 열지 못했습니다. 다시 시도하세요.",null,PlaybackException.ERROR_CODE_IO_UNSPECIFIED)
                    else if(recovery.pending || failedTicket!=null) null else decoder.playerError)
                .setAudioAttributes(decoder.audioAttributes).setAudioSessionId(decoder.audioSessionId)
                .setRepeatMode(if(offline!=null) decoder.repeatMode else when (current?.optString("repeat_mode")) { "one" -> Player.REPEAT_MODE_ONE; "all" -> Player.REPEAT_MODE_ALL; else -> Player.REPEAT_MODE_OFF })
                .setShuffleModeEnabled(if(offline!=null) decoder.shuffleModeEnabled else current?.optBoolean("shuffled") == true).build()
        }
        override fun handleSetPlayWhenReady(playWhenReady: Boolean) = future(if(playWhenReady) "play" else "pause") {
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
                Player.COMMAND_SEEK_TO_PREVIOUS, Player.COMMAND_SEEK_TO_PREVIOUS_MEDIA_ITEM -> previousButton()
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
