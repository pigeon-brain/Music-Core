package org.musiccore.android

import android.content.Context
import android.media.AudioDeviceInfo
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioTrack
import android.net.ConnectivityManager
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.audio.DefaultAudioSink
import org.json.JSONObject
import java.lang.ref.WeakReference

/** Observe the AudioTrack used by Media3. Never infer the active route from paired devices. */
@UnstableApi
@Suppress("DEPRECATION") // Public Media3 1.10.1 hook; no Android hidden API/reflection.
open class PlaybackRoute(private val context:Context) {
    @Volatile private var track=WeakReference<AudioTrack>(null)
    private var lastDevice:AudioDeviceInfo?=null
    val renderers=object:DefaultRenderersFactory(context) {
        override fun buildAudioSink(context:Context,enableFloatOutput:Boolean,enableAudioOutputPlaybackParams:Boolean):AudioSink =
            DefaultAudioSink.Builder(context).setEnableFloatOutput(enableFloatOutput)
                .setEnableAudioOutputPlaybackParameters(enableAudioOutputPlaybackParams)
                .setAudioTrackProvider {config,attributes,sessionId,trackContext->
                    DefaultAudioSink.AudioTrackProvider.DEFAULT.getAudioTrack(config,attributes,sessionId,trackContext).also {track=WeakReference(it)}
                }.build()
    }.apply {setEnableAudioFloatOutput(true)}
    open fun snapshot(profileId:String):JSONObject {
        val network=runCatching {
            val manager=context.getSystemService(ConnectivityManager::class.java)
            if(manager.activeNetwork==null) "unknown" else if(manager.isActiveNetworkMetered) "metered" else "unmetered"
        }.getOrDefault("unknown")
        val value=JSONObject().put("profile_id",profileId).put("network",network).put("route","unknown").put("route_verified",false).put("platform","android")
        val active=track.get() ?: return value
        return runCatching {
            if(active.state!=AudioTrack.STATE_INITIALIZED) return value
            val routed=active.routedDevice
            if(routed!=null) lastDevice=routed
            val device=routed ?: lastDevice?.takeIf {previous->
                context.getSystemService(AudioManager::class.java).getDevices(AudioManager.GET_DEVICES_OUTPUTS).any {it.id==previous.id}
            }
            device?.let {
                value.put("route",routeType(it.type)).put("device_name",it.productName.toString().take(160)).put("route_verified",true)
                // An empty list means arbitrary rates; it does not establish a numeric ceiling.
                it.sampleRates.filter {rate->rate in 8000..768000}.maxOrNull()?.let {rate->value.put("max_sample_rate",rate)}
                if(routeType(it.type)=="bluetooth") {
                    val details=BluetoothDetails.get(context).observe(it)
                    details.keys().forEach {key->value.put(key,details.get(key))}
                }
            }
            active.sampleRate.takeIf {it in 8000..768000}?.let {value.put("pcm_sample_rate",it)}
            value.put("pcm_encoding",encoding(active.audioFormat))
            value
        }.getOrDefault(value)
    }
    fun clear() {track=WeakReference(null);lastDevice=null}
    companion object {
        fun routeType(type:Int)=when(type) {
            AudioDeviceInfo.TYPE_BLUETOOTH_A2DP,AudioDeviceInfo.TYPE_BLUETOOTH_SCO,
            AudioDeviceInfo.TYPE_BLE_HEADSET,AudioDeviceInfo.TYPE_BLE_SPEAKER,AudioDeviceInfo.TYPE_HEARING_AID->"bluetooth"
            AudioDeviceInfo.TYPE_USB_DEVICE,AudioDeviceInfo.TYPE_USB_HEADSET,AudioDeviceInfo.TYPE_USB_ACCESSORY->"usb"
            AudioDeviceInfo.TYPE_WIRED_HEADSET,AudioDeviceInfo.TYPE_WIRED_HEADPHONES,AudioDeviceInfo.TYPE_LINE_ANALOG,AudioDeviceInfo.TYPE_LINE_DIGITAL->"wired"
            AudioDeviceInfo.TYPE_BUILTIN_SPEAKER,AudioDeviceInfo.TYPE_BUILTIN_EARPIECE,AudioDeviceInfo.TYPE_BUILTIN_SPEAKER_SAFE->"speaker"
            AudioDeviceInfo.TYPE_HDMI,AudioDeviceInfo.TYPE_HDMI_ARC,AudioDeviceInfo.TYPE_HDMI_EARC->"hdmi"
            else->"unknown"
        }
        fun encoding(type:Int)=when(type) {
            AudioFormat.ENCODING_PCM_8BIT->"PCM 8 bit"
            AudioFormat.ENCODING_PCM_16BIT->"PCM 16 bit"
            AudioFormat.ENCODING_PCM_24BIT_PACKED->"PCM 24 bit"
            AudioFormat.ENCODING_PCM_32BIT->"PCM 32 bit"
            AudioFormat.ENCODING_PCM_FLOAT->"PCM float 32 bit"
            else->"OS encoding $type"
        }
        fun policyKey(value:JSONObject,previous:JSONObject?=null):String {
            // AudioTrack can disappear while Media3 rebuilds the decoder. Only a
            // verified replacement establishes a new route; report raw telemetry separately.
            val route=if(!value.optBoolean("route_verified") && previous?.optBoolean("route_verified")==true) previous else value
            return listOf(value.optString("network"),route.optString("route"),route.optBoolean("route_verified"),
                route.opt("max_sample_rate"),route.opt("os_sample_rate"),value.opt("max_stream_kbps")).joinToString("|")
        }
        fun streamProfileKey(stream:JSONObject?):String {
            val profile=stream?.optJSONObject("profile") ?: return "original"
            return listOf("codec","kbps","sample_rate","bit_depth","channels").joinToString("|") {profile.opt(it)?.toString() ?: ""}
        }
    }
}
