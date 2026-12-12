package org.musiccore.android

import android.content.Context
import android.net.Uri
import android.os.SystemClock
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.ShuffleOrder
import kotlinx.coroutines.*
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

/** Explicit device playback of a saved manifest. Never replaces or edits the Core queue. */
@UnstableApi
class OfflinePlayback(private val context:Context, private val api:CoreApi, private val decoder:ExoPlayer,
    private val metadata:(JSONObject)->MediaMetadata) : AutoCloseable {
    private lateinit var store:OfflineStore
    private var rows=emptyList<JSONObject>()
    private var queueId=""
    private var ready=false
    private var closed=false
    private var retained=false
    private var lastPosition=""
    @Volatile private var journalFailed=false
    private var history:ListenProgress?=null
    private var historyIndex=-1
    private var checkpointed=-1L
    private var lastCheckpoint=0L
    var playlist=emptyList<SimpleBasePlayer.MediaItemData>();private set
    private var attached=false
    private val artworkScope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
    private var artworkJob:Job?=null
    private var artworkIndex=-1
    private var artworkTarget=-1
    private var snapshotTrack:JSONObject?=null
    private var snapshotTrackJson="null"
    private val listener=object:Player.Listener {
        override fun onMediaItemTransition(mediaItem:MediaItem?,reason:Int) {if(ready) loadArtwork()}
        override fun onIsPlayingChanged(isPlaying:Boolean) {if(ready) {sample();checkpoint();savePosition()}}
        override fun onPositionDiscontinuity(oldPosition:Player.PositionInfo,newPosition:Player.PositionInfo,reason:Int) {
            if(!ready) return
            val now=SystemClock.elapsedRealtime()
            history?.sample(now,oldPosition.positionMs,decoder.isPlaying)
            checkpoint()
            if(oldPosition.mediaItemIndex!=newPosition.mediaItemIndex || reason==Player.DISCONTINUITY_REASON_AUTO_TRANSITION) begin()
            else history?.reset(now,newPosition.positionMs,decoder.isPlaying)
            savePosition()
        }
    }
    suspend fun start(planId:String?,index:Int=0,reference:OfflineMediaId?=null,playWhenReady:Boolean=true,resumeId:String?=null,continuation:SavedPlayback?=null) {
        check(!closed) {"종료된 저장곡 어댑터는 다시 사용할 수 없습니다."}
        var resumedHistory:JSONObject?=null
        val saved=OfflineWrites.read {
            store=OfflineStore(context,api)
            store.recoverHistory()
            val value=continuation?.copy(planId=store.continuationPlan(continuation.tracks)) ?: if(planId==null) {
                val previous=store.savedPlayback() ?: error("복원할 저장곡 재생 기록이 없습니다.")
                resumeId?.let {OfflineResumption.validate(store,it,previous.id)}
                resumedHistory=store.history.resume(previous)
                previous.copy(id=UUID.randomUUID().toString())
            } else {
                val tracks=store.planTracks(planId)
                val loaded=(0 until tracks.length()).map {tracks.getJSONObject(it)}
                require(loaded.isNotEmpty()) {"다운로드가 완료된 곡이 없습니다."}
                reference?.let {require(it.plan==planId && it.index==index);it.validate(store,loaded)}
                SavedPlayback(UUID.randomUUID().toString(),planId,loaded,loaded.indices.shuffled(),index,0,Player.REPEAT_MODE_OFF,false)
            }
            rows=value.tracks
            rows.forEach {OfflineStore.retain(it.getString("sha256"),store.scope,it.getString("id"),queue=true)};retained=true
            require(!store.missingPlaybackFiles(value)) {"마지막 재생에 필요한 저장 파일이 없습니다. 목록을 다시 다운로드하세요."}
            if(resumedHistory==null) resumedHistory=OfflineHistory.fresh(store.user,value.tracks[value.index].getString("id"))
            store.savePlayback(value,resumedHistory)
            api.resumeScope=store.scope
            value
        }
        queueId=saved.id
        val revision=OfflineMediaId.revision(rows)
        playlist=rows.mapIndexed {i,track->SimpleBasePlayer.MediaItemData.Builder("offline:$i:${track.getString("id")}")
            .setMediaItem(MediaItem.Builder().setMediaId(OfflineMediaId(store.scope,saved.planId,revision,i,track.getString("id")).toString()).setUri(Uri.fromFile(store.file(track.getString("sha256"))))
                .setMediaMetadata(metadata(track).buildUpon().setArtworkUri(null).build()).build())
            .setDurationUs((track.getJSONObject("metadata").optDouble("duration",0.0)*1_000_000).toLong()).setIsSeekable(true).build()}
        decoder.repeatMode=saved.repeat;decoder.shuffleModeEnabled=saved.shuffled
        decoder.setMediaItems(playlist.map {it.mediaItem},saved.index,saved.boundedPosition())
        decoder.setShuffleOrder(ShuffleOrder.DefaultShuffleOrder(saved.order.toIntArray(),0L))
        decoder.addListener(listener);attached=true;ready=true;begin(resumedHistory)
        decoder.prepare();decoder.playWhenReady=playWhenReady
    }
    private fun begin(resumed:JSONObject?=null) {
        historyIndex=decoder.currentMediaItemIndex
        val track=rows.getOrNull(historyIndex) ?: return
        history=ListenProgress(resumed ?: OfflineHistory.fresh(store.user,track.getString("id")),SystemClock.elapsedRealtime(),decoder.currentPosition,decoder.isPlaying)
        checkpointed=-1;checkpoint();loadArtwork()
    }
    private fun loadArtwork() {
        val index=decoder.currentMediaItemIndex;val track=rows.getOrNull(index) ?: return
        // Media3 delivers both position discontinuity and item transition for
        // one change. Keep the same in-flight decode instead of cancelling it.
        if(artworkTarget==index && artworkJob?.isActive==true)return
        artworkJob?.cancel()
        // Only the current item carries a small thumbnail across Binder, never all 5,000 covers.
        if(artworkIndex in playlist.indices && artworkIndex!=index) {
            val old=playlist[artworkIndex];val item=old.mediaItem
            playlist=playlist.toMutableList().apply {set(artworkIndex,old.buildUpon().setMediaItem(item.buildUpon().setMediaMetadata(item.mediaMetadata.buildUpon().setArtworkData(null,null).build()).build()).build())}
        }
        if(artworkIndex!=index)artworkIndex=-1
        artworkTarget=index
        artworkJob=artworkScope.launch {
            val bytes=withContext(Dispatchers.IO) {runCatching {OfflineStore(context,api).use {cache->
                if(cache.scope!=store.scope) null else cache.extras.thumbnail(track.getString("id"),track.getString("sha256"))
            }}.getOrNull()} ?: return@launch
            if(closed || decoder.currentMediaItemIndex!=index) return@launch
            val old=playlist[index];val item=old.mediaItem
            playlist=playlist.toMutableList().apply {set(index,old.buildUpon().setMediaItem(item.buildUpon().setMediaMetadata(item.mediaMetadata.buildUpon().setArtworkData(bytes,MediaMetadata.PICTURE_TYPE_FRONT_COVER).build()).build()).build())}
            artworkIndex=index
        }
    }
    private fun sample() {history?.sample(SystemClock.elapsedRealtime(),decoder.currentPosition,decoder.isPlaying)}
    fun tick() {
        if(!ready || closed) return
        sample()
        val now=SystemClock.elapsedRealtime()
        if(now-lastCheckpoint>=5000) {checkpoint();savePosition();lastCheckpoint=now}
    }
    private fun checkpoint() {
        val current=history ?: return
        val track=rows.getOrNull(historyIndex) ?: return
        if(current.millis==checkpointed && !journalFailed) return
        val body=current.snapshot();val index=historyIndex;val hash=track.getString("sha256")
        val position=if(index==decoder.currentMediaItemIndex) decoder.currentPosition.coerceAtLeast(0) else null
        val repeat=decoder.repeatMode;val shuffled=decoder.shuffleModeEnabled
        write {store.history.checkpoint(queueId,index,hash,body,position,repeat,shuffled)}
        checkpointed=current.millis
    }
    private fun write(work:()->Unit)=OfflineWrites.submit({journalFailed=true},work)
    private fun savePosition() {
        if(!ready) return
        val index=decoder.currentMediaItemIndex
        if(index !in rows.indices) return
        val position=decoder.currentPosition.coerceAtLeast(0);val repeat=decoder.repeatMode;val shuffle=decoder.shuffleModeEnabled
        val key="$index:$position:$repeat:$shuffle"
        if(key==lastPosition && !journalFailed) return
        lastPosition=key
        write {store.position(queueId,index,position,repeat,shuffle)}
    }
    fun command(action:String,body:JSONObject) {
        require(ready && !closed && store.origin==api.base && store.user==api.userId) {"Core 연결 계정이 변경됐습니다. 저장곡을 다시 여세요."}
        sample()
        when(action) {
            "play"->{if(decoder.playbackState==Player.STATE_ENDED) {checkpoint();decoder.seekToDefaultPosition();begin()};decoder.play()}
            "pause"->decoder.pause()
            "next"->decoder.seekToNextMediaItem()
            "previous"->decoder.seekToPreviousMediaItem()
            "seek"->decoder.seekTo((body.getDouble("position").coerceAtLeast(0.0)*1000).toLong())
            "select"->{val index=body.getInt("index");require(index in rows.indices);decoder.seekToDefaultPosition(index);decoder.playWhenReady=body.optBoolean("play_when_ready",true)}
            "repeat"->decoder.repeatMode=when(body.getString("repeat_mode")){"one"->Player.REPEAT_MODE_ONE;"all"->Player.REPEAT_MODE_ALL;"off"->Player.REPEAT_MODE_OFF;else->error("반복 모드 오류")}
            "shuffle"->decoder.shuffleModeEnabled=body.getBoolean("shuffled")
            else->error("지원하지 않는 저장 음악 명령")
        }
        savePosition()
    }
    private fun playbackStatus():JSONObject=JSONObject().put("active",true).put("index",decoder.currentMediaItemIndex).put("count",rows.size)
        .put("playing",decoder.isPlaying).put("position",decoder.currentPosition.coerceAtLeast(0)/1000.0)
        .put("repeat_mode",when(decoder.repeatMode){Player.REPEAT_MODE_ONE->"one";Player.REPEAT_MODE_ALL->"all";else->"off"})
        .put("shuffled",decoder.shuffleModeEnabled).put("error",decoder.playerError?.errorCodeName ?: if(journalFailed) "기기 저장소에 재생 기록을 쓰지 못했습니다. 저장 공간을 확인하세요." else JSONObject.NULL)
    fun snapshot():JSONObject=playbackStatus().put("track",rows.getOrNull(decoder.currentMediaItemIndex) ?: JSONObject.NULL)
    internal fun tracks()=rows
    internal fun playbackId()=history?.body?.optString("event_id") ?: queueId
    fun snapshotJson():String {
        // Rows are a fixed saved queue. Encode only its current occurrence once;
        // transport/position/error fields still refresh on every service tick.
        val track=rows.getOrNull(decoder.currentMediaItemIndex)
        if(track!==snapshotTrack) {snapshotTrack=track;snapshotTrackJson=track?.toString() ?: "null"}
        val status=playbackStatus().toString()
        return buildString(status.length+snapshotTrackJson.length+9) {
            append(status,0,status.length-1);append(",\"track\":");append(snapshotTrackJson);append('}')
        }
    }
    override fun close() {
        if(closed) return
        tick();checkpoint();savePosition();closed=true
        artworkScope.cancel()
        if(attached) decoder.removeListener(listener)
        attached=false;ready=false;artworkJob=null;artworkTarget=-1;artworkIndex=-1
        // Journal work needs only file hashes to release pins. Do not keep the
        // closed adapter's complete metadata/thumbnail graph while it drains.
        val releaseRows=if(retained)rows else emptyList()
        val scope=if(retained)store.scope else null
        retained=false;rows=emptyList();playlist=emptyList();history=null;snapshotTrack=null;snapshotTrackJson="null"
        write {
            try {if(::store.isInitialized) store.close()}
            finally {releaseRows.forEach {OfflineStore.release(it.getString("sha256"),scope,it.getString("id"),queue=true)}}
        }
    }
}
