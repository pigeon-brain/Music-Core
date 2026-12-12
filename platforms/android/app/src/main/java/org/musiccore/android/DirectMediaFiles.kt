package org.musiccore.android

import android.content.Context
import android.os.SystemClock
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest

/** Original media storage. The common player owns plans and retention policy. */
internal class DirectMediaFiles(private val context:Context,private val profiles:ConnectionProfiles) {
    companion object {
        private val writes=Any()
        private val partialName=Regex("^[a-f0-9]{64}\\.partial$")
    }
    private fun hash(value:String)=MessageDigest.getInstance("SHA-256").digest(value.toByteArray()).joinToString(""){"%02x".format(it)}
    private val scope=profiles.current()
    private val root=File(context.filesDir,"direct-media/${hash(scope)}")
    fun file(id:String)=File(root,"${hash(id)}.audio")
    fun available(id:String,bytes:Long,expectedScope:String):Boolean {
        require(expectedScope.isNotEmpty()&&scope==expectedScope&&scope==profiles.current()) {"소스 연결이 변경됐습니다."}
        require(id.isNotBlank()&&id.length<=4096&&bytes>0)
        val info=try {
            java.nio.file.Files.readAttributes(file(id).toPath(),java.nio.file.attribute.BasicFileAttributes::class.java,
                java.nio.file.LinkOption.NOFOLLOW_LINKS)
        } catch(_:java.nio.file.NoSuchFileException) {return false}
        return info.isRegularFile && info.size()==bytes
    }
    private fun removeInterruptedWrites(entries:Array<out File>) {
        for(file in entries)if(partialName.matches(file.name)&&file.isFile) {
            check(file.delete()||!file.exists()) {"중단된 저장 파일을 정리하지 못했습니다."}
        }
    }
    private fun queuedIds():Set<String> = DirectJournal(context).use {journal->
        val queue=journal.queue(scope)?.optJSONArray("queue") ?: return@use emptySet()
        (0 until queue.length()).mapNotNull {
            val entry=queue.getJSONObject(it)
            val media=entry.optJSONObject("track")?.optJSONObject("metadata")?.optJSONObject("direct_media")
            if(media==null)entry.getString("asset_id") else media.optString("key").takeUnless {media.isNull("key")||it.isEmpty()}
        }.toSet()
    }
    fun trim(retained:JSONArray,expectedScope:String="") = synchronized(writes) {
        require((expectedScope.isEmpty()||scope==expectedScope)&&scope==profiles.current()) {"소스 연결이 변경됐습니다."}
        val keep=((0 until retained.length()).map {retained.getString(it)}+queuedIds()).map {file(it).name}.toSet()
        val entries=root.listFiles().orEmpty()
        removeInterruptedWrites(entries)
        entries.filter {Regex("^[a-f0-9]{64}\\.audio$").matches(it.name) && it.name !in keep}.forEach {it.delete()}
    }
    fun prune(ids:JSONArray,expectedScope:String):JSONArray = synchronized(writes) {
        require(expectedScope.isNotEmpty()&&scope==expectedScope&&scope==profiles.current()) {"소스 연결이 변경됐습니다."}
        val requested=(0 until ids.length()).map {ids.getString(it)}
        require(requested.all {it.isNotBlank()&&it.length<=4096})
        removeInterruptedWrites(root.listFiles().orEmpty())
        val queued=queuedIds()
        val removed=JSONArray()
        for(id in requested)if(id !in queued) {
            val target=file(id)
            check(target.delete()||!target.exists()) {"저장 파일을 정리하지 못했습니다."}
            removed.put(id)
        }
        removed
    }
    fun download(id:String,maxBytes:Long,spec:JSONObject?=null,unmetered:Boolean=false,expectedScope:String="",
                 cacheKey:String=id,expectedBytes:Long?=null):JSONObject = synchronized(writes) {
        require(expectedScope.isEmpty()||scope==expectedScope) {"소스 연결이 변경됐습니다."}
        require(scope==profiles.current()) {"소스 연결이 변경됐습니다."}
        val kind=profiles.item(scope).optString("kind")
        require(kind=="subsonic"||kind in SourceTransport.kinds)
        require(id.isNotBlank() && id.length<=4096 && maxBytes in 1..32L*1024*1024*1024)
        require(cacheKey==id||Regex("^direct-original:[a-f0-9]{64}$").matches(cacheKey)) {"저장 원본 버전을 확인하세요."}
        require(expectedBytes==null||expectedBytes>0) {"저장 원본 크기를 확인하세요."}
        var networkCheckedAt=0L
        fun checkNetwork() {
            if(unmetered) {
                require(playbackNetwork(context)=="unmetered") {"비종량제 연결을 기다립니다."}
                networkCheckedAt=SystemClock.elapsedRealtime()
            }
        }
        checkNetwork()
        val target=file(cacheKey)
        if(target.isFile&&target.length()>0&&(expectedBytes==null||target.length()==expectedBytes))
            return@synchronized JSONObject().put("bytes",target.length())
        check(root.exists() || root.mkdirs())
        val entries=root.listFiles().orEmpty()
        removeInterruptedWrites(entries)
        val used=entries.filter {it.extension=="audio"&&it!=target}.sumOf {it.length()}
        val remaining=maxBytes-used;require(remaining>0) {"오프라인 저장 한도를 넘었습니다."}
        require(expectedBytes==null||expectedBytes<=remaining) {"오프라인 저장 한도를 넘었습니다."}
        val row=profiles.transportRow(scope)
        val credential=profiles.credential(scope)
        val partial=File(root,"${hash(cacheKey)}.partial")
        try {
            val response=if(kind=="subsonic")SubsonicTransport.client(row).newBuilder().readTimeout(60,java.util.concurrent.TimeUnit.SECONDS).build()
                .newCall(SubsonicTransport.request(row,credential,"download",JSONObject().put("id",id).put("format","raw"))
                    .header("Cache-Control","no-cache, no-store").header("Pragma","no-cache").build()).execute()
                else SourceTransport.openMedia(row,credential,checkNotNull(spec){"소스 원본 주소가 없습니다."},original=true)
            response.use {response->
                    val body=response.body ?: error("빈 원본 응답")
                    require(response.code==200) {"원본 다운로드 실패 (${response.code})."}
                    require(!Regex("^(?:text/(?:html|xml)|application/(?:json|xml))(?:;|$)",RegexOption.IGNORE_CASE)
                        .containsMatchIn(body.contentType()?.toString().orEmpty())) {"서버가 원본 대신 오류 문서를 보냈습니다."}
                    require(body.contentLength()<=remaining) {"오프라인 저장 한도를 넘었습니다."}
                    var bytes=0L
                    body.byteStream().use {input->partial.outputStream().use {out->
                        val buffer=ByteArray(65536)
                        while(true){
                            if(unmetered&&SystemClock.elapsedRealtime()-networkCheckedAt>=2000L)checkNetwork()
                            val n=input.read(buffer);if(n<0)break
                            bytes+=n
                            require(bytes<=remaining) {"오프라인 저장 한도를 넘었습니다."}
                            require(expectedBytes==null||bytes<=expectedBytes) {"서버가 알려 준 원본 크기와 받은 파일이 다릅니다."}
                            out.write(buffer,0,n)
                        }
                        out.fd.sync()
                    }}
                    require(bytes>0 && (body.contentLength()<0 || bytes==body.contentLength())) {"원본 다운로드가 완료되지 않았습니다."}
                    require(expectedBytes==null||bytes==expectedBytes) {"서버가 알려 준 원본 크기와 받은 파일이 다릅니다."}
                    checkNetwork()
                    check(scope==profiles.current()) {"소스 연결이 변경됐습니다."}
                    check(partial.renameTo(target)) {"원본 저장 실패"}
                }
            JSONObject().put("bytes",target.length())
        }finally{partial.delete()}
    }
}
