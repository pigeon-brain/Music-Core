package org.musiccore.android

import kotlinx.coroutines.*
import java.util.concurrent.Executors

/** One ordered I/O lane survives a media service recreation within the same app process. */
internal object OfflineWrites {
    private val dispatcher=Executors.newSingleThreadExecutor {task->Thread(task,"offline-journal").apply {isDaemon=true}}.asCoroutineDispatcher()
    private val scope=CoroutineScope(SupervisorJob()+dispatcher)
    suspend fun <T> read(work:()->T):T=withContext(dispatcher) {work()}
    fun submit(failed:()->Unit,work:()->Unit) {
        scope.launch {try {work()} catch(_:Exception) {failed()}}
    }
}
