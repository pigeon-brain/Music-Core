package org.musiccore.android

import android.content.Context
import android.net.ConnectivityManager
import androidx.work.*
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import org.json.JSONObject
import java.util.concurrent.TimeUnit

class OfflineWorker(context:Context, params:WorkerParameters):CoroutineWorker(context,params) {
    private var madeProgress=false
    companion object {
        private val gate=Mutex()
        fun schedule(context:Context,store:OfflineStore,force:Boolean=true,continuation:Boolean=false) {
            val manager=WorkManager.getInstance(context)
            val constraints=Constraints.Builder().setRequiredNetworkType(NetworkType.CONNECTED).setRequiresStorageNotLow(true).build()
            val input=workDataOf("scope" to store.scope,"force" to force)
            val policy=if(continuation) ExistingWorkPolicy.APPEND_OR_REPLACE else if(force) ExistingWorkPolicy.REPLACE else ExistingWorkPolicy.KEEP
            manager.enqueueUniqueWork("offline-now-${store.scope}",policy,
                OneTimeWorkRequestBuilder<OfflineWorker>().setInputData(input).setInitialDelay(if(continuation) 2L else 0L,TimeUnit.SECONDS)
                    .setConstraints(constraints).setBackoffCriteria(BackoffPolicy.EXPONENTIAL,15,TimeUnit.SECONDS).build())
            manager.enqueueUniquePeriodicWork("offline-auto-${store.scope}",ExistingPeriodicWorkPolicy.KEEP,
                PeriodicWorkRequestBuilder<OfflineWorker>(15,TimeUnit.MINUTES).setInputData(workDataOf("scope" to store.scope)).setConstraints(constraints).build())
        }
        fun retryPlan(context:Context,store:OfflineStore,id:String) {
            require(!store.downloadsPaused) {"다운로드 일시정지를 해제한 뒤 다시 시도하세요."}
            val beforeAttempt=store.retryAttempt(id) ?: error("다시 받을 수 있는 보관 목록을 선택하세요.")
            schedulePlan(context,store,id,beforeAttempt)
        }
        private fun schedulePlan(context:Context,store:OfflineStore,id:String,beforeAttempt:Long?=null) {
            val continuation = beforeAttempt==null
            val constraints=Constraints.Builder()
                .setRequiredNetworkType(if(store.wifiOnly) NetworkType.UNMETERED else NetworkType.CONNECTED)
                .setRequiresStorageNotLow(true).build()
            val request=OneTimeWorkRequestBuilder<OfflineWorker>()
                .setInputData(workDataOf("scope" to store.scope,"plan_id" to id,"before_attempt" to (beforeAttempt ?: -1L)))
                .setInitialDelay(if(continuation) 2L else 0L,TimeUnit.SECONDS)
                .setConstraints(constraints).setBackoffCriteria(BackoffPolicy.EXPONENTIAL,15,TimeUnit.SECONDS).build()
            WorkManager.getInstance(context).enqueueUniqueWork("offline-plan-${store.scope}-$id",
                if(continuation) ExistingWorkPolicy.APPEND_OR_REPLACE else ExistingWorkPolicy.KEEP,request)
        }
    }
    override suspend fun doWork():Result = withContext(Dispatchers.IO) {
        gate.withLock {
            val api=CoreApi(applicationContext)
            if(api.userId.isBlank()) return@withLock Result.failure()
            OfflineStore(applicationContext,api).use {store->
                if(store.scope!=inputData.getString("scope")) return@withLock Result.success()
                val target=inputData.getString("plan_id")
                // A killed process can leave its plan marked updating. Only the
                // scheduled worker may pick it up again after taking the gate.
                val targetAttempt=target?.let {store.retryAttempt(it,allowInterrupted=true)}
                if(target!=null){
                    if(store.downloadsPaused || targetAttempt==null)return@withLock Result.success()
                    val network=applicationContext.getSystemService(ConnectivityManager::class.java)
                    if(store.wifiOnly && network.isActiveNetworkMetered)return@withLock Result.retry()
                }
                try {
                    val credential=CoreApi.token
                    val status=api.request("/status",expectedOrigin=store.origin)
                    if(status.getString("user_id")!=store.user) return@withLock Result.failure()
                    val force=inputData.getBoolean("force",false) && runAttemptCount==0
                    if(target!=null){
                        // A network failure before touching the plan must not
                        // consume the one manual bypass of its prior backoff.
                        val retryNow=targetAttempt==inputData.getLong("before_attempt",-1L)
                        val done=withTimeoutOrNull(420000) {downloadPlans(store,retryNow,credential,target)} ?: false
                        if(done)return@withLock Result.success()
                        if(!madeProgress)return@withLock Result.retry()
                        currentCoroutineContext().ensureActive()
                        schedulePlan(applicationContext,store,target)
                        return@withLock Result.success()
                    }
                    val supportsProgress=status.optJSONObject("capabilities")?.optBoolean("offline_history_progress")==true
                    val moreChanges=withTimeoutOrNull(60000) {OfflineSync.send(store,supportsProgress)} ?: true
                    if(moreChanges) {schedule(applicationContext,store,false,true);return@withLock Result.success()}
                    if(store.playlists.sync()) {schedule(applicationContext,store,false,true);return@withLock Result.success()}
                    if(store.downloadsPaused) return@withLock Result.success()
                    val done=withTimeoutOrNull(420000) {downloadPlans(store,force,credential)} ?: false
                    // Audio gets the first work budget. Metadata has its own bounded retry state.
                    val extrasDone=withTimeoutOrNull(60000) {downloadExtras(store,force)} ?: false
                    if(done && extrasDone) Result.success()
                    else if(madeProgress) {
                        // A successful batch is not a network failure: do not grow retry delays.
                        currentCoroutineContext().ensureActive()
                        schedule(applicationContext,store,false,true)
                        Result.success()
                    } else Result.retry()
                } catch(cancelled:CancellationException) {throw cancelled}
                  catch(failure:CoreApi.Failure) {if(failure.status in listOf(401,403)) Result.failure() else Result.retry()}
                  catch(_:Exception) {Result.retry()}
            }
        }
    }
    private suspend fun downloadExtras(store:OfflineStore,force:Boolean):Boolean {
        if(force) store.extras.refreshNow()
        val network=applicationContext.getSystemService(ConnectivityManager::class.java)
        fun allowed() {
            if(store.downloadsPaused || (store.wifiOnly && network.isActiveNetworkMetered)) throw DownloadDeferred("다운로드 대기")
        }
        return try {
            allowed()
            for(track in store.extras.candidates()) {
                ExtrasDownload.fetch(store,track,::allowed);madeProgress=true
            }
            store.extras.candidates(1).isEmpty()
        } catch(_:DownloadDeferred) {true}
    }
    private suspend fun downloadPlans(store:OfflineStore,force:Boolean,credential:String,target:String?=null):Boolean {
        var completed=0
        var prepared=0
        val plans=store.plans().associateBy {it.getString("id")}
        val queue=plans.values.map { plan->
            val id=plan.getString("id")
            DownloadPolicy.Plan(id,plan.getString("status"),plan.getBoolean("automatic"),plan.getInt("attempts"),
                plan.getLong("next_retry_at"),plan.getLong("last_attempt_at"),target==id && store.readyFilesMissing(plan))
        }
        var pending=(target==null || !force) && DownloadPolicy.waiting(queue,System.currentTimeMillis(),target)
        val network=applicationContext.getSystemService(ConnectivityManager::class.java)
        var lastNetworkCheck:Long?=null
        fun checkAccount() {
            if(store.api.base!=store.origin || store.api.userId!=store.user || CoreApi.token!=credential)
                throw CancellationException("Core 연결 설정이 변경됐습니다.")
        }
        fun checkAllowed() {
            checkAccount()
            if(store.downloadsPaused) throw DownloadDeferred("다운로드가 일시정지됐습니다.")
            val now=android.os.SystemClock.elapsedRealtime()
            if(lastNetworkCheck?.let { now-it<500 }!=true) {
                if(store.wifiOnly && network.isActiveNetworkMetered) throw DownloadDeferred("무제한 네트워크 연결을 기다립니다.")
                lastNetworkCheck=now
            }
        }
        for(item in DownloadPolicy.eligible(queue,force,System.currentTimeMillis(),target)) {
            if(completed+prepared>=DownloadPolicy.batchLimit) return false
            val id=item.id
            val plan=plans.getValue(id)
            if(!store.hasPlan(id)) continue
            if(store.playlists.pending(id)) continue // Preserve the edited order until it is acknowledged or resolved.
            try {
                checkAllowed()
                store.attempt(id,force)
                var manifest=store.api.request("/offline/manifest","POST",plan.getJSONObject("source"),store.origin)
                require(manifest.getString("user_id")==store.user)
                require(manifest.getLong("total_bytes")<=store.maxBytes) {"목록 크기가 오프라인 저장 한도를 초과했습니다."}
                val waiting=manifest.optJSONArray("pending_remote")
                if(waiting!=null) {
                    val count=minOf(waiting.length(),2,DownloadPolicy.batchLimit-completed-prepared)
                    for(i in 0 until count) {
                        checkAllowed()
                        val asset=java.util.UUID.fromString(waiting.getString(i)).toString()
                        store.api.request("/offline/assets/$asset/prepare","POST",JSONObject(),store.origin)
                        prepared++;madeProgress=true
                    }
                    if(count>0) manifest=store.api.request("/offline/manifest","POST",plan.getJSONObject("source"),store.origin)
                }
                require(manifest.getString("user_id")==store.user)
                val rows=manifest.getJSONArray("items")
                require(manifest.getLong("total_bytes")<=store.maxBytes) {"목록 크기가 오프라인 저장 한도를 초과했습니다."}
                checkAccount()
                store.reserve(id,manifest)
                var planComplete=(manifest.optJSONArray("pending_remote")?.length() ?: 0)==0
                if(!planComplete) pending=true
                var thisPlan=0
                for(i in 0 until rows.length()) {
                    if(!store.hasPlan(id)) {planComplete=false;break}
                    val track=rows.getJSONObject(i);val hash=track.getString("sha256")
                    val cached=store.cached(track.getString("id"))
                    if(cached?.optString("sha256")==hash) {store.remember(track);continue}
                    if(completed+prepared>=DownloadPolicy.batchLimit || thisPlan>=DownloadPolicy.quantum) {planComplete=false;pending=true;break}
                    val asset=track.getString("id")
                    OfflineStore.retain(hash,store.scope,asset)
                    try {VerifiedDownload.fetch(store,track,::checkAllowed,credential)} finally {OfflineStore.release(hash,store.scope,asset)}
                    completed++;thisPlan++;madeProgress=true
                }
                checkAccount()
                if(planComplete) {if(!store.complete(id,manifest)) pending=true} else store.mark(id,"pending")
                store.trim()
            } catch(cancelled:CancellationException) {store.mark(id,"pending");throw cancelled}
              catch(deferred:DownloadDeferred) {
                store.mark(id,"pending",deferred.message)
                return store.downloadsPaused
            }
              catch(failure:Exception) {
                val action=when(failure) {
                    is CoreApi.Failure -> DownloadPolicy.failure(failure.status)
                    is java.io.IOException -> DownloadPolicy.Action.RETRY
                    else -> DownloadPolicy.Action.BLOCK
                }
                val message=when(action) {
                    DownloadPolicy.Action.RETRY -> "연결 또는 서버 오류로 다시 시도합니다."
                    DownloadPolicy.Action.AUTH -> "Core 인증을 확인한 뒤 지금 갱신·동기화를 누르세요."
                    DownloadPolicy.Action.BLOCK -> failure.message?.take(300) ?: "다운로드를 확인한 뒤 다시 시도하세요."
                }
                when(action) {
                    DownloadPolicy.Action.RETRY -> {store.retry(id,(if(force) 0 else item.attempts)+1,message);pending=true}
                    DownloadPolicy.Action.BLOCK -> store.mark(id,"blocked",message)
                    DownloadPolicy.Action.AUTH -> {store.mark(id,"auth_required",message);throw failure}
                }
            }
        }
        return !pending
    }
}
