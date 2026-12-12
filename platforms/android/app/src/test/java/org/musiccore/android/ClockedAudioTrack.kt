package org.musiccore.android

import android.media.AudioTrack
import android.os.SystemClock
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.annotation.RealObject
import org.robolectric.shadow.api.Shadow
import org.robolectric.shadows.ShadowAudioTrack
import java.nio.ByteBuffer

/** Consume queued PCM at the test clock's rate with a bounded write buffer. */
@Implements(AudioTrack::class)
class ClockedAudioTrack:ShadowAudioTrack() {
    @RealObject private lateinit var track:AudioTrack
    private var frames=0.0
    private var at=SystemClock.elapsedRealtime()
    private var running=false
    private fun advance() {
        val now=SystemClock.elapsedRealtime()
        if(running)frames=minOf(super.getPlaybackHeadPosition().toDouble(),frames+(now-at).coerceAtLeast(0)*track.sampleRate/1000.0)
        at=now
    }
    @Implementation(minSdk=29)
    @Synchronized override fun native_write_native_bytes(
        audioData:ByteBuffer, positionInBytes:Int, sizeInBytes:Int, format:Int, blocking:Boolean,
    ):Int {
        advance()
        // Unlimited writes can consume the first source before Media3 sees the
        // queued successor, making the renderer treat it as the final item.
        val queuedFrames=super.getPlaybackHeadPosition()-frames.toInt()
        val availableFrames=(track.sampleRate/2-queuedFrames).coerceAtLeast(0)
        val frameBytes=track.format.frameSizeInBytes
        val bytes=minOf(sizeInBytes/frameBytes,availableFrames)*frameBytes
        return if(bytes==0) 0 else super.native_write_native_bytes(audioData,positionInBytes,bytes,format,blocking)
    }
    @Implementation @Synchronized public override fun getPlaybackHeadPosition():Int {advance();return frames.toInt()}
    @Implementation @Synchronized public override fun play(){advance();super.play();running=true}
    @Implementation @Synchronized fun pause(){advance();running=false;Shadow.directlyOn<Unit,AudioTrack>(track,AudioTrack::class.java,"pause")}
    @Implementation @Synchronized fun stop(){advance();running=false;Shadow.directlyOn<Unit,AudioTrack>(track,AudioTrack::class.java,"stop")}
    @Implementation @Synchronized public override fun flush(){super.flush();frames=0.0;at=SystemClock.elapsedRealtime()}
}
