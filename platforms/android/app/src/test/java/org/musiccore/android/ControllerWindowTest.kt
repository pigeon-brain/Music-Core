package org.musiccore.android

import android.app.Activity
import android.graphics.Rect
import android.view.View
import androidx.core.graphics.Insets
import androidx.core.view.DisplayCutoutCompat
import androidx.core.view.ViewCompat
import androidx.core.view.WindowInsetsCompat
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34, 36])
class ControllerWindowTest {
    private val bars = WindowInsetsCompat.Type.systemBars()
    private val ime = WindowInsetsCompat.Type.ime()
    private val cutout = WindowInsetsCompat.Type.displayCutout()

    private fun insets(bottom: Int, top: Int = 24, keyboard: Int = 0, left: Int = 0, right: Int = 0) =
        WindowInsetsCompat.Builder()
            .setInsets(bars, Insets.of(left, top, right, bottom))
            .setInsetsIgnoringVisibility(bars, Insets.of(left, top, right, bottom))
            .setInsets(ime, Insets.of(0, 0, 0, keyboard))
            .setVisible(ime, keyboard > 0)
            .build()

    private fun withViewport(test: (android.widget.FrameLayout, View) -> Unit) {
        val controller = Robolectric.buildActivity(Activity::class.java).setup()
        val activity = controller.get()
        // Robolectric has no Chromium renderer; verify the real host's child layout contract.
        val web = View(activity)
        try {
            test(ControllerWindow.attach(activity, web), web)
        } finally {
            controller.pause().stop().destroy()
        }
    }

    private fun layout(view: View, width: Int = 400, height: Int = 800) {
        view.measure(View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
            View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY))
        view.layout(0, 0, width, height)
    }

    private fun bounds(view: View) = Rect(view.left, view.top, view.right, view.bottom)

    @Test fun navigationModeChangesResizeTheViewportAndDoNotAccumulatePadding() = withViewport { host, web ->
        for (bottom in listOf(48, 24, 0, 48, 48)) {
            ViewCompat.dispatchApplyWindowInsets(host, insets(bottom))
            layout(host)
            assertEquals(Rect(0, 24, 400, 800 - bottom), bounds(web))
            assertEquals(800 - 24 - bottom, web.measuredHeight)
            assertEquals(0, web.paddingTop)
            assertEquals(0, web.paddingBottom)
        }
    }

    @Test fun keyboardUsesLargerInsetAndRestoresViewportWhenClosed() = withViewport { host, web ->
        for (keyboard in listOf(0, 300, 360, 0)) {
            ViewCompat.dispatchApplyWindowInsets(host, insets(48, keyboard = keyboard))
            layout(host)
            assertEquals(Rect(0, 24, 400, 800 - maxOf(48, keyboard)), bounds(web))
        }
    }

    @Test fun landscapeCutoutAndSideNavigationAreOutsideWebContent() = withViewport { host, web ->
        val landscape = WindowInsetsCompat.Builder(insets(0, top = 0, right = 48))
            .setDisplayCutout(DisplayCutoutCompat(Rect(40, 0, 0, 0), listOf(Rect(0, 120, 40, 200))))
            .setInsets(cutout, Insets.of(40, 0, 0, 0)).build()
        ViewCompat.dispatchApplyWindowInsets(host, landscape)
        layout(host, 800, 400)
        assertEquals(Rect(40, 0, 752, 400), bounds(web))
        ViewCompat.dispatchApplyWindowInsets(host, insets(24))
        layout(host)
        assertEquals(Rect(0, 24, 400, 776), bounds(web))
    }

    @Test fun hiddenBarsReleaseSpaceButVisibleCutoutStillProtectsControls() = withViewport { host, web ->
        val hidden = WindowInsetsCompat.Builder(insets(48))
            .setInsets(bars, Insets.NONE)
            .setVisible(bars, false)
            .setInsets(cutout, Insets.of(0, 32, 0, 0)).build()
        ViewCompat.dispatchApplyWindowInsets(host, hidden)
        layout(host)
        assertEquals(Rect(0, 32, 400, 800), bounds(web))
        ViewCompat.dispatchApplyWindowInsets(host, insets(0, top = 0))
        layout(host)
        assertEquals(Rect(0, 0, 400, 800), bounds(web))
    }

    @Test fun childrenReceiveZeroInsetsUpdatesInsteadOfDoublePaddingOrStaleKeyboard() = withViewport { host, web ->
        val received = mutableListOf<WindowInsetsCompat>()
        ViewCompat.setOnApplyWindowInsetsListener(web) { _, value -> received.add(value); value }
        for (keyboard in listOf(300, 0)) {
            ViewCompat.dispatchApplyWindowInsets(host, insets(48, keyboard = keyboard))
            assertEquals(Insets.NONE, received.last().getInsets(bars or ime or cutout))
            assertEquals(Insets.NONE, received.last().getInsetsIgnoringVisibility(bars or cutout))
            assertFalse(received.last().isVisible(ime))
        }
        assertEquals(2, received.size)
    }

    @Test
    @Config(sdk = [26, 29])
    fun oldAndroidVersionsAlsoKeepSystemBarsOutsideTheViewport() = withViewport { host, web ->
        ViewCompat.dispatchApplyWindowInsets(host, insets(48))
        layout(host)
        assertEquals(Rect(0, 24, 400, 752), bounds(web))
        ViewCompat.dispatchApplyWindowInsets(host, insets(0, top = 0))
        layout(host)
        assertEquals(Rect(0, 0, 400, 800), bounds(web))
    }
}
