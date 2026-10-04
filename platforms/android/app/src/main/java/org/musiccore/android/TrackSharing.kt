package org.musiccore.android

import android.app.Activity
import android.content.Intent
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import okhttp3.Request
import org.json.JSONObject
import java.io.File
import java.util.concurrent.TimeUnit

/** Streams one original into a bounded cache; grants read access only to the selected receiver. */
internal class TrackSharing(private val activity:Activity,private val api:CoreApi,private val profiles:ConnectionProfiles){
 private val root=File(activity.cacheDir,"shared-track")
 private var busy=false
 init {root.listFiles()?.filter {it.name.endsWith(".partial")||System.currentTimeMillis()-it.lastModified()>24*60*60*1000}?.forEach {it.delete()}}
 suspend fun share(body:JSONObject):JSONObject {
  check(!busy){"앞선 파일 공유를 처리 중입니다."}
  val id=body.getString("id");val name=body.getString("filename")
  require(id.isNotBlank()&&id.length<=4096&&name.length in 1..200&&name.none {it<' '||it in "<>:\"/\\|?*"})
  val scope=profiles.current();val secret=profiles.credential();val row=profiles.transportRow();val direct=profiles.direct();val base=api.base
  val partial=File(root,"download.partial")
  busy=true
  try {
   val target=withContext(Dispatchers.IO){
    check(root.exists()||root.mkdirs());val limit=512L*1024*1024
    val query=if(profiles.subsonic())SubsonicTransport.request(row,secret,"download",JSONObject().put("id",id))
     else Request.Builder().url(base+"/api/assets/"+android.net.Uri.encode(id)+"/stream").header("Authorization","Bearer $secret")
    val client=SubsonicTransport.client(row).newBuilder().readTimeout(60,TimeUnit.SECONDS).callTimeout(90,TimeUnit.SECONDS).build()
    val response=if(profiles.source())SourceTransport.openMedia(row,secret,checkNotNull(body.optJSONObject("spec")){"소스 원본 주소가 없습니다."}) else client.newCall(query.build()).execute()
    response.use {response->
     require(response.isSuccessful){"원본 파일을 가져오지 못했습니다 (${response.code})."}
     val data=response.body?:error("빈 음원 파일");require(data.contentLength()<=limit){"파일 공유는 512MiB까지 지원합니다."}
     var bytes=0L;data.byteStream().use {input->partial.outputStream().use {out->val buffer=ByteArray(65536)
      while(true){currentCoroutineContext().ensureActive();val n=input.read(buffer);if(n<0)break;bytes+=n;require(bytes<=limit){"파일 공유는 512MiB까지 지원합니다."};out.write(buffer,0,n)};out.fd.sync()
     }}
     require(bytes>0&&(data.contentLength()<0||bytes==data.contentLength())){"음원 다운로드가 완료되지 않았습니다."}
    }
    check(scope==profiles.current()){"서버 연결이 변경됐습니다."}
    root.listFiles()?.filter {it!=partial}?.forEach {check(it.delete())}
    val file=File(root,name);check(partial.renameTo(file));file
   }
   check(scope==profiles.current()){"서버 연결이 변경됐습니다."}
   val uri=FileProvider.getUriForFile(activity,activity.packageName+".shared-track",target)
   val intent=Intent(Intent.ACTION_SEND).setType("audio/*").putExtra(Intent.EXTRA_STREAM,uri).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
   intent.clipData=android.content.ClipData.newRawUri("음원",uri)
   activity.startActivity(Intent.createChooser(intent,"음원 파일 공유"));return JSONObject().put("shared",true)
  }finally{partial.delete();busy=false}
 }
}
