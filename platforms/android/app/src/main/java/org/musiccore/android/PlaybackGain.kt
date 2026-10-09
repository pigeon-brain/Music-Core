package org.musiccore.android

import android.content.Context
import android.media.audiofx.LoudnessEnhancer
import android.os.Bundle
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONObject
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.log10

/** Session-scoped level correction; preserves the system volume slider. */
internal class PlaybackGain(context:Context,private val player:ExoPlayer):AutoCloseable {
    private val prefs=context.applicationContext.getSharedPreferences("playback-replaygain",Context.MODE_PRIVATE)
    private var effect:LoudnessEnhancer?=null
    private var session=-1
    private var headroom=0.0
    private var unsupported=false
    fun eqHeadroom(db:Double){headroom=db;apply()}
    fun snapshot()=JSONObject().put("mode",prefs.getString("mode","off")).put("preamp",prefs.getFloat("preamp",0f).toDouble()).put("amplificationSupported",!unsupported)
    fun apply(){
        val multiplier=multiplier(player.mediaMetadata.extras,prefs.getString("mode","off") ?: "off",prefs.getFloat("preamp",0f).toDouble())*10.0.pow(-headroom/20)
        val id=player.audioSessionId
        if(session!=id){effect?.release();effect=null;session=id;unsupported=false}
        if(multiplier>1&&id>0&&effect==null)runCatching {effect=LoudnessEnhancer(id)}.onFailure{unsupported=true}
        if(multiplier>1&&effect!=null){player.volume=1f;runCatching {effect!!.setTargetGain((20*log10(multiplier)*100).toInt());effect!!.enabled=true}.onFailure{unsupported=true;effect?.release();effect=null}}
        else {effect?.enabled=false;player.volume=multiplier.coerceIn(0.0,1.0).toFloat()}
    }
    override fun close(){effect?.release();effect=null;player.volume=1f}
    companion object {
        fun update(context:Context,body:JSONObject):JSONObject {
            val mode=body.getString("mode");val preamp=body.getDouble("preamp")
            require(mode in setOf("off","track","album")&&preamp.isFinite()&&preamp in -12.0..12.0)
            check(context.applicationContext.getSharedPreferences("playback-replaygain",Context.MODE_PRIVATE).edit().putString("mode",mode).putFloat("preamp",preamp.toFloat()).commit())
            return JSONObject().put("saved",true)
        }
        fun extras(metadata:JSONObject)=Bundle().apply {for(kind in listOf("track","album"))for(field in listOf("gain","peak")){val key="replaygain_${kind}_$field";val value=metadata.opt(key);if(value!=null&&value!==JSONObject.NULL)putString(key,(if(value is org.json.JSONArray)value.opt(0) else value)?.toString())}}
        private fun number(value:String?,gain:Boolean):Double? {
            val text=value?.trim() ?: return null
            val pattern=if(gain)Regex("[+-]?(?:\\d+(?:\\.\\d*)?|\\.\\d+)\\s*(?:dB)?",RegexOption.IGNORE_CASE) else Regex("(?:\\d+(?:\\.\\d*)?|\\.\\d+)")
            if(!pattern.matches(text))return null
            val number=text.replace(Regex("\\s*dB$",RegexOption.IGNORE_CASE),"").toDoubleOrNull() ?: return null
            return number.takeIf {it.isFinite()&&if(gain)it in -60.0..60.0 else it>0&&it<=64}
        }
        internal fun multiplier(tags:Bundle?,mode:String,preamp:Double):Double {
            if(tags==null||mode=="off")return 1.0
            var selected=mode;var gain=number(tags.getString("replaygain_${selected}_gain"),true)
            if(gain==null&&mode=="album"){selected="track";gain=number(tags.getString("replaygain_track_gain"),true)}
            if(gain==null)return 1.0
            val peak=number(tags.getString("replaygain_${selected}_peak"),false)
            return min(10.0.pow((gain+preamp)/20),if(peak==null)1.0 else 1/peak)
        }
    }
}
