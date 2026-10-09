package org.musiccore.android

import android.content.Context
import org.json.JSONObject

internal class PreviousTrackPolicy(context:Context) {
    private val prefs=context.applicationContext.getSharedPreferences("playback-previous",Context.MODE_PRIVATE)
    fun restart(positionMs:Long)=prefs.getBoolean("enabled",true)&&positionMs>=prefs.getInt("seconds",3)*1000L
    fun update(body:JSONObject):JSONObject {
        require(body.opt("restartPrevious") is Boolean&&body.opt("restartPreviousSeconds") is Number)
        val seconds=body.getDouble("restartPreviousSeconds");require(seconds.isFinite()&&seconds%1==0.0&&seconds in 1.0..30.0)
        check(prefs.edit().putBoolean("enabled",body.getBoolean("restartPrevious")).putInt("seconds",seconds.toInt()).commit())
        return JSONObject().put("saved",true)
    }
}
