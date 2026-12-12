package org.musiccore.android

import android.os.Bundle
import androidx.media3.common.MediaItem
import androidx.media3.common.MediaMetadata
import androidx.media3.exoplayer.ExoPlayer
import org.robolectric.RuntimeEnvironment
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.lang.reflect.Proxy

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PlaybackGainTest {
    @Test fun appVolumeIsSavedWithoutChangingSystemVolume(){
        val context=RuntimeEnvironment.getApplication()
        val audio=requireNotNull(context.getSystemService(android.media.AudioManager::class.java))
        val previous=audio.getStreamVolume(android.media.AudioManager.STREAM_MUSIC)
        assertEquals(100,PlaybackGain.appVolume(context))
        PlaybackGain.setAppVolume(context,35.5)
        assertEquals(36,PlaybackGain.appVolume(context))
        PlaybackGain.setAppVolume(context,-1.0)
        assertEquals(0,PlaybackGain.appVolume(context))
        assertEquals(previous,audio.getStreamVolume(android.media.AudioManager.STREAM_MUSIC))
    }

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
    @Test fun r128GainMatchesReplayGainReferenceAndDoesNotBorrowItsPeak(){
        val tags=PlaybackGain.extras(JSONObject().put("r128_track_gain",-2816).put("r128_album_gain","-2048"))
        assertEquals(Math.pow(10.0,-6.0/20),PlaybackGain.multiplier(tags,"track",0.0),1e-10)
        assertEquals(Math.pow(10.0,-3.0/20),PlaybackGain.multiplier(tags,"album",0.0),1e-10)
        tags.remove("r128_album_gain")
        assertEquals(Math.pow(10.0,-6.0/20),PlaybackGain.multiplier(tags,"album",0.0),1e-10)
        tags.putString("replaygain_track_gain","-10 dB")
        assertEquals(Math.pow(10.0,-10.0/20),PlaybackGain.multiplier(tags,"track",0.0),1e-10)
        tags.remove("replaygain_track_gain")
        tags.putString("replaygain_track_peak","0.5")
        for(value in listOf("0"," -2816","-2816\n","-2816 dB","0000001","-32769","32768","-2816.5","[-2816]")){
            tags.putString("r128_track_gain",value)
            assertEquals(1.0,PlaybackGain.multiplier(tags,"track",0.0),0.0)
        }
    }
    @Test fun automaticModeFollowsAlbumOccurrenceAndShuffle(){
        val data=JSONObject().put("replaygain_track_gain","-9 dB").put("r128_album_gain",-2048)
        val fromAlbum=PlaybackGain.extras(data,albumOrigin=true)
        val fromPlaylist=PlaybackGain.extras(data)
        val album=Math.pow(10.0,-3.0/20)
        val track=Math.pow(10.0,-9.0/20)
        assertTrue(PlaybackGain.update(RuntimeEnvironment.getApplication(),JSONObject().put("mode","auto").put("preamp",0)).getBoolean("saved"))
        assertEquals(album,PlaybackGain.multiplier(fromAlbum,"auto",0.0),1e-10)
        assertEquals(track,PlaybackGain.multiplier(fromPlaylist,"auto",0.0),1e-10)
        assertEquals(track,PlaybackGain.multiplier(fromAlbum,"auto",0.0,shuffled=true),1e-10)
        assertEquals(album,PlaybackGain.multiplier(fromAlbum,"album",0.0,shuffled=true),1e-10)
        fromAlbum.remove("r128_album_gain")
        assertEquals(track,PlaybackGain.multiplier(fromAlbum,"auto",0.0),1e-10)
    }
    @Test fun outputSwitchAppliesTheSavedProfileWithoutTransportChanges(){
        val context=RuntimeEnvironment.getApplication()
        val speaker=GainOutput.fromDevice("speaker",2,"","Synthetic")
        val headset=GainOutput.fromDevice("bluetooth",8,"synthetic-device-a","Same name")
        val other=GainOutput.fromDevice("bluetooth",8,"synthetic-device-b","Same name")
        assertNotEquals(headset.id,other.id)
        assertEquals(headset.id,GainOutput.fromDevice("bluetooth",8,"synthetic-device-a","Renamed").id)
        val presets=JSONObject().put("mode","track").put("preamp",0)
            .put("outputs",JSONObject().put(headset.id,JSONObject().put("name",headset.name).put("mode","track").put("preamp",-6)))
        PlaybackGain.update(context,presets)
        val item=MediaItem.Builder().setMediaMetadata(MediaMetadata.Builder()
            .setExtras(PlaybackGain.extras(JSONObject().put("replaygain_track_gain","-6 dB"))).build()).build()
        var volume=1f
        val player=Proxy.newProxyInstance(ExoPlayer::class.java.classLoader,arrayOf(ExoPlayer::class.java)){_,method,args->
            when(method.name){
                "getCurrentMediaItem"->item
                "getShuffleModeEnabled"->false
                "getAudioSessionId"->0
                "setVolume"->{volume=args!![0] as Float;null}
                else->error("Unexpected playback operation: "+method.name)
            }
        } as ExoPlayer
        var output:GainOutput?=speaker
        PlaybackGain(context,player){output}.use {gain->
            gain.apply();assertEquals(Math.pow(10.0,-6.0/20).toFloat(),volume,1e-6f)
            output=headset;gain.apply();assertEquals(Math.pow(10.0,-12.0/20).toFloat(),volume,1e-6f)
            output=other;gain.apply();assertEquals(Math.pow(10.0,-6.0/20).toFloat(),volume,1e-6f)
            output=null;gain.apply();assertEquals(Math.pow(10.0,-6.0/20).toFloat(),volume,1e-6f)
            PlaybackGain.update(context,JSONObject().put("mode","auto").put("preamp",0))
            assertTrue(PlaybackGain.settings(context).getJSONObject("outputs").has(headset.id))
            PlaybackGain.update(context,JSONObject().put("mode","auto").put("preamp",0).put("outputs",JSONObject()))
            assertEquals(0,PlaybackGain.settings(context).getJSONObject("outputs").length())
        }
    }
    @Test fun previousPolicyUsesSavedThresholdAndExplicitDisable(){
        val context=RuntimeEnvironment.getApplication()
        val policy=PreviousTrackPolicy(context)
        policy.update(JSONObject().put("restartPrevious",true).put("restartPreviousSeconds",5))
        assertFalse(policy.restart(4999));assertTrue(policy.restart(5000));assertFalse(policy.restart(0))
        policy.update(JSONObject().put("restartPrevious",false).put("restartPreviousSeconds",5));assertFalse(policy.restart(30000))
    }
}
