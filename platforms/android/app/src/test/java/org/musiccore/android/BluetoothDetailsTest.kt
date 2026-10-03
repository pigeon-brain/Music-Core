package org.musiccore.android

import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class BluetoothDetailsTest {
    class ReportedCodec {
        fun getCodecName()="Example codec"
        fun getCodecType()=999
        fun getSampleRate()=2
        fun getBitsPerSample()=2
    }
    @Test fun codecConfigurationNeverBecomesMeasuredBitrateOrPcmCeiling(){
        val value=BluetoothDetails.decode(ReportedCodec())
        assertEquals("Example codec",value.getString("bluetooth_codec"))
        assertEquals(48000,value.getInt("bluetooth_sample_rate"));assertEquals(24,value.getInt("bluetooth_bit_depth"))
        assertFalse(value.has("max_stream_kbps"));assertFalse(value.has("max_sample_rate"));assertFalse(value.has("pcm_sample_rate"))
        assertNull(BluetoothDetails.oneRate(3));assertNull(BluetoothDetails.oneRate(0))
    }
    @Test fun deniedPermissionDoesNotExposeBondedDevicesOrPretendSuccess(){
        val state=BluetoothDetails.get(RuntimeEnvironment.getApplication()).status()
        assertFalse(state.getBoolean("permission"));assertEquals(0,state.getJSONArray("devices").length())
        assertFalse(state.getJSONObject("current").has("bluetooth_codec"))
    }
}
