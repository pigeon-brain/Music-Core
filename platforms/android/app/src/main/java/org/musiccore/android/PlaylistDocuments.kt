package org.musiccore.android

import android.app.Activity
import android.content.Intent
import android.provider.OpenableColumns
import android.util.Base64
import kotlinx.coroutines.*
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.util.concurrent.atomic.AtomicInteger

/** OS document transport only. Core parses paths; the common Controller resolves choices. */
internal class PlaylistDocuments(private val activity:Activity, private val scope:CoroutineScope,
    private val identity:()->String, private val launch:(Intent,Int)->Unit) {
    companion object {
        const val MAX_BYTES=2*1024*1024
        fun validateDisplaySettings(text:String) {
            require(text.toByteArray(Charsets.UTF_8).size<=16384){"화면 설정 파일은 16KiB까지 저장할 수 있습니다."}
            val value=JSONObject(text);val p=value.getJSONObject("preferences")
            val version=value.get("version")
            require(value.getString("format")=="music-core-display-settings"&&version in setOf(1,2,3))
            require(value.get("created") is String&&value.keys().asSequence().toSet()==setOf("format","version","created","preferences"))
            val fields=mutableSetOf("pageSize","collapsed","albumView")
            if(version in setOf(2,3))fields.add("playback")
            if(version==3)fields.add("coverSize")
            require(p.keys().asSequence().toSet()==fields)
            require(p.get("pageSize") in setOf(20,50,100)&&p.get("collapsed") is Boolean&&p.get("albumView") in if(version==3)setOf("grid","stack","list") else setOf("grid","compact","list"))
            if(version==3)require(p.get("coverSize") is Int&&p.getInt("coverSize") in 120..300)
            if(version in setOf(2,3)){
                val playback=p.getJSONObject("playback")
                val keys=playback.keys().asSequence().toSet()
                val base=setOf("restartPrevious","mixCount","keepScreenAwake")
                require(keys==base||keys==base+"restartPreviousSeconds")
                require(playback.get("restartPrevious") is Boolean&&playback.get("keepScreenAwake") is Boolean&&playback.get("mixCount") in setOf(20,30,50,100,200))
                if(playback.has("restartPreviousSeconds"))require(playback.get("restartPreviousSeconds") is Int&&playback.getInt("restartPreviousSeconds") in 1..30)
            }
        }
        private val requestCodes=AtomicInteger(4200)
        fun readBounded(input:InputStream, active:()->Unit = {}, limit:Int = MAX_BYTES):ByteArray {
            require(limit in setOf(16384,MAX_BYTES,16*1024*1024))
            val output=ByteArrayOutputStream();val buffer=ByteArray(8192)
            while(true) {
                active();val count=input.read(buffer,0,minOf(buffer.size,limit+1-output.size()))
                if(count<0)break
                if(count==0)continue
                require(output.size()+count<=limit){"문서 크기 한도를 초과했습니다."}
                output.write(buffer,0,count)
            }
            active();return output.toByteArray()
        }
    }
    private data class Pending(val id:String,val code:Int,val identity:String,val bytes:ByteArray?,val reply:(JSONObject)->Unit,val fail:(String)->Unit,val maxBytes:Int=MAX_BYTES) {
        var job:Job?=null
        @Volatile var valid=true
    }
    private var pending:Pending?=null
    fun start(id:String,body:JSONObject?,reply:(JSONObject)->Unit,fail:(String)->Unit,maxBytes:Int=MAX_BYTES) {
        require(maxBytes in setOf(16384,MAX_BYTES,16*1024*1024))
        require(pending==null){"파일 선택·저장이 진행 중입니다."}
        require(id.isNotBlank()&&id.length<=128)
        val bytes=body?.getString("text")?.toByteArray(Charsets.UTF_8)
        val settings=body?.optString("format")=="display-settings"
        if(bytes!=null){
            if(settings)validateDisplaySettings(body.getString("text"))
            else require(bytes.size<=MAX_BYTES&&body.getString("text").startsWith("#EXTM3U")){"M3U8 파일은 2MiB까지 저장할 수 있습니다."}
        }
        val intent=Intent(if(bytes==null)Intent.ACTION_OPEN_DOCUMENT else Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
        intent.type=if(bytes==null)"*/*" else if(settings)"application/json" else "audio/x-mpegurl"
        if(bytes!=null){
            val name=body!!.getString("filename")
            require(name.length<=200&&name.endsWith(if(settings)".json" else ".m3u8",true)&&name.none {it<' '||it=='\u007f'||it in "/\\"}){"파일 이름을 확인하세요."}
            intent.putExtra(Intent.EXTRA_TITLE,name)
        }
        // Distinct request codes prevent a late cancelled picker from satisfying a new request.
        val code=requestCodes.incrementAndGet();check(code<60000)
        val value=Pending(id,code,identity(),bytes,reply,fail,maxBytes);pending=value
        try {launch(intent,value.code)}catch(e:Exception){pending=null;throw e}
    }
    fun cancel(id:String?=null) {
        val old=pending?:return
        if(id!=null&&old.id!=id)return
        old.valid=false;old.job?.cancel();pending=null
        runCatching {old.reply(JSONObject().put("cancelled",true))}
    }
    fun result(requestCode:Int,resultCode:Int,data:Intent?):Boolean {
        val value=pending?.takeIf {it.code==requestCode}?:return false
        if(resultCode!=Activity.RESULT_OK){cancel(value.id);return true}
        val uri=data?.data
        if(uri?.scheme!="content"){pending=null;value.fail("선택한 문서에 접근할 수 없습니다.");return true}
        if(value.identity!=identity()){cancel(value.id);return true}
        value.job=scope.launch {
            try {
                val result=withContext(Dispatchers.IO){
                    fun active(){ensureActive();check(value.valid&&value.identity==identity()){"Core 계정이나 화면이 변경됐습니다."}}
                    active()
                    if(value.bytes==null){
                        val name=activity.contentResolver.query(uri,arrayOf(OpenableColumns.DISPLAY_NAME),null,null,null)?.use {cursor->
                            if(cursor.moveToFirst())cursor.getString(0) else null
                        } ?: "playlist.m3u"
                        active()
                        val bytes=activity.contentResolver.openInputStream(uri)?.use {readBounded(it,::active,value.maxBytes)}?:error("파일을 읽을 수 없습니다.")
                        JSONObject().put("name",name.take(200)).put("content_base64",Base64.encodeToString(bytes,Base64.NO_WRAP))
                    } else {
                        active()
                        activity.contentResolver.openOutputStream(uri,"wt")?.use {output->
                            for(start in value.bytes.indices step 8192){active();output.write(value.bytes,start,minOf(8192,value.bytes.size-start))}
                            output.flush()
                        }?:error("파일을 저장할 수 없습니다.")
                        active();JSONObject().put("saved",true)
                    }
                }
                if(pending===value&&value.valid&&value.identity==identity())value.reply(result)
            }catch(cancelled:CancellationException){throw cancelled}
            catch(_:Exception){if(pending===value&&value.valid){val limit=if(value.maxBytes<1024*1024)"${value.maxBytes/1024}KiB" else "${value.maxBytes/1024/1024}MiB";value.fail("문서를 읽거나 저장하지 못했습니다. 파일 크기($limit)와 저장 위치를 확인하세요.")}}
            finally{if(pending===value)pending=null}
        }
        return true
    }
}
