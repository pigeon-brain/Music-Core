package org.musiccore.android

import android.Manifest
import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.content.SharedPreferences
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.webkit.WebResourceRequest
import android.webkit.WebResourceError
import android.webkit.WebView
import android.webkit.WebViewClient
import android.webkit.WebChromeClient
import android.webkit.ValueCallback
import android.widget.EditText
import android.widget.Toast
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import org.json.JSONObject
import kotlinx.coroutines.*

/** Hosts the shared Controller. No Android copies of catalog/playlist screens. */
class MainActivity: Activity() {
    private lateinit var web: WebView
    private var controllerBack: ControllerBack? = null
    private lateinit var api: CoreApi
    private lateinit var profiles:ConnectionProfiles
    private var controllerFailed = false
    private val controllerScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val controllerCalls = ControllerCalls(controllerScope)
    private var outputEvents:Job?=null
    private val appVolumeChanged=SharedPreferences.OnSharedPreferenceChangeListener {_,key->
        if(key=="app_volume"&&::web.isInitialized)web.evaluateJavascript("window.dispatchEvent(new Event('music-core-app-volume-changed'));",null)
    }
    private lateinit var sharing:TrackSharing
    private lateinit var playerUpdate:PlayerUpdate
    private lateinit var documents:PlaylistDocuments
    private var coverSelection:ValueCallback<Array<Uri>>?=null
    private var coverRequest=62000
    private fun cancelCoverSelection(){coverSelection?.onReceiveValue(null);coverSelection=null}
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        api = CoreApi(this)
        documents=PlaylistDocuments(this,controllerScope,{"${api.base}|${api.userId}|${CoreApi.token}"}){intent,code->startActivityForResult(intent,code)}
        profiles=ConnectionProfiles(this,api)
        playerUpdate=PlayerUpdate(this,profiles)
        sharing=TrackSharing(this,api,profiles)
        runCatching {CoreApi.token=if(profiles.direct())"" else profiles.credential()}
        openController()
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED)
            requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 10)
    }

    private fun openController() {
        val pageOrigin=if(profiles.current().isNotBlank())ConnectionProfiles.PLAYER else ConnectionProfiles.SETUP
        web = WebView(this)
        web.settings.javaScriptEnabled = true
        web.settings.domStorageEnabled = true
        web.settings.allowFileAccess = false
        // Only user-selected content URIs are granted by the image document picker.
        web.settings.allowContentAccess = true
        web.settings.mixedContentMode = android.webkit.WebSettings.MIXED_CONTENT_NEVER_ALLOW
        web.settings.mediaPlaybackRequiresUserGesture = true
        web.settings.setSupportMultipleWindows(false)
        WebView.setWebContentsDebuggingEnabled(BuildConfig.DEBUG)
        val resources = ControllerResources(this, api)
        web.webChromeClient=object:WebChromeClient(){
            override fun onShowFileChooser(view:WebView,callback:ValueCallback<Array<Uri>>,params:FileChooserParams):Boolean {
                if(view.url?.startsWith(pageOrigin+"/")!=true || params.mode!=FileChooserParams.MODE_OPEN ||
                    params.acceptTypes.none {it in setOf("image/jpeg","image/png","image/webp","image/*")})return false
                if(coverRequest>=65000)return false
                cancelCoverSelection();coverSelection=callback;coverRequest++
                val intent=Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("image/*")
                    .putExtra(Intent.EXTRA_MIME_TYPES,arrayOf("image/jpeg","image/png","image/webp"))
                try{startActivityForResult(intent,coverRequest)}catch(_:Exception){cancelCoverSelection()}
                return true
            }
        }
        web.webViewClient = object: WebViewClient() {
            override fun onPageStarted(view:WebView,url:String?,favicon:android.graphics.Bitmap?) {documents.cancel();cancelCoverSelection()}
            override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest) = resources.intercept(request)
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                val url = request.url
                return url.scheme != "https" || "${url.scheme}://${url.authority}" != pageOrigin
            }
            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (!request.isForMainFrame) return
                controllerFailed = true
                if (BuildConfig.DEBUG) android.util.Log.d("CoreConnection", "Main document error ${error.errorCode}")
                view.loadDataWithBaseURL(pageOrigin + "/", """<!doctype html><html lang="ko"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Music Core</title>
                    <body style="font:16px sans-serif;padding:32px;line-height:1.6"><h1>Core 연결 안 됨</h1><p>네트워크 연결과 서버 상태를 확인하세요.</p>
                    <a href="${api.base}/">다시 연결</a></body></html>""".trimIndent(), "text/html", "UTF-8", null)
            }
        }
        check(WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)) { "Android System WebView 업데이트가 필요합니다." }
        WebViewCompat.addWebMessageListener(web, "MusicCoreNativeBridge", setOf(pageOrigin)) { _, message, origin, mainFrame, reply ->
            if (!mainFrame || origin.toString().trimEnd('/') != pageOrigin) return@addWebMessageListener
            val request = runCatching { JSONObject(message.data ?: "") }.getOrNull() ?: return@addWebMessageListener
            val id = request.optString("id")
            fun respond(value: Any) { reply.postMessage(JSONObject().put("id", id).put("result", value).toString()) }
            try {
                val action=request.getString("action")
                require(pageOrigin!=ConnectionProfiles.SETUP || action=="connections")
                when (action) {
                    "connections" -> {
                        val body=request.getJSONObject("body")
                        controllerScope.launch {
                            try {
                                when(body.getString("action")) {
                                    "list"->respond(profiles.list())
                                    "player-updates"->{respond(profiles.playerUpdates())}
                                    "player-update-state"->respond(playerUpdate.snapshot())
                                    "player-update-download"->respond(playerUpdate.download(body.getString("version")))
                                    "player-update-install"->respond(playerUpdate.install(body.optString("version").ifEmpty { null }))
                                    "playback-preferences"->respond(PreviousTrackPolicy(this@MainActivity).update(body))
                                    "auto-volume-settings"->respond(PlaybackAutoVolume.settings(this@MainActivity,!profiles.direct()))
                                    "auto-volume"->{
                                        val saved=PlaybackAutoVolume.update(this@MainActivity,body,!profiles.direct())
                                        CorePlaybackService.refreshAutoVolume()
                                        respond(saved)
                                    }
                                    "replay-gain-settings"->respond(PlaybackGain.settings(this@MainActivity))
                                    "gain-output"->respond((if(profiles.direct())DirectPlaybackService.gainOutput() else CorePlaybackService.gainOutput()) ?: JSONObject.NULL)
                                    "replay-gain"->{val saved=PlaybackGain.update(this@MainActivity,body);CorePlaybackService.refreshGain();DirectPlaybackService.refreshGain();respond(saved)}
                                    "context"->respond(profiles.context() ?: JSONObject.NULL)
                                    "configuration"->respond(withContext(Dispatchers.IO) {profiles.configuration(body.getString("id"))})
                                    "certificate-select"->{val selected=kotlinx.coroutines.suspendCancellableCoroutine<String?> {waiter->
                                        android.security.KeyChain.choosePrivateKeyAlias(this@MainActivity,{alias->if(waiter.isActive)waiter.resumeWith(Result.success(alias))},null,null,null,-1,null)
                                    };respond(if(selected==null)JSONObject().put("cancelled",true) else JSONObject().put("alias",selected).put("name",selected))}
                                    "credential"->respond(JSONObject().put("token",if(profiles.direct())"" else profiles.credential()))
                                    "subsonic-request"->{
                                        require(profiles.subsonic())
                                        val scope=profiles.current()
                                        require(!body.has("connection_id") || body.getString("connection_id")==scope){"음악 소스 연결이 변경됐습니다."}
                                        val row=profiles.transportRow();val secret=profiles.credential()
                                        val result=withContext(Dispatchers.IO){SubsonicTransport.json(row,secret,body.getString("endpoint"),body.optJSONObject("params") ?: JSONObject())}
                                        require(scope==profiles.current()){"음악 소스 연결이 변경됐습니다."}
                                        respond(result)
                                    }
                                    "source-request"->{require(profiles.source());val scope=profiles.current();val row=profiles.transportRow();val secret=profiles.credential();val spec=body.optJSONObject("spec") ?: body.optJSONObject("request") ?: body
                                        val result=withContext(Dispatchers.IO){SourceTransport.exchange(row,secret,spec)};require(scope==profiles.current()){ "소스 연결이 변경됐습니다." };respond(result)}
                                    "save"->respond(withContext(Dispatchers.IO) {profiles.add(body)})
                                    "remove"->{profiles.remove(body.getString("id"));respond(JSONObject().put("removed",true))}
                                    "select"->{
                                        val target=body.getString("id");profiles.item(target);profiles.credential(target)
                                        controllerCalls.cancelAll();documents.cancel()
                                        val currentJob=currentCoroutineContext()[Job]
                                        controllerScope.coroutineContext[Job]?.children?.filter {it!==currentJob}?.toList()?.forEach {it.cancelAndJoin()}
                                        // Complete service teardown before changing the global origin/token.
                                        CorePlaybackService.disconnectForServerChange()
                                        stopService(Intent(this@MainActivity,CorePlaybackService::class.java))
                                        DirectPlaybackService.disconnect()
                                        stopService(Intent(this@MainActivity,DirectPlaybackService::class.java))
                                        profiles.select(target);respond(JSONObject().put("selected",true));recreate()
                                    }
                                    else->error("지원하지 않는 연결 작업")
                                }
                            } catch(e:Exception) {reply.postMessage(JSONObject().put("id",id).put("status",(e as? CoreApi.Failure)?.status ?: 0).put("error",e.message ?: "연결 설정 실패").toString())}
                        }
                    }
                    "screen-awake" -> {
                        val active=request.getJSONObject("body").getBoolean("active")
                        web.keepScreenOn=active
                        respond(JSONObject().put("active",active))
                    }
                    "playback-options" -> respond(if(profiles.direct())DirectPlaybackService.playbackOptions(request.optJSONObject("body")) else CorePlaybackService.playbackOptions(request.optJSONObject("body")))
                    "volume" -> {
                        val body = request.optJSONObject("body")
                        if (body != null && body.has("value")) {
                            PlaybackGain.setAppVolume(this,body.getDouble("value"))
                            CorePlaybackService.refreshGain()
                            DirectPlaybackService.refreshGain()
                        }
                        respond(JSONObject().put("value",PlaybackGain.appVolume(this)).put("max",100).put("fixed",false))
                    }
                    "capabilities" -> respond(JSONObject().put("documents",true).put("state_import_documents",true).put("bluetooth_details",true))
                    "open-external" -> {
                        val address=request.getJSONObject("body").getString("url")
                        require(address.length<=2048)
                        val uri=java.net.URI(address)
                        require(uri.scheme=="https"&&!uri.host.isNullOrBlank()&&uri.userInfo==null){"HTTPS 링크만 열 수 있습니다."}
                        startActivity(Intent(Intent.ACTION_VIEW,android.net.Uri.parse(address)))
                        respond(JSONObject().put("opened",true))
                    }
                    "share-text" -> {
                        val text=request.getJSONObject("body").getString("text");require(text.length<=2000)
                        startActivity(Intent.createChooser(Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT,text),"곡 정보 공유"))
                        respond(JSONObject().put("shared",true))
                    }
                    "share-file" -> controllerScope.launch {try{respond(sharing.share(request.getJSONObject("body")))}catch(e:Exception){reply.postMessage(JSONObject().put("id",id).put("error",e.message?:"파일 공유 실패").toString())}}
                    "bluetooth-status" -> respond(BluetoothDetails.get(this).status())
                    "bluetooth-permission" -> {
                        val bluetooth=BluetoothDetails.get(this)
                        if(Build.VERSION.SDK_INT>=31&&!bluetooth.permitted())requestPermissions(arrayOf(Manifest.permission.BLUETOOTH_CONNECT),BluetoothDetails.PERMISSION)
                        respond(bluetooth.status())
                    }
                    "bluetooth-associate" -> {
                        val bluetooth=BluetoothDetails.get(this)
                        bluetooth.beginAssociation(this,request.getJSONObject("body").getString("address")) {sender->
                            runCatching {startIntentSenderForResult(sender,BluetoothDetails.ASSOCIATION,null,0,0,0)}
                                .onFailure {bluetooth.associationFinished();bluetooth.notice="기기 등록 화면을 열지 못했습니다."}
                        }
                        respond(bluetooth.status())
                    }
                    "bluetooth-forget" -> {
                        val bluetooth=BluetoothDetails.get(this)
                        bluetooth.forget(request.getJSONObject("body").getString("address"));respond(bluetooth.status())
                    }
                    "bluetooth-settings" -> {
                        startActivity(Intent(android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS,Uri.parse("package:$packageName")))
                        respond(JSONObject().put("opened",true))
                    }
                    "bluetooth-system-settings" -> {
                        startActivity(Intent(android.provider.Settings.ACTION_BLUETOOTH_SETTINGS))
                        respond(JSONObject().put("opened",true))
                    }
                    "document-open", "document-save" -> documents.start(id,if(request.getString("action")=="document-save")request.getJSONObject("body") else null,
                        {respond(it)},{failure->reply.postMessage(JSONObject().put("id",id).put("error",failure).toString())})
                    "document-import" -> documents.start(id,null,{respond(it)},{failure->reply.postMessage(JSONObject().put("id",id).put("error",failure).toString())},16*1024*1024)
                    "document-settings-open" -> documents.start(id,null,{respond(it)},{failure->reply.postMessage(JSONObject().put("id",id).put("error",failure).toString())},16384)
                    "cancel-document" -> documents.cancel(request.getJSONObject("body").getString("request_id"))
                    "continuity-exit" -> controllerScope.launch {
                        try{respond(CorePlaybackService.exitContinuity())}
                        catch(cancelled:CancellationException){throw cancelled}
                        catch(failure:Exception){
                            reply.postMessage(JSONObject().put("id",id).put("status",(failure as? CoreApi.Failure)?.status ?: 0)
                                .put("error",failure.message ?: "Core 상태를 확인할 수 없습니다.").toString())
                        }
                    }
                    "api" -> {
                        require(!profiles.direct()) {"직접 연결에서는 Core API를 사용하지 않습니다."}
                        val body = request.getJSONObject("body")
                        if(CoreApi.token!=body.optString("token"))documents.cancel()
                        CoreApi.token = body.optString("token")
                        val transport=CorePlaybackService.controllerCommand(body.getString("path"),body.optString("method","GET"),body.optJSONObject("body"))
                        controllerCalls.start(id, body.getString("path"), body.optString("method", "GET")) {
                            try {
                                val local=CorePlaybackService.continuityRequest(body.getString("path"),body.optString("method","GET"),body.optJSONObject("body"))
                                val result=if(local!=null&&body.getString("path").substringBefore("?")=="/playback/sessions")local.getJSONArray("items")
                                    else local ?: api.exchange(body.getString("path"), body.optString("method", "GET"), body.optJSONObject("body"))
                                transport?.invoke((result as? JSONObject)?.optJSONObject("session"))
                                respond(result)
                            }
                            catch (cancelled: CancellationException) {transport?.invoke(null);throw cancelled}
                            catch (failure: Exception) {
                                transport?.invoke(null)
                                reply.postMessage(JSONObject().put("id",id).put("status",(failure as? CoreApi.Failure)?.status ?: 0)
                                    .put("error", if (failure is CoreApi.Failure) failure.message else "Core 연결을 확인하세요.").toString())
                            }
                        }
                    }
                    "cancel-api" -> controllerCalls.cancel(request.getJSONObject("body").getString("request_id"))
                    "hello" -> {
                        if(profiles.direct()) {respond(JSONObject().put("clientId",api.clientId).put("sessionId",profiles.current()).put("platform","android"));return@addWebMessageListener}
                        if(CoreApi.token!=(request.optJSONObject("body")?.optString("token") ?: ""))documents.cancel()
                        CoreApi.token = request.optJSONObject("body")?.optString("token") ?: ""
                        respond(JSONObject().put("clientId", api.clientId).put("sessionId", api.sessionId).put("platform", "android"))
                    }
                    "direct-status" -> {require(profiles.direct());val snapshot=DirectPlaybackService.snapshot(profiles.current())
                        DirectJournal(this).use {journal->snapshot.put("history",journal.events(profiles.current(),true)).put("pending",journal.pending(profiles.current()));if(!snapshot.optBoolean("active")&&request.optJSONObject("body")?.optBoolean("include_saved",true)!=false)snapshot.put("saved",journal.queue(profiles.current()) ?: JSONObject.NULL)}
                        if(!snapshot.has("context"))snapshot.put("context",PlaybackRoute(this).snapshot(profiles.current()));respond(snapshot)}
                    "direct-history-ack" -> {require(profiles.direct());DirectJournal(this).use {it.ack(profiles.current(),request.getJSONObject("body").getJSONArray("ids"),true)};respond(JSONObject().put("accepted",true))}
                    "direct-history-sync" -> {require(profiles.subsonic()){ "이 소스의 서버 이력 동기화는 지원하지 않습니다." };DirectSyncWorker.schedule(this,profiles.current());respond(JSONObject().put("scheduled",true))}
                    "direct-update" -> {
                        require(profiles.direct())
                        val body=request.getJSONObject("body");require(body.getString("id")==profiles.current())
                        val applied=DirectPlaybackService.updateIfRunning(body)
                        if(!applied){require(body.optJSONArray("queue")!=null){"재생목록을 다시 불러와야 합니다."};startService(Intent(this,DirectPlaybackService::class.java).putExtra("command_key",ServiceCommands.put("update",body)))}
                        respond(JSONObject().put("accepted",true).put("applied",applied))
                    }
                    "direct-stop" -> {DirectPlaybackService.disconnect();respond(JSONObject().put("stopped",true))}
                    "direct-offline-network" -> respond(JSONObject().put("network",playbackNetwork(this)))
                    "direct-download", "direct-trim", "direct-prune", "direct-media-available" -> controllerScope.launch {
                        try{require(profiles.direct());val body=request.getJSONObject("body")
                            respond(withContext(Dispatchers.IO){
                                val connection=body.optString("connection_id")
                                require(connection.isEmpty()||connection==profiles.current()) {"소스 연결이 변경됐습니다."}
                                val files=DirectMediaFiles(this@MainActivity,profiles)
                                when(action){
                                    "direct-download"->files.download(body.getString("id"),body.getLong("max_bytes"),body.optJSONObject("spec"),body.optBoolean("unmetered"),connection,
                                        body.optString("cache_key",body.getString("id")),if(body.has("expected_bytes"))body.getLong("expected_bytes") else null)
                                    "direct-media-available"->JSONObject().put("available",
                                        files.available(body.getString("id"),body.getLong("bytes"),connection))
                                    "direct-prune"->JSONObject().put("removed",files.prune(body.getJSONArray("ids"),connection))
                                    else->{files.trim(body.getJSONArray("retained"),connection);JSONObject().put("trimmed",true)}
                                }})
                        }catch(e:Exception){reply.postMessage(JSONObject().put("id",id).put("error",e.message ?: "원본 저장 실패").toString())}
                    }
                    "offline" -> {
                        val body=request.getJSONObject("body")
                        controllerScope.launch {
                            try {
                                val result=withContext(Dispatchers.IO) {
                                    if(body.optString("action")=="track-retention"&&api.userId.isBlank())
                                        throw CoreApi.Failure(401,"먼저 Core에 연결하세요.")
                                    OfflineStore(this@MainActivity,api).use {store->
                                        when(body.getString("action")) {
                                            "state"->store.snapshot().put("playback",JSONObject(CorePlaybackService.offlineState)).put("stream_cache",PlaybackCache.snapshot(this@MainActivity,api))
                                            "stream-cache-config"->{PlaybackCache.settings(this@MainActivity,body);PlaybackCache.snapshot(this@MainActivity,api)}
                                            "stream-cache-clear"->{PlaybackCache.clear(this@MainActivity,api);PlaybackCache.snapshot(this@MainActivity,api)}
                                            "tracks"->store.controllerTracks(body.getString("plan_id"))
                                            "track-retention"->store.trackRetention(body.getString("asset_id"),
                                                body.optString("plan_id").takeIf {it.isNotEmpty()})
                                            "extras"->store.extras.state(body.getString("asset_id"),body.getString("revision"))
                                            "playlist-open"->store.playlists.open(body.getString("plan_id"))
                                            "playlist-catalog"->store.playlists.catalog(body.optString("query"),body.optInt("offset"))
                                            "playlist-save"->{val value=store.playlists.save(body.getString("plan_id"),body.getInt("version"),body.getJSONObject("draft"));OfflineWorker.schedule(this@MainActivity,store,false);value}
                                            "playlist-create"->{val value=store.playlists.newPlaylist(body.getJSONObject("draft"));OfflineWorker.schedule(this@MainActivity,store,false);value}
                                            "playlist-compare"->store.playlists.compare(body.getString("plan_id"))
                                            "playlist-resolve"->{val value=store.playlists.resolve(body.getString("plan_id"),body.getInt("version"),body.getString("choice"),body.getInt("server_version"));OfflineWorker.schedule(this@MainActivity,store,false);value}
                                            "playlist-discard"->store.playlists.discardConflict(body.getString("plan_id"),body.getInt("version"))
                                            "save"->{store.savePlan(body);OfflineWorker.schedule(this@MainActivity,store,false);store.snapshot()}
                                            "remove"->{store.deletePlan(body.getString("plan_id"));store.trim();store.snapshot()}
                                            "config"->{store.config(body);OfflineWorker.schedule(this@MainActivity,store,false);store.snapshot()}
                                            "retry-plan"->{OfflineWorker.retryPlan(this@MainActivity,store,body.getString("plan_id"));store.snapshot()}
                                            "sync"->{OfflineWorker.schedule(this@MainActivity,store);store.snapshot()}
                                            "trim"->{store.trim();store.snapshot()}
                                            "forget-playback"->{store.clearPlayback();store.trim();store.snapshot()}
                                            "preferences"->{store.editPreferences(body.getString("asset_id"),body.getJSONObject("changes"));OfflineWorker.schedule(this@MainActivity,store,false);store.snapshot()}
                                            "resolve"->{store.resolve(body.getString("id"),body.getString("choice"));OfflineWorker.schedule(this@MainActivity,store,false);store.snapshot()}
                                            else->error("지원하지 않는 저장 관리 명령")
                                        }
                                    }
                                }
                                respond(result)
                            } catch(failure:Exception) {
                                val result=JSONObject().put("id",id).put("error",failure.message ?: "저장 관리 실패")
                                if(body.optString("action")=="track-retention"){
                                    val status=when(failure){
                                        is CoreApi.Failure->failure.status
                                        is NoSuchElementException->404
                                        is IllegalArgumentException, is org.json.JSONException->422
                                        else->500
                                    }
                                    result.put("status",status)
                                }
                                reply.postMessage(result.toString())
                            }
                        }
                    }
                    "offline-play", "offline-resume", "offline-command" -> {
                        require(api.userId.isNotBlank())
                        startService(Intent(this,CorePlaybackService::class.java).putExtra("command_key",ServiceCommands.put(request.getString("action"),request.getJSONObject("body"))))
                        respond(JSONObject().put("accepted",true))
                    }
                    "claim" -> {
                        val payload = request.getJSONObject("body")
                        startService(Intent(this, CorePlaybackService::class.java).putExtra("command_key", ServiceCommands.put("claim", payload)))
                        respond(JSONObject().put("accepted", true))
                    }
                    "stop" -> {
                        startService(Intent(this, CorePlaybackService::class.java).putExtra("command_key", ServiceCommands.put("stop", null)))
                        respond(JSONObject().put("accepted", true))
                    }
                    else -> error("지원하지 않는 플랫폼 명령")
                }
            } catch (_: Exception) {
                reply.postMessage(JSONObject().put("id", id).put("error", "네이티브 재생 서비스 연결 실패").toString())
            }
        }
        ControllerWindow.attach(this, web)
        controllerBack?.dispose()
        controllerBack = ControllerBack(this, { script, reply -> web.evaluateJavascript(script, reply) }) {
            if (web.canGoBack()) web.goBack()
            else if (isTaskRoot) moveTaskToBack(true) else finish()
        }
        web.loadUrl(pageOrigin + "/")
    }
    override fun onWindowFocusChanged(hasFocus: Boolean) {
        super.onWindowFocusChanged(hasFocus)
        if (hasFocus && controllerFailed && ::web.isInitialized) {
            controllerFailed = false
            web.loadUrl((if(profiles.current().isNotBlank())ConnectionProfiles.PLAYER else ConnectionProfiles.SETUP) + "/")
        }
    }
    @Deprecated("Deprecated in Java")
    override fun onBackPressed() { controllerBack?.handle() ?: super.onBackPressed() }
    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode:Int,resultCode:Int,data:Intent?) {
        if(requestCode in 62001..65000){
            if(requestCode==coverRequest){val callback=coverSelection;coverSelection=null
                val uri=data?.data
                val valid=resultCode==RESULT_OK && uri?.scheme=="content" && contentResolver.getType(uri) in setOf("image/jpeg","image/png","image/webp")
                callback?.onReceiveValue(if(valid)arrayOf(uri!!) else null)
            }
            return
        }
        if(requestCode==BluetoothDetails.ASSOCIATION){
            BluetoothDetails.get(this).apply {associationFinished();notice=if(resultCode==RESULT_OK)"기기를 등록했습니다. 해당 기기로 재생해 주세요." else "기기 등록을 취소했습니다."};return
        }
        if(!documents.result(requestCode,resultCode,data))super.onActivityResult(requestCode,resultCode,data)
    }
    override fun onRequestPermissionsResult(requestCode:Int,permissions:Array<out String>,grantResults:IntArray){
        super.onRequestPermissionsResult(requestCode,permissions,grantResults)
        if(requestCode==BluetoothDetails.PERMISSION)BluetoothDetails.get(this).apply {
            invalidate();notice=if(permitted())"권한을 허용했습니다. 조회할 기기를 등록하세요." else "권한을 허용하지 않았습니다. 기본 출력 정보와 재생은 계속 사용할 수 있습니다."
        }
    }
    override fun onPause() {
        outputEvents?.cancel();outputEvents=null
        PlaybackGain.volumePrefs(this).unregisterOnSharedPreferenceChangeListener(appVolumeChanged)
        if(::web.isInitialized){web.evaluateJavascript("window.MusicCoreBackground=true;window.dispatchEvent(new Event('music-core-visibility'));",null);web.onPause()}
        super.onPause()
    }
    override fun onResume() {
        super.onResume()
        if(::web.isInitialized){web.onResume();web.evaluateJavascript("window.MusicCoreBackground=false;window.dispatchEvent(new Event('music-core-visibility'));",null)}
        PlaybackGain.volumePrefs(this).registerOnSharedPreferenceChangeListener(appVolumeChanged)
        if(!profiles.direct()&&api.base.isNotBlank())outputEvents=controllerScope.launch {
            val origin=api.base
            val credential=CoreApi.token
            while(isActive&&api.base==origin&&CoreApi.token==credential) {
                runCatching {api.playbackEvents(origin,credential) {event->
                    if(event.optBoolean("outputs_changed"))launch {
                        if(isActive&&api.base==origin&&CoreApi.token==credential)web.evaluateJavascript("window.dispatchEvent(new Event('music-core-output-changed'));",null)
                    }
                }}
                delay(1500)
            }
        }
    }
    override fun onDestroy() {
        if(::playerUpdate.isInitialized)playerUpdate.close()
        cancelCoverSelection()
        controllerBack?.dispose()
        if(::documents.isInitialized)documents.cancel()
        controllerScope.cancel()
        if (::web.isInitialized) { web.stopLoading(); web.destroy() }
        // The media service owns playback; destroying the Controller never stops it.
        super.onDestroy()
    }
}
