package org.musiccore.android

import android.content.ContentValues
import android.database.sqlite.SQLiteDatabase
import org.json.JSONObject
import java.time.Instant
import java.util.UUID
import kotlin.math.roundToLong

/** Actual playback observations, independent of wall-clock date and seek distance. */
internal class ListenProgress(var body:JSONObject,now:Long,position:Long,playing:Boolean) {
    var millis=(body.optDouble("listened_seconds",0.0)*1000).roundToLong();private set
    private var previousTime=now
    private var previousPosition=position
    private var wasPlaying=playing
    fun sample(now:Long,position:Long,playing:Boolean) {
        val wall=(now-previousTime).coerceAtLeast(0)
        val delta=position-previousPosition
        if(wasPlaying && delta>0 && delta<=wall+1000) millis=(millis+minOf(delta,wall)).coerceAtMost(86400000)
        reset(now,position,playing)
    }
    fun reset(now:Long,position:Long,playing:Boolean) {previousTime=now;previousPosition=position;wasPlaying=playing}
    fun snapshot():JSONObject=JSONObject(body.toString()).put("listened_seconds",millis/1000.0)
}

/** One resumable listen plus coalesced cumulative checkpoints. Never rewrites old /history events. */
class OfflineHistory(private val store:OfflineStore,private val db:SQLiteDatabase) {
    companion object {
        fun create(db:SQLiteDatabase) {db.execSQL("CREATE TABLE listening(slot INTEGER PRIMARY KEY CHECK(slot=1),queue_id TEXT NOT NULL,item_index INTEGER NOT NULL,audio_hash TEXT NOT NULL,body TEXT NOT NULL)")}
        fun fresh(user:String,asset:String)=JSONObject().put("user_id",user).put("asset_id",asset)
            .put("event_id",UUID.randomUUID().toString()).put("source","android-offline-v2")
            .put("session_id",UUID.randomUUID().toString()).put("played_at",Instant.now().toString()).put("listened_seconds",0.0)
    }
    fun resume(value:SavedPlayback):JSONObject?=db.rawQuery("SELECT body,audio_hash FROM listening WHERE slot=1 AND queue_id=? AND item_index=?",arrayOf(value.id,value.index.toString())).use {c->
        if(!c.moveToFirst()) null else {
            val body=JSONObject(c.getString(0));val track=value.tracks[value.index]
            if(c.getString(1)==track.getString("sha256") && body.getString("asset_id")==track.getString("id") && body.getString("user_id")==store.user) body else null
        }
    }
    fun checkpoint(queue:String,index:Int,hash:String,body:JSONObject,positionMs:Long?=null,repeat:Int=0,shuffled:Boolean=false) {
        require(body.getString("user_id")==store.user)
        db.beginTransaction()
        try {
            // Late writes from an old service cannot replace a new queue's journal.
            val current=db.rawQuery("SELECT 1 FROM playback WHERE slot=1 AND queue_id=?",arrayOf(queue)).use {it.moveToFirst()}
            if(!current) return
            if(positionMs!=null) store.position(queue,index,positionMs,repeat,shuffled)
            db.insertWithOnConflict("listening",null,ContentValues().apply {
                put("slot",1);put("queue_id",queue);put("item_index",index);put("audio_hash",hash);put("body",body.toString())
            },SQLiteDatabase.CONFLICT_REPLACE)
            if(body.getDouble("listened_seconds")>0) {
                db.insertWithOnConflict("outbox",null,ContentValues().apply {
                    put("id",body.getString("event_id"));put("asset_id",body.getString("asset_id"));put("kind","history-progress")
                    put("body",body.toString());put("status","pending")
                },SQLiteDatabase.CONFLICT_REPLACE)
            }
            db.setTransactionSuccessful()
        } finally {db.endTransaction()}
    }
}
