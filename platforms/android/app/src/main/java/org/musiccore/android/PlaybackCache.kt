package org.musiccore.android

import android.content.Context
import android.net.Uri
import androidx.media3.common.util.UnstableApi
import androidx.media3.database.StandaloneDatabaseProvider
import androidx.media3.datasource.*
import androidx.media3.datasource.cache.*
import androidx.media3.datasource.okhttp.OkHttpDataSource
import okhttp3.OkHttpClient
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.util.concurrent.TimeUnit

/** Byte cache only. Core still authorizes every playback and owns the output lease. */
@UnstableApi
object PlaybackCache {
    const val PREFIX_BYTES=4L*1024*1024
    private const val RESERVE=64L*1024*1024
    private const val DEFAULT=128L*1024*1024
    private val keyPattern=Regex("^mc:([a-f0-9]{32}):([a-f0-9]{64})$")
    private var holder:Holder?=null
    // Core media URLs are final. Redirects could persist signed URLs in cache metadata or
    // forward a prefetch Authorization header to another host, so reject them entirely.
    internal val http=OkHttpClient.Builder().followRedirects(false).followSslRedirects(false)
        .connectTimeout(8,TimeUnit.SECONDS).readTimeout(8,TimeUnit.SECONDS).build()
    @Volatile private var error:String?=null
    @Volatile var generation=0;private set
    data class Config(val limit:Long,val prefetch:Boolean)
    fun config(context:Context):Config=context.getSharedPreferences("playback-cache",Context.MODE_PRIVATE).let {
        Config(it.getLong("limit",DEFAULT),it.getBoolean("prefetch",true))
    }
    fun scope(api:CoreApi)=OfflineStore.sha256((api.base+"\n"+api.userId).toByteArray()).take(32)
    fun key(api:CoreApi,hash:String):String {
        require(api.userId.isNotBlank() && hash.matches(Regex("[a-f0-9]{64}")))
        return "mc:${scope(api)}:$hash"
    }
    private class ResizableEvictor(limit:Long):CacheEvictor {
        private var delegate=LeastRecentlyUsedCacheEvictor(limit)
        fun resize(cache:Cache,limit:Long)=synchronized(cache) {
            delegate=LeastRecentlyUsedCacheEvictor(limit)
            val spans=cache.keys.flatMap {cache.getCachedSpans(it)}.sortedBy {it.lastTouchTimestamp}
            for(span in spans) delegate.onSpanAdded(cache,span)
        }
        override fun requiresCacheSpanTouches()=true
        override fun onCacheInitialized()=delegate.onCacheInitialized()
        override fun onStartFile(cache:Cache,key:String,position:Long,length:Long)=delegate.onStartFile(cache,key,position,length)
        override fun onSpanAdded(cache:Cache,span:CacheSpan)=delegate.onSpanAdded(cache,span)
        override fun onSpanRemoved(cache:Cache,span:CacheSpan)=delegate.onSpanRemoved(cache,span)
        override fun onSpanTouched(cache:Cache,old:CacheSpan,new:CacheSpan)=delegate.onSpanTouched(cache,old,new)
    }
    private class Holder(context:Context,limit:Long) {
        val directory=File(context.cacheDir,"music-playback")
        val database=StandaloneDatabaseProvider(context)
        val evictor=ResizableEvictor(limit)
        val cache=SimpleCache(directory,evictor,database)
    }
    @Synchronized internal fun cache(context:Context):SimpleCache = (holder ?: Holder(context.applicationContext,config(context).limit).also {holder=it}).cache
    fun settings(context:Context,body:JSONObject) {
        val limit=body.getLong("max_bytes")
        require(limit==0L || limit in (16L*1024*1024)..(2L*1024*1024*1024)) {"임시 캐시는 끔 또는 16MiB~2GiB입니다."}
        require(body.get("prefetch") is Boolean)
        check(context.getSharedPreferences("playback-cache",Context.MODE_PRIVATE).edit().putLong("limit",limit).putBoolean("prefetch",body.getBoolean("prefetch")).commit())
        synchronized(this) {holder?.let {it.evictor.resize(it.cache,limit)};generation++;error=null}
    }
    fun snapshot(context:Context,api:CoreApi):JSONObject {
        val config=config(context)
        val bytes=runCatching {cache(context).cacheSpace}.getOrElse {error="임시 캐시를 읽지 못했습니다.";0L}
        val own=runCatching {val cache=cache(context);cache.keys.filter {it.startsWith("mc:${scope(api)}:")}.sumOf {k->cache.getCachedSpans(k).sumOf {it.length}}}.getOrDefault(0L)
        return JSONObject().put("max_bytes",config.limit).put("used_bytes",bytes).put("account_bytes",own).put("prefetch",config.prefetch)
            .put("scope",scope(api)).put("error",error ?: JSONObject.NULL)
    }
    fun clear(context:Context,api:CoreApi) {
        val cache=cache(context);val prefix="mc:${scope(api)}:"
        synchronized(cache) {for(key in cache.keys.filter {it.startsWith(prefix)})cache.removeResource(key)}
        synchronized(this) {generation++;error=null}
    }
    private fun writable(context:Context)=config(context).limit>0 && context.cacheDir.usableSpace>RESERVE
    private fun upstream(context:Context)=DefaultDataSource.Factory(context,OkHttpDataSource.Factory(http))
    private fun stableUri(upstream:DataSource.Factory)=DataSource.Factory {
        val source=upstream.createDataSource()
        object:DataSource by source {
            private var requested:Uri?=null
            override fun open(spec:DataSpec):Long {requested=spec.uri;return source.open(spec)}
            // Redirects are disabled above. Even harmless HTTP URL canonicalization must not
            // make CacheDataSource persist the signed playback URL as a redirected URI.
            override fun getUri():Uri?=requested
            override fun close() {try {source.close()} finally {requested=null}}
        }
    }
    internal fun cacheSource(context:Context,cache:Cache,upstream:DataSource.Factory,write:Boolean=true,canWrite:()->Boolean={writable(context)}):CacheDataSource {
        val factory=CacheDataSource.Factory().setCache(cache).setUpstreamDataSourceFactory(stableUri(upstream))
            .setFlags(CacheDataSource.FLAG_IGNORE_CACHE_ON_ERROR)
        if(write) factory.setCacheWriteDataSinkFactory {SafeSink(cache,canWrite)} else factory.setCacheWriteDataSinkFactory(null)
        return factory.createDataSource()
    }
    /** Cache writes are optional. A full disk must not corrupt a span or stop network playback. */
    private class SafeSink(private val cache:Cache,private val canWrite:()->Boolean):DataSink {
        private var sink:DataSink?=null
        private var key:String?=null
        override fun open(spec:DataSpec) {
            key=spec.key
            if(!canWrite()) return
            sink=CacheDataSink.Factory().setCache(cache).setFragmentSize(2L*1024*1024).createDataSink()
            try {sink!!.open(spec)} catch(_:IOException) {failed()}
        }
        override fun write(buffer:ByteArray,offset:Int,length:Int) {
            if(!canWrite()) {failed();return}
            try {sink?.write(buffer,offset,length)} catch(_:IOException) {failed()}
        }
        override fun close() {try {sink?.close()} catch(_:IOException) {failed()};sink=null}
        private fun failed() {
            val previous=sink ?: return;sink=null
            runCatching {previous.close()}
            key?.let {runCatching {cache.removeResource(it)}}
            error="임시 캐시 쓰기를 중단했습니다. 네트워크 재생은 계속합니다. 저장 공간을 확인하세요."
        }
    }
    fun factory(context:Context):DataSource.Factory=DataSource.Factory {
        object:DataSource {
            private var source:DataSource?=null
            private var owner:String?=null
            private val listeners=mutableListOf<TransferListener>()
            override fun addTransferListener(listener:TransferListener) {listeners.add(listener);source?.addTransferListener(listener)}
            override fun open(spec:DataSpec):Long {
                val api=CoreApi(context);val key=spec.key
                val matched=key?.let {keyPattern.matchEntire(it)}
                if(matched!=null) {
                    if(api.userId.isBlank() || matched.groupValues[1]!=scope(api)) throw IOException("재생 계정이 변경됐습니다.")
                    owner=scope(api)
                }
                val base=upstream(context)
                val selected=if(matched!=null && matched.groupValues[1]==scope(api) && api.userId.isNotBlank() && config(context).limit>0) {
                    try {cacheSource(context,cache(context),base,writable(context))}
                    catch(_:Exception) {error="임시 캐시를 열지 못해 네트워크로 재생합니다.";base.createDataSource()}
                } else base.createDataSource()
                source=selected;listeners.forEach(selected::addTransferListener)
                return selected.open(spec.buildUpon().setFlags(spec.flags or DataSpec.FLAG_ALLOW_CACHE_FRAGMENTATION).build())
            }
            override fun read(buffer:ByteArray,offset:Int,length:Int):Int {
                if(owner?.let {it!=scope(CoreApi(context))}==true) throw IOException("재생 계정이 변경됐습니다.")
                return checkNotNull(source).read(buffer,offset,length)
            }
            override fun getUri():Uri?=source?.uri
            override fun getResponseHeaders():Map<String,List<String>> = source?.responseHeaders ?: emptyMap()
            override fun close() {try {source?.close()} finally {source=null;owner=null}}
        }
    }
    fun prefetchSource(context:Context)=cacheSource(context,cache(context),upstream(context))
    internal fun resetForTest()=synchronized(this) {holder?.cache?.release();holder?.database?.close();holder=null;error=null}
}
