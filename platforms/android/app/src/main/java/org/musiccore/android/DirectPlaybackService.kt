package org.musiccore.android

import android.app.PendingIntent
import android.content.Intent
import android.net.Uri
import androidx.media3.common.*
import androidx.media3.datasource.DefaultDataSource
import androidx.media3.datasource.ResolvingDataSource
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.session.MediaSession
import androidx.media3.session.MediaSessionService
import org.json.JSONObject
import org.json.JSONArray
import java.lang.ref.WeakReference
import android.os.SystemClock
import kotlinx.coroutines.*
import java.util.UUID

/** Media3 owns audio focus, background decoding, notification and device controls.
 * The shared Controller supplies queue snapshots; no Core server or catalog copy.
 */
class DirectPlaybackService:MediaSessionService() {
    companion object {
        fun updateIfRunning(snapshot:JSONObject):Boolean {
            val service=active.get() ?: return false
            service.apply(snapshot);return true
        }
        fun playbackOptions(body:JSONObject?):JSONObject {val service=active.get() ?: error("이 기기에서 먼저 재생하세요.");return if(body==null)service.tools.snapshot() else service.tools.update(body)}
        fun refreshGain(){active.get()?.tools?.refreshGain()}
        fun gainOutput()=active.get()?.route?.gainOutput?.json()
        private var active=WeakReference<DirectPlaybackService>(null)
        fun disconnect(){active.get()?.let {it.tools.cancel();it.tools.resume();it.sleepRevision=null;it.checkpoint();it.clearPlayback()}}
        fun snapshot(scope:String):JSONObject {
            val service=active.get() ?: return JSONObject().put("active",false)
            val s=service.state ?: return JSONObject().put("active",false)
            if(s.optString("id")!=scope)return JSONObject().put("active",false)
            return JSONObject().put("active",true).put("revision",s.optInt("transport_revision"))
                .put("output_id",CoreApi(service).clientId)
                .put("entry_id",service.player.currentMediaItem?.mediaId ?: JSONObject.NULL)
                .put("position",service.player.currentPosition.coerceAtLeast(0)/1000.0)
                .put("state",if(service.tools.blocked)"paused" else if(service.player.playbackState==Player.STATE_ENDED)"stopped" else if(service.player.playWhenReady)"playing" else "paused")
                .put("repeat_mode",when(service.player.repeatMode){Player.REPEAT_MODE_ONE->"one";Player.REPEAT_MODE_ALL->"all";else->"off"})
                .put("context",service.route.snapshot(scope))
                .put("error",service.player.playerError?.let {"음악을 재생하지 못했습니다 (${it.errorCode})."} ?: JSONObject.NULL)
        }
    }
    private lateinit var player:ExoPlayer
    private lateinit var tools:PlaybackTools
    private var sleepRevision:Int?=null
    private lateinit var profiles:ConnectionProfiles
    private lateinit var route:PlaybackRoute
    private var session:MediaSession?=null
    private var state:JSONObject?=null
    private var queueRevision=-1
    private var seekRevision=-1
    private lateinit var journal:DirectJournal
    private var listen:ListenProgress?=null
    private var listeningEntry:String?=null
    private var applying=false
    private val tasks=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
    private val recovery=StreamRecovery()
    private var checkpointAt=0L
    override fun onCreate() {
        super.onCreate();active=WeakReference(this)
        profiles=ConnectionProfiles(this,CoreApi(this));route=PlaybackRoute(this);journal=DirectJournal(this)
        // Media3 creates the call on its loader thread. KeyChain must never be
        // queried on the service's main thread, including a process restart.
        val resolving=androidx.media3.datasource.DataSource.Factory {DirectDataSource(this,profiles)}
        player=ExoPlayer.Builder(this,route.renderers).setLoadControl(AudioBufferPolicy.create()).setMediaSourceFactory(DefaultMediaSourceFactory(resolving).setLoadErrorHandlingPolicy(CoreLoadErrorPolicy())).build().apply {
            setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MUSIC).build(),true)
            setHandleAudioBecomingNoisy(true);setWakeMode(C.WAKE_MODE_NETWORK)
        }
        tools=PlaybackTools(this,player,route){sleepRevision=state?.optInt("transport_revision");checkpoint()}
        player.addListener(object:Player.Listener {
            override fun onPositionDiscontinuity(old:Player.PositionInfo,new:Player.PositionInfo,reason:Int) {
                listen?.sample(SystemClock.elapsedRealtime(),old.positionMs,player.isPlaying)
                if(old.mediaItem?.mediaId==new.mediaItem?.mediaId&&reason!=Player.DISCONTINUITY_REASON_AUTO_TRANSITION)listen?.reset(SystemClock.elapsedRealtime(),new.positionMs,player.isPlaying)
            }
            override fun onMediaItemTransition(item:MediaItem?,reason:Int) {
                if(applying)return
                finishListen();listeningEntry=null;listen=null;recovery.reset();beginListen(reason==Player.MEDIA_ITEM_TRANSITION_REASON_REPEAT);checkpoint()
            }
            override fun onIsPlayingChanged(isPlaying:Boolean){if(!applying){beginListen();checkpoint()}}
            override fun onPlaybackStateChanged(value:Int){if(value==Player.STATE_ENDED)finishListen()}
        })
        val mediaControls=object:androidx.media3.common.ForwardingPlayer(player) {
            override fun seekToPrevious(){previous()}
            override fun seekToPreviousMediaItem(){previous()}
            private fun previous(){if(PreviousTrackPolicy(this@DirectPlaybackService).restart(player.currentPosition))player.seekTo(0) else player.seekToPreviousMediaItem()}
        }
        session=MediaSession.Builder(this,mediaControls).setId("direct-player")
            .setSessionActivity(PendingIntent.getActivity(this,0,Intent(this,MainActivity::class.java),PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
            .setCallback(object:MediaSession.Callback {
                override fun onConnect(session:MediaSession,controller:MediaSession.ControllerInfo):MediaSession.ConnectionResult =
                    if(controller.isTrusted || controller.packageName==packageName)super.onConnect(session,controller) else MediaSession.ConnectionResult.reject()
            }).build()
        addSession(checkNotNull(session))
        if(profiles.direct())journal.queue(profiles.current())?.let {saved->runCatching {apply(saved)}}
        tasks.launch {while(isActive){delay(1000);if(player.isPlaying||player.playerError!=null){beginListen();listen?.sample(SystemClock.elapsedRealtime(),player.currentPosition,player.isPlaying)
            qualify();if(SystemClock.elapsedRealtime()-checkpointAt>10000)checkpoint()
            recovery.recover(player,false,{state!=null&&profiles.direct()},preserveQueue=true){player.currentMediaItem}
        }}}
    }
    private fun entry(id:String?=player.currentMediaItem?.mediaId):JSONObject? {val rows=state?.optJSONArray("queue") ?: return null;for(i in 0 until rows.length())if(rows.getJSONObject(i).getString("id")==id)return rows.getJSONObject(i);return null}
    private fun beginListen(fresh:Boolean=false){
        val entry=entry() ?: return;val id=entry.getString("id");if(listeningEntry==id&&!fresh)return
        if(listeningEntry!=id)finishListen()
        listeningEntry=id
        val body=(if(!fresh)journal.resume(profiles.current(),id) else null) ?: JSONObject().put("event_id",UUID.randomUUID().toString()).put("asset_id",entry.getString("asset_id")).put("entry",id).put("time",System.currentTimeMillis()).put("listened_seconds",0.0)
        listen=ListenProgress(body,SystemClock.elapsedRealtime(),player.currentPosition,player.isPlaying)
    }
    private fun qualify(){val e=entry(listeningEntry) ?: return;val progress=listen ?: return
        val duration=e.getJSONObject("track").getJSONObject("metadata").optDouble("duration",0.0).takeIf {it>0} ?: (player.duration.coerceAtLeast(0)/1000.0)
        if(duration<=0||progress.millis/1000.0<minOf(duration/2,240.0))return
        val body=progress.snapshot();if(journal.record(profiles.current(),body,e.getJSONObject("track").getJSONObject("metadata").optInt("total_play_count"))){progress.body.put("submitted",true);if(profiles.subsonic())DirectSyncWorker.schedule(this,profiles.current()) else journal.ack(profiles.current(),JSONArray().put(body.getString("event_id")))}
    }
    private fun finishListen(){qualify();listen?.let {journal.checkpoint(profiles.current(),listeningEntry ?: return,it.snapshot())}}
    private fun checkpoint(){if(state==null)return;checkpointAt=SystemClock.elapsedRealtime();listen?.sample(checkpointAt,player.currentPosition,player.isPlaying);qualify();finishListen()
        journal.position(profiles.current(),player.currentMediaItem?.mediaId ?: "",player.currentPosition.coerceAtLeast(0)/1000.0,when(player.repeatMode){Player.REPEAT_MODE_ONE->"one";Player.REPEAT_MODE_ALL->"all";else->"off"},if(player.playWhenReady)"playing" else "paused")
    }
    private fun apply(snapshot:JSONObject) {
        require(profiles.direct() && snapshot.getString("id")==profiles.current())
        val previous=state
        if(previous!=null && snapshot.getInt("transport_revision")<previous.getInt("transport_revision"))return
        if(sleepRevision==snapshot.getInt("transport_revision"))return
        if(sleepRevision!=null){sleepRevision=null;tools.resume()}
        val queue=QueueSync.attachNativeQueue(previous,snapshot)
        val current=snapshot.optString("current_entry_id")
        val index=(0 until queue.length()).indexOfFirst {queue.getJSONObject(it).getString("id")==current}.coerceAtLeast(0)
        val position=(snapshot.optDouble("desired_position")*1000).toLong().coerceAtLeast(0)
        val changed=queueRevision!=snapshot.optInt("queue_version") || previous?.optString("id")!=snapshot.getString("id") || previous?.optInt("native_limit_kbps")!=snapshot.optInt("native_limit_kbps")
        checkpoint();applying=true
        tools.queueShuffled(snapshot.optBoolean("shuffled"))
        if(changed) {
            val items=(0 until queue.length()).map {i->
                val entry=queue.getJSONObject(i);val m=entry.getJSONObject("track").getJSONObject("metadata")
                val uri=Uri.Builder().scheme("musiccore-direct").authority(profiles.current()).appendQueryParameter("asset",entry.getString("asset_id"))
                m.optJSONObject("direct_media")?.let {media->
                    uri.appendQueryParameter("cache",if(media.isNull("key"))"" else media.getString("key"))
                    if(media.optBoolean("required"))uri.appendQueryParameter("saved","1")
                }
                val limit=snapshot.optInt("native_limit_kbps",0)
                if(profiles.subsonic()&&limit>0 && (m.optInt("bitrate",0)==0 || m.optInt("bitrate")>limit))uri.appendQueryParameter("maxBitRate",limit.toString())
                if(profiles.source()){val spec=m.optJSONObject("provider_media") ?: error("소스 원본 주소가 없습니다.");require(spec.toString().length<=32768);uri.appendQueryParameter("spec",spec.toString())}
                val artist=m.opt("artist");val display=if(artist is JSONArray)(0 until artist.length()).joinToString(", "){artist.optString(it)} else artist?.toString()
                MediaItem.Builder().setMediaId(entry.getString("id")).setUri(uri.build())
                    .setMediaMetadata(MediaMetadata.Builder().setTitle(m.optString("title")).setArtist(display).setAlbumTitle(m.optString("album"))
                        .setExtras(PlaybackGain.extras(m,PlaybackGain.isAlbum(entry))).build()).build()
            }
            player.setMediaItems(items,index,position);player.prepare();queueRevision=snapshot.optInt("queue_version")
        }else if(player.currentMediaItem?.mediaId!=current || seekRevision!=snapshot.optInt("seek_revision"))player.seekTo(index,position)
        seekRevision=snapshot.optInt("seek_revision")
        player.repeatMode=when(snapshot.optString("repeat_mode")){"one"->Player.REPEAT_MODE_ONE;"all"->Player.REPEAT_MODE_ALL;else->Player.REPEAT_MODE_OFF}
        // The common player's shuffled snapshot already has the requested order.
        player.shuffleModeEnabled=false
        if(snapshot.optString("desired_state")=="playing")player.play() else player.pause()
        state=snapshot;applying=false
        if(listeningEntry!=player.currentMediaItem?.mediaId){finishListen();listeningEntry=null;listen=null;recovery.reset()}
        journal.save(profiles.current(),snapshot,rewriteQueue=changed);beginListen();checkpoint()
    }
    override fun onStartCommand(intent:Intent?,flags:Int,startId:Int):Int {
        ServiceCommands.take(intent?.getStringExtra("command_key"))?.let {(action,body)->
            if(action=="update" && body!=null)runCatching {apply(body)}.onFailure {disconnect()}
        }
        super.onStartCommand(intent,flags,startId);return START_NOT_STICKY
    }
    override fun onGetSession(controllerInfo:MediaSession.ControllerInfo)=session
    private fun clearPlayback() {
        // The caller has durably checkpointed the last item and position.
        // Clearing Media3 sends transition callbacks; they must not replace that
        // checkpoint with an empty current item or begin another listen.
        applying=true
        state=null;listen=null;listeningEntry=null;recovery.reset()
        try {player.pause();player.clearMediaItems();route.clearGainOutput()}
        finally {applying=false}
    }
    override fun onDestroy(){checkpoint();tools.close();tasks.cancel();clearPlayback();session?.release();session=null;player.release();route.clear();journal.close();if(active.get()===this)active=WeakReference(null);super.onDestroy()}
}
