package org.musiccore.android

import android.content.Context
import android.media.audiofx.LoudnessEnhancer
import android.os.Bundle
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONObject
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.log10
import kotlin.math.roundToInt

internal data class GainOutput(val id:String,val name:String) {
    fun json()=JSONObject().put("id",id).put("name",name)

    companion object {
        fun fromDevice(route:String,type:Int,address:String,name:String):GainOutput {
            val label=name.trim().take(160).ifBlank {"출력 장치"}
            val identity=if(address.isNotBlank())"$route\n$address" else "$type\n$label"
            return GainOutput(OfflineStore.sha256(("android\n"+identity).toByteArray()).take(32),label)
        }
    }
}

/** Session-scoped level correction; preserves the system volume slider. */
internal class PlaybackGain(context:Context,private val player:ExoPlayer,private val output:()->GainOutput?):AutoCloseable {
    private val appContext=context.applicationContext
    private val prefs=preferences(context)
    private var effect:LoudnessEnhancer?=null
    private var session=-1
    private var headroom=0.0
    private var unsupported=false
    private var queueShuffled=false
    private var trackLevel:Double?=null
    fun trackLevel(value:Double?){trackLevel=value;apply()}
    fun eqHeadroom(db:Double){headroom=db;apply()}
    fun queueShuffled(value:Boolean) {
        if(queueShuffled==value)return
        queueShuffled=value
        apply()
    }
    fun snapshot()=effective(prefs,output()?.id).put("amplificationSupported",!unsupported)
    fun apply(){
        val tags=player.currentMediaItem?.mediaMetadata?.extras ?: player.mediaMetadata.extras
        val settings=effective(prefs,output()?.id)
        val multiplier=(trackLevel ?: multiplier(tags,settings.getString("mode"),settings.getDouble("preamp"),
            queueShuffled||player.shuffleModeEnabled))*10.0.pow(-headroom/20)
        val level=appVolume(appContext)/100f
        val id=player.audioSessionId
        if(session!=id){effect?.release();effect=null;session=id;unsupported=false}
        if(multiplier>1&&id>0&&effect==null)runCatching {effect=LoudnessEnhancer(id)}.onFailure{unsupported=true}
        if(multiplier>1&&effect!=null){player.volume=level;runCatching {effect!!.setTargetGain((20*log10(multiplier)*100).toInt());effect!!.enabled=true}.onFailure{unsupported=true;effect?.release();effect=null}}
        else {effect?.enabled=false;player.volume=level*multiplier.coerceIn(0.0,1.0).toFloat()}
    }
    override fun close(){effect?.release();effect=null;player.volume=appVolume(appContext)/100f}
    companion object {
        val tagKeys = listOf("replaygain_track_gain", "replaygain_album_gain",
            "replaygain_track_peak", "replaygain_album_peak", "r128_track_gain", "r128_album_gain")
        private val r128Text = Regex("[+-]?[0-9]+")
        private val trackGainOrder = listOf("track")
        private val albumGainOrder = listOf("album", "track")
        private const val ALBUM_ORIGIN = "musiccore_album_origin"
        private const val MAX_OUTPUTS=24
        private val outputId=Regex("[a-f0-9]{32}")
        private fun preferences(context:Context)=context.applicationContext.getSharedPreferences("playback-replaygain",Context.MODE_PRIVATE)
        private fun outputs(prefs:android.content.SharedPreferences)=runCatching {JSONObject(prefs.getString("outputs","{}") ?: "{}")}.getOrElse {JSONObject()}
        private fun defaults(prefs:android.content.SharedPreferences)=JSONObject()
            .put("mode",prefs.getString("mode","off") ?: "off").put("preamp",prefs.getFloat("preamp",0f).toDouble())
        private fun effective(prefs:android.content.SharedPreferences,id:String?)=
            id?.let {outputs(prefs).optJSONObject(it)} ?: defaults(prefs)
        fun settings(context:Context)=preferences(context).let {defaults(it).put("outputs",outputs(it))}
        fun isAlbum(entry:JSONObject)=entry.optJSONObject("origin")?.optString("kind")=="album"
        private fun validated(body:JSONObject):JSONObject {
            val mode=body.getString("mode")
            val preamp=(body.get("preamp") as? Number)?.toDouble() ?: error("음량 보정 값을 확인하세요.")
            require(mode in setOf("off","auto","track","album")&&preamp.isFinite()&&preamp in -12.0..12.0)
            return JSONObject().put("mode",mode).put("preamp",preamp)
        }
        fun volumePrefs(context:Context)=context.applicationContext.getSharedPreferences("playback-tools",Context.MODE_PRIVATE)
        fun appVolume(context:Context)=volumePrefs(context).getInt("app_volume",100).coerceIn(0,100)
        fun setAppVolume(context:Context,value:Double) {
            require(value.isFinite())
            val level=value.coerceIn(0.0,100.0).roundToInt()
            if(level!=appVolume(context))volumePrefs(context).edit().putInt("app_volume",level).apply()
        }
        fun update(context:Context,body:JSONObject):JSONObject {
            val defaults=validated(body)
            val editor=preferences(context).edit().putString("mode",defaults.getString("mode"))
                .putFloat("preamp",defaults.getDouble("preamp").toFloat())
            if(body.has("outputs")) {
                val requested=body.getJSONObject("outputs")
                require(requested.length()<=MAX_OUTPUTS)
                val checked=JSONObject()
                for(id in requested.keys()){
                    require(outputId.matches(id))
                    val profile=requested.getJSONObject(id)
                    val label=profile.getString("name")
                    require(label.isNotBlank()&&label.length<=160)
                    checked.put(id,validated(profile).put("name",label))
                }
                editor.putString("outputs",checked.toString())
            }
            check(editor.commit())
            return JSONObject().put("saved",true)
        }
        fun extras(metadata:JSONObject,albumOrigin:Boolean=false)=Bundle().apply {
            if(albumOrigin)putBoolean(ALBUM_ORIGIN,true)
            for(key in tagKeys) {
                val value=metadata.opt(key)
                if(value!=null&&value!==JSONObject.NULL)putString(key,
                    (if(value is org.json.JSONArray&&!key.startsWith("r128_"))value.opt(0) else value)?.toString())
            }
        }
        private fun number(value:String?,gain:Boolean):Double? {
            val text=value?.trim() ?: return null
            val pattern=if(gain)Regex("[+-]?(?:\\d+(?:\\.\\d*)?|\\.\\d+)\\s*(?:dB)?",RegexOption.IGNORE_CASE) else Regex("(?:\\d+(?:\\.\\d*)?|\\.\\d+)")
            if(!pattern.matches(text))return null
            val number=text.replace(Regex("\\s*dB$",RegexOption.IGNORE_CASE),"").toDoubleOrNull() ?: return null
            return number.takeIf {it.isFinite()&&if(gain)it in -60.0..60.0 else it>0&&it<=64}
        }
        private fun r128Gain(value: String?): Double? {
            if (value == null || value.length > 6 || !r128Text.matches(value)) return null
            // Q7.8 at -23 LUFS. The decoder handles the Opus header gain.
            return value.toShortOrNull()?.let { it / 256.0 + 5.0 }
        }
        internal fun multiplier(tags:Bundle?,mode:String,preamp:Double,shuffled:Boolean=false):Double {
            if(tags==null||mode=="off")return 1.0
            val album=mode=="album"||(mode=="auto"&&!shuffled&&tags.getBoolean(ALBUM_ORIGIN))
            for (selected in if(album)albumGainOrder else trackGainOrder) {
                val replayGain = number(tags.getString("replaygain_${selected}_gain"),true)
                val gain = replayGain ?: r128Gain(tags.getString("r128_${selected}_gain")) ?: continue
                val peak = if(replayGain==null)null else number(tags.getString("replaygain_${selected}_peak"),false)
                return min(10.0.pow((gain+preamp)/20),if(peak==null)1.0 else 1/peak)
            }
            return 1.0
        }
    }
}
