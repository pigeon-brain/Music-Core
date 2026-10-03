package org.musiccore.android

import android.content.Context
import android.content.Intent
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.MediaButtonReceiver
import androidx.media3.session.MediaSession
import java.util.UUID

/** Read-only System UI preview; the opaque ID is revalidated when playback actually starts. */
@UnstableApi
object OfflineResumption {
    private val pattern=Regex("^offline-resume:([a-f0-9]{32}):([a-f0-9-]{36})$")
    fun owns(id:String)=id.startsWith("offline-resume:")
    fun validate(store:OfflineStore,id:String,queueId:String) {
        val match=pattern.matchEntire(id) ?: error("재개 요청 형식 오류")
        UUID.fromString(match.groupValues[2])
        require(store.systemResumeEnabled && store.api.resumeScope==store.scope) {"시스템 재개가 꺼져 있거나 마지막 재생 종류가 변경됐습니다."}
        require(match.groupValues[1]==store.scope && match.groupValues[2]==queueId) {"저장된 재생 기록이 변경됐습니다. 다시 선택하세요."}
    }
    suspend fun describe(context:Context,api:CoreApi):MediaSession.MediaItemsWithStartPosition=OfflineWrites.read {
        OfflineStore(context,api).use {store->
            val summary=store.resumeSummary() ?: error("복원할 저장곡이 없습니다.")
            val id="offline-resume:${store.scope}:${summary.getString("queue_id")}";validate(store,id,summary.getString("queue_id"))
            require(summary.getBoolean("available")) {"저장 파일이 없습니다. 다시 다운로드하세요."}
            val track=summary.getJSONObject("track");val data=track.getJSONObject("metadata")
            val artists=data.optJSONArray("artist")?.let {rows->(0 until rows.length()).joinToString(" · "){rows.optString(it)}} ?: data.optString("artist")
            val image=runCatching {store.extras.thumbnail(track.getString("id"),track.getString("sha256"))}.getOrNull()
            val metadata=MediaMetadata.Builder().setTitle(data.optString("title")).setArtist(artists).setAlbumTitle(data.optString("album"))
                .setIsBrowsable(false).setIsPlayable(true).setMediaType(MediaMetadata.MEDIA_TYPE_MUSIC)
                .setArtworkData(image,if(image!=null) MediaMetadata.PICTURE_TYPE_FRONT_COVER else null).build()
            require(api.resumeScope==store.scope && api.userId==store.user && api.base==store.origin)
            MediaSession.MediaItemsWithStartPosition(listOf(MediaItem.Builder().setMediaId(id).setMediaMetadata(metadata).build()),0,(summary.getDouble("position")*1000).toLong())
        }
    }
    fun available(context:Context,api:CoreApi,checkQueue:Boolean=false):Boolean=runCatching {
        if(api.userId.isBlank() || api.resumeScope.isBlank()) return@runCatching false
        OfflineStore(context,api).use {store->
            if(!store.systemResumeEnabled || api.resumeScope!=store.scope) return@use false
            if(checkQueue) {
                val saved=store.savedPlayback() ?: return@use false
                !store.missingPlaybackFiles(saved)
            } else store.resumeSummary()?.optBoolean("available")==true
        }
    }.getOrDefault(false)
}

/** Media3 filters action/up/repeated keys and handles platform foreground-start restrictions. */
@UnstableApi
class CoreMediaButtonReceiver:MediaButtonReceiver() {
    override fun shouldStartForegroundService(context:Context,intent:Intent):Boolean=
        OfflineResumption.available(context,CoreApi(context))
}
