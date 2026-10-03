package org.musiccore.android

import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import androidx.test.ext.junit.runners.AndroidJUnit4

@RunWith(AndroidJUnit4::class)
class CoreApiTest {
    @Test fun originIsAnExactHttpsAuthority() {
        assertEquals("https://example.org", CoreApi.origin(" https://example.org:443/ "))
        assertEquals("https://example.org:8443", CoreApi.origin("https://example.org:8443"))
        for (bad in listOf("http://example.org", "https://user:password@example.org", "https://example.org/path", "https://example.org/?token=secret", "https://example.org/#fragment", "file:///music")) {
            assertThrows(IllegalArgumentException::class.java) { CoreApi.origin(bad) }
        }
    }
    @Test fun exportedServiceCommandsRequireAnInProcessCapability() {
        assertNull(ServiceCommands.take("external-intent"))
        val id = ServiceCommands.put("stop", null)
        assertEquals("stop", ServiceCommands.take(id)?.first)
        assertNull(ServiceCommands.take(id))
    }
}
