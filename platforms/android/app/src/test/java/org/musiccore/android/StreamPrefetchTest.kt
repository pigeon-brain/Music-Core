package org.musiccore.android

import android.content.Context
import android.net.Uri
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.*
import kotlinx.coroutines.*
import org.json.JSONArray
import org.json.JSONObject
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.util.UUID
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class StreamPrefetchTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private val scope=CoroutineScope(SupervisorJob()+Dispatchers.IO)
    private val api get()=CoreApi(context)
    private val transferred=AtomicLong()
    private val active=AtomicInteger()
    private val maxActive=AtomicInteger()
    private val requests=AtomicInteger()
    private val tracks=(1..3).map {n->UUID.randomUUID().toString() to ByteArray(6*1024*1024){n.toByte()}}.toMap()
    @Volatile private var unmetered=true
    @Volatile private var allowed=true
    private var firstRead:CountDownLatch?=null
    private var releaseRead:CountDownLatch?=null
    private lateinit var prefetch:StreamPrefetch
    @Before fun before() {
        PlaybackCache.resetForTest();api.configure("https://prefetch.invalid");api.userId="prefetch"
        PlaybackCache.settings(context,JSONObject().put("max_bytes",128L*1024*1024).put("prefetch",true))
        val cache=PlaybackCache.cache(context);cache.keys.toList().forEach {cache.removeResource(it)}
        val factory=DataSource.Factory {object:DataSource {
            private var source:ByteArrayDataSource?=null
            override fun addTransferListener(listener:TransferListener) {}
            override fun open(spec:DataSpec):Long {
                val data=tracks.getValue(spec.uri.pathSegments[3]);source=ByteArrayDataSource(data)
                val count=active.incrementAndGet();maxActive.updateAndGet {maxOf(it,count)}
                return source!!.open(spec)
            }
            override fun read(buffer:ByteArray,offset:Int,length:Int):Int {
                firstRead?.countDown();releaseRead?.await(5,TimeUnit.SECONDS)
                return source!!.read(buffer,offset,length).also {if(it>0)transferred.addAndGet(it.toLong())}
            }
            override fun getUri():Uri?=source?.uri
            override fun close() {if(source!=null){source!!.close();source=null;active.decrementAndGet()}}
        }}
        prefetch=StreamPrefetch(context,scope,api,{unmetered},{PlaybackCache.cacheSource(context,cache,factory,canWrite={true})})
    }
    @After fun after() {
        prefetch.cancel();releaseRead?.countDown();scope.cancel();await {active.get()==0}
        val cache=PlaybackCache.cache(context);cache.keys.toList().forEach {cache.removeResource(it)};PlaybackCache.resetForTest()
    }
    private fun response():JSONObject {
        requests.incrementAndGet();val items=JSONArray()
        for((id,bytes)in tracks){val hash=OfflineStore.sha256(bytes);items.put(JSONObject().put("asset_id",id).put("sha256",hash)
            .put("bytes",bytes.size).put("content_url","/api/offline/assets/$id/content?revision=$hash"))}
        return JSONObject().put("cache_next",items)
    }
    private fun update(id:String="one",position:Double=250.0,playing:Boolean=true)=prefetch.update(id,position,300.0,playing,{allowed}) {response()}
    private fun await(condition:()->Boolean) {
        val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(6)
        while(!condition() && System.nanoTime()<deadline)Thread.sleep(10)
        assertTrue("background work did not reach expected state",condition())
    }
    @Test fun prefetchStartsNearEndOnlyOnUnmeteredAndReadsAtMostTwoPrefixes() {
        update(position=100.0);Thread.sleep(50);assertEquals(0,requests.get())
        unmetered=false;update();Thread.sleep(50);assertEquals(0,requests.get())
        unmetered=true;update(playing=false);Thread.sleep(50);assertEquals(0,requests.get())
        update();await {PlaybackCache.cache(context).cacheSpace==2*PlaybackCache.PREFIX_BYTES && active.get()==0}
        assertEquals(2*PlaybackCache.PREFIX_BYTES,transferred.get());assertEquals(1,requests.get())
        repeat(3){update()};Thread.sleep(50);assertEquals(1,requests.get())
        assertEquals(1,maxActive.get())
    }
    @Test fun cancelAndReplacementCannotOverlapWritersOrLetOldJobClearNewWork() {
        firstRead=CountDownLatch(1);releaseRead=CountDownLatch(1)
        update();assertTrue(firstRead!!.await(5,TimeUnit.SECONDS))
        prefetch.cancel();update("replacement")
        Thread.sleep(50);assertEquals(1,requests.get());assertEquals(1,maxActive.get())
        releaseRead!!.countDown()
        await {requests.get()==2 && PlaybackCache.cache(context).cacheSpace==2*PlaybackCache.PREFIX_BYTES && active.get()==0}
        assertEquals(1,maxActive.get());update("replacement");Thread.sleep(50);assertEquals(2,requests.get())
    }
    @Test fun losingLeaseOrAccountStopsPrefetchAndCannotAuthorizeNewRequests() {
        firstRead=CountDownLatch(1);releaseRead=CountDownLatch(1)
        update();assertTrue(firstRead!!.await(5,TimeUnit.SECONDS));allowed=false;api.userId="different"
        releaseRead!!.countDown();await {active.get()==0}
        assertTrue(transferred.get()<PlaybackCache.PREFIX_BYTES)
        update("new");Thread.sleep(100);assertEquals(1,requests.get())
    }
}
