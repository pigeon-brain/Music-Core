package org.musiccore.android

import android.app.Activity
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [26, 34, 36])
class ControllerBackTest {
    @Test fun controllerConsumesBackAndRootFallsBackOnlyOnce() {
        val controller = Robolectric.buildActivity(Activity::class.java).setup()
        var reply: ((String?) -> Unit)? = null
        var calls = 0
        var exits = 0
        val back = ControllerBack(controller.get(), { script, callback ->
            assertTrue(script.contains("MusicCoreBack")); calls++; reply = callback
        }) { exits++ }
        try {
            back.handle(); back.handle(); assertEquals(1, calls)
            reply!!("true"); assertEquals(0, exits)
            back.handle(); reply!!("false"); assertEquals(1, exits)
            back.handle(); back.dispose(); reply!!("null"); assertEquals(1, exits)
            back.handle(); assertEquals(3, calls)
        } finally { back.dispose(); controller.pause().stop().destroy() }
    }
}
