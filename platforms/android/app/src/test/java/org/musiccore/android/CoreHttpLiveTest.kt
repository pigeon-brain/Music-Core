package org.musiccore.android

import kotlinx.coroutines.runBlocking
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

/** Explicit opt-in, read-only check through the production HTTP adapter. No credentials in source. */
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class CoreHttpLiveTest {
    @Test fun configuredServerSupportsStatusAlbumAndCatalogQueries()=runBlocking {
        val origin=System.getenv("MUSIC_CORE_VERIFY_ORIGIN") ?: ""
        assumeTrue("Set MUSIC_CORE_VERIFY_ORIGIN for a trusted read-only server check",origin.isNotEmpty())
        CoreApi.token=""
        val api=CoreApi(RuntimeEnvironment.getApplication()).apply {configure(origin)}
        val status=api.request("/status")
        assertTrue(status.getInt("file_count")>0);assertEquals(status.getString("user_id"),api.userId)
        val albums=api.request("/browse/albums?limit=1").getJSONArray("items")
        assertEquals(1,albums.length())
        val result=api.request("/catalog/query","POST",JSONObject().put("limit",1))
        assertEquals(1,result.getJSONArray("items").length())
        assertTrue(result.getInt("total")>0)
    }
}
