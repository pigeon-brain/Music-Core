package org.musiccore.android

import android.content.Context
import android.net.Uri
import android.os.Looper
import androidx.media3.common.*
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.ByteArrayDataSource
import androidx.media3.datasource.DataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.session.MediaBrowser
import com.google.common.util.concurrent.ListenableFuture
import kotlinx.coroutines.runBlocking
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.UUID
import java.util.concurrent.TimeUnit

@UnstableApi
@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class CoreMediaLibraryTest {
    private val context:Context get()=RuntimeEnvironment.getApplication()
    private inner class Server:CoreApi(context) {
        val collection=UUID.randomUUID().toString();var revision="a".repeat(64)
        val tracks=(0..1).map {JSONObject().put("id",UUID.randomUUID().toString()).put("available",true)
            .put("metadata",JSONObject().put("title","곡 $it").put("duration",20).put("artist",JSONArray().put("가수")).put("album","앨범"))}
        val ordered=listOf(tracks[0],tracks[1],tracks[0]);val session=UUID.randomUUID().toString()
        val requests=mutableListOf<String>();val replacements=mutableListOf<JSONObject>();var claims=0
        var failReplace=false;var mutateDuringBrowse:()->Unit={}
        val state:JSONObject
        init {
            configure("https://core-browse.invalid");userId="core_browse";sessionId=session
            state=JSONObject().put("id",session).put("version",1).put("transport_revision",1).put("seek_revision",1)
                .put("queue",JSONArray()).put("current",JSONObject.NULL).put("current_entry_id",JSONObject.NULL)
                .put("playback_id",UUID.randomUUID().toString()).put("desired_state","paused").put("desired_position",0)
                .put("output",JSONObject().put("id",JSONObject.NULL).put("generation",1).put("connected",false))
        }
        private fun snapshot()=JSONObject(state.toString())
        private fun advance() {state.put("version",state.getInt("version")+1).put("transport_revision",state.getInt("transport_revision")+1)}
        override suspend fun request(path:String,method:String,body:JSONObject?,expectedOrigin:String?):JSONObject {
            require(expectedOrigin==null || expectedOrigin==base);requests.add(path)
            val uri=Uri.parse("https://core-browse.invalid$path")
            return when {
                path.startsWith("/browse/albums")->JSONObject().put("items",JSONArray().put(JSONObject().put("id",collection).put("title","앨범")))
                path=="/playlists"->JSONObject().put("items",JSONArray().put(JSONObject().put("id",collection).put("name","목록")))
                path.startsWith("/browse/collections/")-> {
                    val expected=uri.getQueryParameter("expected_revision")
                    if(expected!=null && expected!=revision) throw Failure(409,"목록이 변경됐습니다.")
                    val offset=uri.getQueryParameter("offset")?.toInt() ?: 0;val limit=uri.getQueryParameter("limit")?.toInt() ?: 100
                    mutateDuringBrowse()
                    JSONObject().put("kind",uri.pathSegments[2]).put("id",collection).put("name","목록").put("revision",revision).put("total",3)
                        .put("offset",offset).put("items",JSONArray(ordered.drop(offset).take(limit)))
                }
                path.substringBefore("?").endsWith("/commands")-> {
                    val command=checkNotNull(body)
                    when(command.getString("action")) {
                        "replace"->{
                            replacements.add(JSONObject(command.toString()))
                            val ref=command.getJSONObject("source").getJSONObject("collection")
                            if(failReplace || ref.getString("expected_revision")!=revision) throw Failure(409,"목록이 변경됐습니다.")
                            val queue=JSONArray(ordered.map {JSONObject().put("id",UUID.randomUUID().toString()).put("asset_id",it.getString("id")).put("track",it)})
                            val current=queue.getJSONObject(command.getInt("start_index"))
                            state.put("queue",queue).put("current",current).put("current_entry_id",current.getString("id"))
                                .put("desired_state",if(command.getBoolean("play_when_ready")) "playing" else "paused")
                        }
                        "play"->state.put("desired_state","playing")
                        "pause"->state.put("desired_state","paused")
                        "select"->{
                            val queue=state.getJSONArray("queue");val selected=(0 until queue.length()).map {queue.getJSONObject(it)}.single {it.getString("id")==command.getString("entry_id")}
                            state.put("current",selected).put("current_entry_id",selected.getString("id")).put("playback_id",UUID.randomUUID().toString())
                                .put("desired_state",if(command.getBoolean("play_when_ready")) "playing" else "paused")
                        }
                        else->error("Unexpected command")
                    }
                    advance();JSONObject().put("session",snapshot())
                }
                path.substringBefore("?").endsWith("/output/claim")-> {claims++;state.getJSONObject("output").put("id",clientId).put("connected",true);advance()
                    JSONObject().put("session",snapshot()).put("lease_seconds",15).put("lease_token","x".repeat(64))}
                path.substringBefore("?").endsWith("/output/ticket")->JSONObject().put("playback_id",state.getString("playback_id")).put("url","/api/media/${state.getJSONObject("current").getString("asset_id")}?ticket=fake")
                path.contains("/output/report")->JSONObject().put("session",snapshot()).put("lease_seconds",15)
                path.startsWith("/playback/sessions/$session")->snapshot()
                else->error("Unexpected path: $path")
            }
        }
    }
    private fun pump(done:()->Boolean) {
        val deadline=System.nanoTime()+TimeUnit.SECONDS.toNanos(8)
        while(!done() && System.nanoTime()<deadline) {shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofMillis(20));Thread.sleep(5)}
        assertTrue("MediaLibrary operation timed out",done())
    }
    private fun <T> await(future:ListenableFuture<T>):T {pump {future.isDone};return future.get(1,TimeUnit.SECONDS)}
    private fun withBrowser(work:(Server,MediaBrowser,ExoPlayer)->Unit) {
        val api=Server();PlaybackCache.settings(context,JSONObject().put("max_bytes",0).put("prefetch",false))
        val controller=Robolectric.buildService(CorePlaybackService::class.java).create();val service=controller.get()
        val bytes=ByteBuffer.allocate(320044).order(ByteOrder.LITTLE_ENDIAN).apply {
            put("RIFF".toByteArray());putInt(320036);put("WAVEfmt ".toByteArray());putInt(16);putShort(1);putShort(1)
            putInt(8000);putInt(16000);putShort(2);putShort(16);put("data".toByteArray());putInt(320000)
        }.array()
        val player=ExoPlayer.Builder(context).setMediaSourceFactory(DefaultMediaSourceFactory(DataSource.Factory {ByteArrayDataSource(bytes)})).build()
        ReflectionHelpers.getField<ExoPlayer>(service,"decoder").release()
        ReflectionHelpers.setField(service,"decoder",player);ReflectionHelpers.setField(service,"api",api);ReflectionHelpers.setField(service,"coreLibrary",CoreMediaLibrary(api))
        val browser=await(MediaBrowser.Builder(context,service.sessions.single().token).buildAsync())
        try {work(api,browser,player)} finally {browser.release();controller.destroy();PlaybackCache.resetForTest()}
    }
    @Test fun scopedPagedIdsKeepDuplicateOccurrenceAndResolveWithoutAudioUri()=runBlocking {
        val api=Server();val library=CoreMediaLibrary(api)
        val folder=library.children("playlists",0,100).single();val items=library.children(folder.mediaId,0,100)
        assertNotEquals(items[0].mediaId,items[2].mediaId)
        val second=library.children(folder.mediaId,2,1).single();assertEquals(items[2].mediaId,second.mediaId)
        val ref=CoreMediaId.parse(second.mediaId);assertEquals(2,ref.index);assertEquals(api.tracks[0].getString("id"),ref.asset)
        assertNull(library.item(second.mediaId).localConfiguration)
        assertEquals(2,library.selection(second.mediaId).getInt("start_index"))
        assertTrue(api.requests.any {it.contains("offset=2&limit=1")})
    }
    @Test fun staleRevisionWrongAccountAndMalformedSelectionAreRejected()=runBlocking {
        val api=Server();val library=CoreMediaLibrary(api);val folder=library.children("albums",0,100).single().mediaId
        val old=library.children(folder,0,100).first().mediaId
        api.revision="b".repeat(64)
        try {library.item(old);fail()} catch(failure:CoreApi.Failure) {assertEquals(409,failure.status)}
        api.userId="other"
        try {library.children(folder,0,100);fail()} catch(_:IllegalArgumentException) {}
        try {library.selection(old);fail()} catch(_:IllegalArgumentException) {}
        assertThrows(IllegalArgumentException::class.java) {CoreMediaId.parse("core-track:../../private")}
        assertThrows(IllegalArgumentException::class.java) {CoreMediaId.parse(old.replace(":0:",":5000:"))}
        Unit
    }
    @Test fun accountChangeDuringFetchDiscardsReturnedMetadata()=runBlocking {
        val api=Server();val library=CoreMediaLibrary(api);val folder=library.children("playlists",0,100).single().mediaId
        api.mutateDuringBrowse={api.userId="another"}
        try {library.children(folder,0,100);fail("cross-account response accepted")} catch(_:IllegalArgumentException) {}
    }
    @Test fun mediaBrowserPlaylistSelectionExpandsCoreQueueAtDuplicateIndexWithoutAutoplay()=withBrowser {api,browser,player->
        val folder=await(browser.getChildren("playlists",0,100,null)).value!!.single()
        val items=await(browser.getChildren(folder.mediaId,0,100,null)).value!!
        browser.setMediaItem(items[2]);browser.prepare()
        pump {browser.mediaItemCount==3 && browser.currentMediaItemIndex==2 && player.playbackState==Player.STATE_READY}
        assertFalse(player.playWhenReady);assertEquals("paused",api.state.getString("desired_state"))
        assertEquals(2,api.replacements.single().getInt("start_index"));assertEquals("playlist",api.replacements.single().getJSONObject("source").getJSONObject("collection").getString("kind"))
        browser.play();pump {player.playWhenReady && api.state.getString("desired_state")=="playing"}
        browser.pause();pump {!player.playWhenReady}
        browser.seekToDefaultPosition(1);pump {browser.currentMediaItemIndex==1};assertFalse(player.playWhenReady)
    }
    @Test fun mediaBrowserAlbumSelectionUsesCoreCollectionInsteadOfNativeSort()=withBrowser {api,browser,player->
        val album=await(browser.getChildren("albums",0,100,null)).value!!.single()
        val rows=await(browser.getChildren(album.mediaId,0,100,null)).value!!
        browser.setMediaItem(rows[1]);browser.prepare();pump {browser.mediaItemCount==3 && browser.currentMediaItemIndex==1}
        assertEquals("album",api.replacements.single().getJSONObject("source").getJSONObject("collection").getString("kind"))
        assertEquals(1,api.claims);assertFalse(player.playWhenReady)
    }
    @Test fun conflictBetweenBrowseAndQueueMutationCannotReplaceQueueOrClaimOutput()=withBrowser {api,browser,player->
        val folder=await(browser.getChildren("playlists",0,100,null)).value!!.single()
        val item=await(browser.getChildren(folder.mediaId,0,100,null)).value!![1]
        api.failReplace=true;browser.setMediaItem(item)
        pump {api.replacements.size==1};shadowOf(Looper.getMainLooper()).idleFor(java.time.Duration.ofSeconds(2))
        assertEquals(0,api.state.getJSONArray("queue").length());assertEquals(0,api.claims);assertEquals(0,player.mediaItemCount)
    }
}
