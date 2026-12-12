package org.musiccore.android

import android.content.ContentValues
import android.database.sqlite.SQLiteDatabase
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

/** Durable documents and immutable requests. Selection/editing UI stays in the common Controller. */
class OfflinePlaylists(private val store:OfflineStore,private val db:SQLiteDatabase) {
    companion object {
        private val gate=Any()
        fun create(db:SQLiteDatabase) {
            db.execSQL("CREATE TABLE playlist_drafts(plan_id TEXT PRIMARY KEY,playlist_id TEXT NOT NULL UNIQUE,base TEXT NOT NULL,draft TEXT NOT NULL,version INTEGER NOT NULL,dirty INTEGER NOT NULL,operation TEXT,status TEXT NOT NULL,error TEXT,local_order TEXT)")
        }
        fun upgradeSnapshotOrder(db:SQLiteDatabase) {
            db.execSQL("ALTER TABLE playlist_drafts ADD COLUMN local_order TEXT")
            // Preserve unacknowledged edits and newly created lists. Clean server documents
            // use the last completed manifest until their next complete download.
            db.rawQuery("SELECT plan_id,draft FROM playlist_drafts WHERE dirty=1 OR operation IS NOT NULL OR plan_id IN (SELECT id FROM plans WHERE manifest IS NULL)",null).use {c->
                while(c.moveToNext()) {
                    val draft=JSONObject(c.getString(1))
                    if(draft.optString("kind","STATIC")=="STATIC") db.execSQL("UPDATE playlist_drafts SET local_order=? WHERE plan_id=?",arrayOf(draft.getJSONArray("entries").toString(),c.getString(0)))
                }
            }
        }
    }
    internal fun <T> atomic(work:()->T):T=synchronized(gate) {
        db.beginTransaction()
        try {val result=work();db.setTransactionSuccessful();result} finally {db.endTransaction()}
    }
    private fun row(plan:String):JSONObject?=db.rawQuery("SELECT playlist_id,base,draft,version,dirty,operation,status,error FROM playlist_drafts WHERE plan_id=?",arrayOf(plan)).use {c->
        if(!c.moveToFirst()) null else JSONObject().put("plan_id",plan).put("id",c.getString(0)).put("base",JSONObject(c.getString(1)))
            .put("draft",JSONObject(c.getString(2))).put("version",c.getInt(3)).put("dirty",c.getInt(4)!=0)
            .put("operation",if(c.isNull(5)) JSONObject.NULL else JSONObject(c.getString(5))).put("status",c.getString(6))
            .put("error",if(c.isNull(7)) JSONObject.NULL else c.getString(7))
    }
    private fun kind(source:JSONObject)=source.optString("kind","STATIC")
    private fun document(source:JSONObject):JSONObject {
        val result=JSONObject().put("name",source.getString("name"))
        if(kind(source)=="SMART") {
            result.put("kind","SMART").put("entries",JSONArray()).put("rule",JSONObject(source.getJSONObject("rule").toString()))
                .put("sort_by",source.getString("sort_by")).put("limit",source.getInt("limit"))
        } else result.put("entries",JSONArray(source.getJSONArray("entries").toString()))
        return result
    }
    // JSON object key order is not document identity; array order remains significant.
    private fun canonical(value:Any?):String=when(value) {
        is JSONObject->value.keys().asSequence().toList().sorted().joinToString(",","{","}") {JSONObject.quote(it)+":"+canonical(value.get(it))}
        is JSONArray->(0 until value.length()).joinToString(",","[","]") {canonical(value.get(it))}
        is String->JSONObject.quote(value)
        null,JSONObject.NULL->"null"
        else->value.toString()
    }
    private fun same(a:JSONObject,b:JSONObject)=canonical(document(a))==canonical(document(b))
    private fun rename(plan:String,name:String) {db.execSQL("UPDATE plans SET name=? WHERE id=?",arrayOf(name,plan));OfflineStore.libraryChanges.tryEmit(store.scope)}
    fun observe(plan:String,source:JSONObject?)=atomic {
        if(source==null || !store.hasPlan(plan)) return@atomic
        val old=row(plan)
        if(kind(source) !in setOf("STATIC","SMART") || (kind(source)=="SMART" && !source.has("rule"))) {
            // Old manifests have no smart definition: refresh once before editing.
            if(old!=null && !old.getBoolean("dirty") && old.isNull("operation")) db.delete("playlist_drafts","plan_id=?",arrayOf(plan))
            return@atomic
        }
        if(kind(source)=="STATIC" && !source.has("entries")) return@atomic
        if(old!=null && (old.getBoolean("dirty") || !old.isNull("operation") || old.getJSONObject("base").getInt("version")>=source.getInt("version"))) return@atomic
        val values=ContentValues().apply {put("plan_id",plan);put("playlist_id",source.getString("id"));put("base",source.toString());put("draft",document(source).toString())
            if(kind(source)=="STATIC") put("local_order",order(plan)?.toString())
            put("version",(old?.optInt("version") ?: 0)+1);put("dirty",0);putNull("operation");put("status","clean");putNull("error")}
        db.insertWithOnConflict("playlist_drafts",null,values,SQLiteDatabase.CONFLICT_REPLACE)
        rename(plan,source.getString("name"))
    }
    fun open(plan:String):JSONObject=atomic {
        UUID.fromString(plan)
        if(row(plan)==null) {
            val p=store.plans().firstOrNull {it.getString("id")==plan} ?: error("보관 목록이 없습니다.")
            observe(plan,(p.optJSONObject("manifest") ?: p.optJSONObject("pending_manifest"))?.optJSONObject("source"))
        }
        val value=row(plan) ?: error("편집할 목록 정의가 없습니다. 연결 후 목록을 한 번 갱신하세요.")
        val byId=mutableMapOf<String,JSONObject>()
        val planData=store.plans().firstOrNull {it.getString("id")==plan}
        val manifest=planData?.optJSONObject("manifest") ?: planData?.optJSONObject("pending_manifest")
        for(key in listOf("items","unavailable_items")) {
            val rows=manifest?.optJSONArray(key) ?: continue
            for(i in 0 until rows.length()) {val t=rows.getJSONObject(i);byId[t.getString("id")]=t.apply {put("downloaded",has("sha256") && store.hasFile(this))}}
        }
        val local=metadata(value.getJSONObject("draft").getJSONArray("entries"))
        for(i in 0 until local.length()) {val t=local.getJSONObject(i);byId.putIfAbsent(t.getString("id"),t)}
        value.put("items",JSONArray(byId.values.toList())).apply {remove("operation")}
    }
    private fun metadata(ids:JSONArray):JSONArray {
        val result=JSONArray()
        for(batch in (0 until ids.length()).map {ids.getString(it)}.distinct().chunked(400)) {
            db.rawQuery("SELECT metadata,hash,size FROM files WHERE asset_id IN (${batch.joinToString(","){"?"}})",batch.toTypedArray()).use {c->while(c.moveToNext()) {
                val file=store.file(c.getString(1));result.put(JSONObject(c.getString(0)).put("downloaded",file.isFile && file.length()==c.getLong(2)))
            }}
        }
        return result
    }
    fun catalog(query:String,offset:Int):JSONArray {
        require(query.length<=200 && offset>=0)
        val pattern="%"+query.replace("\\","\\\\").replace("%","\\%").replace("_","\\_")+"%"
        return db.rawQuery("SELECT metadata,hash,size FROM files WHERE metadata LIKE ? ESCAPE '\\' ORDER BY asset_id LIMIT 100 OFFSET ?",arrayOf(pattern,offset.toString())).use {c->
            JSONArray().apply {while(c.moveToNext()) {val f=store.file(c.getString(1));put(JSONObject(c.getString(0)).put("downloaded",f.isFile && f.length()==c.getLong(2)))}}
        }
    }
    fun save(plan:String,version:Int,draft:JSONObject):JSONObject=atomic {
        val old=row(plan) ?: error("보관 목록이 없습니다.")
        require(old.getInt("version")==version) {"기기의 목록이 갱신됐습니다. 편집 화면을 다시 여세요."}
        val name=draft.getString("name").trim();require(name.isNotEmpty() && name.length<=200)
        require(kind(draft)==kind(old.getJSONObject("draft"))) {"목록 종류를 바꿀 수 없습니다. 새 목록으로 복사하세요."}
        // Opaque rule storage only; shared Controller and Core own rule semantics.
        if(kind(draft)=="SMART") {
            require(draft.getJSONObject("rule").toString().length<=524288)
            require(draft.getInt("limit") in 1..5000 && draft.getString("sort_by").length<=64)
        }
        val ids=draft.getJSONArray("entries");require(ids.length()<=5000)
        if(kind(draft)=="SMART") require(ids.length()==0) {"스마트 목록에는 고정 곡 순서를 저장할 수 없습니다."}
        for(i in 0 until ids.length()) UUID.fromString(ids.getString(i))
        val prior=old.getJSONObject("draft").getJSONArray("entries")
        val known=(0 until prior.length()).map {prior.getString(it)}.toSet()+knownIds()+metadata(ids).let {items->(0 until items.length()).map {items.getJSONObject(it).getString("id")}}
        require((0 until ids.length()).all {ids.getString(it) in known}) {"추가할 곡을 기기에 먼저 보관하세요."}
        val copy=document(draft).put("name",name)
        if(same(copy,old.getJSONObject("draft"))) return@atomic open(plan)
        db.update("playlist_drafts",ContentValues().apply {put("draft",copy.toString());put("dirty",1);put("version",version+1)
            if(kind(copy)=="STATIC") put("local_order",ids.toString())
            if(old.getString("status")!="conflict") put("status","pending")},"plan_id=?",arrayOf(plan))
        rename(plan,name);open(plan)
    }
    fun newPlaylist(draft:JSONObject):JSONObject=atomic {
        val id=UUID.randomUUID().toString()
        val plan=store.savePlan(JSONObject().put("name",draft.getString("name")).put("source",JSONObject().put("playlist_id",id)).put("automatic",true))
        require(kind(draft) in setOf("STATIC","SMART"))
        val base=(if(kind(draft)=="SMART") document(draft) else JSONObject().put("name",draft.getString("name")).put("entries",JSONArray()))
            .put("id",id).put("kind",kind(draft)).put("version",0)
        observe(plan,base)
        save(plan,1,draft)
        // An empty new list is also a real creation request.
        db.execSQL("UPDATE playlist_drafts SET dirty=1,status='pending' WHERE plan_id=?",arrayOf(plan))
        if(kind(draft)=="STATIC") db.execSQL("UPDATE playlist_drafts SET local_order=? WHERE plan_id=?",arrayOf(draft.getJSONArray("entries").toString(),plan))
        open(plan)
    }
    fun pending(plan:String)=row(plan)?.let {it.getBoolean("dirty") || !it.isNull("operation")} ?: false
    fun order(plan:String):JSONArray?=db.rawQuery("SELECT local_order FROM playlist_drafts WHERE plan_id=?",arrayOf(plan)).use {c->if(c.moveToFirst() && !c.isNull(0)) JSONArray(c.getString(0)) else null}
    internal fun canComplete(plan:String,source:JSONObject?):Boolean {
        val row=row(plan) ?: return true
        return !pending(plan) && (source==null || row.getJSONObject("base").getInt("version")<=source.getInt("version"))
    }
    internal fun completed(plan:String,source:JSONObject?) {
        observe(plan,source)
        db.execSQL("UPDATE playlist_drafts SET local_order=NULL WHERE plan_id=? AND dirty=0 AND operation IS NULL",arrayOf(plan))
    }
    fun remove(plan:String) {require(!pending(plan)) {"미전송 목록 변경을 동기화하거나 충돌을 해결한 뒤 보관을 해제하세요."};db.delete("playlist_drafts","plan_id=?",arrayOf(plan))}
    fun summaries(visit:(String,JSONArray)->Unit={_,_->}):JSONArray =
        db.rawQuery("SELECT plan_id,version,status,error,draft FROM playlist_drafts ORDER BY rowid",null).use {c->
            JSONArray().apply {
                while(c.moveToNext()) {
                    val plan=c.getString(0)
                    val draft=JSONObject(c.getString(4))
                    visit(plan,draft.getJSONArray("entries"))
                    put(JSONObject().put("plan_id",plan).put("version",c.getInt(1)).put("status",c.getString(2))
                        .put("kind",kind(draft)).put("error",if(c.isNull(3)) JSONObject.NULL else c.getString(3)))
                }
            }
        }
    private fun knownIds():Set<String> = db.rawQuery("SELECT draft FROM playlist_drafts",null).use {c->buildSet {while(c.moveToNext()) {val entries=JSONObject(c.getString(0)).getJSONArray("entries");for(i in 0 until entries.length())add(entries.getString(i))}}}
    fun pinnedHashes():Set<String> = buildSet {
        for(batch in knownIds().toList().chunked(400)) db.rawQuery("SELECT hash FROM files WHERE asset_id IN (${batch.joinToString(","){"?"}})",batch.toTypedArray()).use {c->while(c.moveToNext())add(c.getString(0))}
    }
    internal fun begin(plan:String):JSONObject?=atomic {
        val old=row(plan) ?: return@atomic null
        if(old.getString("status")=="conflict" || !old.getBoolean("dirty")) return@atomic null
        old.optJSONObject("operation")?.let {return@atomic it}
        val op=document(old.getJSONObject("draft")).put("user_id",store.user).put("expected_version",old.getJSONObject("base").getInt("version")).put("operation_id",UUID.randomUUID().toString())
        db.execSQL("UPDATE playlist_drafts SET operation=? WHERE plan_id=?",arrayOf(op.toString(),plan));op
    }
    internal fun acknowledge(plan:String,id:String,result:JSONObject)=atomic {
        val old=row(plan) ?: return@atomic
        val op=old.optJSONObject("operation") ?: return@atomic
        require(op.getString("operation_id")==id && result.getString("id")==old.getString("id"))
        val unchanged=same(op,old.getJSONObject("draft"))
        db.update("playlist_drafts",ContentValues().apply {put("base",result.toString());putNull("operation");putNull("error")
            put("dirty",if(unchanged) 0 else 1);put("status",if(unchanged) "clean" else "pending");if(unchanged)put("draft",document(result).toString())},"plan_id=?",arrayOf(plan))
        db.execSQL("UPDATE plans SET status='pending',error=NULL,next_retry_at=0 WHERE id=?",arrayOf(plan))
        OfflineStore.libraryChanges.tryEmit(store.scope)
    }
    suspend fun sync(request:suspend(String,String,JSONObject?)->JSONObject={p,m,b->store.api.request(p,m,b,store.origin)}):Boolean {
        val plans=db.rawQuery("SELECT plan_id FROM playlist_drafts WHERE dirty=1 AND status!='conflict' LIMIT 20",null).use {c->buildList {while(c.moveToNext())add(c.getString(0))}}
        for(plan in plans) {
            require(store.api.userId==store.user && store.api.base==store.origin) {"Core 계정이 바뀌었습니다."}
            val op=begin(plan) ?: continue
            val id=row(plan)?.getString("id") ?: continue
            try {
                val result=request("/offline/playlists/$id/commit","POST",op)
                require(store.api.userId==store.user && store.api.base==store.origin)
                acknowledge(plan,op.getString("operation_id"),result)
            }
            catch(failure:CoreApi.Failure) {
                if(failure.status !in listOf(404,409,422)) throw failure
                atomic {db.execSQL("UPDATE playlist_drafts SET status='conflict',error=?,version=version+1 WHERE plan_id=? AND operation=?",arrayOf(failure.message?.take(300),plan,op.toString()))}
            }
        }
        return db.rawQuery("SELECT 1 FROM playlist_drafts WHERE dirty=1 AND status!='conflict' LIMIT 1",null).use {it.moveToFirst()}
    }
    suspend fun compare(plan:String,request:suspend(String)->JSONObject={store.api.request(it,expectedOrigin=store.origin)}):JSONObject {
        val current=open(plan)
        val latest=try {request("/playlists/"+current.getString("id"))} catch(f:CoreApi.Failure) {if(f.status==404) null else throw f}
        require(store.api.userId==store.user && store.api.base==store.origin)
        return current.put("server",latest ?: JSONObject.NULL)
    }
    suspend fun resolve(plan:String,version:Int,choice:String,serverVersion:Int,request:suspend(String)->JSONObject={store.api.request(it,expectedOrigin=store.origin)}):JSONObject {
        require(choice in setOf("server","local"))
        val fresh=compare(plan,request);val latest=fresh.optJSONObject("server")
        require(latest!=null && latest.getString("kind")==kind(fresh.getJSONObject("draft"))) {"Core 목록이 삭제되거나 종류가 바뀌었습니다. 편집본을 새 목록으로 복사하세요."}
        require(latest.getInt("version")==serverVersion) {"Core 목록이 다시 바뀌었습니다. 내용을 다시 비교하세요."}
        return atomic {
            val old=row(plan) ?: error("보관 목록이 없습니다.")
            require(old.getString("status")=="conflict" && old.getInt("version")==version) {"편집본 상태가 바뀌었습니다. 다시 여세요."}
            db.update("playlist_drafts",ContentValues().apply {put("base",latest.toString());putNull("operation");putNull("error");put("version",version+1)
                put("dirty",if(choice=="local") 1 else 0);put("status",if(choice=="local") "pending" else "clean");if(choice=="server") {put("draft",document(latest).toString());put("local_order",if(kind(latest)=="STATIC") latest.getJSONArray("entries").toString() else null)}},"plan_id=?",arrayOf(plan))
            rename(plan,row(plan)!!.getJSONObject("draft").getString("name"));store.mark(plan,"pending");open(plan)
        }
    }
    fun discardConflict(plan:String,version:Int)=atomic {
        val old=row(plan) ?: error("보관 목록이 없습니다.")
        require(old.getString("status")=="conflict" && old.getInt("version")==version)
        db.execSQL("UPDATE playlist_drafts SET draft=base,dirty=0,operation=NULL,local_order=NULL,status='clean',error=NULL,version=version+1 WHERE plan_id=?",arrayOf(plan))
        if(kind(old.getJSONObject("base"))=="STATIC") db.execSQL("UPDATE playlist_drafts SET local_order=? WHERE plan_id=?",arrayOf(old.getJSONObject("base").getJSONArray("entries").toString(),plan))
        rename(plan,old.getJSONObject("base").getString("name"));open(plan)
    }
}
