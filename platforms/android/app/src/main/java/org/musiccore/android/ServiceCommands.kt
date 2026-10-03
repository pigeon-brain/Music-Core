package org.musiccore.android

import org.json.JSONObject
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/** The exported media browser service must not accept arbitrary external start intents. */
internal object ServiceCommands {
    private val pending = ConcurrentHashMap<String, Pair<String, JSONObject?>>()
    fun put(action: String, body: JSONObject?): String {
        require(pending.size < 32)
        return UUID.randomUUID().toString().also { pending[it] = action to body }
    }
    fun take(id: String?) = id?.let { pending.remove(it) }
}
