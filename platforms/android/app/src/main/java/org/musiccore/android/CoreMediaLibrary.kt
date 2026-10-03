package org.musiccore.android

import androidx.media3.common.MediaItem
import androidx.media3.common.util.UnstableApi
import org.json.JSONObject
import java.util.UUID

/** A collection occurrence, not just a song ID. The Core verifies revision and order again on play. */
data class CoreMediaId(val scope:String,val kind:String,val collection:String,val revision:String,val index:Int,val asset:String) {
    init {
        require(scope.matches(Regex("[0-9a-f]{32}")) && revision.matches(Regex("[0-9a-f]{64}")))
        require(kind in listOf("album","playlist") && index in 0..4999)
        require(UUID.fromString(collection).toString()==collection && UUID.fromString(asset).toString()==asset)
    }
    override fun toString()="core-track:$scope:$kind:$collection:$revision:$index:$asset"
    companion object {
        fun parse(value:String):CoreMediaId {
            val p=value.split(':');require(p.size==7 && p[0]=="core-track")
            return CoreMediaId(p[1],p[2],p[3],p[4],p[5].toInt(),p[6])
        }
    }
}

/** OS presentation only. Ordering, smart rules, availability and queue expansion belong to Core. */
@UnstableApi
class CoreMediaLibrary(private val api:CoreApi) {
    companion object {fun owns(id:String)=id.startsWith("core-")}
    private fun scope():String {require(api.userId.isNotBlank());return PlaybackCache.scope(api)}
    private fun folder(kind:String,id:String,name:String,owner:String)=OfflineMediaLibrary.folder("core-$kind:$owner:$id",name)
    private fun parseParent(id:String):Pair<String,String> {
        val p=id.split(':');require(p.size==3 && p[0] in listOf("core-album","core-playlist") && p[1]==scope()) {"Core 계정이 변경됐습니다. 목록을 다시 여세요."}
        require(UUID.fromString(p[2]).toString()==p[2]);return p[0].removePrefix("core-") to p[2]
    }
    private suspend fun request(path:String,owner:String):JSONObject {
        require(owner==scope());val origin=api.base
        val result=api.request(path,expectedOrigin=origin)
        require(api.base==origin && owner==scope()) {"Core 계정이 변경됐습니다. 목록을 다시 여세요."}
        return result
    }
    private fun track(view:JSONObject,index:Int,track:JSONObject,owner:String)=MediaItem.Builder()
        .setMediaId(CoreMediaId(owner,view.getString("kind"),view.getString("id"),view.getString("revision"),index,track.getString("id")).toString())
        .setMediaMetadata(OfflineMediaLibrary.metadata(track)).build()
    suspend fun children(parent:String,page:Int,pageSize:Int):List<MediaItem> {
        val offset=OfflineMediaLibrary.pageOffset(page,pageSize);val limit=pageSize.coerceAtMost(100);val owner=scope()
        if(parent=="albums") {
            val rows=request("/browse/albums?limit=$limit&offset=$offset",owner).getJSONArray("items")
            return (0 until rows.length()).map {val r=rows.getJSONObject(it);folder("album",r.getString("id"),r.getString("title"),owner)}
        }
        if(parent=="playlists") {
            val rows=request("/playlists",owner).getJSONArray("items")
            return (0 until rows.length()).drop(offset).take(limit).map {val r=rows.getJSONObject(it);folder("playlist",r.getString("id"),r.getString("name"),owner)}
        }
        val (kind,id)=parseParent(parent)
        val view=request("/browse/collections/$kind/$id?offset=$offset&limit=$limit",owner)
        val rows=view.getJSONArray("items")
        return (0 until rows.length()).map {track(view,offset+it,rows.getJSONObject(it),owner)}
    }
    suspend fun item(id:String):MediaItem {
        val owner=scope()
        if(!id.startsWith("core-track:")) {
            val (kind,parent)=parseParent(id);val view=request("/browse/collections/$kind/$parent?limit=1",owner)
            return folder(kind,parent,view.getString("name"),owner)
        }
        val ref=CoreMediaId.parse(id);require(ref.scope==owner) {"Core 계정이 변경됐습니다. 목록을 다시 여세요."}
        val view=request("/browse/collections/${ref.kind}/${ref.collection}?offset=${ref.index}&limit=1&expected_revision=${ref.revision}",owner)
        val rows=view.getJSONArray("items")
        require(view.getString("revision")==ref.revision && rows.length()==1 && rows.getJSONObject(0).getString("id")==ref.asset) {"목록이 변경됐습니다. 다시 여세요."}
        return track(view,ref.index,rows.getJSONObject(0),owner)
    }
    suspend fun selection(id:String):JSONObject {
        val ref=CoreMediaId.parse(id)
        item(id) // Check identity and availability before changing the existing output.
        return JSONObject().put("source",JSONObject().put("collection",JSONObject().put("kind",ref.kind).put("id",ref.collection)
            .put("expected_revision",ref.revision))).put("start_index",ref.index)
    }
}
