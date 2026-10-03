package org.musiccore.android

import android.content.ContentValues
import android.database.sqlite.SQLiteDatabase
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.util.UUID

/** Optional, bounded cache. Audio revisions and account scopes never share metadata records. */
class OfflineExtras(private val store:OfflineStore,private val db:SQLiteDatabase) {
    private val directory get()=File(store.directory,"extras").apply {mkdirs()}
    val limitBytes get()=minOf(128L*1024*1024,store.maxBytes/10)
    companion object {
        private val gate=Any()
        const val ART_LIMIT=8*1024*1024
        const val LYRICS_LIMIT=4*1024*1024
        private const val DAY=24L*60*60*1000
        private const val RETRY=30L*60*1000
        fun create(db:SQLiteDatabase) {
            db.execSQL("CREATE TABLE extras(asset_id TEXT NOT NULL,audio_hash TEXT NOT NULL,kind TEXT NOT NULL,hash TEXT,size INTEGER NOT NULL DEFAULT 0,mime TEXT,status TEXT NOT NULL,error TEXT,next_check INTEGER NOT NULL,PRIMARY KEY(asset_id,audio_hash,kind))")
            db.execSQL("CREATE INDEX extras_blob ON extras(hash)")
        }
        private fun check(asset:String,revision:String,kind:String) {
            UUID.fromString(asset);require(Regex("^[a-f0-9]{64}$").matches(revision));require(kind in setOf("artwork","lyrics"))
        }
    }
    private fun blob(hash:String):File {require(Regex("^[a-f0-9]{64}$").matches(hash));return File(directory,hash)}
    fun usedBytes():Long=directory.listFiles().orEmpty().filter {it.isFile}.sumOf {it.length()}
    private fun row(asset:String,revision:String,kind:String):JSONObject? {
        check(asset,revision,kind)
        return db.rawQuery("SELECT hash,size,mime,status,error,next_check FROM extras WHERE asset_id=? AND audio_hash=? AND kind=?",arrayOf(asset,revision,kind)).use {c->
            if(!c.moveToFirst()) null else JSONObject().put("hash",if(c.isNull(0)) JSONObject.NULL else c.getString(0)).put("size",c.getLong(1))
                .put("mime",c.getString(2)).put("status",c.getString(3)).put("error",if(c.isNull(4)) JSONObject.NULL else c.getString(4)).put("next_check",c.getLong(5))
        }
    }
    fun file(asset:String,revision:String,kind:String):File?=synchronized(gate) {
        val value=row(asset,revision,kind) ?: return@synchronized null
        if(value.isNull("hash")) return@synchronized null
        blob(value.getString("hash")).takeIf {it.isFile && it.length()==value.getLong("size")}
    }
    fun bytes(asset:String,revision:String,kind:String):ByteArray?=synchronized(gate) {file(asset,revision,kind)?.readBytes()}
    fun thumbnail(asset:String,revision:String):ByteArray? {
        // Keep one file descriptor open across both passes. Cache eviction may unlink
        // this optional cover, but cannot replace the bytes being decoded mid-request.
        val cover=synchronized(gate) {file(asset,revision,"artwork")?.let {runCatching {java.io.RandomAccessFile(it,"r")}.getOrNull()}} ?: return null
        return cover.use { thumbnail(it) }
    }
    private fun thumbnail(cover:java.io.RandomAccessFile):ByteArray? {
        val options=android.graphics.BitmapFactory.Options().apply {inJustDecodeBounds=true}
        android.graphics.BitmapFactory.decodeFileDescriptor(cover.fd,null,options)
        if(options.outWidth !in 1..32768 || options.outHeight !in 1..32768) return null
        options.inJustDecodeBounds=false;options.inSampleSize=1
        while(maxOf(options.outWidth,options.outHeight)/options.inSampleSize>512) options.inSampleSize*=2
        cover.seek(0)
        val bitmap=android.graphics.BitmapFactory.decodeFileDescriptor(cover.fd,null,options) ?: return null
        return try {java.io.ByteArrayOutputStream().use {out->bitmap.compress(android.graphics.Bitmap.CompressFormat.JPEG,85,out);out.toByteArray().takeIf {it.size in 1..256*1024}}}
        finally {bitmap.recycle()}
    }
    fun state(asset:String,revision:String):JSONObject=synchronized(gate) {
        val result=JSONObject()
        for(kind in listOf("artwork","lyrics")) {
            val value=row(asset,revision,kind)
            val file=file(asset,revision,kind)
            val status=if(file!=null) "ready" else if(value?.optString("status")=="empty") "empty" else value?.optString("status")?.takeIf {it!="ready"} ?: "pending"
            val part=JSONObject().put("status",status).put("error",value?.opt("error") ?: JSONObject.NULL)
            if(file!=null) {
                if(kind=="lyrics") part.put("value",JSONObject(file.readText(Charsets.UTF_8)))
                else part.put("url","/_offline/${store.scope}/$asset/$revision/artwork?v=${value!!.getString("hash")}")
            }
            result.put(kind,part)
        }
        result
    }
    fun candidates(limit:Int=32,now:Long=System.currentTimeMillis()):List<JSONObject> {
        // SQL selects only due records; do not parse every complete manifest for every cover.
        val pinned=store.pinnedHashes()
        return db.rawQuery("SELECT f.metadata FROM files f LEFT JOIN extras a ON a.asset_id=f.asset_id AND a.audio_hash=f.hash AND a.kind='artwork' LEFT JOIN extras l ON l.asset_id=f.asset_id AND l.audio_hash=f.hash AND l.kind='lyrics' WHERE a.next_check IS NULL OR a.next_check<=? OR l.next_check IS NULL OR l.next_check<=? ORDER BY f.accessed",arrayOf(now.toString(),now.toString())).use {c->
            buildList {while(size<limit && c.moveToNext()) {val track=JSONObject(c.getString(0));val hash=track.getString("sha256");if(hash in pinned && store.file(hash).isFile) add(track)}}
        }
    }
    fun due(asset:String,revision:String,kind:String,now:Long=System.currentTimeMillis())=row(asset,revision,kind)?.getLong("next_check")?.let {it<=now} ?: true
    fun refreshNow() {db.execSQL("UPDATE extras SET next_check=0")}
    private fun record(asset:String,revision:String,kind:String,status:String,hash:String?=null,size:Long=0,mime:String?=null,error:String?=null) {
        check(asset,revision,kind)
        db.insertWithOnConflict("extras",null,ContentValues().apply {put("asset_id",asset);put("audio_hash",revision);put("kind",kind);put("status",status)
            put("hash",hash);put("size",size);put("mime",mime);put("error",error);put("next_check",System.currentTimeMillis()+if(status in setOf("ready","empty")) DAY else RETRY)},SQLiteDatabase.CONFLICT_REPLACE)
    }
    fun failed(asset:String,revision:String,kind:String)=synchronized(gate) {
        val old=row(asset,revision,kind)
        // Keep usable older data on refresh failure, with a separate stale/error indicator.
        record(asset,revision,kind,"error",old?.optString("hash")?.takeIf {it!="null"},old?.optLong("size") ?: 0,old?.optString("mime"),"저장하지 못했습니다. 연결·저장 공간을 확인하고 갱신하세요.")
    }
    fun empty(asset:String,revision:String,kind:String)=synchronized(gate) {record(asset,revision,kind,"empty");collect()}
    fun reuse(asset:String,revision:String,kind:String,hash:String,size:Long,mime:String):Boolean=synchronized(gate) {
        val file=blob(hash)
        if(!file.isFile || file.length()!=size || OfflineStore.sha256(file.readBytes())!=hash) return@synchronized false
        record(asset,revision,kind,"ready",hash,size,mime);file.setLastModified(System.currentTimeMillis());collect();true
    }
    fun put(asset:String,revision:String,kind:String,data:ByteArray,mime:String,expected:String)=synchronized(gate) {
        check(asset,revision,kind)
        require(data.isNotEmpty() && data.size<=if(kind=="artwork") ART_LIMIT else LYRICS_LIMIT)
        require(OfflineStore.sha256(data)==expected) {"부가 자료 해시 불일치"}
        if(kind=="lyrics") JSONObject(data.toString(Charsets.UTF_8))
        if(reuse(asset,revision,kind,expected,data.size.toLong(),mime)) return@synchronized
        val size=data.size.toLong();require(size<=limitBytes)
        collect()
        var extrasBytes=usedBytes();var totalBytes=store.usedBytes()
        for(entry in directory.listFiles().orEmpty().filter {it.isFile}.sortedBy {it.lastModified()}) {
            if(extrasBytes+size<=limitBytes && totalBytes+size<=store.maxBytes) break
            val removed=evict(entry);extrasBytes-=removed;totalBytes-=removed
        }
        require(usedBytes()+size<=limitBytes && store.usedBytes()+size<=store.maxBytes && directory.usableSpace>size+64L*1024*1024) {"부가 자료 저장 공간 부족"}
        val part=File(directory,"$expected.part")
        try {
            FileOutputStream(part).use {it.write(data);it.fd.sync()}
            check(part.renameTo(blob(expected)))
            record(asset,revision,kind,"ready",expected,size,mime)
        } finally {part.delete()}
        collect()
    }
    private fun evict(file:File):Long {
        val size=file.length()
        if(!file.delete()) return 0
        db.execSQL("UPDATE extras SET hash=NULL,size=0,status='evicted',error=NULL,next_check=? WHERE hash=?",arrayOf(System.currentTimeMillis()+DAY,file.name))
        return size
    }
    private fun collect() {
        val keep=db.rawQuery("SELECT DISTINCT hash FROM extras WHERE hash IS NOT NULL",null).use {c->buildSet {while(c.moveToNext())add(c.getString(0))}}
        directory.listFiles().orEmpty().filter {it.isFile && it.name !in keep}.forEach {it.delete()}
    }
    fun trim(required:Long,pinned:Set<String>)=synchronized(gate) {
        db.rawQuery("SELECT DISTINCT audio_hash FROM extras",null).use {c->while(c.moveToNext()) if(c.getString(0) !in pinned) db.delete("extras","audio_hash=?",arrayOf(c.getString(0)))}
        collect()
        var extrasBytes=usedBytes();var totalBytes=store.usedBytes()
        for(entry in directory.listFiles().orEmpty().filter {it.isFile}.sortedBy {it.lastModified()}) {
            if(extrasBytes<=limitBytes && totalBytes+required<=store.maxBytes) break
            val removed=evict(entry);extrasBytes-=removed;totalBytes-=removed
        }
    }
}
