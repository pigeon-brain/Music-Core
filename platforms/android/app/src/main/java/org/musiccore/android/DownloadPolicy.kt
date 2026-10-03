package org.musiccore.android

import java.io.IOException

/** Scheduling only; file identity and playlist rules remain owned by Core. */
object DownloadPolicy {
    const val quantum = 4
    const val batchLimit = 32
    enum class Action { RETRY, BLOCK, AUTH }
    fun failure(status:Int?):Action = when {
        status == null -> Action.RETRY
        status == 401 -> Action.AUTH
        status == 408 || status == 429 || status in 500..599 -> Action.RETRY
        else -> Action.BLOCK
    }
    fun delayMillis(attempts:Int):Long = (30_000L shl (attempts - 1).coerceIn(0, 6)).coerceAtMost(1_800_000L)
    data class Plan(val id:String,val status:String,val automatic:Boolean,val attempts:Int,val retryAt:Long,val lastAttempt:Long)
    fun eligible(plans:List<Plan>,force:Boolean,now:Long):List<Plan> = plans.filter {
        force || (it.status !in setOf("blocked","auth_required") && it.retryAt <= now && (it.automatic || it.status != "ready"))
    }.sortedWith(compareBy<Plan> {it.lastAttempt}.thenBy {it.id})
    fun waiting(plans:List<Plan>,now:Long):Boolean = plans.any {it.status == "retry_wait" && it.retryAt > now}
}

class DownloadDeferred(message:String):IOException(message)
