package org.musiccore.android

import android.content.Context
import android.database.sqlite.SQLiteDatabase
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.net.HttpURLConnection
import java.net.URL
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class OfflineExtrasTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private fun api()=CoreApi(context).apply {configure("https://extras-test.invalid");userId="test_"+UUID.randomUUID()}
    private fun track(store:OfflineStore,content:String=UUID.randomUUID().toString()):JSONObject {
        val hash=OfflineStore.sha256(content.toByteArray());store.file(hash).writeText(content)
        val item=JSONObject().put("id",UUID.randomUUID().toString()).put("sha256",hash).put("bytes",content.length)
            .put("metadata",JSONObject().put("title","fixture").put("duration",60)).put("preferences",JSONObject().put("version",0))
        store.remember(item)
        val id=store.savePlan(JSONObject().put("name","fixture").put("source",JSONObject().put("asset_ids",JSONArray().put(item.getString("id")))))
        store.complete(id,JSONObject().put("items",JSONArray().put(item)).put("order",JSONArray().put(item.getString("id"))))
        return item
    }
    private fun put(store:OfflineStore,track:JSONObject,data:ByteArray,kind:String="artwork")=store.extras.put(track.getString("id"),track.getString("sha256"),kind,data,if(kind=="artwork") "image/png" else "application/json",OfflineStore.sha256(data))
    private fun state(store:OfflineStore,track:JSONObject)=store.extras.state(track.getString("id"),track.getString("sha256"))
    @Test fun coversDeduplicateAcrossTracksAndStaleRefreshRetainsDataWithoutTouchingAudio() {
        val api=api();lateinit var a:JSONObject;lateinit var b:JSONObject
        OfflineStore(context,api).use {store->
            a=track(store);b=track(store);val image="same cover".toByteArray()
            put(store,a,image);put(store,b,image)
            assertEquals(image.size.toLong(),store.extras.usedBytes())
            store.extras.failed(a.getString("id"),a.getString("sha256"),"artwork")
            assertEquals("ready",state(store,a).getJSONObject("artwork").getString("status"))
            assertFalse(state(store,a).getJSONObject("artwork").isNull("error"))
            store.deletePlan(store.planHeaders().first().first);store.trim()
            assertEquals(image.size.toLong(),store.extras.usedBytes())
        }
        OfflineStore(context,api).use {store->
            assertTrue(store.extras.usedBytes()>0)
            store.planHeaders().forEach {store.deletePlan(it.first)};store.trim();assertEquals(0L,store.extras.usedBytes())
        }
        api.userId="another_"+UUID.randomUUID()
        OfflineStore(context,api).use {assertNull(it.extras.bytes(a.getString("id"),a.getString("sha256"),"artwork"))}
    }
    @Test fun audioReservationEvictsOptionalDataAndRevisionMismatchCannotReadPreviousLyrics() {
        OfflineStore(context,api()).use {store->
            val item=track(store)
            put(store,item,ByteArray(6*1024*1024))
            store.config(JSONObject().put("max_bytes",50L*1024*1024).put("wifi_only",true).put("downloads_paused",true))
            assertEquals(0L,store.extras.usedBytes()) // Lowering a limit also works while downloads are paused.
            put(store,item,"{\"text\":\"local\"}".toByteArray(),"lyrics")
            assertEquals("pending",store.extras.state(item.getString("id"),"0".repeat(64)).getJSONObject("lyrics").getString("status"))
            store.trim(store.maxBytes-store.file(item.getString("sha256")).length())
            assertEquals(0L,store.extras.usedBytes());assertTrue(store.file(item.getString("sha256")).isFile)
            assertEquals("evicted",state(store,item).getJSONObject("lyrics").getString("status"))
            assertThrows(IllegalArgumentException::class.java) {put(store,item,ByteArray(6*1024*1024))}
        }
    }
    private class Reply(url:String,private val bytes:ByteArray,private val status:Int=200,private val length:Long=bytes.size.toLong(),private val digest:String=OfflineStore.sha256(bytes)):HttpURLConnection(URL(url)) {
        var read=false
        override fun getResponseCode()=status
        override fun getHeaderField(name:String)=when(name){"Content-Length"->length.toString();"X-Content-SHA256"->digest;else->null}
        override fun getContentType()=if(url.path.endsWith("lyrics")) "application/json" else "image/png"
        override fun getInputStream()=bytes.inputStream().also {read=true}
        override fun connect() {};override fun disconnect() {};override fun usingProxy()=false
    }
    @Test fun downloaderUsesHeadForSharedArtAndMissingOrFailedLyricsDoNotBlockAudio()=runBlocking {
        OfflineStore(context,api()).use {store->
            val a=track(store);val b=track(store);val replies=mutableListOf<Reply>()
            val connect:(String)->HttpURLConnection={url->Reply(url,"picture".toByteArray(),if(url.contains("/lyrics?")) 503 else 200).also {replies.add(it)}}
            ExtrasDownload.fetch(store,a,{},connect);ExtrasDownload.fetch(store,b,{},connect)
            assertEquals(1,replies.count {it.read}) // Second album cover needs only HEAD.
            assertEquals("error",state(store,b).getJSONObject("lyrics").getString("status"))
            assertTrue(store.cached(b.getString("id"))!=null);assertEquals("ready",store.plans().last().getString("status"))
            assertTrue(store.extras.candidates().isEmpty()) // Durable negative/error backoff.
            store.extras.refreshNow()
            ExtrasDownload.fetch(store,b,{}, {url->Reply(url,byteArrayOf(),204)})
            assertEquals("empty",state(store,b).getJSONObject("artwork").getString("status"))
            assertEquals("empty",state(store,b).getJSONObject("lyrics").getString("status"))
        }
    }
    @Test fun oversizedBodiesAndBadHashesStayOptionalAndAreNeverPersisted()=runBlocking {
        OfflineStore(context,api()).use {store->
            val item=track(store);val replies=mutableListOf<Reply>()
            ExtrasDownload.fetch(store,item,{}, {url->Reply(url,"data".toByteArray(),length=100L*1024*1024).also {replies.add(it)}})
            assertTrue(replies.none {it.read});assertEquals(0L,store.extras.usedBytes())
            store.extras.refreshNow()
            ExtrasDownload.fetch(store,item,{}, {url->Reply(url,"{}".toByteArray(),digest="0".repeat(64))})
            assertEquals(0L,store.extras.usedBytes());assertNotNull(store.cached(item.getString("id")))
        }
    }
    @Test fun versionFourUpgradeKeepsAudioPlansAndPendingOperations() {
        val api=api();lateinit var item:JSONObject;lateinit var scope:String
        OfflineStore(context,api).use {store->item=track(store);scope=store.scope;store.enqueue(UUID.randomUUID().toString(),item.getString("id"),"preferences",JSONObject().put("rating",4))}
        SQLiteDatabase.openDatabase(context.getDatabasePath("offline-$scope.db").path,null,SQLiteDatabase.OPEN_READWRITE).use {it.execSQL("DROP TABLE extras");it.execSQL("DROP TABLE playlist_drafts");it.execSQL("DROP TABLE listening");it.version=4}
        OfflineStore(context,api).use {store->
            assertEquals(1,store.planHeaders().size);assertEquals(1,store.outbox().size);assertNotNull(store.cached(item.getString("id")))
            put(store,item,"upgrade cover".toByteArray());assertEquals("ready",state(store,item).getJSONObject("artwork").getString("status"))
        }
    }
    @Test @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    fun localArtworkRouteRejectsAnotherAccountAndNativeThumbnailIsBounded() {
        val api=api()
        OfflineStore(context,api).use {store->
            val item=track(store)
            val bitmap=android.graphics.Bitmap.createBitmap(2048,1024,android.graphics.Bitmap.Config.ARGB_8888)
            bitmap.eraseColor(android.graphics.Color.BLUE)
            val bytes=java.io.ByteArrayOutputStream().use {out->bitmap.compress(android.graphics.Bitmap.CompressFormat.PNG,100,out);out.toByteArray()};bitmap.recycle()
            put(store,item,bytes)
            val thumb=store.extras.thumbnail(item.getString("id"),item.getString("sha256"))!!
            assertTrue(thumb.size<=256*1024)
            val decoded=android.graphics.BitmapFactory.decodeByteArray(thumb,0,thumb.size)
            assertTrue(decoded.width<=512 && decoded.height<=512);decoded.recycle()
            // Thumbnail decoding must never rewrite the saved cover or audio revision.
            assertArrayEquals(bytes,store.extras.bytes(item.getString("id"),item.getString("sha256"),"artwork"))
            assertNotNull(store.cached(item.getString("id")))
            assertNull(store.extras.thumbnail(item.getString("id"),"0".repeat(64)))
            val path=state(store,item).getJSONObject("artwork").getString("url")
            fun request(path:String)=object:android.webkit.WebResourceRequest {
                override fun getUrl()=android.net.Uri.parse(api.base+path)
                override fun isForMainFrame()=false;override fun isRedirect()=false;override fun hasGesture()=false
                override fun getMethod()="GET";override fun getRequestHeaders()=mutableMapOf<String,String>()
            }
            val resources=ControllerResources(context,api)
            val response=resources.intercept(request(path))!!
            assertEquals(200,response.statusCode);assertArrayEquals(bytes,response.data.use {it.readBytes()})
            assertEquals(404,resources.intercept(request(path.replace(store.scope,"0".repeat(32))))!!.statusCode)
            api.userId="changed_"+UUID.randomUUID()
            assertEquals(404,resources.intercept(request(path))!!.statusCode)
        }
    }
}
