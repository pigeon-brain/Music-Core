package org.musiccore.android

import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.util.Base64
import kotlinx.coroutines.*
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.time.Duration

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class PlaylistDocumentsTest {
    @Test fun currentSettingsBackupPreservesRestartSecondsAndCoverSizeWithoutAllowingSecrets() {
        val playback=JSONObject().put("restartPrevious",true).put("restartPreviousSeconds",5).put("mixCount",30).put("keepScreenAwake",false)
        val prefs=JSONObject().put("pageSize",100).put("collapsed",false).put("albumView","stack").put("coverSize",180).put("playback",playback)
        val value=JSONObject().put("format","music-core-display-settings").put("version",3).put("created","2026-10-09").put("preferences",prefs)
        PlaylistDocuments.validateDisplaySettings(value.toString())
        for(seconds in listOf(0,31,1.5,"3")){
            playback.put("restartPreviousSeconds",seconds)
            try{PlaylistDocuments.validateDisplaySettings(value.toString());fail("invalid threshold accepted")}catch(_:IllegalArgumentException){}
        }
        playback.put("restartPreviousSeconds",3).put("token","private")
        try{PlaylistDocuments.validateDisplaySettings(value.toString());fail("private data accepted")}catch(_:IllegalArgumentException){}
    }
    @Test fun playbackSettingsBackupAcceptsV2AndRejectsUnboundedOrPrivateData() {
        val playback=JSONObject().put("restartPrevious",false).put("mixCount",200).put("keepScreenAwake",true)
        val value=JSONObject().put("format","music-core-display-settings").put("version",2).put("created","2026-10-03")
            .put("preferences",JSONObject().put("pageSize",50).put("collapsed",false).put("albumView","grid").put("playback",playback))
        PlaylistDocuments.validateDisplaySettings(value.toString())
        playback.put("mixCount",999)
        try{PlaylistDocuments.validateDisplaySettings(value.toString());fail("unbounded mix accepted")}catch(_:IllegalArgumentException){}
        playback.put("mixCount",30).put("password","private")
        try{PlaylistDocuments.validateDisplaySettings(value.toString());fail("private data accepted")}catch(_:IllegalArgumentException){}
    }
    @Test fun displaySettingsUseJsonDocumentAndRejectOtherData() {
        val activity=Robolectric.buildActivity(Activity::class.java).setup().get()
        val scope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
        val launched=mutableListOf<Intent>()
        val adapter=PlaylistDocuments(activity,scope,{"account"}){intent,_->launched+=intent}
        val value=JSONObject().put("format","music-core-display-settings").put("version",1).put("created","2026-10-03")
            .put("preferences",JSONObject().put("pageSize",50).put("collapsed",true).put("albumView","list"))
        try {
            val body=JSONObject().put("format","display-settings").put("filename","settings.json").put("text",value.toString())
            adapter.start("save-json",body,{},{fail(it)})
            assertEquals("application/json",launched.last().type);assertEquals(Intent.ACTION_CREATE_DOCUMENT,launched.last().action)
            adapter.cancel()
            value.put("token","unexpected")
            try{adapter.start("private",body.put("text",value.toString()),{},{fail(it)});fail("unknown data accepted")}catch(_:IllegalArgumentException){}
            try{PlaylistDocuments.readBounded(ByteArrayInputStream(ByteArray(16385)),limit=16384);fail("settings limit not enforced")}catch(_:IllegalArgumentException){}
            assertEquals(1,launched.size)
        }finally{adapter.cancel();scope.cancel();activity.finish()}
    }
    @Test fun importDocumentsHaveAnExplicit16MiBLimitWithoutChangingPlaylistLimit() {
        val bytes=ByteArray(3*1024*1024){65}
        assertArrayEquals(bytes,PlaylistDocuments.readBounded(ByteArrayInputStream(bytes),limit=16*1024*1024))
        try{PlaylistDocuments.readBounded(ByteArrayInputStream(bytes));fail("legacy limit changed")}catch(_:IllegalArgumentException){}
        try{PlaylistDocuments.readBounded(ByteArrayInputStream(ByteArray(16*1024*1024+1)),limit=16*1024*1024);fail("import limit not enforced")}catch(_:IllegalArgumentException){}
    }
    @Test fun readLimitPreservesLegacyBytesAndStopsAtTheLimit() {
        val bytes=byteArrayOf(-1,-2,65,0,13,0,10,0)
        assertArrayEquals(bytes,PlaylistDocuments.readBounded(ByteArrayInputStream(bytes)))
        val large=ByteArray(PlaylistDocuments.MAX_BYTES+100)
        val input=ByteArrayInputStream(large)
        try{PlaylistDocuments.readBounded(input);fail("oversized document accepted")}catch(_:IllegalArgumentException){}
        assertEquals(99,input.available())
        assertEquals(PlaylistDocuments.MAX_BYTES,PlaylistDocuments.readBounded(ByteArrayInputStream(large.copyOf(PlaylistDocuments.MAX_BYTES))).size)
    }
    @Test fun nativePickerPreservesReadBytesAndWritesUtf8WithoutStoragePermission() {
        val activity=Robolectric.buildActivity(Activity::class.java).setup().get()
        val scope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
        val launched=mutableListOf<Pair<Intent,Int>>();val replies=mutableListOf<JSONObject>();val errors=mutableListOf<String>()
        val adapter=PlaylistDocuments(activity,scope,{"account"}){intent,code->launched+=intent to code}
        val uri=Uri.parse("content://fixture/playlist.m3u")
        val input=byteArrayOf(-1,-2,65,0,10,0)
        shadowOf(activity.contentResolver).registerInputStream(uri,ByteArrayInputStream(input))
        try {
            adapter.start("open",null,{replies+=it},{errors+=it})
            assertEquals(Intent.ACTION_OPEN_DOCUMENT,launched.last().first.action)
            assertTrue(launched.last().first.hasCategory(Intent.CATEGORY_OPENABLE))
            adapter.result(launched.last().second,Activity.RESULT_OK,Intent().setData(uri))
            pump {replies.isNotEmpty()||errors.isNotEmpty()}
            assertTrue(errors.toString(),errors.isEmpty())
            assertArrayEquals(input,Base64.decode(replies.last().getString("content_base64"),Base64.NO_WRAP))
            val text="#EXTM3U\r\n./음악/夜.flac\r\n";val output=ByteArrayOutputStream()
            shadowOf(activity.contentResolver).registerOutputStream(uri,output)
            adapter.start("save",JSONObject().put("filename","목록.m3u8").put("text",text),{replies+=it},{errors+=it})
            assertEquals(Intent.ACTION_CREATE_DOCUMENT,launched.last().first.action)
            assertEquals("목록.m3u8",launched.last().first.getStringExtra(Intent.EXTRA_TITLE))
            adapter.result(launched.last().second,Activity.RESULT_OK,Intent().setData(uri))
            pump {replies.size==2||errors.isNotEmpty()}
            assertTrue(errors.toString(),errors.isEmpty());assertArrayEquals(text.toByteArray(Charsets.UTF_8),output.toByteArray())
        }finally{adapter.cancel();scope.cancel();activity.finish()}
    }
    @Test fun cancelledPickerLateResultCannotWriteForANewRequestOrAccount() {
        val activity=Robolectric.buildActivity(Activity::class.java).setup().get()
        val scope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
        var identity="first";val launched=mutableListOf<Int>();val replies=mutableListOf<JSONObject>()
        val adapter=PlaylistDocuments(activity,scope,{identity}){_,code->launched+=code}
        val uri=Uri.parse("content://fixture/out");val output=ByteArrayOutputStream()
        shadowOf(activity.contentResolver).registerOutputStream(uri,output)
        val body=JSONObject().put("filename","list.m3u8").put("text","#EXTM3U\r\n./song.flac\r\n")
        try {
            adapter.start("one",body,{replies+=it},{fail(it)})
            try{adapter.start("busy",body,{},{fail(it)});fail("two pickers accepted")}catch(_:IllegalArgumentException){}
            adapter.cancel("one");adapter.start("two",body,{replies+=it},{fail(it)})
            assertFalse(adapter.result(launched.first(),Activity.RESULT_OK,Intent().setData(uri)))
            identity="second"
            assertTrue(adapter.result(launched.last(),Activity.RESULT_OK,Intent().setData(uri)))
            assertEquals(0,output.size());assertEquals(2,replies.size);assertTrue(replies.all {it.getBoolean("cancelled")})
            adapter.start("three",null,{replies+=it},{fail(it)});adapter.result(launched.last(),Activity.RESULT_CANCELED,null)
            assertEquals(3,replies.size)
        }finally{adapter.cancel();scope.cancel();activity.finish()}
    }
    @Test fun onlyUserChosenContentDocumentsAndBoundedM3u8CanBeWritten() {
        val activity=Robolectric.buildActivity(Activity::class.java).setup().get();val scope=CoroutineScope(SupervisorJob()+Dispatchers.Main.immediate)
        var code=0;var failed=false
        val adapter=PlaylistDocuments(activity,scope,{"account"}){_,c->code=c}
        try {
            for(body in listOf(JSONObject().put("filename","../list.m3u8").put("text","#EXTM3U"),
                JSONObject().put("filename","list.m3u8").put("text","#EXTM3U"+"x".repeat(PlaylistDocuments.MAX_BYTES)))) {
                try{adapter.start("bad",body,{},{fail(it)});fail("invalid save accepted")}catch(_:IllegalArgumentException){}
            }
            adapter.start("open",null,{fail("unexpected success")},{failed=true})
            adapter.result(code,Activity.RESULT_OK,Intent().setData(Uri.parse("file:///private/secret")))
            assertTrue(failed)
        }finally{adapter.cancel();scope.cancel();activity.finish()}
    }
    private fun pump(done:()->Boolean){repeat(200){shadowOf(android.os.Looper.getMainLooper()).idleFor(Duration.ofMillis(20));if(done())return;Thread.sleep(10)};fail("document operation did not finish")}
}
