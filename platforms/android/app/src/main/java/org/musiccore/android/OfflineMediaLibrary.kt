package org.musiccore.android

import android.content.Context
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.util.UUID

/** A browsed item identifies its account, parent, revision and duplicate occurrence. No file URI is accepted from a controller. */
data class OfflineMediaId(val scope:String,val plan:String,val revision:String,val index:Int,val asset:String) {
    init {
        require(scope.matches(Regex("[0-9a-f]{32}")) && revision.matches(Regex("[0-9a-f]{64}")))
        require(UUID.fromString(plan).toString()==plan && UUID.fromString(asset).toString()==asset && index in 0..4999)
    }
    override fun toString()="offline-track:$scope:$plan:$revision:$index:$asset"
    fun validate(store:OfflineStore,tracks:List<JSONObject>) {
        require(scope==store.scope && revision==revision(tracks) && tracks.getOrNull(index)?.optString("id")==asset) {"저장 목록이 변경됐습니다. 목록을 다시 여세요."}
    }
    companion object {
        fun parse(id:String):OfflineMediaId {
            val values=id.split(':');require(values.size==6 && values[0]=="offline-track")
            return OfflineMediaId(values[1],values[2],values[3],values[4].toInt(),values[5])
        }
        fun revision(tracks:List<JSONObject>)=OfflineStore.sha256(tracks.joinToString("\n") {it.getString("id")+":"+it.getString("sha256")}.toByteArray(Charsets.UTF_8))
    }
}

/** MediaLibrary is an OS presentation adapter over the same saved plans used by the common Controller. */
class OfflineMediaLibrary(private val context:Context,private val api:CoreApi) {
    companion object {
        fun owns(id:String)=id=="offline" || id.startsWith("offline-")
        fun pageOffset(page:Int,pageSize:Int):Int {
            require(page>=0 && pageSize>0)
            return (page.toLong()*pageSize.coerceAtMost(100)).coerceAtMost(Int.MAX_VALUE.toLong()).toInt()
        }
        fun folder(id:String,name:String)=MediaItem.Builder().setMediaId(id).setMediaMetadata(MediaMetadata.Builder()
            .setTitle(name).setIsBrowsable(true).setIsPlayable(false).setMediaType(MediaMetadata.MEDIA_TYPE_FOLDER_MIXED).build()).build()
        fun metadata(track:JSONObject):MediaMetadata {
            val data=track.getJSONObject("metadata")
            val artist=data.optJSONArray("artist")?.let {a->(0 until a.length()).joinToString(" · ") {a.optString(it)}} ?: data.optString("artist","")
            return MediaMetadata.Builder().setTitle(data.optString("title")).setArtist(artist).setAlbumTitle(data.optString("album"))
                .setIsBrowsable(false).setIsPlayable(true).setMediaType(MediaMetadata.MEDIA_TYPE_MUSIC).build()
        }
    }
    private fun planId(id:String,store:OfflineStore):String {
        val values=id.split(':');require(values.size==3 && values[0]=="offline-plan" && values[1]==store.scope)
        return UUID.fromString(values[2]).toString().also {require(it==values[2])}
    }
    private fun tracks(store:OfflineStore,plan:String):List<JSONObject> = store.planTracks(plan).let {a->(0 until a.length()).map {a.getJSONObject(it)}}
    private fun item(store:OfflineStore,plan:String,revision:String,index:Int,track:JSONObject)=MediaItem.Builder()
        .setMediaId(OfflineMediaId(store.scope,plan,revision,index,track.getString("id")).toString()).setMediaMetadata(metadata(track)).build()
    suspend fun children(parent:String,page:Int,pageSize:Int):List<MediaItem> = withContext(Dispatchers.IO) {
        val offset=pageOffset(page,pageSize);val limit=pageSize.coerceAtMost(100)
        if(api.userId.isBlank()) return@withContext emptyList()
        OfflineStore(context,api).use {store->
            if(parent=="offline") store.planHeaders().drop(offset).take(limit).map {(id,name)->folder("offline-plan:${store.scope}:$id",name)}
            else {
                val plan=planId(parent,store);val rows=tracks(store,plan);val revision=OfflineMediaId.revision(rows)
                rows.drop(offset).take(limit).mapIndexed {i,track->item(store,plan,revision,offset+i,track)}
            }
        }
    }
    suspend fun item(id:String):MediaItem = withContext(Dispatchers.IO) {
        if(id=="offline") return@withContext folder("offline","저장된 음악")
        OfflineStore(context,api).use {store->
            if(id.startsWith("offline-plan:")) {
                val plan=planId(id,store);val data=store.planHeaders().firstOrNull {it.first==plan} ?: error("저장 목록이 없습니다.")
                folder(id,data.second)
            } else {
                val ref=OfflineMediaId.parse(id);val rows=tracks(store,ref.plan);ref.validate(store,rows)
                item(store,ref.plan,ref.revision,ref.index,rows[ref.index])
            }
        }
    }
    suspend fun search(query:String):List<MediaItem> = withContext(Dispatchers.IO) {
        require(query.length<=500)
        val words=query.trim().split(Regex("\\s+")).filter {it.isNotBlank()}
        if(words.isEmpty() || api.userId.isBlank()) return@withContext emptyList()
        OfflineStore(context,api).use {store->
            val found=linkedMapOf<String,MediaItem>()
            for((id,_) in store.planHeaders()) {
                val rows=tracks(store,id);val revision=OfflineMediaId.revision(rows)
                for((index,track) in rows.withIndex()) {
                    val data=track.getJSONObject("metadata");val text=listOf("title","artist","album").joinToString(" ") {data.optString(it,"")}
                    if(words.all {text.contains(it,ignoreCase=true)}) found.putIfAbsent(track.getString("id"),item(store,id,revision,index,track))
                    if(found.size>=5000) return@use found.values.toList()
                }
            }
            found.values.toList()
        }
    }
}
