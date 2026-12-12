package org.musiccore.android

import android.os.Looper
import androidx.media3.common.PlaybackParameters
import androidx.media3.common.Player
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.lang.reflect.Proxy
import java.util.concurrent.TimeUnit

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class PlaybackToolsTest {
    @Test fun actualMedia3SpeedAndTimerCancellation() {
        val context=RuntimeEnvironment.getApplication();val player=ExoPlayer.Builder(context).build();var stops=0
        val tools=PlaybackTools(context,player,PlaybackRoute(context)){stops++}
        try {
            tools.update(JSONObject().put("speed",1.5));assertEquals(1.5f,player.playbackParameters.speed);assertEquals(1f,player.playbackParameters.pitch)
            assertThrows(IllegalArgumentException::class.java){tools.update(JSONObject().put("speed",.75).put("minutes",181))};assertEquals(1.5f,player.playbackParameters.speed)
            tools.update(JSONObject().put("minutes",.001));tools.update(JSONObject().put("minutes",0));shadowOf(Looper.getMainLooper()).idleFor(100,TimeUnit.MILLISECONDS);assertEquals(0,stops)
            tools.update(JSONObject().put("minutes",.001));shadowOf(Looper.getMainLooper()).idleFor(100,TimeUnit.MILLISECONDS);assertEquals(1,stops);assertTrue(tools.blocked);assertTrue(tools.snapshot().isNull("deadline"))
        } finally {tools.close();player.release()}
    }
    @Test fun finishSongArmsMedia3BoundaryAndStopsOnlyOnce() {
        var pauseAtEnd=false;var stops=0;var parameters=PlaybackParameters.DEFAULT;val listeners=mutableListOf<Player.Listener>()
        val player=Proxy.newProxyInstance(ExoPlayer::class.java.classLoader,arrayOf(ExoPlayer::class.java)){_,method,args->when(method.name){
            "setPlaybackSpeed"->{parameters=PlaybackParameters(args!![0] as Float);null}
            "getPlaybackParameters"->parameters
            "getCurrentMediaItem"->null
            "getMediaMetadata"->androidx.media3.common.MediaMetadata.EMPTY
            "getShuffleModeEnabled"->false
            "getAudioSessionId"->0
            "setVolume"->null
            "isPlaying"->true
            "setPauseAtEndOfMediaItems"->{pauseAtEnd=args!![0] as Boolean;null}
            "addListener"->{listeners.add(args!![0] as Player.Listener);null}
            "removeListener"->{listeners.remove(args!![0] as Player.Listener);null}
            "pause"->null
            else->error(method.name)
        }} as ExoPlayer
        val context=RuntimeEnvironment.getApplication()
        val tools=PlaybackTools(context,player,PlaybackRoute(context)){stops++}
        try {
            tools.update(JSONObject().put("minutes",.001).put("finishTrack",true));shadowOf(Looper.getMainLooper()).idleFor(100,TimeUnit.MILLISECONDS)
            assertTrue(pauseAtEnd);assertEquals(0,stops);assertTrue(tools.snapshot().getBoolean("waiting"))
            listeners.toList().forEach {it.onPlayWhenReadyChanged(false,Player.PLAY_WHEN_READY_CHANGE_REASON_END_OF_MEDIA_ITEM)}
            listeners.toList().forEach {it.onPlaybackStateChanged(Player.STATE_ENDED)}
            assertEquals(1,stops);assertFalse(pauseAtEnd);assertTrue(tools.blocked)
        } finally {tools.close()}
    }
}
