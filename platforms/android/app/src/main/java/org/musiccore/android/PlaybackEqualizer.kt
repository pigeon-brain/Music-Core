package org.musiccore.android

import android.content.Context
import android.media.audiofx.Equalizer
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONArray
import org.json.JSONObject

/** OS effect attached only to this ExoPlayer session, never the global output mix. */
internal class PlaybackEqualizer(context:Context,private val player:ExoPlayer,private val headroomChanged:(Double)->Unit):AutoCloseable {
 private val prefs=context.getSharedPreferences("playback-equalizer",Context.MODE_PRIVATE)
 private var effect:Equalizer?=null
 private var session=-1
 private fun ensure(){
  val id=player.audioSessionId;if(id<=0||session==id)return
  close();session=id
  runCatching {
   val e=Equalizer(0,id);effect=e
   for(i in 0 until e.numberOfBands.toInt())e.setBandLevel(i.toShort(),prefs.getInt("band-${e.getCenterFreq(i.toShort())}",0).coerceIn(maxOf(-600,e.bandLevelRange[0].toInt()),minOf(600,e.bandLevelRange[1].toInt())).toShort())
   e.enabled=prefs.getBoolean("enabled",false);headroom()
  }.onFailure{effect?.release();effect=null;headroomChanged(0.0)}
 }
 private fun headroom(){val e=effect;var boost=0
  if(e?.enabled==true)for(i in 0 until e.numberOfBands.toInt())boost+=e.getBandLevel(i.toShort()).toInt().coerceAtLeast(0)
  headroomChanged(boost/100.0)
 }
 fun snapshot():JSONObject {
  ensure();val e=effect;val bands=JSONArray();val frequencies=JSONArray()
  if(e!=null)for(i in 0 until e.numberOfBands.toInt()){bands.put(e.getBandLevel(i.toShort())/100.0);frequencies.put(e.getCenterFreq(i.toShort())/1000.0)}
  val range=e?.bandLevelRange
  return JSONObject().put("enabled",e?.enabled?:false).put("bands",bands).put("frequencies",frequencies)
   .put("min",maxOf(-6.0,(range?.get(0)?:-600)/100.0)).put("max",minOf(6.0,(range?.get(1)?:600)/100.0)).put("supported",e!=null)
 }
 fun validate(value:JSONObject){
  ensure();val e=effect?:error("이 출력에서는 이퀄라이저를 지원하지 않습니다.")
  require(value.get("enabled") is Boolean)
  val bands=value.getJSONArray("bands");val range=e.bandLevelRange
  require(bands.length()==e.numberOfBands.toInt())
  for(i in 0 until bands.length()){val n=bands.getDouble(i);require(n.isFinite()&&n in maxOf(-6.0,range[0]/100.0)..minOf(6.0,range[1]/100.0))}
 }
 fun update(value:JSONObject){validate(value);val e=checkNotNull(effect);val old=e.properties
  try{val bands=value.getJSONArray("bands");for(i in 0 until bands.length())e.setBandLevel(i.toShort(),(bands.getDouble(i)*100).toInt().toShort());e.enabled=value.getBoolean("enabled");headroom()
   val edit=prefs.edit().putBoolean("enabled",e.enabled);for(i in 0 until bands.length())edit.putInt("band-${e.getCenterFreq(i.toShort())}",e.getBandLevel(i.toShort()).toInt());edit.apply()
  }catch(error:Exception){runCatching {e.properties=old;headroom()};throw error}
 }
 override fun close(){effect?.release();effect=null;headroomChanged(0.0)}
}
