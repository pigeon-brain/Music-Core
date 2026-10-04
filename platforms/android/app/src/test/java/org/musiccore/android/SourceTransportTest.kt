package org.musiccore.android

import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.Response
import okhttp3.Protocol
import okhttp3.ResponseBody.Companion.toResponseBody
import org.json.JSONObject
import org.json.JSONArray
import org.junit.Test
import org.junit.Assert.*

class SourceTransportTest {
    private fun row(kind:String,url:String="https://server.test/music")=JSONObject().put("id","device-one").put("kind",kind).put("url",url).put("username","listener")
    @Test fun eachProviderInjectsNativeAuthWithoutSecretQueryOrBrowserDescriptor() {
        for(kind in SourceTransport.kinds) {
            val url=if(kind in setOf("onedrive","gdrive","dropbox","box","pcloud"))SourceTransport.server(kind,"") else "https://server.test/music"
            val spec=JSONObject().put("path","/library").put("query",JSONObject().put("offset",10));val before=spec.toString()
            val request=SourceTransport.request(row(kind,url),"native-secret",spec)
            assertFalse(request.url.toString().contains("native-secret"));assertEquals(before,spec.toString());assertEquals("10",request.url.queryParameter("offset"))
            when(kind){
                "plex"->assertEquals("native-secret",request.header("X-Plex-Token"))
                "jellyfin","emby"->{assertEquals("native-secret",request.header("X-Emby-Token"));assertTrue(request.header("X-Emby-Authorization")!!.contains("Music Core"))}
                "webdav","kodi"->assertEquals(okhttp3.Credentials.basic("listener","native-secret",Charsets.UTF_8),request.header("Authorization"))
                else->assertEquals("Bearer native-secret",request.header("Authorization"))
            }
        }
    }
    @Test fun cloudHostsAndUnsafeSpecsCannotRedirectInjectedCredentials() {
        for(kind in listOf("onedrive","gdrive","dropbox","box","pcloud"))try{SourceTransport.server(kind,"https://wrong.test");fail(kind)}catch(_:IllegalArgumentException){}
        val row=row("jellyfin")
        for(path in listOf("https://wrong.test/a","//wrong.test/a","/../a","/%2e%2e/a","/a?access_token=secret","/a#fragment","/a\\b"))try{SourceTransport.request(row,"secret",JSONObject().put("path",path));fail(path)}catch(_:IllegalArgumentException){}
        for(name in listOf("Authorization","X-Emby-Token","Cookie","Host","Range"))try{SourceTransport.request(row,"secret",JSONObject().put("path","/a").put("headers",JSONObject().put(name,"wrong")));fail(name)}catch(_:IllegalArgumentException){}
        for(name in listOf("access_token","token","api_key","password"))try{SourceTransport.request(row,"secret",JSONObject().put("path","/a").put("query",JSONObject().put(name,"wrong")));fail(name)}catch(_:IllegalArgumentException){}
    }
    @Test fun webdavXmlAndDropboxContentRequestsKeepMethodBodyAndSafeHeaders() {
        val xml="<?xml version=\"1.0\"?><propfind xmlns=\"DAV:\"><allprop/></propfind>"
        val req=SourceTransport.request(row("webdav"),"雪",JSONObject().put("path","/folder%20name/").put("method","PROPFIND").put("body",xml).put("response","text").put("headers",JSONObject().put("Depth","1")))
        assertEquals("PROPFIND",req.method);assertEquals("1",req.header("Depth"));val buffer=okio.Buffer();req.body!!.writeTo(buffer);assertEquals(xml,buffer.readUtf8())
        val dropbox=SourceTransport.request(row("dropbox",SourceTransport.server("dropbox","")),"token",JSONObject().put("path","/2/files/download").put("method","POST").put("headers",JSONObject().put("Dropbox-API-Arg",JSONObject().put("path","/Music/song.flac").toString())))
        assertEquals("content.dropboxapi.com",dropbox.url.host);assertEquals("POST",dropbox.method);assertEquals("/Music/song.flac",JSONObject(dropbox.header("Dropbox-API-Arg")!!).getString("path"))
    }
    @Test fun cloudMediaRedirectsStripAllCredentialsAndOnlyCarryRangePolicy() {
        val initial=SourceTransport.request(row("box",SourceTransport.server("box","")),"private-token",JSONObject().put("path","/2.0/files/123/content")).newBuilder().header("Range","bytes=42-").header("Cache-Control","no-store").build()
        val redirected=SourceTransport.redirectedRequest("box",initial,"https://dl.boxcloud.com/file/signed")
        assertNull(redirected.header("Authorization"));assertEquals("bytes=42-",redirected.header("Range"));assertEquals("no-store",redirected.header("Cache-Control"))
        for(url in listOf("https://boxcloud.com.evil.test/file","http://dl.boxcloud.com/file","https://user:pass@dl.boxcloud.com/file","https://127.0.0.1/file"))try{SourceTransport.redirectedRequest("box",initial,url);fail(url)}catch(_:IllegalArgumentException){}
        assertFalse(SourceTransport.redirectAllowed("jellyfin","https://server.test".toHttpUrl(),"https://another.test".toHttpUrl()))
    }
    @Test fun nativeLoginExtractsOnlyPublicIdentityAndReturnsTokenToCredentialOwner() {
        for(kind in listOf("jellyfin","emby","audiobookshelf")) {
            val source=JSONObject().put("rootPath","/music");val response=if(kind=="audiobookshelf")JSONObject().put("user",JSONObject().put("id","listener-id").put("token","native-token")).put("userDefaultLibraryId","library-one") else JSONObject().put("User",JSONObject().put("Id","listener-id")).put("AccessToken","native-token")
            assertEquals("native-token",SourceTransport.loginResult(kind,source,response));assertEquals("listener-id",source.getString("userId"));assertFalse(source.toString().contains("native-token"))
            if(kind=="audiobookshelf")assertEquals("library-one",source.getString("libraryId"))
        }
        try{SourceTransport.loginResult("jellyfin",JSONObject(),JSONObject().put("AccessToken","invalid"));fail()}catch(_:IllegalArgumentException){}
        assertEquals("https://eapi.pcloud.com",SourceTransport.server("pcloud","",JSONObject().put("region","eu")))
    }
    @Test fun rawResponseStatusAndEightMiBBoundApplyBeforeControllerSeesBody() {
        val request=SourceTransport.request(row("audiobookshelf"),"token",JSONObject().put("path","/api/libraries"))
        fun response(code:Int,text:String)=Response.Builder().request(request).protocol(Protocol.HTTP_1_1).code(code).message("fixture").body(text.toResponseBody()).build()
        assertEquals("xml body",SourceTransport.decode(response(200,"xml body"),JSONObject().put("response","text")))
        assertEquals(2,(SourceTransport.decode(response(200,"[{\"id\":1},{\"id\":2}]"),JSONObject()) as JSONArray).length())
        try{SourceTransport.decode(response(401,"private-token-server-error"),JSONObject());fail()}catch(e:CoreApi.Failure){assertEquals(401,e.status);assertFalse(e.message!!.contains("private-token"))}
        try{SourceTransport.decode(response(200,"x".repeat(8*1024*1024+1)),JSONObject().put("response","text"));fail()}catch(_:IllegalArgumentException){}
    }
    @Test fun audiobookshelfModernAccessTokenLoginAndMeProbeMatchServerContract() {
        val profile=row("audiobookshelf")
        val modern=JSONObject().put("user",JSONObject().put("id","listener-id").put("accessToken","current-token").put("token","legacy-token").put("refreshToken","private-refresh")).put("userDefaultLibraryId","library-one")
        assertEquals("current-token",SourceTransport.probeWithExchange(profile,"password",true){secret,spec->
            assertEquals("",secret);assertEquals("/login",spec.getString("path"));assertEquals("POST",spec.getString("method"));assertEquals("password",spec.getJSONObject("body").getString("password"));modern
        })
        assertEquals("token",profile.getString("auth"));assertEquals("listener-id",profile.getJSONObject("source").getString("userId"));assertFalse(profile.toString().contains("private-refresh"));assertFalse(profile.toString().contains("current-token"))
        assertEquals("current-token",SourceTransport.probeWithExchange(profile,"current-token",false){secret,spec->
            assertEquals("current-token",secret);assertEquals("/api/me",spec.getString("path"));assertEquals("GET",spec.optString("method","GET"));JSONObject().put("id","verified-listener")
        })
        assertEquals("verified-listener",profile.getJSONObject("source").getString("userId"))
        assertEquals("flat-token",SourceTransport.loginResult("audiobookshelf",JSONObject(),JSONObject().put("id","flat-user").put("accessToken","flat-token")))
        assertEquals("fallback-token",SourceTransport.loginResult("audiobookshelf",JSONObject(),JSONObject().put("user",JSONObject().put("id","listener-id")).put("token","fallback-token")))
        try{SourceTransport.probeWithExchange(profile,"current-token",false){_,_->JSONObject().put("error","missing identity")};fail()}catch(_:IllegalArgumentException){}
    }
    @Test fun nativeMediaResolversUseAuthorizedSourceRequestsAndTokenFreeCdnLinks() {
        val plex=SourceTransport.mediaRequest(row("plex"),"token",JSONObject().put("resolve","plex").put("id","123")){spec->
            assertEquals("/library/metadata/123",spec.getString("path"));JSONObject("{\"MediaContainer\":{\"Metadata\":[{\"Media\":[{\"Part\":[{\"key\":\"/library/parts/123/file.flac\"}]}]}]}}")
        }
        assertEquals("/music/library/parts/123/file.flac",plex.url.encodedPath);assertEquals("token",plex.header("X-Plex-Token"))
        val cloud=SourceTransport.mediaRequest(row("pcloud",SourceTransport.server("pcloud","")),"token",JSONObject().put("resolve","pcloud").put("id","123")){spec->assertEquals("123",spec.getJSONObject("query").getString("fileid"));JSONObject().put("result",0).put("hosts",JSONArray().put("c63.pcloud.com")).put("path","/signed/audio.flac")}
        assertEquals("c63.pcloud.com",cloud.url.host);assertNull(cloud.header("Authorization"));assertFalse(cloud.url.toString().contains("token"))
        val abs=SourceTransport.mediaRequest(row("audiobookshelf"),"token",JSONObject().put("resolve","audiobookshelf").put("id","item-one::42")){spec->assertEquals("/api/items/item-one",spec.getString("path"));JSONObject().put("media",JSONObject().put("tracks",JSONArray().put(JSONObject().put("metadata",JSONObject().put("ino",42)).put("contentUrl","/s/item/item-one/audio.flac"))))}
        assertEquals("/music/s/item/item-one/audio.flac",abs.url.encodedPath);assertEquals("Bearer token",abs.header("Authorization"))
        val methods=mutableListOf<String>()
        val kodi=SourceTransport.mediaRequest(row("kodi"),"password",JSONObject().put("resolve","kodi").put("id","13")){spec->val method=spec.getJSONObject("body").getString("method");methods.add(method)
            if(method=="AudioLibrary.GetSongDetails")JSONObject().put("result",JSONObject().put("songdetails",JSONObject().put("file","/Music/audio.flac"))) else JSONObject().put("result",JSONObject().put("protocol","http").put("details",JSONObject().put("path","vfs/%2fMusic%2faudio.flac")))
        }
        assertEquals(listOf("AudioLibrary.GetSongDetails","Files.PrepareDownload"),methods);assertEquals("/music/vfs/%2fMusic%2faudio.flac",kodi.url.encodedPath)
    }
}
