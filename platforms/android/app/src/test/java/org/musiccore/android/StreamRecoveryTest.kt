package org.musiccore.android

import android.net.Uri
import android.os.Looper
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.*
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import com.google.common.util.concurrent.Futures
import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.IOException
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLHandshakeException

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class StreamRecoveryTest {
    private fun network()=PlaybackException("connection",IOException(),PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED)
    private fun http(status:Int)=HttpDataSource.InvalidResponseCodeException(status,"failure",null,emptyMap(),DataSpec(Uri.parse("https://test.invalid/song")),ByteArray(0))
    private class TestPlayer:SimpleBasePlayer(Looper.getMainLooper()) {
        var failure:PlaybackException?=null
        var ready=false
        var wants=true
        var position=12789L
        var item=MediaItem.fromUri("https://test.invalid/old")
        var preparations=0
        fun changed()=invalidateState()
        override fun getState()=State.Builder().setAvailableCommands(Player.Commands.Builder().addAll(Player.COMMAND_SET_MEDIA_ITEM,Player.COMMAND_PREPARE,Player.COMMAND_PLAY_PAUSE).build())
            .setPlaylist(listOf(MediaItemData.Builder("song").setMediaItem(item).build())).setCurrentMediaItemIndex(0)
            .setPlaybackState(if(failure!=null || !ready) Player.STATE_IDLE else Player.STATE_READY)
            .setPlayerError(failure).setPlayWhenReady(wants,Player.PLAY_WHEN_READY_CHANGE_REASON_USER_REQUEST).setContentPositionMs(position).build()
        override fun handleSetMediaItems(items:MutableList<MediaItem>,index:Int,positionMs:Long)=Futures.immediateVoidFuture().also {item=items.single();position=positionMs;failure=null;ready=false;changed()}
        override fun handlePrepare()=Futures.immediateVoidFuture().also {preparations++;failure=null;ready=true;changed()}
        override fun handleSetPlayWhenReady(value:Boolean)=Futures.immediateVoidFuture().also {wants=value;changed()}
    }
    @Test fun onlyTransientTransportFailuresRetryAndCategoriesDoNotExposeExceptions() {
        assertTrue(StreamFailure.transient(network()))
        for(code in listOf(408,429,500,502,503,504)) assertTrue(StreamFailure.transient(http(code)))
        for(code in listOf(301,400,401,403,404,409,410,416,501)) assertFalse(StreamFailure.transient(http(code)))
        assertFalse(StreamFailure.transient(PlaybackException("tls",SSLHandshakeException("secret"),2001)))
        for(code in listOf(2003,2005,2006,2008,3001,4003,4005,5001)) assertFalse(StreamFailure.transient(PlaybackException("fatal",null,code)))
        assertEquals("network",StreamFailure.category(network()))
        assertEquals("file_unavailable",StreamFailure.category(PlaybackException("private-url",http(403),2004)))
        assertEquals("media_unsupported",StreamFailure.category(PlaybackException("unsupported",null,4005)))
        assertEquals("decode",StreamFailure.category(PlaybackException("decode",null,4003)))
    }
    @Test fun boundedDelaysRetainPositionAndSuccessfulPrepareDoesNotImmediatelyResetBudget()=runBlocking {
        var now=0L;val recovery=StreamRecovery {now};val player=TestPlayer();var tickets=0
        suspend fun step()=recovery.recover(player,false,{true}) {tickets++;MediaItem.fromUri("https://test.invalid/new-$tickets")}
        repeat(3) {attempt->
            player.failure=network();player.changed();assertTrue(step());val delay=1000L shl attempt
            now+=delay-1;step();assertEquals(attempt,tickets)
            now++;step();assertEquals(attempt+1,tickets);assertEquals(12789L,player.currentPosition)
            assertEquals("https://test.invalid/new-$tickets",player.currentMediaItem!!.localConfiguration!!.uri.toString())
            step() // A moment of READY must not give another unlimited retry budget.
        }
        player.failure=network();player.changed();now+=60000;assertFalse(step());assertFalse(recovery.pending);assertEquals(3,tickets)
    }
    @Test fun manualReplayRetriesPermanentFailureOnceAndThirtySecondsOfPlaybackRestoresBudget()=runBlocking {
        var now=0L;val recovery=StreamRecovery {now};val player=TestPlayer();var tickets=0
        suspend fun step(manual:Boolean=false)=recovery.recover(player,manual,{true}) {tickets++;MediaItem.fromUri("https://test.invalid/new")}
        player.failure=PlaybackException("missing",http(404),2004);player.changed();assertFalse(step());assertEquals(0,tickets)
        assertTrue(step(true));assertEquals(1,tickets);step();now=30000;step()
        player.failure=network();player.changed();step();now+=1000;step();assertEquals(2,tickets)
    }
    @Test fun pauseLeaseLossResetOrChangedQueueDuringTicketCannotPrepareOldAudio()=runBlocking {
        for(change in listOf("lease","reset","pause","queue")) {
            val recovery=StreamRecovery();val player=TestPlayer();player.failure=network();player.changed();var allowed=true
            recovery.recover(player,true,{allowed}) {
                when(change) {"lease"->allowed=false;"reset"->recovery.reset();"pause"->{player.wants=false;player.changed()}}
                if(change=="queue") null else MediaItem.fromUri("https://test.invalid/late")
            }
            assertEquals(change,0,player.preparations);assertFalse(recovery.pending)
        }
    }
    @Test fun ticketNetworkFailuresAreBoundedAndCancellationDoesNotLeaveLoadingState()=runBlocking {
        var now=0L;val recovery=StreamRecovery {now};val player=TestPlayer();player.failure=network();player.changed();var requests=0
        suspend fun step()=recovery.recover(player,false,{true}) {requests++;throw IOException("network")}
        repeat(3) {attempt->step();now+=1000L shl attempt;step()}
        now+=60000;assertFalse(step());assertEquals(3,requests);assertFalse(recovery.pending)
        try {recovery.recover(player,true,{true}) {throw CancellationException()};fail()} catch(_:CancellationException) {}
        assertFalse(recovery.pending)
    }
    @Test fun pausedOutputDoesNotScheduleAndFatalAuthorizationCannotLoop()=runBlocking {
        val recovery=StreamRecovery();val player=TestPlayer();player.failure=network();player.wants=false;player.changed()
        recovery.recover(player,false,{true}) {fail("paused output");null};assertFalse(recovery.pending)
        player.wants=true;player.changed()
        try {recovery.recover(player,true,{true}) {throw CoreApi.Failure(403,"forbidden")};fail()} catch(_:CoreApi.Failure) {}
        recovery.recover(player,false,{true}) {fail("permanent authorization failure");null};assertFalse(recovery.pending)
    }
    @Test fun convertedRecoveryUsesNewServerOffsetWithoutSeekingTwice()=runBlocking {
        val recovery=StreamRecovery();val player=TestPlayer();player.failure=network();player.changed()
        var absoluteOffset=30000L
        assertTrue(recovery.recover(player,true,{true},{true}) {
            absoluteOffset+=player.currentPosition
            MediaItem.fromUri("https://test.invalid/converted-from-offset")
        })
        assertEquals(42789L,absoluteOffset);assertEquals(0L,player.currentPosition)
    }
    @Test fun realExoPlayerRecoversOriginalWavAtSamePositionAfterHttpFailure()=runBlocking {
        val bytes=ByteBuffer.allocate(320044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(320036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(320000)
        }.array()
        var allow=false;var failedOpens=0;var readBytes=0
        val factory=DataSource.Factory {object:DataSource {
            private val source=ByteArrayDataSource(bytes)
            override fun addTransferListener(listener:TransferListener) {}
            override fun open(spec:DataSpec):Long {if(!allow) {failedOpens++;throw http(403)};return source.open(spec)}
            override fun read(buffer:ByteArray,offset:Int,length:Int)=source.read(buffer,offset,length).also {if(it>0) readBytes+=it}
            override fun getUri():Uri?=source.uri
            override fun close()=source.close()
        }}
        val player=ExoPlayer.Builder(RuntimeEnvironment.getApplication()).setMediaSourceFactory(DefaultMediaSourceFactory(factory).setLoadErrorHandlingPolicy(CoreLoadErrorPolicy())).build()
        fun pump(done:()->Boolean) {
            val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(8)
            while(!done() && System.nanoTime()<deadline) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(10));Thread.sleep(5)}
            assertTrue("ExoPlayer did not reach expected state",done())
        }
        try {
            player.setMediaItem(MediaItem.fromUri("https://test.invalid/song"),4500);player.prepare();player.playWhenReady=true
            pump {player.playerError!=null};assertEquals(1,failedOpens);assertEquals(4500L,player.currentPosition)
            val recovery=StreamRecovery();assertFalse(recovery.recover(player,false,{true}) {fail("403 cannot auto retry");null})
            allow=true
            assertTrue(recovery.recover(player,true,{true}) {player.currentMediaItem!!.buildUpon().setUri("https://test.invalid/new-ticket").build()})
            pump {player.playbackState==Player.STATE_READY};assertNull(player.playerError)
            assertTrue(player.currentPosition>=4500);assertEquals("https://test.invalid/new-ticket",player.currentMediaItem!!.localConfiguration!!.uri.toString())
            assertTrue(readBytes>0);assertEquals(1,failedOpens)
        } finally {player.release()}
    }
}
