package org.musiccore.android

import android.net.Uri
import android.webkit.WebResourceRequest
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class ControllerArtworkRequestTest {
    @Test fun packagedRasterLogosAreServedLocallyOnSetupAndPlayerWithTheirImageMimeType() {
        val context=RuntimeEnvironment.getApplication()
        val api=CoreApi(context).apply {configure("https://example.test")}
        val resources=ControllerResources(context,api)
        // Smaller cloud logos are data URLs; Audiobookshelf exceeds Vite's inline limit.
        val logos=context.assets.list("controller/assets")!!.filter {it.startsWith("audiobookshelf-")&&it.endsWith(".png")}
        assertEquals(1,logos.size)
        for(origin in listOf(ConnectionProfiles.SETUP,ConnectionProfiles.PLAYER))for(logo in logos){
            val request=object:WebResourceRequest {
                override fun getUrl()=Uri.parse("$origin/assets/$logo")
                override fun isForMainFrame()=false
                override fun isRedirect()=false
                override fun hasGesture()=false
                override fun getMethod()="GET"
                override fun getRequestHeaders()=emptyMap<String,String>()
            }
            val response=resources.intercept(request)!!
            assertEquals(200,response.statusCode);assertEquals("image/png",response.mimeType);assertNull(response.encoding)
            assertArrayEquals(context.assets.open("controller/assets/$logo").use {it.readBytes()},response.data.use {it.readBytes()})
        }
    }
    @Test fun originalsOmitServerResizeWhileThumbnailSizesRemainExplicit() {
        val row=JSONObject().put("url","https://example.test/music").put("username","listener")
        for((size,expected) in listOf("0" to null,null to "384","384" to "384","960" to "960")) {
            val url=SubsonicTransport.request(row,"test-secret","getCoverArt",coverArtParams("cover-id",size)).build().url
            assertEquals("cover-id",url.queryParameter("id"))
            assertEquals(expected,url.queryParameter("size"))
            assertEquals("listener",url.queryParameter("u"))
            assertNotNull(url.queryParameter("t"))
        }
    }
    @Test fun anOfflineThumbnailIsNeverReturnedAsAnOriginal() {
        val context=RuntimeEnvironment.getApplication()
        val api=CoreApi(context).apply {configure("https://example.test");userId="original_test"}
        val asset=UUID.randomUUID().toString();val revision="a".repeat(64)
        val image=byteArrayOf(137.toByte(),80,78,71,13,10,26,10,1)
        val offlinePath=OfflineStore(context,api).use {store->
            store.extras.put(asset,revision,"artwork",image,"image/png",OfflineStore.sha256(image))
            "/_offline/${store.scope}/$asset/$revision/artwork"
        }
        val resources=ControllerResources(context,api)
        fun request(query:String)=object:WebResourceRequest {
            override fun getUrl()=Uri.parse(api.base+offlinePath+query)
            override fun isForMainFrame()=false
            override fun isRedirect()=false
            override fun hasGesture()=false
            override fun getMethod()="GET"
            override fun getRequestHeaders()=emptyMap<String,String>()
        }
        val thumbnail=resources.intercept(request("?size=384"))!!
        assertEquals(200,thumbnail.statusCode)
        assertArrayEquals(image,thumbnail.data.use {it.readBytes()})
        val original=resources.intercept(request("?size=0"))!!
        assertEquals(404,original.statusCode)
        assertEquals(0,original.data.use {it.readBytes()}.size)
    }
}
