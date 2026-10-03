package org.musiccore.android

import android.app.Activity
import android.os.Build
import android.window.OnBackInvokedCallback
import android.window.OnBackInvokedDispatcher
import androidx.annotation.RequiresApi

/** OS back reaches the shared Controller before falling back to Activity navigation. */
internal class ControllerBack(
    activity: Activity,
    private val evaluate: (String, (String?) -> Unit) -> Unit,
    private val fallback: () -> Unit,
) {
    private var pending = false
    private var disposed = false
    private val modern = if (Build.VERSION.SDK_INT >= 33) Modern(activity, ::handle) else null

    fun handle() {
        if (pending || disposed) return
        pending = true
        evaluate("(() => { try { return window.MusicCoreBack?.() === true; } catch { return false; } })()") { result ->
            pending = false
            if (!disposed && result != "true") fallback()
        }
    }

    fun dispose() { disposed = true; modern?.dispose() }

    @RequiresApi(33)
    private class Modern(activity: Activity, back: () -> Unit) {
        private val dispatcher = activity.onBackInvokedDispatcher
        private val callback = OnBackInvokedCallback { back() }
        init { dispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT, callback) }
        fun dispose() = dispatcher.unregisterOnBackInvokedCallback(callback)
    }
}
