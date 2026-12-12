package org.musiccore.android

import android.content.Context
import android.content.ContentValues
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper
import android.net.ConnectivityManager
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest
import java.util.UUID
import kotlinx.coroutines.channels.BufferOverflow
import kotlinx.coroutines.flow.MutableSharedFlow

/** Device storage adapter: Core remains responsible for rules, identity and conflict checks. */
class OfflineStore(private val context: Context, val api: CoreApi): AutoCloseable {
    val user = api.userId
    val origin = api.base
    val scope = sha256((origin + "\n" + user).toByteArray()).take(32)
    val directory = File(context.filesDir, "offline/$scope").apply {mkdirs()}
    private val prefs = context.getSharedPreferences("offline-$scope", Context.MODE_PRIVATE)
    val maxBytes: Long get() = prefs.getLong("max_bytes", 2L*1024*1024*1024)
    val wifiOnly: Boolean get() = prefs.getBoolean("wifi_only",true)
    val downloadsPaused: Boolean get() = prefs.getBoolean("downloads_paused",false)
    val systemResumeEnabled:Boolean get()=prefs.getBoolean("system_resume_enabled",true)
    private val helper = object: SQLiteOpenHelper(context,"offline-$scope.db",null,8) {
        override fun onCreate(db: SQLiteDatabase) {
            db.execSQL("CREATE TABLE plans(id TEXT PRIMARY KEY,name TEXT NOT NULL,source TEXT NOT NULL,manifest TEXT,pending_manifest TEXT,status TEXT NOT NULL,error TEXT,automatic INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,next_retry_at INTEGER NOT NULL DEFAULT 0,last_attempt_at INTEGER NOT NULL DEFAULT 0)")
            db.execSQL("CREATE TABLE files(asset_id TEXT PRIMARY KEY,hash TEXT NOT NULL,size INTEGER NOT NULL,metadata TEXT NOT NULL,accessed INTEGER NOT NULL)")
            db.execSQL("CREATE TABLE outbox(id TEXT PRIMARY KEY,asset_id TEXT NOT NULL,kind TEXT NOT NULL,body TEXT NOT NULL,status TEXT NOT NULL,error TEXT,owner_epoch TEXT)")
            createPlayback(db)
            OfflineExtras.create(db)
            OfflinePlaylists.create(db)
            OfflineHistory.create(db)
        }
        override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
            if(oldVersion<2) db.execSQL("ALTER TABLE plans ADD COLUMN pending_manifest TEXT")
            if(oldVersion<3) for(column in listOf("attempts","next_retry_at","last_attempt_at")) db.execSQL("ALTER TABLE plans ADD COLUMN $column INTEGER NOT NULL DEFAULT 0")
            if(oldVersion<4) {db.execSQL("ALTER TABLE outbox ADD COLUMN owner_epoch TEXT");createPlayback(db)}
            if(oldVersion<5) OfflineExtras.create(db)
            if(oldVersion<6) OfflinePlaylists.create(db)
            if(oldVersion<7) OfflineHistory.create(db)
            if(oldVersion in 6..7) OfflinePlaylists.upgradeSnapshotOrder(db)
        }
    }
    private val db get() = helper.writableDatabase
    val extras get() = OfflineExtras(this,db)
    val playlists get() = OfflinePlaylists(this,db)
    val history get() = OfflineHistory(this,db)
    init {require(user.isNotBlank()) {"먼저 Core에 연결하세요."}}
    companion object {
        internal val libraryChanges=MutableSharedFlow<String>(extraBufferCapacity=1,onBufferOverflow=BufferOverflow.DROP_OLDEST)
        internal val processEpoch=UUID.randomUUID().toString()
        private fun createPlayback(db:SQLiteDatabase) {
            db.execSQL("CREATE TABLE playback(slot INTEGER PRIMARY KEY CHECK(slot=1),queue_id TEXT NOT NULL,plan_id TEXT NOT NULL,shuffle_order TEXT NOT NULL,item_index INTEGER NOT NULL,position_ms INTEGER NOT NULL,repeat_mode INTEGER NOT NULL,shuffled INTEGER NOT NULL)")
            db.execSQL("CREATE TABLE playback_items(queue_id TEXT NOT NULL,item_index INTEGER NOT NULL,hash TEXT NOT NULL,size INTEGER NOT NULL,track TEXT NOT NULL,PRIMARY KEY(queue_id,item_index))")
        }
        private val edits = Any()
        private val references=java.util.concurrent.ConcurrentHashMap<String,Int>()
        internal data class ScopedReference(val scope:String,val hash:String,val asset:String,val queue:Boolean)
        private val scopedReferences=java.util.concurrent.ConcurrentHashMap<ScopedReference,Int>()
        val inUse:Set<String> get()=references.keys.toSet()
        fun retain(hash:String,scope:String?=null,asset:String?=null,queue:Boolean=false) {
            references.compute(hash) {_,count->(count ?: 0)+1}
            if(scope!=null&&asset!=null)scopedReferences.compute(ScopedReference(scope,hash,asset,queue)) {_,count->(count ?: 0)+1}
        }
        fun release(hash:String,scope:String?=null,asset:String?=null,queue:Boolean=false) {
            if(scope!=null&&asset!=null)scopedReferences.computeIfPresent(ScopedReference(scope,hash,asset,queue)) {_,count->if(count<=1) null else count-1}
            references.computeIfPresent(hash) {_,count->if(count<=1) null else count-1}
        }
        fun sha256(bytes: ByteArray) = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") {"%02x".format(it.toInt() and 255)}
    }
    fun planHeaders():List<Pair<String,String>> = db.rawQuery("SELECT id,name FROM plans ORDER BY name,id",null).use {c->buildList {while(c.moveToNext())add(c.getString(0) to c.getString(1))}}
    fun config(body: JSONObject) {
        val limit = body.getLong("max_bytes")
        require(limit in (50L*1024*1024)..(100L*1024*1024*1024)) {"저장 한도는 50MiB~100GiB입니다."}
        require(limit >= pinnedBytes()) {"보관 중인 목록보다 작은 한도입니다. 목록을 먼저 해제하세요."}
        require(body.get("wifi_only") is Boolean && (!body.has("downloads_paused") || body.get("downloads_paused") is Boolean))
        require(!body.has("system_resume_enabled") || body.get("system_resume_enabled") is Boolean)
        check(prefs.edit().putLong("max_bytes",limit).putBoolean("wifi_only",body.getBoolean("wifi_only"))
            .putBoolean("downloads_paused",body.optBoolean("downloads_paused",downloadsPaused))
            .putBoolean("system_resume_enabled",body.optBoolean("system_resume_enabled",systemResumeEnabled)).commit()) {"저장 설정을 기록하지 못했습니다."}
        extras.trim(0,pinnedHashes()+inUse)
    }
    fun plans(): List<JSONObject> = db.rawQuery("SELECT id,name,source,manifest,status,error,automatic,pending_manifest,attempts,next_retry_at,last_attempt_at FROM plans ORDER BY name",null).use { cursor ->
        buildList {while(cursor.moveToNext()) add(JSONObject().put("id",cursor.getString(0)).put("name",cursor.getString(1)).put("source",JSONObject(cursor.getString(2)))
            .put("manifest",if(cursor.isNull(3)) JSONObject.NULL else JSONObject(cursor.getString(3))).put("status",cursor.getString(4))
            .put("error",if(cursor.isNull(5)) JSONObject.NULL else cursor.getString(5)).put("automatic",cursor.getInt(6)==1)
            .put("pending_manifest",if(cursor.isNull(7)) JSONObject.NULL else JSONObject(cursor.getString(7)))
            .put("attempts",cursor.getInt(8)).put("next_retry_at",cursor.getLong(9)).put("last_attempt_at",cursor.getLong(10)))}
    }
    fun savePlan(body: JSONObject): String {
        val requested=body.getJSONObject("source")
        val source=if(requested.has("artist_id")) {
            val id=UUID.fromString(requested.getString("artist_id")).toString()
            val selection=JSONObject().put("artist_id",id)
            if(requested.has("artist_role")) {
                val role=requested.getString("artist_role")
                require(role in setOf("primary","featured","album","composer","lyricist","remixer","conductor"))
                selection.put("artist_role",role)
            }
            require(requested.length()==selection.length())
            selection
        } else if(requested.has("genre")) {
            val genre=requested.get("genre")
            require(requested.length()==1 && genre is String && genre.isNotBlank() &&
                genre.codePointCount(0,genre.length)<=500 && '\u0000' !in genre)
            JSONObject().put("genre",genre)
        } else if(requested.has("favorites")) {
            require(requested.length()==1 && requested.get("favorites")==true)
            JSONObject().put("favorites",true)
        } else {
            val ids=requested.optJSONArray("asset_ids")
            require((ids != null && ids.length() in 1..5000) xor requested.has("playlist_id"))
            if(ids!=null) for(i in 0 until ids.length()) UUID.fromString(ids.getString(i)) else UUID.fromString(requested.getString("playlist_id"))
            require(requested.length()==1)
            requested
        }
        val name = body.getString("name").trim(); require(name.isNotEmpty() && name.length<=200)
        val id=playlists.atomic {
            val current=plans()
            val existing=current.firstOrNull {it.getJSONObject("source").toString()==source.toString()}
            require(existing!=null||current.size<50) {"보관 목록은 최대 50개입니다."}
            val plan=existing?.getString("id") ?: UUID.randomUUID().toString()
            val values=ContentValues().apply {put("id",plan);put("name",name);put("source",source.toString());put("status","pending");put("attempts",0);put("next_retry_at",0L);putNull("error");put("automatic",if(body.optBoolean("automatic")) 1 else 0)}
            if(existing==null)db.insertOrThrow("plans",null,values) else db.update("plans",values,"id=?",arrayOf(plan))
            plan
        }
        libraryChanges.tryEmit(scope)
        return id
    }
    fun deletePlan(id: String) {
        UUID.fromString(id);playlists.atomic {
            playlists.remove(id)
            db.delete("plans","id=?",arrayOf(id))
            db.execSQL("DELETE FROM playback_items WHERE queue_id IN (SELECT queue_id FROM playback WHERE plan_id=?)",arrayOf(id))
            db.delete("playback","plan_id=?",arrayOf(id))
        }
        libraryChanges.tryEmit(scope)
    }
    fun hasPlan(id:String):Boolean=db.rawQuery("SELECT 1 FROM plans WHERE id=?",arrayOf(id)).use {it.moveToFirst()}
    fun retryAttempt(id:String,allowInterrupted:Boolean=false):Long? = playlists.atomic {
        val plan=plans().firstOrNull {it.getString("id")==id} ?: return@atomic null
        val status=plan.getString("status")
        val eligible=DownloadPolicy.canRetry(status,readyFilesMissing(plan)) || allowInterrupted && status=="updating"
        if(playlists.pending(id) || !eligible) null else plan.getLong("last_attempt_at")
    }
    internal fun readyFilesMissing(plan:JSONObject):Boolean {
        if(plan.getString("status")!="ready")return false
        val manifest=plan.optJSONObject("pending_manifest") ?: plan.optJSONObject("manifest") ?: return false
        val items=manifestItems(manifest)
        return ids(manifest.optJSONArray("order")).any {items[it]?.let {track->!hasFile(track)}==true}
    }

    fun mark(id:String,status:String,error:String?=null) { db.update("plans",ContentValues().apply {put("status",status);put("error",error)},"id=?",arrayOf(id)) }
    fun attempt(id:String,force:Boolean=false) {
        db.execSQL("UPDATE plans SET last_attempt_at=MAX(?,last_attempt_at+1),status='updating',error=NULL${if(force) ",attempts=0,next_retry_at=0" else ""} WHERE id=?",arrayOf<Any>(System.currentTimeMillis(),id))
    }
    fun retry(id:String,attempts:Int,message:String) {
        db.update("plans",ContentValues().apply {put("status","retry_wait");put("attempts",attempts.coerceAtMost(100));put("next_retry_at",System.currentTimeMillis()+DownloadPolicy.delayMillis(attempts));put("error",message)},"id=?",arrayOf(id))
    }
    fun complete(id:String,manifest:JSONObject):Boolean {
        val completed=playlists.atomic {
            val plan=plans().firstOrNull {it.getString("id")==id} ?: error("보관이 해제된 목록입니다.")
            val pending=plan.optJSONObject("pending_manifest")
            require(pending==null || pending.toString()==manifest.toString()) {"다운로드할 목록이 바뀌었습니다. 다시 갱신하세요."}
            if(!playlists.canComplete(id,manifest.optJSONObject("source"))) {mark(id,"pending");return@atomic false}
            val items=manifest.getJSONArray("items")
            require((0 until items.length()).all {hasFile(items.getJSONObject(it))}) {"목록 파일이 없거나 크기가 다릅니다. 다시 다운로드하세요."}
            db.update("plans",ContentValues().apply {put("manifest",manifest.toString());putNull("pending_manifest");put("status","ready");putNull("error");put("attempts",0);put("next_retry_at",0L)},"id=?",arrayOf(id))
            playlists.completed(id,manifest.optJSONObject("source"))
            true
        }
        libraryChanges.tryEmit(scope)
        return completed
    }
    fun reserve(id:String,manifest:JSONObject) = playlists.atomic {
        val plans=plans()
        val current=requireNotNull(plans.firstOrNull {it.getString("id")==id}) {"보관이 해제된 목록입니다."}
        if(current.getJSONObject("source").optBoolean("favorites")) {
            val selection=manifest.optJSONObject("source")
            require(selection!=null && selection.optString("kind")=="FAVORITES" && selection.opt("favorites")==true &&
                manifest.optJSONArray("unavailable")?.length()==0) {
                "서버에서 좋아요 곡 전체를 확인할 수 없습니다."
            }
        }
        val sizes=mutableMapOf<String,Long>()
        fun include(value:JSONObject?) {val rows=value?.optJSONArray("items") ?: return;for(i in 0 until rows.length()) {val t=rows.getJSONObject(i);sizes[t.getString("sha256")]=t.getLong("bytes")}}
        for(plan in plans) {include(plan.optJSONObject("manifest"));if(plan.getString("id")!=id) include(plan.optJSONObject("pending_manifest"))}
        sizes.putAll(savedFileSizes())
        include(manifest)
        require(sizes.values.sum()<=maxBytes) {"기존 보관 파일과 새 목록을 함께 저장할 공간이 부족합니다. 한도를 늘리거나 보관을 해제하세요."}
        db.update("plans",ContentValues().apply {put("pending_manifest",manifest.toString())},"id=?",arrayOf(id))
        playlists.observe(id,manifest.optJSONObject("source"))
    }
    fun file(hash:String):File { require(Regex("^[0-9a-f]{64}$").matches(hash)); return File(directory,hash) }
    internal fun hasFile(track:JSONObject):Boolean {
        val file=file(track.getString("sha256"))
        return file.isFile && file.length()==track.getLong("bytes")
    }
    fun cached(assetId:String): JSONObject? = db.rawQuery("SELECT hash,size,metadata FROM files WHERE asset_id=?",arrayOf(assetId)).use { cursor ->
        if(!cursor.moveToFirst()) null else JSONObject(cursor.getString(2)).takeIf(::hasFile)
    }
    fun remember(track:JSONObject) {
        db.insertWithOnConflict("files",null,ContentValues().apply {put("asset_id",track.getString("id"));put("hash",track.getString("sha256"));put("size",track.getLong("bytes"));put("metadata",track.toString());put("accessed",System.currentTimeMillis())},SQLiteDatabase.CONFLICT_REPLACE)
        libraryChanges.tryEmit(scope)
    }
    fun allFiles(): List<JSONObject> = db.rawQuery("SELECT metadata FROM files ORDER BY accessed",null).use { cursor ->buildList {while(cursor.moveToNext()) add(JSONObject(cursor.getString(0)))}}
    private fun savedFileSizes():Map<String,Long> = db.rawQuery("SELECT DISTINCT hash,size FROM playback_items",null).use {c->buildMap {while(c.moveToNext())put(c.getString(0),c.getLong(1))}}
    private fun manifestHashes(plan:JSONObject):Set<String> = buildSet {
        for(key in listOf("manifest","pending_manifest")) {
            val items=plan.optJSONObject(key)?.getJSONArray("items") ?: continue
            for(i in 0 until items.length()) add(items.getJSONObject(i).getString("sha256"))
        }
    }
    fun pinnedHashes(): Set<String> = plans().flatMap(::manifestHashes).toSet()+savedFileSizes().keys+playlists.pinnedHashes()
    fun pinnedBytes():Long = pinnedHashes().sumOf { file(it).length() }
    fun usedBytes():Long = directory.listFiles()?.filter {it.isFile}?.sumOf {it.length()}?.plus(extras.usedBytes()) ?: 0
    fun trim(required:Long=0, protected:Set<String> = emptySet()) {
        val pinned = pinnedHashes()+protected+inUse
        extras.trim(required,pinned)
        var used=usedBytes()
        for (entry in directory.listFiles().orEmpty().filter {it.isFile}.sortedBy {it.lastModified()}) {
            val hash=entry.name.removeSuffix(".part")
            if(hash in pinned) continue
            if(required>0 && used+required<=maxBytes) break
            val size=entry.length()
            if(entry.delete()) {used-=size;db.delete("files","hash=?",arrayOf(hash))}
        }
        require(usedBytes()+required<=maxBytes) {"오프라인 저장 한도를 초과했습니다. 목록을 해제하거나 한도를 늘리세요."}
    }
    private fun manifestItems(manifest:JSONObject?):Map<String,JSONObject> {
        val items=manifest?.optJSONArray("items") ?: return emptyMap()
        return (0 until items.length()).associate {items.getJSONObject(it).let {t->t.getString("id") to t}}
    }
    private fun ids(order:JSONArray?)=if(order==null) emptyList() else (0 until order.length()).map {order.getString(it)}
    private fun playbackOrder(plan:JSONObject,localOrder:JSONArray?)=localOrder ?: (plan.optJSONObject("manifest") ?: plan.optJSONObject("pending_manifest"))?.optJSONArray("order")
    private fun selection(plan:JSONObject,localOrder:JSONArray?,latest:Map<String,JSONObject>):Pair<List<String>,Map<String,JSONObject>> {
        val manifest=plan.optJSONObject("manifest") ?: plan.optJSONObject("pending_manifest")
        val order=ids(playbackOrder(plan,localOrder))
        val items=manifestItems(manifest).toMutableMap()
        // An explicit local edit may add cached songs. Never replace a manifest's revision
        // (including a missing file) with the latest asset row from another plan/download.
        val manifestIds=ids(manifest?.optJSONArray("order")).toSet()+ids(manifest?.optJSONArray("unavailable"))
        if(localOrder!=null) for(id in order) if(id !in manifestIds) latest[id]?.let {items[id]=it}
        return order to items
    }
    private data class StorageUsage(val audioBytes:Long,val trimBytes:Long,val plans:Map<String,JSONObject>)
    private fun storageUsage(plans:List<JSONObject>,references:MutableMap<String,MutableSet<String>>):StorageUsage {
        val sizes=mutableMapOf<String,Long>()
        for(file in directory.listFiles().orEmpty()) if(file.isFile) {
            val hash=file.name.removeSuffix(".part")
            sizes[hash]=(sizes[hash] ?: 0L)+file.length()
        }
        for(plan in plans) references.getOrPut(plan.getString("id")){mutableSetOf()}.addAll(manifestHashes(plan))
        val queueOwner=db.rawQuery("SELECT plan_id FROM playback WHERE slot=1",null).use {if(it.moveToFirst()) it.getString(0) else null}
        val saved=savedFileSizes().keys
        val protected=inUse.toMutableSet()
        // Deleting the parent plan also deletes its saved queue. Active playback still holds its own pins.
        val queueReferences=queueOwner?.let(references::get)
        if(queueReferences!=null) queueReferences.addAll(saved) else protected.addAll(saved)
        val counts=mutableMapOf<String,Int>()
        for(hashes in references.values) for(hash in hashes) counts[hash]=(counts[hash] ?: 0)+1
        val planUsage=references.mapValues {(id,hashes)->
            var stored=0L;var shared=0L;var reclaimable=0L
            for(hash in hashes) {
                val size=sizes[hash] ?: continue
                stored+=size
                if((counts[hash] ?: 0)>1) shared+=size
                else if(hash !in protected) reclaimable+=size
            }
            JSONObject().put("stored_bytes",stored).put("shared_bytes",shared).put("reclaimable_bytes",reclaimable)
                .put("clears_resume",queueOwner==id)
        }
        val trimBytes=sizes.entries.sumOf { (hash,size)->if(hash in counts || hash in protected) 0L else size }
        return StorageUsage(sizes.values.sum(),trimBytes,planUsage)
    }
    fun snapshot():JSONObject = playlists.atomic {
        val cached=allFiles().associateBy {it.getString("id")}
        val present=mutableMapOf<Pair<String,Long>,Boolean>()
        fun available(t:JSONObject)=present.getOrPut(t.getString("sha256") to t.getLong("bytes")) {hasFile(t)}
        val cachedIds=cached.values.filter(::available).mapTo(mutableSetOf()) {it.getString("id")}
        val references=mutableMapOf<String,MutableSet<String>>()
        val draftSummaries=playlists.summaries {plan,entries->
            val hashes=references.getOrPut(plan){mutableSetOf()}
            for(i in 0 until entries.length()) cached[entries.getString(i)]?.let {hashes.add(it.getString("sha256"))}
        }
        val drafts=(0 until draftSummaries.length()).associate {draftSummaries.getJSONObject(it).getString("plan_id") to draftSummaries.getJSONObject(it)}
        val rows=plans()
        val storage=storageUsage(rows,references)
        val plans=JSONArray(rows.map {plan ->
            val id=plan.getString("id");val manifest=plan.optJSONObject("pending_manifest") ?: plan.optJSONObject("manifest")
            val edited=playlists.order(id)
            val (playingOrder,playingItems)=selection(plan,edited,cached)
            val pending=playlists.pending(id)
            val useManifest=manifest!=null && !pending
            val (order,items)=if(useManifest) ids(manifest?.optJSONArray("order")) to manifestItems(manifest) else playingOrder to playingItems
            for(key in listOf("manifest","pending_manifest")) manifestItems(plan.optJSONObject(key)).values.filter(::available).forEach {cachedIds.add(it.getString("id"))}
            JSONObject(plan.toString()).apply {
                remove("manifest");remove("pending_manifest");put("count",order.size)
                put("bytes",order.mapNotNull {items[it]}.distinctBy {it.getString("sha256")}.sumOf {it.getLong("bytes")})
                put("unavailable",if(useManifest) manifest?.optJSONArray("unavailable")?.length() ?: 0 else order.count {it !in items})
                put("downloaded",order.count {items[it]?.let(::available)==true})
                put("missing_files",order.count {items[it]?.let {t->!available(t)}==true})
                put("playable_count",playingOrder.count {playingItems[it]?.let(::available)==true});put("playback_count",playingOrder.size)
                put("updating_snapshot",plan.optJSONObject("manifest")!=null && plan.optJSONObject("pending_manifest")!=null)
                val definition=manifest?.optJSONObject("source")
                put("editable",id in drafts || definition?.optString("kind")=="STATIC" || (definition?.optString("kind")=="SMART" && definition.has("rule")))
                put("kind",drafts[id]?.optString("kind") ?: definition?.optString("kind") ?: "STATIC")
                put("draft_status",drafts[id]?.optString("status") ?: "")
                put("storage",storage.plans.getValue(id))
                put("remove_blocked",pending)
                put("retry_available",!pending && DownloadPolicy.canRetry(plan.getString("status"),
                    order.any {items[it]?.let {track->!available(track)}==true}))
            }
        })
        val extrasBytes=extras.usedBytes()
        JSONObject().put("capabilities",JSONObject().put("offline_plan_retry",true).put("offline_track_retention",true))
            .put("plans",plans).put("used_bytes",storage.audioBytes+extrasBytes).put("max_bytes",maxBytes).put("wifi_only",wifiOnly)
            .put("playlist_drafts",draftSummaries).put("trim_audio_bytes",storage.trimBytes)
            .put("extras_bytes",extrasBytes).put("extras_limit_bytes",extras.limitBytes)
            .put("resume",resumeSummary() ?: JSONObject.NULL)
            .put("downloads_paused",downloadsPaused)
            .put("waiting_for_unmetered",wifiOnly && context.getSystemService(ConnectivityManager::class.java)?.isActiveNetworkMetered==true)
            .put("system_resume_enabled",systemResumeEnabled)
            .put("cached_tracks",cachedIds.size).put("outbox",JSONArray(outbox().map {row->JSONObject(row.toString()).apply {remove("body")}}))
    }
    fun trackRetention(asset:String,planId:String?=null):JSONObject = playlists.atomic {
        require(UUID.fromString(asset).toString()==asset) {"보관 이유를 확인할 곡을 선택하세요."}
        val rows=plans()
        val plans=rows.associateBy {it.getString("id")}
        if(planId!=null && planId !in plans)throw NoSuchElementException("보관 목록을 찾을 수 없습니다.")
        data class Evidence(val asset:String,val hash:String,val reason:String,val plan:String?=null,val size:Long?=null)
        val evidence=mutableListOf<Evidence>()
        val cached=allFiles().associateBy {it.getString("id")}
        fun record(track:JSONObject,reason:String,plan:String?=null){
            evidence.add(Evidence(track.getString("id"),track.getString("sha256"),reason,plan,track.getLong("bytes")))
        }
        for((id,plan) in plans){
            for((key,reason) in listOf("manifest" to "published_plan","pending_manifest" to "partial_download"))
                manifestItems(plan.optJSONObject(key)).values.forEach {record(it,reason,id)}
        }
        playlists.summaries {id,entries->for(i in 0 until entries.length()){
            cached[entries.getString(i)]?.let {record(it,"draft",id)}
        }}
        savedPlayback()?.tracks?.forEach {record(it,"saved_queue")}
        for(ref in scopedReferences.keys)if(ref.scope==scope)
            evidence.add(Evidence(ref.asset,ref.hash,if(ref.queue)"current_queue" else "active_use"))

        val keys=evidence.asSequence().filter {it.asset==asset&&(planId==null||it.plan==planId)}.map {it.hash}.toCollection(linkedSetOf())
        if(planId==null)cached[asset]?.getString("sha256")?.let(keys::add)
        if(keys.isEmpty())throw NoSuchElementException("저장된 곡을 찾을 수 없습니다.")
        val selected=keys.take(100).toSet()
        val matches=evidence.filter {it.hash in selected}.groupBy {it.hash}
        var truncated=keys.size>selected.size
        val files=JSONArray(selected.map {hash->
            val refs=matches[hash].orEmpty()
            val owners=refs.mapNotNull {it.plan}.distinct()
            val reasons=refs.map {it.reason}.toMutableSet()
            if(owners.size>1)reasons.add("shared_plans")
            if(owners.size>50)truncated=true
            val complete=file(hash)
            val partial=File(directory,"$hash.part")
            val bytes=complete.length()+partial.length()
            val expected=refs.firstNotNullOfOrNull {it.size} ?: cached[asset]?.takeIf {it.getString("sha256")==hash}?.getLong("bytes")
            val state=when {
                complete.isFile && expected!=null && complete.length()==expected -> "complete"
                partial.isFile && partial.length()>0 -> "partial"
                else -> "missing"
            }
            JSONObject().put("stored_bytes",bytes).put("state",state).put("reasons",JSONArray(reasons.toList()))
                .put("owners",JSONArray(owners.take(50).map {id->
                    val plan=plans.getValue(id)
                    val mode=when {
                        plan.getBoolean("automatic")->"automatic"
                        plan.optJSONObject("manifest")==null && refs.none {it.plan==id&&it.reason=="partial_download"}->"unknown"
                        else->"manual"
                    }
                    JSONObject().put("plan_id",id).put("name",plan.getString("name")).put("mode",mode)
                }))
        })
        JSONObject().put("asset_id",asset).put("truncated",truncated).put("files",files)
    }
    fun planTracks(id:String):JSONArray = playlists.atomic {
        val plan=plans().firstOrNull {it.getString("id")==id} ?: error("저장 목록이 없습니다.")
        val edited=playlists.order(id)
        val pending=outbox().filter {it.getString("kind")=="preferences"}.associate {it.getString("asset_id") to it.getJSONObject("body")}
        val latest=mutableMapOf<String,JSONObject>()
        // Stay below older Android SQLite bind limits and avoid one query for every song.
        for(batch in ids(playbackOrder(plan,edited)).distinct().chunked(400)) db.rawQuery("SELECT asset_id,metadata FROM files WHERE asset_id IN (${batch.joinToString(",") {"?"}})",batch.toTypedArray()).use {c->
            while(c.moveToNext()) latest[c.getString(0)]=JSONObject(c.getString(1))
        }
        val (order,items)=selection(plan,edited,latest)
        val loaded=items.filterValues(::hasFile).mapValues {(asset,item)->JSONObject(item.toString()).apply {
            // Preferences are account state, not audio identity; retain confirmed newer edits.
            latest[asset]?.optJSONObject("preferences")?.let {preferences->
                if(preferences.optInt("version")>=(optJSONObject("preferences")?.optInt("version") ?: -1)) {
                    put("preferences",preferences)
                    optJSONObject("metadata")?.put("favorite",preferences.optBoolean("favorite"))?.put("rating",preferences.optDouble("rating",0.0))
                }
            }
            pending[asset]?.let {put("pending_preferences",it)}
        }}
        JSONArray(order.mapNotNull {loaded[it]})
    }
    fun controllerTracks(id:String):JSONArray {
        val tracks=planTracks(id)
        val rows=(0 until tracks.length()).map {tracks.getJSONObject(it)}
        val revision=OfflineMediaId.revision(rows)
        // Per-occurrence IDs protect a displayed selection if a refresh changes the list.
        return JSONArray(rows.mapIndexed {index,track->JSONObject(track.toString()).put("offline_media_id",OfflineMediaId(scope,id,revision,index,track.getString("id")).toString())})
    }
    fun outbox():List<JSONObject> {recoverHistory();return db.rawQuery("SELECT id,asset_id,kind,body,status,error FROM outbox ORDER BY rowid",null).use {cursor->buildList {
        while(cursor.moveToNext()) add(JSONObject().put("id",cursor.getString(0)).put("asset_id",cursor.getString(1)).put("kind",cursor.getString(2)).put("body",JSONObject(cursor.getString(3)))
            .put("status",cursor.getString(4)).put("error",if(cursor.isNull(5)) JSONObject.NULL else cursor.getString(5)))
    }}}
    fun editPreferences(assetId:String,changes:JSONObject) = synchronized(edits) {
        val track=cached(assetId) ?: error("저장된 곡이 없습니다.")
        val pending=outbox().firstOrNull {it.getString("asset_id")==assetId && it.getString("kind")=="preferences"}
        require(pending==null) {"이 곡의 이전 변경을 먼저 동기화하거나 충돌을 해결하세요."}
        require(changes.keys().asSequence().all {it in setOf("favorite","rating")} && changes.length()>0)
        if(changes.has("favorite")) require(changes.get("favorite") is Boolean)
        if(changes.has("rating")) {
            val rating=changes.get("rating")
            require(rating is Number && rating.toDouble().isFinite() && rating.toDouble() in 0.0..5.0 && rating.toDouble()*2%1==0.0)
        }
        val id=UUID.randomUUID().toString()
        val body=JSONObject(changes.toString()).put("operation_id",id).put("expected_version",track.getJSONObject("preferences").getInt("version"))
        enqueue(id,assetId,"preferences",body)
    }
    suspend fun resolve(id:String,choice:String) {
        require(choice in setOf("server","local","discard"))
        val old=outbox().firstOrNull {it.getString("id")==id} ?: return
        require(old.getString("status")=="conflict") {"전송 중인 변경입니다. 결과를 기다리세요."}
        if(choice=="discard") {outboxDone(id);return}
        require(old.getString("kind")=="preferences")
        val asset=old.getString("asset_id")
        val latest=api.request("/assets/$asset/preferences")
        synchronized(edits) {
            db.beginTransaction()
            try {
                cached(asset)?.let {track->track.put("preferences",latest);track.getJSONObject("metadata").put("favorite",latest.optBoolean("favorite")).put("rating",latest.optDouble("rating",0.0));remember(track)}
                outboxDone(id)
                if(choice=="local") {val changes=old.getJSONObject("body");changes.remove("expected_version");changes.remove("operation_id");editPreferences(asset,changes)}
                db.setTransactionSuccessful()
            } finally {db.endTransaction()}
        }
    }
    fun checkpointHistory(id:String,assetId:String,body:JSONObject) {
        val values=ContentValues().apply {put("id",id);put("asset_id",assetId);put("kind","history");put("body",body.toString());put("status","recording");put("owner_epoch",processEpoch)}
        db.insertWithOnConflict("outbox",null,values,SQLiteDatabase.CONFLICT_IGNORE)
        db.update("outbox",values,"id=? AND status='recording' AND owner_epoch=?",arrayOf(id,processEpoch))
    }
    fun finishHistory(id:String) {db.update("outbox",ContentValues().apply {put("status","pending")},"id=? AND status='recording'",arrayOf(id))}
    fun recoverHistory() {db.update("outbox",ContentValues().apply {put("status","pending")},"status='recording' AND (owner_epoch IS NULL OR owner_epoch!=?)",arrayOf(processEpoch))}
    fun savePlayback(value:SavedPlayback,listen:JSONObject?=null) {
        db.beginTransaction()
        try {
            require(hasPlan(value.planId)) {"보관이 해제된 목록입니다."}
            // Queue data is written once; periodic position saves only update this small row.
            db.delete("playback_items",null,null);db.delete("playback",null,null)
            db.insertOrThrow("playback",null,ContentValues().apply {
                put("slot",1);put("queue_id",value.id);put("plan_id",value.planId);put("shuffle_order",value.orderJson())
                put("item_index",value.index);put("position_ms",value.boundedPosition());put("repeat_mode",value.repeat);put("shuffled",if(value.shuffled) 1 else 0)
            })
            db.compileStatement("INSERT INTO playback_items(queue_id,item_index,hash,size,track) VALUES(?,?,?,?,?)").use {statement->
                value.tracks.forEachIndexed {index,track->
                    statement.bindString(1,value.id);statement.bindLong(2,index.toLong());statement.bindString(3,track.getString("sha256"))
                    statement.bindLong(4,track.getLong("bytes"));statement.bindString(5,track.toString());statement.executeInsert()
                }
            }
            if(listen!=null) history.checkpoint(value.id,value.index,value.tracks[value.index].getString("sha256"),listen)
            db.setTransactionSuccessful()
        } finally {db.endTransaction()}
    }
    /** One account-local recovery snapshot, with a real browsable/resumable parent.
     * Only this deterministic device-owned plan is replaced; user plans are untouched.
     */
    internal fun continuationPlan(rows:List<JSONObject>):String {
        require(rows.isNotEmpty()&&rows.size<=5000&&rows.all(::hasFile))
        val id=UUID.nameUUIDFromBytes(("music-core-continuity\n"+scope).toByteArray(Charsets.UTF_8)).toString()
        val order=JSONArray(rows.map {it.getString("id")})
        val source=JSONObject().put("asset_ids",order)
        val manifest=JSONObject().put("items",JSONArray(rows.distinctBy {it.getString("id")})).put("order",order)
            .put("unavailable",JSONArray()).put("pending_remote",JSONArray())
        db.insertWithOnConflict("plans",null,ContentValues().apply {
            put("id",id);put("name","연결 장애 이어 듣기");put("source",source.toString());put("manifest",manifest.toString())
            put("status","ready");put("automatic",0);putNull("pending_manifest");putNull("error")
        },SQLiteDatabase.CONFLICT_REPLACE)
        libraryChanges.tryEmit(scope)
        return id
    }
    fun position(id:String,index:Int,positionMs:Long,repeat:Int,shuffled:Boolean) {
        require(index>=0 && positionMs>=0 && repeat in 0..2)
        db.update("playback",ContentValues().apply {put("item_index",index);put("position_ms",positionMs);put("repeat_mode",repeat);put("shuffled",if(shuffled) 1 else 0)},"queue_id=?",arrayOf(id))
    }
    fun savedPlayback():SavedPlayback?=db.rawQuery("SELECT queue_id,plan_id,shuffle_order,item_index,position_ms,repeat_mode,shuffled FROM playback WHERE slot=1",null).use {c->
        if(!c.moveToFirst()) null else {
            val tracks=db.rawQuery("SELECT track FROM playback_items WHERE queue_id=? ORDER BY item_index",arrayOf(c.getString(0))).use {t->buildList {while(t.moveToNext())add(JSONObject(t.getString(0)))}}
            val order=JSONArray(c.getString(2))
            SavedPlayback(c.getString(0),c.getString(1),tracks,(0 until order.length()).map {order.getInt(it)},c.getInt(3),c.getLong(4),c.getInt(5),c.getInt(6)!=0)
        }
    }
    fun missingPlaybackFiles(value:SavedPlayback):Boolean=value.tracks.any {val f=file(it.getString("sha256"));!f.isFile || f.length()!=it.getLong("bytes")}
    fun resumeSummary():JSONObject?=db.rawQuery("SELECT i.track,p.item_index,p.position_ms,(SELECT COUNT(*) FROM playback_items WHERE queue_id=p.queue_id),p.queue_id FROM playback p JOIN playback_items i ON i.queue_id=p.queue_id AND i.item_index=p.item_index WHERE p.slot=1",null).use {c->
        if(!c.moveToFirst()) null else {
            val track=JSONObject(c.getString(0));val file=file(track.getString("sha256"))
            JSONObject().put("track",track).put("count",c.getInt(3)).put("index",c.getInt(1)).put("position",c.getLong(2)/1000.0)
                .put("queue_id",c.getString(4))
                .put("available",file.isFile && file.length()==track.getLong("bytes"))
        }
    }
    fun clearPlayback() {
        db.beginTransaction()
        try {db.delete("playback_items",null,null);db.delete("playback",null,null);db.setTransactionSuccessful()} finally {db.endTransaction()}
    }
    fun enqueue(id:String,assetId:String,kind:String,body:JSONObject) {
        db.insertWithOnConflict("outbox",null,ContentValues().apply {put("id",id);put("asset_id",assetId);put("kind",kind);put("body",body.toString());put("status","pending")},SQLiteDatabase.CONFLICT_IGNORE)
    }
    fun outboxDone(id:String) {db.delete("outbox","id=?",arrayOf(id))}
    fun pendingOutbox(progressSupported:Boolean=true):List<JSONObject> {
        recoverHistory()
        return db.rawQuery("SELECT id,asset_id,kind,body FROM outbox WHERE status='pending' ${if(progressSupported) "" else "AND kind!='history-progress'"} ORDER BY rowid LIMIT 100",null).use {c->buildList {
            while(c.moveToNext()) add(JSONObject().put("id",c.getString(0)).put("asset_id",c.getString(1)).put("kind",c.getString(2)).put("body",JSONObject(c.getString(3))))
        }}
    }
    fun hasPendingOutbox(progressSupported:Boolean=true)=db.rawQuery("SELECT 1 FROM outbox WHERE status='pending' ${if(progressSupported) "" else "AND kind!='history-progress'"} LIMIT 1",null).use {it.moveToFirst()}
    fun outboxAcknowledge(id:String,body:JSONObject) {db.delete("outbox","id=? AND body=?",arrayOf(id,body.toString()))}
    fun outboxFailure(id:String,body:JSONObject,error:String) {db.update("outbox",ContentValues().apply {put("status","conflict");put("error",error)},"id=? AND body=?",arrayOf(id,body.toString()))}
    fun outboxError(id:String,error:String) {db.update("outbox",ContentValues().apply {put("status","conflict");put("error",error)},"id=?",arrayOf(id))}
    fun pendingValues(assetId:String):JSONObject? = outbox().firstOrNull {it.getString("asset_id")==assetId && it.getString("kind")=="preferences"}?.getJSONObject("body")
    override fun close() = helper.close()
}
