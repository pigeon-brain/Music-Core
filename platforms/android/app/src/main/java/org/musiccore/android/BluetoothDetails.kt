package org.musiccore.android

import android.Manifest
import android.app.Activity
import android.bluetooth.BluetoothA2dp
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothProfile
import android.companion.AssociationInfo
import android.companion.AssociationRequest
import android.companion.BluetoothDeviceFilter
import android.companion.CompanionDeviceManager
import android.content.Context
import android.content.Intent
import android.content.IntentSender
import android.content.pm.PackageManager
import android.media.AudioDeviceInfo
import android.os.Build
import android.os.Handler
import android.os.Looper
import org.json.JSONArray
import org.json.JSONObject
import java.lang.reflect.InvocationTargetException

/** Optional user-approved codec inspection. No hidden-API exemptions or privileged grants. */
@Suppress("DEPRECATION")
class BluetoothDetails private constructor(private val context:Context) {
    @Volatile private var proxy:BluetoothA2dp?=null
    private var binding=false
    @Volatile var notice="근처 기기 권한과 기기 등록 후 코덱 조회를 시도합니다."
    private var currentAddress=""
    private var cached=JSONObject()
    private var cachedAt=0L
    private var associationStarted=0L
    private val manager get()=context.getSystemService(CompanionDeviceManager::class.java)
    fun permitted()=Build.VERSION.SDK_INT<31 || context.checkSelfPermission(Manifest.permission.BLUETOOTH_CONNECT)==PackageManager.PERMISSION_GRANTED
    private fun bind() {
        if(!permitted()||proxy!=null||binding)return
        binding=true
        Handler(Looper.getMainLooper()).post {
            try {
                val adapter=context.getSystemService(BluetoothManager::class.java)?.adapter
                binding=adapter?.getProfileProxy(context,object:BluetoothProfile.ServiceListener {
                    override fun onServiceConnected(profile:Int,value:BluetoothProfile){proxy=value as? BluetoothA2dp;binding=false;cachedAt=0}
                    override fun onServiceDisconnected(profile:Int){proxy=null;binding=false;cachedAt=0}
                },BluetoothProfile.A2DP)==true
            } catch(_:Exception){binding=false}
        }
    }
    private fun associations():Set<String> = runCatching {
        if(Build.VERSION.SDK_INT>=33)manager.myAssociations.mapNotNull {it.deviceMacAddress?.toString()?.uppercase()}.toSet()
        else manager.associations.map {it.uppercase()}.toSet()
    }.getOrDefault(emptySet())
    fun status():JSONObject {
        bind()
        val registered=associations()
        val devices=if(permitted()) runCatching {
            context.getSystemService(BluetoothManager::class.java)?.adapter?.bondedDevices.orEmpty().map {
                JSONObject().put("address",it.address).put("name",(it.name ?: "Bluetooth 기기").take(160)).put("registered",it.address.uppercase() in registered)
            }
        }.getOrDefault(emptyList()) else emptyList()
        return JSONObject().put("permission",permitted()).put("devices",JSONArray(devices))
            .put("message",notice).put("current",JSONObject(cached.toString()))
            .put("permission_settings",Build.VERSION.SDK_INT>=31)
    }
    fun invalidate(){cachedAt=0}
    fun associationFinished(){associationStarted=0;invalidate()}
    fun associated(address:String)=address.uppercase() in associations()
    fun forget(address:String) {
        if(Build.VERSION.SDK_INT>=33)manager.myAssociations.filter {it.deviceMacAddress?.toString().equals(address,true)}.forEach {manager.disassociate(it.id)}
        else if(associated(address))manager.disassociate(address)
        invalidate();notice="Music Core의 조회용 기기 등록을 해제했습니다. Bluetooth 페어링은 유지됩니다."
    }
    fun beginAssociation(activity:Activity,address:String,onChooser:(IntentSender)->Unit) {
        check(permitted()) {"근처 기기 권한을 먼저 허용하세요."}
        if(associationStarted>0&&android.os.SystemClock.elapsedRealtime()-associationStarted<120000){notice="열려 있는 시스템 기기 등록 화면에서 완료하거나 취소하세요.";return}
        check(context.getSystemService(BluetoothManager::class.java)?.adapter?.bondedDevices.orEmpty().any {it.address==address}) {"페어링된 기기를 선택하세요."}
        if(associated(address)){notice="이미 Music Core에 등록된 기기입니다.";return}
        val filter=BluetoothDeviceFilter.Builder().setAddress(address).build()
        notice="시스템 화면에서 선택한 기기의 등록을 승인하세요."
        associationStarted=android.os.SystemClock.elapsedRealtime()
        try {manager.associate(AssociationRequest.Builder().addDeviceFilter(filter).setSingleDevice(true).build(),object:CompanionDeviceManager.Callback(){
            override fun onDeviceFound(chooserLauncher:IntentSender){if(!activity.isDestroyed)onChooser(chooserLauncher)}
            override fun onAssociationPending(intentSender:IntentSender){if(!activity.isDestroyed)onChooser(intentSender)}
            override fun onAssociationCreated(info:AssociationInfo){associationFinished();notice="기기를 등록했습니다. 해당 기기로 재생하면 코덱 조회를 시도합니다."}
            override fun onFailure(error:CharSequence?){associationFinished();notice="기기 등록 실패 또는 취소. 기기 연결 상태를 확인하고 다시 시도하세요."}
        },Handler(Looper.getMainLooper()))}catch(_:Exception){associationFinished();notice="이 OS에서 기기 등록을 시작하지 못했습니다."}
    }
    fun observe(device:AudioDeviceInfo):JSONObject {
        if(!permitted())return detail("근처 기기 권한 필요")
        bind()
        if(PlaybackRoute.routeType(device.type)!="bluetooth")return JSONObject()
        // LE Audio and hearing aid profiles do not use A2DP codec APIs.
        if(device.type!=AudioDeviceInfo.TYPE_BLUETOOTH_A2DP)return detail("이 Bluetooth 출력은 A2DP 코덱 조회 대상이 아닙니다.")
        val address=if(Build.VERSION.SDK_INT>=28)device.address else ""
        if(!Regex("(?i)[0-9a-f]{2}(:[0-9a-f]{2}){5}").matches(address))return detail("실제 출력의 Bluetooth 주소를 확인할 수 없습니다.")
        if(!associated(address))return detail("출력 기기의 Music Core 연결 등록 필요")
        val now=android.os.SystemClock.elapsedRealtime()
        if(currentAddress==address&&now-cachedAt<4000)return JSONObject(cached.toString())
        currentAddress=address
        cached=try {
            val a2dp=proxy ?: return detail("Bluetooth 서비스 연결 중")
            val remote=a2dp.connectedDevices.singleOrNull {it.address.equals(address,true)} ?: return detail("출력 기기의 A2DP 연결을 확인할 수 없습니다.")
            // Ordinary reflection honors the OS non-SDK restrictions. Never unseal/exempt.
            val status=BluetoothA2dp::class.java.getMethod("getCodecStatus",BluetoothDevice::class.java).invoke(a2dp,remote)
                ?: return detail("연결 코덱 정보가 아직 없습니다.")
            val config=status.javaClass.getMethod("getCodecConfig").invoke(status) ?: return detail("연결 코덱 설정이 없습니다.")
            decode(config)
        } catch(error:Throwable) {
            when(val cause=if(error is InvocationTargetException)error.targetException else error) {
                is SecurityException->detail("OS가 코덱 조회를 허용하지 않았습니다. 기기 등록과 권한을 확인하세요.")
                is ReflectiveOperationException,is LinkageError->detail("이 OS에서 코덱 조회 API에 접근할 수 없습니다.")
                else->detail("코덱 조회 실패 · 현재 출력 정보는 계속 사용합니다.")
            }
        }
        cachedAt=now
        return JSONObject(cached.toString())
    }
    companion object {
        const val PERMISSION=6201
        const val ASSOCIATION=6202
        @Volatile private var instance:BluetoothDetails?=null
        fun get(context:Context):BluetoothDetails=instance ?: synchronized(this){instance ?: BluetoothDetails(context.applicationContext).also {instance=it}}
        fun detail(message:String)=JSONObject().put("bluetooth_status",message)
        internal fun oneRate(mask:Int)=mapOf(1 to 44100,2 to 48000,4 to 88200,8 to 96000,16 to 176400,32 to 192000)[mask]
        internal fun decode(config:Any):JSONObject {
            fun number(name:String)=(config.javaClass.getMethod(name).invoke(config) as Number).toInt()
            val name=runCatching {config.javaClass.getMethod("getCodecName").invoke(config) as String}.getOrElse {"코덱 #${number("getCodecType")}"}
            val result=detail("OS 코덱 구성 조회 성공 · 실제 링크 비트레이트 미측정").put("bluetooth_codec",name.take(64))
            oneRate(number("getSampleRate"))?.let {result.put("bluetooth_sample_rate",it)}
            mapOf(1 to 16,2 to 24,4 to 32)[number("getBitsPerSample")]?.let {result.put("bluetooth_bit_depth",it)}
            return result
        }
    }
}
