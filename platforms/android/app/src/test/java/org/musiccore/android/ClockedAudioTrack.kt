package org.musiccore.android

import android.media.AudioTrack
import android.os.SystemClock
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.annotation.RealObject
import org.robolectric.shadow.api.Shadow
import org.robolectric.shadows.ShadowAudioTrack

/** Robolectric's default head is all bytes written, so decoder scheduling can
 * appear as a multi-second seek. Keep its real PCM writes, but consume queued
 * frames using the test clock. This models timing, not physical audio output. */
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
    @Implementation @Synchronized public override fun getPlaybackHeadPosition():Int {advance();return frames.toInt()}
    @Implementation @Synchronized public override fun play(){advance();super.play();running=true}
    @Implementation @Synchronized fun pause(){advance();running=false;Shadow.directlyOn<Unit,AudioTrack>(track,AudioTrack::class.java,"pause")}
    @Implementation @Synchronized fun stop(){advance();running=false;Shadow.directlyOn<Unit,AudioTrack>(track,AudioTrack::class.java,"stop")}
    @Implementation @Synchronized public override fun flush(){super.flush();frames=0.0;at=SystemClock.elapsedRealtime()}
}
