package org.musiccore.android

import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

/** Local queue revisions are independent of Core's live queue and of later plan refreshes. */
data class SavedPlayback(val id:String, val planId:String, val tracks:List<JSONObject>,
    val order:List<Int>, val index:Int, val positionMs:Long, val repeat:Int, val shuffled:Boolean) {
    init {
        UUID.fromString(id);UUID.fromString(planId)
        require(tracks.size in 1..5000 && index in tracks.indices)
        require(positionMs>=0 && repeat in 0..2)
        require(order.size==tracks.size && order.toSet()==tracks.indices.toSet())
        tracks.forEach {
            UUID.fromString(it.getString("id"))
            require(Regex("^[0-9a-f]{64}$").matches(it.getString("sha256")))
            require(it.getLong("bytes")>0)
            val duration=it.getJSONObject("metadata").optDouble("duration",0.0)
            require(duration.isFinite() && duration>=0)
        }
    }
    fun boundedPosition():Long {
        val duration=(tracks[index].getJSONObject("metadata").optDouble("duration",0.0)*1000).toLong()
        return if(duration>0) positionMs.coerceAtMost(duration) else positionMs
    }
    fun tracksJson()=JSONArray(tracks).toString()
    fun orderJson()=JSONArray(order).toString()
}
