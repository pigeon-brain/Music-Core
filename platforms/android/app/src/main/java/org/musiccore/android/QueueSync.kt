package org.musiccore.android

import org.json.JSONObject

/** Wire hints refer to a complete locally held queue, never just a transport version. */
internal object QueueSync {
    fun attachNativeQueue(previous:JSONObject?,incoming:JSONObject):org.json.JSONArray {
        val queue=incoming.optJSONArray("queue") ?: previous?.takeIf {
            it.optString("id")==incoming.getString("id") && incoming.optLong("queue_version")>0 &&
                it.optLong("queue_version",-1)==incoming.getLong("queue_version")
        }?.optJSONArray("queue") ?: error("재생목록을 다시 불러와야 합니다.")
        require(queue.length()<=5000);incoming.put("queue",queue);return queue
    }
    fun hint(state: JSONObject): String = if (state.optJSONArray("queue") != null && state.optLong("queue_version") > 0)
        "known_queue_version=${state.getLong("queue_version")}" else ""

    fun revision(state: JSONObject): String = if (state.has("queue_version"))
        "queue:${state.getLong("queue_version")}" else "legacy:${state.getLong("version")}" 

    fun reusable(previous: JSONObject?, incoming: JSONObject): Boolean = previous != null &&
        previous.optString("id") == incoming.optString("id") &&
        (!incoming.has("queue_version") || previous.optLong("queue_version", -1) == incoming.getLong("queue_version"))
}
