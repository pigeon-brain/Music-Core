package org.musiccore.android

import android.content.ComponentName
import android.os.Bundle
import android.os.SystemClock
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.MediaBrowser
import androidx.media3.session.SessionToken
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.ext.junit.runners.AndroidJUnit4
import com.google.common.util.concurrent.ListenableFuture
import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.util.concurrent.TimeUnit
import java.util.UUID

@UnstableApi
@RunWith(AndroidJUnit4::class)
class NativePlaybackTest {
    @Test fun backgroundAndMediaControls() = runBlocking {
        assumeTrue("Explicit opt-in for audible device test", InstrumentationRegistry.getArguments().getString("playback_test") == "true")
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        val context = instrumentation.targetContext
        val api = CoreApi(context)
        val original = api.request("/playback/current", "PUT")
        assumeTrue(original.getInt("queue_count") > 1)
        api.sessionId = original.getString("id")
        val path = "/playback/sessions/${api.sessionId}"
        suspend fun read() = api.request(path)
        suspend fun until(predicate: (JSONObject) -> Boolean): JSONObject {
            val deadline = SystemClock.elapsedRealtime() + 15000
            while (true) { val value = read(); if (predicate(value)) return value; check(SystemClock.elapsedRealtime()<deadline) {"Playback state timeout: ${value.optString("observed_state")}"}; kotlinx.coroutines.delay(250) }
        }
        suspend fun restore(action: String, values: JSONObject = JSONObject()) {
            api.request("$path/commands", "POST", values.put("action",action).put("expected_version",read().getInt("version")).put("command_id",UUID.randomUUID().toString()))
        }
        var future: ListenableFuture<MediaBrowser>? = null
        instrumentation.runOnMainSync { future = MediaBrowser.Builder(context, SessionToken(context, ComponentName(context, CorePlaybackService::class.java))).buildAsync() }
        val browser = future!!.get(20,TimeUnit.SECONDS)
        try {
            instrumentation.runOnMainSync { browser.play() }
            val start = until { it.optString("observed_state") == "playing" }
            instrumentation.uiAutomation.executeShellCommand("input keyevent KEYCODE_HOME").close()
            instrumentation.uiAutomation.executeShellCommand("input keyevent KEYCODE_SLEEP").close()
            kotlinx.coroutines.delay(30000)
            val background = read()
            assertEquals("playing", background.getString("observed_state"))
            assertTrue(background.getInt("reported_sequence") > start.getInt("reported_sequence") + 5)
            instrumentation.uiAutomation.executeShellCommand("input keyevent KEYCODE_MEDIA_PAUSE").close()
            val pause = until { it.optString("observed_state") == "paused" }
            instrumentation.uiAutomation.executeShellCommand("input keyevent KEYCODE_MEDIA_PLAY").close()
            until { it.optString("observed_state") == "playing" }
            instrumentation.uiAutomation.executeShellCommand("input keyevent KEYCODE_MEDIA_NEXT").close()
            val next = until { it.optString("observed_state") == "playing" && it.optString("current_entry_id") != pause.optString("current_entry_id") }
            val report = JSONObject().put("screen_off_seconds",30).put("position_before",start.getDouble("position"))
                .put("position_after",background.getDouble("position")).put("reports_before",start.getInt("reported_sequence"))
                .put("reports_after",background.getInt("reported_sequence")).put("pause",true).put("resume",true).put("next",true).put("queue_count",next.getInt("queue_count"))
            instrumentation.sendStatus(0,Bundle().apply {putString("native_playback",report.toString())})
        } finally {
            restore("pause")
            if (!original.isNull("current_entry_id")) {
                restore("select",JSONObject().put("entry_id",original.getString("current_entry_id")))
                restore("seek",JSONObject().put("position",original.getDouble("position")))
                restore("pause")
            }
            instrumentation.runOnMainSync { browser.release() }
        }
    }
}
