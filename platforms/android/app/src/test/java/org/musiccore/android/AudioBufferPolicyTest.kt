package org.musiccore.android

import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.Timeline
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.LoadControl
import androidx.media3.exoplayer.analytics.PlayerId
import androidx.media3.exoplayer.source.MediaSource
import androidx.media3.exoplayer.source.SinglePeriodTimeline
import org.junit.Test
import org.junit.Assert.*
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class AudioBufferPolicyTest {
    @Test fun boundsCompressedAudioAndPreservesStartAndRecoveryThresholds() {
        for(uri in listOf("https://example.test/music.flac", "file:///music.flac")) {
            val control=AudioBufferPolicy.create()
            val id=PlayerId("test")
            val timeline=SinglePeriodTimeline(180_000_000L,true,false,false,null,MediaItem.fromUri(uri))
            val period=MediaSource.MediaPeriodId(timeline.getPeriod(0,Timeline.Period(),true).uid!!)
            fun params(buffer:Long,rebuffer:Boolean=false)=LoadControl.Parameters(id,timeline,period,0L,buffer,1f,true,rebuffer,C.TIME_UNSET,C.TIME_UNSET)
            control.onPrepared(id)
            control.onTracksSelected(params(0),androidx.media3.exoplayer.source.TrackGroupArray.EMPTY,emptyArray())
            assertFalse(control.shouldStartPlayback(params(999_000)))
            assertTrue(control.shouldStartPlayback(params(1_000_000)))
            assertFalse(control.shouldStartPlayback(params(1_999_000,true)))
            assertTrue(control.shouldStartPlayback(params(2_000_000,true)))
            assertTrue(control.shouldContinueLoading(params(1_000_000)))
            assertFalse(control.shouldContinueLoading(params(15_000_000)))
            val allocator=control.getAllocator(id)
            val blocks=mutableListOf<androidx.media3.exoplayer.upstream.Allocation>()
            while(allocator.totalBytesAllocated<4*1024*1024)blocks.add(allocator.allocate())
            // Byte cap wins over the 5-second minimum for very high bitrate audio.
            assertFalse(control.shouldContinueLoading(params(3_000_000)))
            blocks.forEach {allocator.release(it)}
            control.onReleased(id)
        }
    }
}
