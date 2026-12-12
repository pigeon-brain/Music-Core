package org.musiccore.android

import android.content.Context
import android.net.Uri
import androidx.media3.common.C
import androidx.media3.datasource.BaseDataSource
import androidx.media3.datasource.DataSource
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.DefaultDataSource
import okhttp3.Response
import org.json.JSONObject
import java.io.IOException
import java.io.InputStream

/** Resolves native credentials at load time; queued URIs/descriptors remain token-free. */
internal class DirectDataSource(context:Context,private val profiles:ConnectionProfiles):BaseDataSource(true) {
    private val local=DefaultDataSource.Factory(context).createDataSource()
    private var delegated=false
    private var opened=false
    private var input:InputStream?=null
    private var response:Response?=null
    private var uri:Uri?=null
    private var remaining=C.LENGTH_UNSET.toLong()
    override fun open(dataSpec:DataSpec):Long {
        uri=dataSpec.uri
        if(dataSpec.uri.scheme!="musiccore-direct"){delegated=true;return local.open(dataSpec)}
        transferInitializing(dataSpec)
        require(dataSpec.uri.host==profiles.current()&&profiles.direct()) {"음악 소스가 변경됐습니다."}
        val id=dataSpec.uri.getQueryParameter("asset") ?: error("곡 ID 없음")
        val cacheKey=dataSpec.uri.getQueryParameter("cache") ?: id
        val cached=cacheKey.takeIf(String::isNotEmpty)?.let {DirectMediaFiles(contextRef,profiles).file(it)}
        if(cached?.isFile==true){delegated=true;return local.open(dataSpec.withUri(Uri.fromFile(cached)))}
        if(dataSpec.uri.getQueryParameter("saved")=="1")throw IOException("저장 파일이 없습니다. 보관 목록을 다시 갱신하세요.")
        try {
            val end=if(dataSpec.length!=C.LENGTH_UNSET.toLong())(dataSpec.position+dataSpec.length-1).toString() else ""
            val range=if(dataSpec.position>0||dataSpec.length!=C.LENGTH_UNSET.toLong())"bytes=${dataSpec.position}-$end" else null
            val row=profiles.transportRow();val secret=profiles.credential()
            val result=if(profiles.subsonic()) {
                val params=JSONObject().put("id",id);dataSpec.uri.getQueryParameter("maxBitRate")?.let {params.put("maxBitRate",it).put("format","mp3")}
                val request=SubsonicTransport.request(row,secret,"stream",params).apply {range?.let {header("Range",it)}}.build()
                SubsonicTransport.client(row).newCall(request).execute()
            } else {
                val encoded=dataSpec.uri.getQueryParameter("spec") ?: error("소스 원본 주소가 없습니다.")
                require(encoded.length<=32768)
                SourceTransport.openMedia(row,secret,JSONObject(encoded),range)
            }
            response=result
            if(result.code !in setOf(200,206))throw IOException("미디어 요청 실패 (${result.code}).")
            if(result.code==206&&dataSpec.position>0)require(result.header("Content-Range")?.startsWith("bytes ${dataSpec.position}-")==true) {"미디어 범위가 다릅니다."}
            val body=result.body ?: throw IOException("빈 미디어 응답")
            input=SourceTransport.stream(result)
            // Servers without Range may return200; skip explicitly rather than play wrong bytes.
            var skip=if(result.code==200)dataSpec.position else 0L
            val scratch=ByteArray(8192)
            while(skip>0){val n=checkNotNull(input).read(scratch,0,minOf(scratch.size.toLong(),skip).toInt());if(n<0)throw IOException("미디어 범위를 읽지 못했습니다.");skip-=n}
            remaining=if(dataSpec.length!=C.LENGTH_UNSET.toLong())dataSpec.length else body.contentLength().takeIf {it>=0}?.let {it-if(result.code==200)dataSpec.position else 0L} ?: C.LENGTH_UNSET.toLong()
            opened=true;transferStarted(dataSpec);return remaining
        }catch(e:Exception){close();throw if(e is IOException)e else IOException("소스 원본을 불러오지 못했습니다.",e)}
    }
    private val contextRef=context.applicationContext
    override fun read(buffer:ByteArray,offset:Int,length:Int):Int {
        if(delegated)return local.read(buffer,offset,length)
        if(length==0)return 0
        if(remaining==0L)return C.RESULT_END_OF_INPUT
        val count=checkNotNull(input).read(buffer,offset,if(remaining<0)length else minOf(length.toLong(),remaining).toInt())
        if(count<0)return C.RESULT_END_OF_INPUT
        if(remaining>=0)remaining-=count
        bytesTransferred(count);return count
    }
    override fun getUri()=if(delegated)local.uri else uri
    override fun getResponseHeaders():Map<String,List<String>> = if(delegated)local.responseHeaders else response?.headers?.toMultimap() ?: emptyMap()
    override fun close() {
        try{if(delegated)local.close() else input?.close()}
        finally{response?.close();input=null;response=null;uri=null;delegated=false;if(opened){opened=false;transferEnded()}}
    }
}
