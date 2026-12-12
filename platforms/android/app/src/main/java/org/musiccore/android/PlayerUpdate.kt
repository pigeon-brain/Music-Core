package org.musiccore.android

import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import kotlinx.coroutines.*
import okhttp3.Request
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.security.MessageDigest
import java.util.concurrent.TimeUnit

/** Private scoped download. Android confirms an in-place installation; it
 * owns signature enforcement and preserves this package's existing data. */
internal class PlayerUpdate(private val activity:Activity,private val profiles:ConnectionProfiles):AutoCloseable {
    private val scope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
    private val root=File(activity.cacheDir,"player-update").apply {mkdirs()}
    private val apk=File(root,"update.apk")
    private val receipt=File(root,"candidate.json")
    private val http=CoreHttp.defaultClient().newBuilder().readTimeout(30,TimeUnit.SECONDS).callTimeout(15,TimeUnit.MINUTES).build()
    private var state=JSONObject().put("phase","idle").put("percent",0)
    private var ready:JSONObject?=null
    private var job:Job?=null
    private var call:okhttp3.Call?=null
    private var installing=false
    init {job=scope.launch {
        val row=withContext(Dispatchers.IO) {
            File(root,"update.part").delete();File(root,"candidate.part").delete()
            val saved=try {
                if(receipt.length() in 1..4096)JSONObject(receipt.readText()).takeUnless {verify(apk,it,allowInstalled=true)} else null
            } catch(e:CancellationException){throw e}
            catch(_:Exception){null}
            if(saved==null)clearCandidate()
            saved
        }
        if(row!=null){ready=row;state=updateState("ready",100,row.getString("version"))}
    }}
    private fun updateState(phase:String,percent:Long,version:String,message:String?=null)=
        JSONObject().put("phase",phase).put("percent",percent).put("version",version).put("message",message)
    private fun clearCandidate(){apk.delete();receipt.delete()}
    fun snapshot()=JSONObject(state.toString())
    fun download(version:String):JSONObject {
        if(installing||job?.isActive==true)return snapshot()
        if(state.optString("phase")=="ready"&&ready?.optString("version")==version)return snapshot()
        require(Regex("(0|[1-9]\\d*)\\.(0|[1-9]\\d*)\\.(0|[1-9]\\d*)").matches(version))
        state=updateState("downloading",0,version)
        job=scope.launch {
            val temporary=File(root,"update.part")
            try {
                val (origin,token)=profiles.updateConnection()
                val feed=CoreHttp.shared.playerUpdateFeed(origin,token)
                require(feed.getBoolean("published")&&feed.getString("version")==version&&feed.getBoolean("installable")) {"업데이트를 다시 확인하세요."}
                val row=JSONObject(feed.getJSONObject("installers").getJSONObject("android").toString()).put("version",version)
                require(row.getString("name")=="MusicCore-$version-dev.apk")
                val bytes=row.getLong("bytes");require(bytes in 1..1_000_000_000)
                require(Regex("[a-f0-9]{64}").matches(row.getString("sha256")))
                withContext(Dispatchers.IO) {
                    val request=Request.Builder().url("$origin/api/player-updates/files/$version/${row.getString("name")}")
                        .apply {if(token.isNotBlank())header("Authorization","Bearer $token")}.build()
                    val active=http.newCall(request);call=active
                    active.execute().use {response->
                        require(response.code==200) {"설치 파일을 받지 못했습니다."}
                        val body=response.body ?: error("설치 파일이 비어 있습니다.")
                        require(body.contentLength()==-1L||body.contentLength()==bytes)
                        var received=0L
                        body.byteStream().use {input->FileOutputStream(temporary).use {output->
                            val buffer=ByteArray(65536)
                            while(true) {ensureActive();val count=input.read(buffer);if(count<0)break
                                received+=count;require(received<=bytes);output.write(buffer,0,count)
                                withContext(Dispatchers.Main){state=updateState("downloading",received*100/bytes,version)}
                            }
                            output.fd.sync()
                        }}
                        require(received==bytes)
                    }
                    verify(temporary,row)
                    val journal=File(root,"candidate.part");FileOutputStream(journal).use {it.write(row.toString().toByteArray());it.fd.sync()}
                    android.system.Os.rename(temporary.absolutePath,apk.absolutePath)
                    android.system.Os.rename(journal.absolutePath,receipt.absolutePath)
                }
                ready=row;state=updateState("ready",100,version)
            } catch(e:CancellationException){throw e}
            catch(_:Exception) {state=updateState("error",0,version,"업데이트를 받거나 서명을 확인하지 못했습니다. 기존 앱은 유지됩니다.")}
            finally {call=null;temporary.delete();File(root,"candidate.part").delete()}
        }
        return snapshot()
    }
    @Suppress("DEPRECATION")
    private fun verify(file:File,row:JSONObject,allowInstalled:Boolean=false):Boolean {
        require(file.isFile&&file.length()==row.getLong("bytes"))
        val hash=MessageDigest.getInstance("SHA-256");file.inputStream().use {input->val buffer=ByteArray(65536);while(true){val n=input.read(buffer);if(n<0)break;hash.update(buffer,0,n)}}
        require(hash.digest().joinToString(""){"%02x".format(it)}==row.getString("sha256"))
        val pm=activity.packageManager
        val flags=if(Build.VERSION.SDK_INT>=28)PackageManager.GET_SIGNING_CERTIFICATES else PackageManager.GET_SIGNATURES
        val archive=pm.getPackageArchiveInfo(file.absolutePath,flags) ?: error("APK를 확인하지 못했습니다.")
        val installed=pm.getPackageInfo(activity.packageName,flags)
        require(archive.packageName==activity.packageName&&archive.versionName==row.getString("version")+"-dev")
        val next=if(Build.VERSION.SDK_INT>=28)archive.longVersionCode else archive.versionCode.toLong()
        val current=if(Build.VERSION.SDK_INT>=28)installed.longVersionCode else installed.versionCode.toLong()
        require(allowInstalled||next>current)
        val a=if(Build.VERSION.SDK_INT>=28)archive.signingInfo?.apkContentsSigners else archive.signatures
        val b=if(Build.VERSION.SDK_INT>=28)installed.signingInfo?.apkContentsSigners else installed.signatures
        require(!a.isNullOrEmpty()&&!b.isNullOrEmpty()&&a.map {it.toCharsString()}.toSet()==b.map {it.toCharsString()}.toSet()) {"기존 앱과 서명이 다릅니다."}
        return next<=current
    }
    suspend fun install(expectedVersion:String?=null):JSONObject {
        val row=ready ?: error("업데이트를 먼저 받으세요.")
        check(!installing&&job?.isActive!=true) {"업데이트 작업이 진행 중입니다."}
        val version=row.getString("version")
        check(state.getString("phase")=="ready"&&(expectedVersion==null||expectedVersion==version)) {"업데이트를 다시 확인하세요."}
        installing=true
        try {
            val verified=withContext(Dispatchers.IO){
                try {verify(apk,row);true}
                catch(e:CancellationException){throw e}
                catch(_:Exception){clearCandidate();false}
            }
            if(!verified){
                ready=null
                state=updateState("error",0,version,"저장된 업데이트 파일을 확인하지 못했습니다. 업데이트를 다시 다운로드하세요.")
                return snapshot()
            }
            if(Build.VERSION.SDK_INT>=26&&!activity.packageManager.canRequestPackageInstalls()) {
                activity.startActivity(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,Uri.parse("package:${activity.packageName}")))
                return snapshot().put("permissionRequired",true)
            }
            val uri=FileProvider.getUriForFile(activity,"${activity.packageName}.player-update",apk)
            activity.startActivity(Intent(Intent.ACTION_VIEW).setDataAndType(uri,"application/vnd.android.package-archive").addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
            return snapshot().put("installerOpened",true)
        } finally {
            installing=false
        }
    }
    override fun close(){call?.cancel();scope.cancel()}
}
