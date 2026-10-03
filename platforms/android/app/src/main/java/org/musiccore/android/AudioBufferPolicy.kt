package org.musiccore.android

import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.DefaultLoadControl

/** Shared by Core and independent playback. Disk caching remains separate. */
@UnstableApi
internal object AudioBufferPolicy {
    // Media3's audio default is 200 x 64 KiB (12.5 MiB), with 50 seconds ahead.
    // Keep a short seek/start buffer and cap compressed high-resolution audio.
    fun create(): DefaultLoadControl = DefaultLoadControl.Builder()
        .setBufferDurationsMs(5_000, 15_000, 1_000, 2_000)
        .setTargetBufferBytes(4 * 1024 * 1024)
        .setPrioritizeTimeOverSizeThresholds(false)
        .setBackBuffer(0, false)
        .build()
}
