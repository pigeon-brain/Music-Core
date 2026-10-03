package org.musiccore.android

import android.media.AudioDeviceInfo
import android.media.AudioFormat
import androidx.media3.common.util.UnstableApi
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class PlaybackRouteTest {
    @Test fun noActiveTrackDoesNotInventOutputCapabilities() {
        val value=PlaybackRoute(RuntimeEnvironment.getApplication()).snapshot("00000000-0000-0000-0000-000000000001")
        assertEquals("unknown",value.getString("route"));assertFalse(value.getBoolean("route_verified"))
        assertFalse(value.has("max_stream_kbps"));assertFalse(value.has("max_sample_rate"));assertFalse(value.has("pcm_sample_rate"))
    }
    @Test fun pcmFormatChangesDoNotCauseEndlessStreamReloads() {
        val source=JSONObject().put("network","unmetered").put("route","bluetooth").put("device_name","Headset").put("route_verified",true).put("max_sample_rate",96000)
        val converted=JSONObject(source.toString()).put("pcm_sample_rate",48000).put("pcm_encoding","PCM 16 bit")
        assertEquals(PlaybackRoute.policyKey(source),PlaybackRoute.policyKey(converted))
        converted.put("network","metered")
        assertNotEquals(PlaybackRoute.policyKey(source),PlaybackRoute.policyKey(converted))
        assertEquals("bluetooth",PlaybackRoute.routeType(AudioDeviceInfo.TYPE_BLE_HEADSET))
        assertEquals("usb",PlaybackRoute.routeType(AudioDeviceInfo.TYPE_USB_HEADSET))
        assertEquals("PCM float 32 bit",PlaybackRoute.encoding(AudioFormat.ENCODING_PCM_FLOAT))
    }
}
