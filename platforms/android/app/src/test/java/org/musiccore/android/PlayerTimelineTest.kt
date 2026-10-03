package org.musiccore.android

import androidx.media3.common.MediaMetadata
import androidx.media3.common.SimpleBasePlayer
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class PlayerTimelineTest {
    @Test fun reuseTimelineButFollowCurrentTrackAndReorder() {
        val items=(0 until 5000).map {SimpleBasePlayer.MediaItemData.Builder("entry-$it")
            .setMediaMetadata(MediaMetadata.Builder().setTitle("Song $it").build()).build()}
        val cache=PlayerTimeline()
        val first=cache.builder(items).setCurrentMediaItemIndex(0).build()
        repeat(100){val next=cache.builder(items).setCurrentMediaItemIndex(4999).build()
            assertSame(first.timeline,next.timeline);assertEquals("Song 4999",next.currentMetadata.title)}
        assertEquals(4999,cache.index("entry-4999"))
        val reordered=cache.builder(items.reversed()).setCurrentMediaItemIndex(0).build()
        assertNotSame(first.timeline,reordered.timeline);assertEquals(0,cache.index("entry-4999"))
        assertEquals("Song 4999",reordered.currentMetadata.title)
        assertTrue(cache.builder(emptyList()).build().timeline.isEmpty)
    }
}
