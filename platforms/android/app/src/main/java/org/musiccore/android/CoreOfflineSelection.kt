package org.musiccore.android

import org.json.JSONObject
import java.util.UUID

/** Storage selection only. Core's occurrence order is preserved; missing songs are never skipped. */
internal object CoreOfflineSelection {
    fun create(state:JSONObject,positionMs:Long,resource:JSONObject,cached:(String)->JSONObject?):SavedPlayback? {
        val queue=state.optJSONArray("queue") ?: return null
        val current=(0 until queue.length()).firstOrNull {queue.getJSONObject(it).optString("id")==state.optString("current_entry_id")} ?: return null
        val entries=(0 until queue.length()).map {queue.getJSONObject(it)}
        val loaded=entries.map {entry->cached(entry.getString("asset_id"))?.let {row->
            JSONObject(row.toString()).put("core_entry_id",entry.getString("id")).apply {
                if(PlaybackGain.isAlbum(entry))put("origin",JSONObject().put("kind","album"))
                else remove("origin")
            }
        }}
        val playing=loaded[current] ?: return null
        if(playing.getString("id")!=resource.optString("asset_id")||playing.getString("sha256")!=resource.optString("sha256")||playing.getLong("bytes")!=resource.optLong("bytes"))return null
        val full=loaded.all {it!=null}
        val begin=if(full)0 else current
        val end=if(full)loaded.size else ((current until loaded.size).firstOrNull {loaded[it]==null} ?: loaded.size)
        val tracks=loaded.subList(begin,end).map {checkNotNull(it)}
        val repeat=when(state.optString("repeat_mode")){"one"->1;"all"->if(full)2 else 0;else->0}
        return SavedPlayback(UUID.randomUUID().toString(),UUID.randomUUID().toString(),tracks,tracks.indices.toList(),current-begin,
            positionMs.coerceAtLeast(0),repeat,state.optBoolean("shuffled"))
    }
}
