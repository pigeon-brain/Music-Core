package org.musiccore.android

import android.content.Context
import android.net.Uri
import androidx.media3.common.C
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.*
import androidx.media3.datasource.cache.*
import org.json.JSONObject
import org.junit.*
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InterruptedIOException

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class PlaybackCacheTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private val api get()=CoreApi(context)
    private val cache get()=PlaybackCache.cache(context)
    private val payload=ByteArray(1024*1024) {(it*31).toByte()}
    @Before fun before() {
        PlaybackCache.resetForTest();api.configure("https://cache.invalid");api.userId="cache_test"
        configure(128);cache.keys.toList().forEach {cache.removeResource(it)}
    }
    @After fun after() {cache.keys.toList().forEach {cache.removeResource(it)};PlaybackCache.resetForTest()}
    private fun configure(mib:Long)=PlaybackCache.settings(context,JSONObject().put("max_bytes",mib*1024*1024).put("prefetch",true))
    private fun spec(data:ByteArray=payload,position:Long=0,length:Long=C.LENGTH_UNSET.toLong(),ticket:String="ephemeral-secret")=
        DataSpec.Builder().setUri("https://cache.invalid/api/media/song?ticket=$ticket").setKey(PlaybackCache.key(api,OfflineStore.sha256(data)))
            .setPosition(position).setLength(length).setFlags(DataSpec.FLAG_ALLOW_CACHE_FRAGMENTATION).build()
    private class Network(private val bytes:ByteArray):DataSource.Factory {
        var opens=0;var readBytes=0L;var available=true
        override fun createDataSource():DataSource=object:DataSource {
            private val source=ByteArrayDataSource(bytes)
            override fun addTransferListener(listener:TransferListener)=source.addTransferListener(listener)
            override fun open(spec:DataSpec):Long {if(!available)throw IOException("offline");opens++;return source.open(spec)}
            override fun read(buffer:ByteArray,offset:Int,length:Int):Int=source.read(buffer,offset,length).also {if(it>0)readBytes+=it}
            override fun getUri():Uri?=source.uri?.buildUpon()?.authority("cache.invalid:443")?.build()
            override fun close()=source.close()
        }
    }
    private fun source(net:Network,canWrite:()->Boolean={true})=PlaybackCache.cacheSource(context,cache,net,canWrite=canWrite)
    private fun read(source:DataSource,spec:DataSpec):ByteArray {
        val out=ByteArrayOutputStream();val buffer=ByteArray(16384)
        try {source.open(spec);while(true){val n=source.read(buffer,0,buffer.size);if(n<0)break;out.write(buffer,0,n)}}finally{source.close()}
        return out.toByteArray()
    }
    @Test fun prefixPrefetchAndPlaybackShareExactBytesAcrossTicketRotationAndRestart() {
        val net=Network(payload);val prefix=262144L
        CacheWriter(source(net),spec(length=prefix),null,null).cache()
        assertEquals(prefix,net.readBytes)
        assertArrayEquals(payload,read(source(net),spec(ticket="rotated-secret")))
        assertEquals(payload.size.toLong(),net.readBytes) // Only the missing suffix crossed upstream.
        assertEquals(2,net.opens)
        assertNull(ContentMetadata.getRedirectedUri(cache.getContentMetadata(spec().key!!)))
        PlaybackCache.resetForTest();net.available=false
        assertArrayEquals(payload.copyOfRange(120,200120),read(source(net),spec(position=120,length=200000)))
        assertEquals(2,net.opens);assertFalse(cache.keys.any {it.contains("secret")||it.contains("https")})
    }
    @Test fun cancelledPrefixCanResumeWithoutRewritingCommittedRanges() {
        val net=Network(payload);lateinit var writer:CacheWriter
        writer=CacheWriter(source(net),spec(),null) {_,done,_->if(done>=262144)writer.cancel()}
        assertThrows(InterruptedIOException::class.java) {writer.cache()}
        assertTrue(net.readBytes in 262144 until payload.size.toLong())
        CacheWriter(source(net),spec(),null,null).cache()
        assertEquals(payload.size.toLong(),net.readBytes)
        net.available=false;assertArrayEquals(payload,read(source(net),spec()))
    }
    @Test fun loweringLimitEvictsOldSpansAndDisablingClearsCache() {
        configure(32)
        val tracks=(1..3).map {n->ByteArray(6*1024*1024) {n.toByte()}}
        for(data in tracks)read(source(Network(data)),spec(data))
        Thread.sleep(2)
        read(source(Network(tracks[0])),spec(tracks[0]))
        configure(16)
        assertTrue(cache.cacheSpace<=16L*1024*1024)
        assertEquals(tracks[0].size.toLong(),cache.getCachedBytes(spec(tracks[0]).key!!,0,tracks[0].size.toLong()))
        assertTrue(cache.getCachedBytes(spec(tracks[1]).key!!,0,tracks[1].size.toLong())<tracks[1].size)
        configure(0);assertEquals(0L,cache.cacheSpace)
        assertThrows(IllegalArgumentException::class.java) {configure(1)}
        assertEquals(0L,PlaybackCache.config(context).limit)
    }
    @Test fun lowSpaceDuringWriteDiscardsPartialCacheAndPreservesForegroundBytes() {
        val net=Network(payload)
        assertArrayEquals(payload,read(source(net) {net.readBytes<262144},spec()))
        assertEquals(0L,cache.cacheSpace)
        assertFalse(PlaybackCache.snapshot(context,api).isNull("error"))
        assertArrayEquals(payload,read(source(net),spec()))
        assertEquals(payload.size.toLong(),cache.cacheSpace)
    }
    @Test fun accountSwitchRejectsOldCacheReadsAndClearPreservesOtherAccountAndPermanentFiles() {
        val original=spec();read(source(Network(payload)),original)
        val loaded=PlaybackCache.factory(context).createDataSource();loaded.open(original)
        val permanent=OfflineStore(context,api).use {it.file(OfflineStore.sha256(payload)).also {f->f.writeBytes(payload)}}
        api.userId="other"
        assertThrows(IOException::class.java) {loaded.read(ByteArray(16),0,16)};loaded.close()
        assertThrows(IOException::class.java) {PlaybackCache.factory(context).createDataSource().open(original)}
        read(source(Network(payload)),spec());assertEquals(payload.size*2L,cache.cacheSpace)
        PlaybackCache.clear(context,api);assertEquals(payload.size.toLong(),cache.cacheSpace)
        assertTrue(permanent.isFile);assertArrayEquals(payload,permanent.readBytes())
        api.userId="cache_test";assertArrayEquals(payload,read(PlaybackCache.factory(context).createDataSource(),original))
    }
    @Test fun originalRevisionsNeverReuseDifferentBytesAndHttpRedirectsAreDisabled() {
        read(source(Network(payload)),spec())
        val changed=payload.clone().also {it[0]=1};val net=Network(changed)
        assertArrayEquals(changed,read(source(net),spec(changed)))
        assertEquals(changed.size.toLong(),net.readBytes)
        assertFalse(PlaybackCache.http.followRedirects);assertFalse(PlaybackCache.http.followSslRedirects)
    }
}
