package org.musiccore.android

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject
import okhttp3.Request
import java.io.File
import java.security.MessageDigest

/** Original media storage. The common player owns plans and retention policy. */
internal class DirectMediaFiles(context:Context,private val profiles:ConnectionProfiles) {
    private fun hash(value:String)=MessageDigest.getInstance("SHA-256").digest(value.toByteArray()).joinToString(""){"%02x".format(it)}
    private val scope=profiles.current()
    private val root=File(context.filesDir,"direct-media/${hash(scope)}")
    fun file(id:String)=File(root,"${hash(id)}.audio")
    fun trim(retained:JSONArray) {
        val keep=(0 until retained.length()).map {file(retained.getString(it)).name}.toSet()
        root.listFiles()?.filter {Regex("^[a-f0-9]{64}\\.audio$").matches(it.name) && it.name !in keep}?.forEach {it.delete()}
    }
    @Synchronized fun download(id:String,maxBytes:Long,spec:JSONObject?=null):JSONObject {
        require(profiles.subsonic()||profiles.source())
        require(id.isNotBlank() && id.length<=4096 && maxBytes in 1..32L*1024*1024*1024)
        val target=file(id)
        if(target.isFile)return JSONObject().put("bytes",target.length())
        check(root.exists() || root.mkdirs())
        val used=root.listFiles()?.filter {it.extension=="audio"}?.sumOf {it.length()} ?: 0
        val remaining=maxBytes-used;require(remaining>0) {"오프라인 저장 한도를 넘었습니다."}
        val row=profiles.transportRow()
        val partial=File(root,"${hash(id)}.partial")
        try {
            val response=if(profiles.subsonic())SubsonicTransport.client(row).newBuilder().readTimeout(60,java.util.concurrent.TimeUnit.SECONDS).build()
                .newCall(SubsonicTransport.request(row,profiles.credential(),"download",JSONObject().put("id",id)).build()).execute()
                else SourceTransport.openMedia(row,profiles.credential(),checkNotNull(spec){"소스 원본 주소가 없습니다."})
            response.use {response->
                    require(response.isSuccessful) {"원본 다운로드 실패 (${response.code})."}
                    val body=response.body ?: error("빈 원본 응답")
                    require(body.contentLength()<=remaining) {"오프라인 저장 한도를 넘었습니다."}
                    var bytes=0L
                    body.byteStream().use {input->partial.outputStream().use {out->
                        val buffer=ByteArray(65536)
                        while(true){val n=input.read(buffer);if(n<0)break;bytes+=n;require(bytes<=remaining) {"오프라인 저장 한도를 넘었습니다."};out.write(buffer,0,n)}
                        out.fd.sync()
                    }}
                    require(bytes>0 && (body.contentLength()<0 || bytes==body.contentLength())) {"원본 다운로드가 완료되지 않았습니다."}
                    check(scope==profiles.current()) {"소스 연결이 변경됐습니다."}
                    check(partial.renameTo(target)) {"원본 저장 실패"}
                }
            return JSONObject().put("bytes",target.length())
        }finally{partial.delete()}
    }
}
