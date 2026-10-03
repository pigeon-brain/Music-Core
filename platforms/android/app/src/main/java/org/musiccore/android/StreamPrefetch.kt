package org.musiccore.android

import android.content.Context
import android.net.ConnectivityManager
import android.os.SystemClock
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DataSpec
import androidx.media3.datasource.cache.CacheWriter
import androidx.media3.datasource.cache.CacheDataSource
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import org.json.JSONObject
import java.io.InterruptedIOException

/** At most two 4MiB prefixes, one writer, only while the current output remains authorized. */
@UnstableApi
class StreamPrefetch(private val context:Context,private val scope:CoroutineScope,private val api:CoreApi,
    private val unmetered:()->Boolean={!context.getSystemService(ConnectivityManager::class.java).isActiveNetworkMetered},
    private val source:()->CacheDataSource={PlaybackCache.prefetchSource(context)}) {
    companion object {
        fun allowed(context:Context)=PlaybackCache.config(context).let {it.prefetch && it.limit>0} &&
            !context.getSystemService(ConnectivityManager::class.java).isActiveNetworkMetered
    }
    private class Work(val key:String) {
        var job:Job?=null
        @Volatile var writer:CacheWriter?=null
        @Volatile var retryAt=Long.MAX_VALUE
    }
    private val writerGate=Mutex()
    @Volatile private var current:Work?=null
    fun cancel() {val old=current;current=null;old?.writer?.cancel();old?.job?.cancel()}
    fun update(identity:String,position:Double,duration:Double,playing:Boolean,authorized:()->Boolean,ticket:suspend()->JSONObject) {
        val config=PlaybackCache.config(context)
        if(!playing || !config.prefetch || config.limit==0L || !unmetered() || duration<=0 || duration-position>60) {cancel();return}
        val wanted="$identity:${PlaybackCache.generation}"
        current?.let {if(wanted==it.key && (it.job?.isActive==true || SystemClock.elapsedRealtime()<it.retryAt))return}
        cancel();val work=Work(wanted);current=work
        val origin=api.base;val user=api.userId
        work.job=scope.launch(Dispatchers.IO) {writerGate.withLock {
            fun check() {
                if(!isActive || current!==work || wanted!="$identity:${PlaybackCache.generation}" || !authorized() || api.base!=origin || api.userId!=user || !PlaybackCache.config(context).prefetch || PlaybackCache.config(context).limit==0L || !unmetered())
                    throw InterruptedIOException("미리 받기 중단")
            }
            try {
                check();val result=ticket();check()
                val tracks=result.optJSONArray("cache_next") ?: return@launch
                for(i in 0 until minOf(2,tracks.length())) {
                    check();val item=tracks.getJSONObject(i);val hash=item.getString("sha256");val size=item.getLong("bytes")
                    val path=item.getString("content_url")
                    require(path=="/api/offline/assets/${item.getString("asset_id")}/content?revision=$hash")
                    require(Regex("^[a-f0-9-]{36}$").matches(item.getString("asset_id")) && size>0)
                    val headers=if(CoreApi.token.isBlank()) emptyMap() else mapOf("Authorization" to "Bearer ${CoreApi.token}")
                    val spec=DataSpec.Builder().setUri(origin+path).setKey(PlaybackCache.key(api,hash)).setLength(minOf(size,PlaybackCache.PREFIX_BYTES))
                        .setFlags(DataSpec.FLAG_ALLOW_CACHE_FRAGMENTATION).setHttpRequestHeaders(headers).build()
                    val task=CacheWriter(source(),spec,null) {_,_,_->check()}
                    work.writer=task;check();task.cache();work.writer=null
                }
            } catch(_:Exception) {work.retryAt=SystemClock.elapsedRealtime()+30000}
            finally {work.writer=null}
        }}
    }
}
