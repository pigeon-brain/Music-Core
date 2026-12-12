package org.musiccore.android

import android.content.Context
import org.json.JSONObject

internal object PlaybackAutoVolume {
    private const val KEY = "track_level_enabled"

    fun enabled(context: Context): Boolean = preferences(context).getBoolean(KEY, false)

    fun settings(context: Context, supported: Boolean): JSONObject = JSONObject().put("enabled", supported && enabled(context))

    fun update(context: Context, body: JSONObject, supported: Boolean): JSONObject {
        val enabled = body.opt("enabled") as? Boolean ?: error("곡 간 음량 설정을 확인하세요.")
        require(!enabled || supported) { "곡 간 음량 맞추기는 연결된 Music Core에서 사용할 수 있습니다." }
        preferences(context).edit().putBoolean(KEY, enabled).apply()
        return JSONObject().put("enabled", enabled)
    }

    private fun preferences(context: Context) =
        context.getSharedPreferences("music-core-auto-volume", Context.MODE_PRIVATE)
}

internal sealed interface TrackLevelDecision {
    data object Original : TrackLevelDecision
    data object Pending : TrackLevelDecision
    data object Unavailable : TrackLevelDecision
    data class Fixed(val multiplier: Double) : TrackLevelDecision
}

/** Hold one decision for the current occurrence, including reloads of its stream. */
internal class TrackLevelGate {
    var occurrence: String? = null
        private set
    var decision: TrackLevelDecision = TrackLevelDecision.Original
        private set

    fun select(key: String, enabled: Boolean): TrackLevelDecision {
        if (occurrence != key) {
            occurrence = key
            decision = if (enabled) TrackLevelDecision.Pending else TrackLevelDecision.Original
        }
        return decision
    }

    fun accept(key: String, value: Any?): Boolean {
        if (occurrence != key || decision != TrackLevelDecision.Pending) return false
        val multiplier = (value as? Number)?.toDouble()
        decision = if (multiplier != null && multiplier.isFinite() && multiplier in 0.0..1.0) {
            TrackLevelDecision.Fixed(multiplier)
        } else {
            TrackLevelDecision.Unavailable
        }
        return true
    }

    fun cancelPending() {
        if (isBlocked()) reset()
    }

    fun permitsPreparedNext(enabled: Boolean) = !enabled && decision == TrackLevelDecision.Original

    fun isBlocked() = decision == TrackLevelDecision.Pending || decision == TrackLevelDecision.Unavailable

    fun reset() {
        occurrence = null
        decision = TrackLevelDecision.Original
    }
}
