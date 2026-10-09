package org.musiccore.android

import android.os.Bundle
import androidx.test.core.app.ApplicationProvider
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

@RunWith(RobolectricTestRunner::class)
class PlaybackGainTest {
    @Test fun measuredGainAndPeakBound(){
        val tags=Bundle().apply {putString("replaygain_track_gain","-6 dB")}
        assertEquals(Math.pow(10.0,-6.0/20),PlaybackGain.multiplier(tags,"track",0.0),1e-10)
        assertEquals(1.0,PlaybackGain.multiplier(tags,"off",12.0),0.0)
        tags.putString("replaygain_track_gain","+6 dB")
        assertEquals(1.0,PlaybackGain.multiplier(tags,"track",0.0),0.0)
        tags.putString("replaygain_track_peak","0.8")
        assertEquals(1.25,PlaybackGain.multiplier(tags,"album",0.0),0.0)
        tags.putString("replaygain_track_gain","NaN")
        assertEquals(1.0,PlaybackGain.multiplier(tags,"track",0.0),0.0)
    }
    @Test fun previousPolicyUsesSavedThresholdAndExplicitDisable(){
        val context=ApplicationProvider.getApplicationContext<android.content.Context>()
        val policy=PreviousTrackPolicy(context)
        policy.update(JSONObject().put("restartPrevious",true).put("restartPreviousSeconds",5))
        assertFalse(policy.restart(4999));assertTrue(policy.restart(5000));assertFalse(policy.restart(0))
        policy.update(JSONObject().put("restartPrevious",false).put("restartPreviousSeconds",5));assertFalse(policy.restart(30000))
    }
}
