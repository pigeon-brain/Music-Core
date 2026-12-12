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
    private val retryableStates=setOf("pending","retry_wait","blocked","auth_required","error")
    fun canRetry(status:String,missingFiles:Boolean=false):Boolean =
        status in retryableStates || status=="ready" && missingFiles

    data class Plan(val id:String,val status:String,val automatic:Boolean,val attempts:Int,val retryAt:Long,val lastAttempt:Long,
                    val missingFiles:Boolean=false)
    fun eligible(plans:List<Plan>,force:Boolean,now:Long,target:String?=null):List<Plan> = plans.filter {
        (target==null || it.id==target && (canRetry(it.status,it.missingFiles) || it.status=="updating")) &&
            (force || it.status !in setOf("blocked","auth_required") && it.retryAt <= now &&
                (it.automatic || it.status != "ready" || target!=null && it.missingFiles))
    }.sortedWith(compareBy<Plan> {it.lastAttempt}.thenBy {it.id})
    fun waiting(plans:List<Plan>,now:Long,target:String?=null):Boolean =
        plans.any { (target==null || it.id==target) && it.status == "retry_wait" && it.retryAt > now }
}

class DownloadDeferred(message:String):IOException(message)
