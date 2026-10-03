package org.musiccore.android

import android.app.Activity
import android.graphics.Color
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.widget.FrameLayout
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat

/** The browser viewport itself stays inside system UI, including fixed-position web controls. */
internal object ControllerWindow {
    @Suppress("DEPRECATION")
    fun attach(activity: Activity, content: View): FrameLayout {
        val window = activity.window
        WindowCompat.setDecorFitsSystemWindows(window, false)
        window.statusBarColor = Color.TRANSPARENT
        window.navigationBarColor = Color.TRANSPARENT
        WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = true
            isAppearanceLightNavigationBars = true
        }

        val host = FrameLayout(activity).apply {
            setBackgroundColor(Color.rgb(250, 250, 255))
            addView(content, FrameLayout.LayoutParams(MATCH_PARENT, MATCH_PARENT))
        }
        ViewCompat.setOnApplyWindowInsetsListener(host) { view, insets ->
            val bars = WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout()
            val handled = bars or WindowInsetsCompat.Type.ime()
            // getInsets uses the maximum per edge, not bar + keyboard heights. Hidden bars are zero.
            val safe = insets.getInsets(handled)
            view.setPadding(safe.left, safe.top, safe.right, safe.bottom)
            // Keep dispatching zeroed updates so WebView cannot retain old CSS/keyboard insets.
            WindowInsetsCompat.Builder(insets)
                .setInsets(handled, Insets.NONE)
                .setInsetsIgnoringVisibility(bars, Insets.NONE)
                .setDisplayCutout(null)
                .setVisible(handled, false)
                .build()
        }
        host.addOnAttachStateChangeListener(object : View.OnAttachStateChangeListener {
            override fun onViewAttachedToWindow(view: View) = ViewCompat.requestApplyInsets(view)
            override fun onViewDetachedFromWindow(view: View) = Unit
        })
        activity.setContentView(host)
        return host
    }
}
