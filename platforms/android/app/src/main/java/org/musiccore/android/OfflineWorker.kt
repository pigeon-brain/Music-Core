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
    }
    override suspend fun doWork():Result = withContext(Dispatchers.IO) {
        gate.withLock {
            val api=CoreApi(applicationContext)
            if(api.userId.isBlank()) return@withLock Result.failure()
            OfflineStore(applicationContext,api).use {store->
                if(store.scope!=inputData.getString("scope")) return@withLock Result.success()
                try {
                    val status=api.request("/status")
                    if(status.getString("user_id")!=store.user) return@withLock Result.failure()
                    val supportsProgress=status.optJSONObject("capabilities")?.optBoolean("offline_history_progress")==true
                    val moreChanges=withTimeoutOrNull(60000) {OfflineSync.send(store,supportsProgress)} ?: true
                    if(moreChanges) {schedule(applicationContext,store,false,true);return@withLock Result.success()}
                    if(store.playlists.sync()) {schedule(applicationContext,store,false,true);return@withLock Result.success()}
                    if(store.downloadsPaused) return@withLock Result.success()
                    val force=inputData.getBoolean("force",false) && runAttemptCount==0
                    val done=withTimeoutOrNull(420000) {downloadPlans(store,force)} ?: false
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
    private suspend fun downloadPlans(store:OfflineStore,force:Boolean):Boolean {
        var completed=0
        var prepared=0
        val plans=store.plans().associateBy {it.getString("id")}
        val queue=plans.values.map { DownloadPolicy.Plan(it.getString("id"),it.getString("status"),it.getBoolean("automatic"),it.getInt("attempts"),it.getLong("next_retry_at"),it.getLong("last_attempt_at")) }
        var pending=DownloadPolicy.waiting(queue,System.currentTimeMillis())
        val network=applicationContext.getSystemService(ConnectivityManager::class.java)
        var lastNetworkCheck=0L
        fun checkAllowed() {
            if(store.downloadsPaused) throw DownloadDeferred("다운로드가 일시정지됐습니다.")
            val now=android.os.SystemClock.elapsedRealtime()
            if(now-lastNetworkCheck>=500) {
                if(store.wifiOnly && network.isActiveNetworkMetered) throw DownloadDeferred("무제한 네트워크 연결을 기다립니다.")
                lastNetworkCheck=now
            }
        }
        for(item in DownloadPolicy.eligible(queue,force,System.currentTimeMillis())) {
            if(completed+prepared>=DownloadPolicy.batchLimit) return false
            val id=item.id
            val plan=plans.getValue(id)
            if(!store.hasPlan(id)) continue
            if(store.playlists.pending(id)) continue // Preserve the edited order until it is acknowledged or resolved.
            try {
                checkAllowed()
                store.attempt(id,force)
                var manifest=store.api.request("/offline/manifest","POST",plan.getJSONObject("source"))
                require(manifest.getString("user_id")==store.user)
                require(manifest.getLong("total_bytes")<=store.maxBytes) {"목록 크기가 오프라인 저장 한도를 초과했습니다."}
                val waiting=manifest.optJSONArray("pending_remote")
                if(waiting!=null) {
                    val count=minOf(waiting.length(),2,DownloadPolicy.batchLimit-completed-prepared)
                    for(i in 0 until count) {
                        checkAllowed()
                        val asset=java.util.UUID.fromString(waiting.getString(i)).toString()
                        store.api.request("/offline/assets/$asset/prepare","POST",JSONObject())
                        prepared++;madeProgress=true
                    }
                    if(count>0) manifest=store.api.request("/offline/manifest","POST",plan.getJSONObject("source"))
                }
                require(manifest.getString("user_id")==store.user)
                val rows=manifest.getJSONArray("items")
                require(manifest.getLong("total_bytes")<=store.maxBytes) {"목록 크기가 오프라인 저장 한도를 초과했습니다."}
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
                    OfflineStore.retain(hash)
                    try {VerifiedDownload.fetch(store,track,::checkAllowed)} finally {OfflineStore.release(hash)}
                    completed++;thisPlan++;madeProgress=true
                }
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
