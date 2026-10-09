package org.musiccore.android

import android.content.Context
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import androidx.media3.common.Player
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONObject

/** Only native timing/audio parameters; shared Controller owns the settings UI. */
class PlaybackTools(context:Context,private val player:ExoPlayer,private val sleep:()->Unit):AutoCloseable {
    private val prefs=context.getSharedPreferences("playback-tools",Context.MODE_PRIVATE)
    private val gain=PlaybackGain(context,player)
    private val equalizer=PlaybackEqualizer(context,player,gain::eqHeadroom)
    private val handler=Handler(Looper.getMainLooper())
    private var due=0L
    private var finishTrack=false
    private var waiting=false
    var blocked=false;private set
    private val alarm=Runnable {
        if(due!=0L) {
            if(finishTrack&&player.isPlaying){waiting=true;player.pauseAtEndOfMediaItems=true}
            else end()
        }
    }
    private val listener=object:Player.Listener {
        override fun onPlayWhenReadyChanged(ready:Boolean,reason:Int){
            if(waiting&&!ready&&reason==Player.PLAY_WHEN_READY_CHANGE_REASON_END_OF_MEDIA_ITEM)end()
        }
        override fun onAudioSessionIdChanged(id:Int){equalizer.snapshot();gain.apply()}
        override fun onMediaMetadataChanged(metadata:androidx.media3.common.MediaMetadata){gain.apply()}
        override fun onPlaybackStateChanged(state:Int){if(waiting&&state==Player.STATE_ENDED)end()}
    }
    init {player.setPlaybackSpeed(prefs.getFloat("speed",1f).coerceIn(.5f,2f));player.addListener(listener)}
    fun snapshot()=JSONObject().put("speed",player.playbackParameters.speed.toDouble()).put("ready",true)
        .put("deadline",if(due==0L)JSONObject.NULL else System.currentTimeMillis()+(due-SystemClock.elapsedRealtime()).coerceAtLeast(0))
        .put("finishTrack",finishTrack).put("waiting",waiting).put("equalizer",equalizer.snapshot()).put("replayGain",gain.snapshot())
    fun refreshGain(){gain.apply()}
    fun update(body:JSONObject):JSONObject {
        // Validate all input before changing any playback setting.
        val speed=if(body.has("speed"))body.getDouble("speed") else null
        val minutes=if(body.has("minutes"))body.getDouble("minutes") else null
        require(speed==null||speed.isFinite()&&speed in .5..2.0){"재생 속도는 0.5~2배입니다."}
        require(minutes==null||minutes.isFinite()&&minutes in 0.0..180.0){"수면 타이머는 최대 180분입니다."}
        body.optJSONObject("equalizer")?.let {equalizer.validate(it);equalizer.update(it)}
        speed?.let {player.setPlaybackSpeed(it.toFloat());prefs.edit().putFloat("speed",it.toFloat()).apply()}
        minutes?.let {cancel();if(it>0){due=SystemClock.elapsedRealtime()+(it*60000).toLong();finishTrack=body.optBoolean("finishTrack");handler.postDelayed(alarm,(it*60000).toLong())}}
        return snapshot()
    }
    private fun end(){cancel();blocked=true;player.pause();sleep()}
    fun resume(){blocked=false}
    fun cancel(){handler.removeCallbacks(alarm);due=0;finishTrack=false;waiting=false;player.pauseAtEndOfMediaItems=false}
    override fun close(){equalizer.close();gain.close();cancel();player.removeListener(listener)}
}
