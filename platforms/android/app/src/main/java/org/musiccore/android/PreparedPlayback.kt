package org.musiccore.android

import android.os.SystemClock
import androidx.media3.common.Player
import org.json.JSONObject

/** One Core-authorized next item. Selection/repeat/shuffle remain server decisions. */
class PreparedPlayback(val next:JSONObject,val generation:Int,val seekRevision:Int,started:Long,
    private val clock:()->Long={SystemClock.elapsedRealtime()}) {
    val playbackId=next.getString("playback_id")
    val entryId=next.getString("entry_id")
    val version=next.getInt("expected_version")
    val transport=next.getInt("transport_revision")
    private val deadline=started+(next.getDouble("expires_in")*1000).toLong()
    var previousPosition:Long?=null;private set
    var initialPosition:Long=0;private set
    var request:JSONObject?=null;private set
    val pending get()=previousPosition!=null
    fun valid()=clock()<deadline
    fun matches(state:JSONObject)=state.optInt("version")==version && state.optInt("transport_revision")==transport &&
        state.optString("playback_id")==next.getString("from_playback_id") && state.optString("desired_state")=="playing" &&
        state.optJSONObject("output")?.optInt("generation")==generation
    fun adopted(state:JSONObject)=state.optString("playback_id")==playbackId && state.optString("current_entry_id")==entryId
    fun crossed(old:Player.PositionInfo,new:Player.PositionInfo,reason:Int):Boolean {
        if(pending || reason!=Player.DISCONTINUITY_REASON_AUTO_TRANSITION || old.mediaItemIndex!=0 || new.mediaItemIndex!=1 || new.mediaItem?.mediaId!=playbackId) return false
        previousPosition=old.positionMs.coerceAtLeast(0);initialPosition=new.positionMs.coerceAtLeast(0)
        return true
    }
    fun body(lease:JSONObject,sequence:()->Int):JSONObject = request ?: JSONObject(lease.toString())
        .put("command_id",next.getString("command_id")).put("expected_version",version).put("prepared_token",next.getString("token"))
        .put("sequence",sequence()).put("previous_position",checkNotNull(previousPosition)/1000.0).put("position",initialPosition/1000.0)
        .also {request=it}
}
