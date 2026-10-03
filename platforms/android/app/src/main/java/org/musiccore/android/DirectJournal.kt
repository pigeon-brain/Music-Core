package org.musiccore.android

import android.content.Context
import android.content.ContentValues
import android.database.sqlite.SQLiteOpenHelper
import android.database.sqlite.SQLiteDatabase
import org.json.JSONObject
import org.json.JSONArray
import androidx.work.*
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.util.concurrent.TimeUnit

/** Queue and listening journal belong to the device, not a Core HTTP session.
 * Events keep their timestamps on retry. Account IDs isolate every record. */
internal class DirectJournal(context:Context):SQLiteOpenHelper(context,"direct-player.sqlite",null,1) {
    override fun onCreate(db:SQLiteDatabase) {
        db.execSQL("CREATE TABLE queues(scope TEXT PRIMARY KEY,body TEXT,current TEXT,position REAL,mode TEXT,desired TEXT)")
        db.execSQL("CREATE TABLE progress(scope TEXT PRIMARY KEY,entry TEXT,body TEXT)")
        db.execSQL("CREATE TABLE counts(scope TEXT,asset TEXT,count INTEGER,last INTEGER,PRIMARY KEY(scope,asset))")
        db.execSQL("CREATE TABLE events(id TEXT PRIMARY KEY,scope TEXT,asset TEXT,time INTEGER,count INTEGER,sent INTEGER DEFAULT 0,shown INTEGER DEFAULT 0)")
    }
    override fun onUpgrade(db:SQLiteDatabase,old:Int,new:Int) {}
    @Synchronized fun queue(scope:String):JSONObject?=readableDatabase.rawQuery("SELECT body,current,position,mode,desired FROM queues WHERE scope=?",arrayOf(scope)).use {c->
        if(!c.moveToFirst())null else JSONObject(c.getString(0)).apply {
            put("current_entry_id",c.getString(1));put("position",c.getDouble(2));put("desired_position",c.getDouble(2));put("repeat_mode",c.getString(3));put("desired_state","paused")
            val rows=getJSONArray("queue");for(i in 0 until rows.length())if(rows.getJSONObject(i).getString("id")==c.getString(1))put("current",rows.getJSONObject(i))
        }
    }
    @Synchronized fun save(scope:String,state:JSONObject) {writableDatabase.insertWithOnConflict("queues",null,ContentValues().apply {
        put("scope",scope);put("body",state.toString());put("current",state.optString("current_entry_id"));put("position",state.optDouble("desired_position"));put("mode",state.optString("repeat_mode"));put("desired",state.optString("desired_state"))
    },SQLiteDatabase.CONFLICT_REPLACE)}
    @Synchronized fun position(scope:String,entry:String,position:Double,mode:String,desired:String) {writableDatabase.update("queues",ContentValues().apply {
        put("current",entry);put("position",position);put("mode",mode);put("desired",desired)
    },"scope=?",arrayOf(scope))}
    @Synchronized fun resume(scope:String,entry:String):JSONObject?=readableDatabase.rawQuery("SELECT body FROM progress WHERE scope=? AND entry=?",arrayOf(scope,entry)).use {if(it.moveToFirst())JSONObject(it.getString(0)) else null}
    @Synchronized fun checkpoint(scope:String,entry:String,body:JSONObject) {writableDatabase.insertWithOnConflict("progress",null,ContentValues().apply {put("scope",scope);put("entry",entry);put("body",body.toString())},SQLiteDatabase.CONFLICT_REPLACE)}
    @Synchronized fun record(scope:String,body:JSONObject,baseline:Int):Boolean {
        val db=writableDatabase;db.beginTransaction();try {
            val id=body.getString("event_id");val asset=body.getString("asset_id");val time=body.getLong("time")
            if(db.rawQuery("SELECT 1 FROM events WHERE id=?",arrayOf(id)).use {it.moveToFirst()})return false
            // Delivered events may be pruned, so the progress journal also
            // records submission; restarting the service cannot count it again.
            if(body.optBoolean("submitted"))return false
            val checkpoint=resume(scope,body.getString("entry"))
            if(checkpoint?.optString("event_id")==id&&checkpoint.optBoolean("submitted"))return false
            val old=db.rawQuery("SELECT count FROM counts WHERE scope=? AND asset=?",arrayOf(scope,asset)).use {if(it.moveToFirst())it.getInt(0) else 0}
            val count=maxOf(old,baseline)+1
            db.insertWithOnConflict("counts",null,ContentValues().apply {put("scope",scope);put("asset",asset);put("count",count);put("last",time)},SQLiteDatabase.CONFLICT_REPLACE)
            db.insertOrThrow("events",null,ContentValues().apply {put("id",id);put("scope",scope);put("asset",asset);put("time",time);put("count",count)})
            body.put("submitted",true)
            db.insertWithOnConflict("progress",null,ContentValues().apply {put("scope",scope);put("entry",body.getString("entry"));put("body",body.toString())},SQLiteDatabase.CONFLICT_REPLACE)
            db.setTransactionSuccessful();return true
        }finally {db.endTransaction()}
    }
    @Synchronized fun events(scope:String,shown:Boolean=false):JSONArray=readableDatabase.rawQuery("SELECT id,asset,time,count FROM events WHERE scope=? AND ${if(shown)"shown" else "sent"}=0 ORDER BY time,id LIMIT 100",arrayOf(scope)).use {c->
        JSONArray().apply {while(c.moveToNext())put(JSONObject().put("id",c.getString(0)).put("asset",c.getString(1)).put("time",c.getLong(2)).put("count",c.getInt(3)))}
    }
    @Synchronized fun ack(scope:String,ids:JSONArray,shown:Boolean=false) {
        val column=if(shown)"shown" else "sent";for(i in 0 until minOf(ids.length(),100))writableDatabase.execSQL("UPDATE events SET $column=1 WHERE scope=? AND id=?",arrayOf(scope,ids.getString(i)))
        writableDatabase.execSQL("DELETE FROM events WHERE scope=? AND sent=1 AND shown=1",arrayOf(scope))
    }
    @Synchronized fun pending(scope:String):Int=readableDatabase.rawQuery("SELECT COUNT(*) FROM events WHERE scope=? AND sent=0",arrayOf(scope)).use {it.moveToFirst();it.getInt(0)}
}

/** WorkManager retries queued scrobbles even after the player UI is destroyed. */
class DirectSyncWorker(context:Context,params:WorkerParameters):CoroutineWorker(context,params) {
    companion object {
        fun schedule(context:Context,scope:String) {WorkManager.getInstance(context).enqueueUniqueWork("direct-history-$scope",ExistingWorkPolicy.KEEP,
            OneTimeWorkRequestBuilder<DirectSyncWorker>().setInputData(workDataOf("scope" to scope))
                .setConstraints(Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).build())
                .setBackoffCriteria(BackoffPolicy.EXPONENTIAL,30,TimeUnit.SECONDS).build())}
    }
    override suspend fun doWork():Result=withContext(Dispatchers.IO) {
        val scope=inputData.getString("scope") ?: return@withContext Result.failure()
        val profiles=ConnectionProfiles(applicationContext,CoreApi(applicationContext))
        try {val item=profiles.transportRow(scope);if(item.optString("kind")!="subsonic")return@withContext Result.failure()
            DirectJournal(applicationContext).use {journal->
                while(true){val rows=journal.events(scope);if(rows.length()==0)break
                    for(i in 0 until rows.length()){if(isStopped)return@withContext Result.retry();val row=rows.getJSONObject(i)
                        SubsonicTransport.json(item,profiles.credential(scope),"scrobble",JSONObject().put("id",row.getString("asset")).put("time",row.getLong("time")))
                        journal.ack(scope,JSONArray().put(row.getString("id")))
                    }
                }
            };Result.success()
        }catch(e:CoreApi.Failure){if(e.status in listOf(401,403,404))Result.failure() else Result.retry()}
         catch(e:javax.net.ssl.SSLException){Result.failure()}
         catch(e:java.io.IOException){Result.retry()}
         catch(e:Exception){Result.failure()}
    }
}
