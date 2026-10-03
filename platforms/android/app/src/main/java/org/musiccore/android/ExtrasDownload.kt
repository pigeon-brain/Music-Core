package org.musiccore.android

import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.URI
import java.util.UUID

/** Capped, authenticated optional requests. A metadata failure never fails an audio plan. */
object ExtrasDownload {
    private data class Reply(val status:Int,val hash:String,val mime:String,val size:Long,val bytes:ByteArray)
    private suspend fun request(store:OfflineStore,path:String,method:String,cap:Int,allowed:()->Unit,
        connect:(String)->HttpURLConnection):Reply {
        allowed();currentCoroutineContext().ensureActive()
        require(store.origin==store.api.base && store.user==store.api.userId)
        val connection=connect(store.origin+path)
        try {
            connection.requestMethod=method;connection.instanceFollowRedirects=false
            connection.connectTimeout=8000;connection.readTimeout=8000
            if(CoreApi.token.isNotEmpty()) connection.setRequestProperty("Authorization","Bearer ${CoreApi.token}")
            val status=connection.responseCode
            if(status==204) return Reply(status,"","",0,byteArrayOf())
            if(status!=200) throw CoreApi.Failure(status,"부가 자료 요청 실패")
            val hash=connection.getHeaderField("X-Content-SHA256") ?: ""
            require(Regex("^[a-f0-9]{64}$").matches(hash))
            val size=connection.getHeaderFieldLong("Content-Length",-1)
            require(size in 1..cap.toLong()) {"부가 자료 크기 오류"}
            val mime=connection.contentType?.substringBefore(';') ?: ""
            require(store.origin==store.api.base && store.user==store.api.userId)
            if(method=="HEAD") return Reply(status,hash,mime,size,byteArrayOf())
            val buffer=ByteArray(16384);val output=ByteArrayOutputStream(minOf(size.toInt(),65536))
            connection.inputStream.use {input->while(true) {
                allowed();currentCoroutineContext().ensureActive()
                val read=input.read(buffer);if(read<0)break
                require(output.size().toLong()+read<=size) {"부가 자료 크기 초과"};output.write(buffer,0,read)
            }}
            require(output.size().toLong()==size)
            require(store.origin==store.api.base && store.user==store.api.userId)
            return Reply(status,hash,mime,size,output.toByteArray())
        } finally {connection.disconnect()}
    }
    suspend fun fetch(store:OfflineStore,track:JSONObject,allowed:()->Unit,
        connect:(String)->HttpURLConnection={URI(it).toURL().openConnection() as HttpURLConnection}) {
        val asset=UUID.fromString(track.getString("id")).toString();val revision=track.getString("sha256")
        require(Regex("^[a-f0-9]{64}$").matches(revision))
        for(kind in listOf("artwork","lyrics")) {
            if(!store.extras.due(asset,revision,kind)) continue
            try {
                val path="/api/offline/assets/$asset/$kind?revision=$revision"
                val cap=if(kind=="artwork") OfflineExtras.ART_LIMIT else OfflineExtras.LYRICS_LIMIT
                if(kind=="artwork") {
                    val head=request(store,path,"HEAD",cap,allowed,connect)
                    if(head.status==204) {store.extras.empty(asset,revision,kind);continue}
                    require(head.mime in setOf("image/jpeg","image/png","image/webp"))
                    if(store.extras.reuse(asset,revision,kind,head.hash,head.size,head.mime)) continue
                }
                val result=request(store,path,"GET",cap,allowed,connect)
                if(result.status==204) {store.extras.empty(asset,revision,kind);continue}
                require(if(kind=="artwork") result.mime in setOf("image/jpeg","image/png","image/webp") else result.mime=="application/json")
                store.extras.put(asset,revision,kind,result.bytes,result.mime,result.hash)
            } catch(cancelled:kotlinx.coroutines.CancellationException) {throw cancelled}
              catch(deferred:DownloadDeferred) {throw deferred}
              catch(_:Exception) {store.extras.failed(asset,revision,kind)}
        }
    }
}
