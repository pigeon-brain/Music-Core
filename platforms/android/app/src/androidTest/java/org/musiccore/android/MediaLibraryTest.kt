package org.musiccore.android

import android.content.ComponentName
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.MediaBrowser
import androidx.media3.session.SessionToken
import androidx.media3.session.LibraryResult
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.ext.junit.runners.AndroidJUnit4
import com.google.common.util.concurrent.ListenableFuture
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import java.util.concurrent.TimeUnit

/** Real Core read-only browsing through the same MediaLibrary API used by Android Auto. */
@UnstableApi
@RunWith(AndroidJUnit4::class)
class MediaLibraryTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private fun <T> mainFuture(block: () -> ListenableFuture<T>): T {
        var future: ListenableFuture<T>? = null
        instrumentation.runOnMainSync { future = block() }
        return future!!.get(20, TimeUnit.SECONDS)
    }
    @Test fun browseSearchAndResolveTracks() {
        val context = instrumentation.targetContext
        val browser = mainFuture { MediaBrowser.Builder(context, SessionToken(context, ComponentName(context, CorePlaybackService::class.java))).buildAsync() }
        try {
            val root = mainFuture { browser.getLibraryRoot(null) }
            assertEquals(LibraryResult.RESULT_SUCCESS, root.resultCode)
            assertEquals("root", root.value!!.mediaId)
            val categories = mainFuture { browser.getChildren("root", 0, 10, null) }
            assertEquals(listOf("albums", "playlists", "offline"), categories.value!!.map { it.mediaId })
            val albums = mainFuture { browser.getChildren("albums", 0, 10, null) }
            assertEquals(LibraryResult.RESULT_SUCCESS, albums.resultCode)
            assertTrue(albums.value!!.isNotEmpty())
            val tracks = mainFuture { browser.getChildren(albums.value!![0].mediaId, 0, 100, null) }
            assertEquals(LibraryResult.RESULT_SUCCESS, tracks.resultCode)
            assertTrue(tracks.value!!.isNotEmpty())
            assertTrue(tracks.value!![0].mediaMetadata.isPlayable == true)
            val item = mainFuture { browser.getItem(tracks.value!![0].mediaId) }
            assertEquals(tracks.value!![0].mediaId, item.value!!.mediaId)
            val lists = mainFuture { browser.getChildren("playlists", 0, 100, null) }
            assertEquals(LibraryResult.RESULT_SUCCESS, lists.resultCode)
            assertTrue(lists.value!!.isNotEmpty())
            val search = mainFuture { browser.search("Cory Wong", null) }
            assertEquals(LibraryResult.RESULT_SUCCESS, search.resultCode)
            val results = mainFuture { browser.getSearchResult("Cory Wong", 0, 10, null) }
            assertEquals(LibraryResult.RESULT_SUCCESS, results.resultCode)
            assertTrue(results.value!!.isNotEmpty())
        } finally { instrumentation.runOnMainSync { browser.release() } }
    }
}
