package org.musiccore.android

import kotlinx.coroutines.*
import java.util.concurrent.ConcurrentHashMap

/** Controller request IDs only; never owns playback or offline worker jobs. */
internal class ControllerCalls(private val scope: CoroutineScope) {
    private data class Pending(val job: Job, val cancellable: Boolean)
    private val pending = ConcurrentHashMap<String, Pending>()
    internal val size get() = pending.size
    fun start(id: String, path: String, method: String, work: suspend () -> Unit) {
        require(id.isNotBlank() && id.length <= 128)
        val job = scope.launch(start = CoroutineStart.LAZY) { work() }
        val readOnlyPost = method == "POST" && (
            path in setOf("/catalog/query", "/discovery/preview", "/playlist-files/preview", "/imports/musicbee/preview", "/imports/navidrome/preview") ||
                Regex("^/playlists/[\\w-]+/export-m3u$").matches(path) ||
                Regex("^/browse/artists/[\\w-]+/split-preview(?:\\?.*)?$").matches(path) ||
                Regex("^/libraries/[\\w-]+/artist-rules/preview(?:\\?.*)?$").matches(path)
            )
        val query = method == "GET" || method == "HEAD" || readOnlyPost
        val entry = Pending(job, query)
        if (pending.putIfAbsent(id, entry) != null) { job.cancel(); error("중복 Controller 요청") }
        job.invokeOnCompletion { pending.remove(id, entry) }
        job.start()
    }
    fun cancel(id: String) { pending[id]?.takeIf { it.cancellable }?.job?.cancel() }
    fun cancelAll() { pending.values.forEach { it.job.cancel() } }
}
