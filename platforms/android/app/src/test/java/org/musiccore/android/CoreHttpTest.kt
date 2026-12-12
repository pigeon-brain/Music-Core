package org.musiccore.android

import kotlinx.coroutines.*
import okhttp3.*
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.ResponseBody.Companion.toResponseBody
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config
import java.net.ServerSocket
import java.security.KeyPairGenerator
import java.security.Signature
import java.util.Base64
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread

@RunWith(RobolectricTestRunner::class)
@Config(sdk=[34])
class CoreHttpTest {
    private fun reply(request:Request, code:Int=200, body:String="{}")=Response.Builder().request(request)
        .protocol(Protocol.HTTP_1_1).code(code).message("fixture").body(body.toResponseBody("application/json".toMediaType())).build()

    @Test fun cancellingBodyReadClosesTheRealSocket()=runBlocking {
        ServerSocket(0).use { server ->
            val bodyStarted=CountDownLatch(1);val disconnected=CountDownLatch(1)
            val worker=thread(isDaemon=true) {
                server.accept().use { socket ->
                    socket.soTimeout=4000
                    val input=socket.getInputStream().bufferedReader()
                    var length=0
                    while(true) {val line=input.readLine() ?: break;if(line.isEmpty())break
                        if(line.startsWith("Content-Length:",true))length=line.substringAfter(':').trim().toInt()}
                    repeat(length) {input.read()}
                    socket.getOutputStream().apply {write("HTTP/1.1 200 OK\r\nContent-Length: 99999\r\n\r\n{\"slow\":".toByteArray());flush()}
                    bodyStarted.countDown()
                    try { if(input.read()==-1) disconnected.countDown() } catch(_:java.io.IOException) {disconnected.countDown()}
                }
            }
            val pending=async(Dispatchers.IO) {CoreHttp().exchange("http://127.0.0.1:${server.localPort}/api/catalog/query","/catalog/query","POST","{}","")}
            assertTrue(bodyStarted.await(3,TimeUnit.SECONDS))
            withTimeout(1500) {pending.cancelAndJoin()}
            assertTrue(disconnected.await(2,TimeUnit.SECONDS));worker.join(1000)
        }
    }

    @Test fun cancelledCoroutineNeverAcceptsALateCompletedResponse()=runBlocking {
        val entered=CountDownLatch(1);val release=CountDownLatch(1)
        val client=CoreHttp.defaultClient().newBuilder().addInterceptor {chain->
            entered.countDown();release.await(3,TimeUnit.SECONDS);reply(chain.request(),body="{\"old\":true}")
        }.build()
        var delivered=false
        val pending=launch(Dispatchers.IO) {CoreHttp(client).exchange("https://fixture.invalid/api/status","/status","GET",null,"");delivered=true}
        assertTrue(entered.await(3,TimeUnit.SECONDS));pending.cancel();release.countDown();pending.join();assertFalse(delivered)
    }

    @Test fun oneShotMutationDoesNotFollow503RetryAfterZero()=runBlocking {
        ServerSocket(0).use {server->
            var connections=0
            val worker=thread(isDaemon=true) {
                server.soTimeout=1200
                try {while(true) server.accept().use {socket->
                    connections++;socket.soTimeout=1500
                    val input=socket.getInputStream().bufferedReader();var length=0
                    while(true) {val line=input.readLine() ?: break;if(line.isEmpty()) break
                        if(line.startsWith("Content-Length:",true))length=line.substringAfter(':').trim().toInt()}
                    repeat(length) {input.read()}
                    socket.getOutputStream().write("HTTP/1.1 503 Service Unavailable\r\nRetry-After: 0\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}".toByteArray())
                }}catch(_:java.net.SocketTimeoutException) {}
            }
            val result=CoreHttp().exchange("http://127.0.0.1:${server.localPort}/api/playlists","/playlists","POST","{}","")
            assertEquals(503,result.first);worker.join(2000);assertEquals(1,connections)
        }
    }

    @Test fun coreApiPreservesArraysConflictBodyAndCapturedCredentials()=runBlocking {
        CoreApi.token="test-token"
        val client=CoreHttp.defaultClient().newBuilder().addInterceptor {chain->
            val request=chain.request();assertEquals("Bearer test-token",request.header("Authorization"))
            assertEquals("controller",request.header("X-Music-Core-Request"))
            if(request.method=="PUT") {
                assertTrue(request.body!!.isOneShot());val sink=okio.Buffer();request.body!!.writeTo(sink)
                assertEquals(3,JSONObject(sink.readUtf8()).getInt("expected_version"));reply(request,409,"{\"detail\":\"conflict\"}")
            } else reply(request,body="[{\"id\":\"playlist\"}]")
        }.build()
        try {
            val api=CoreApi(RuntimeEnvironment.getApplication(),CoreHttp(client)).apply {configure("https://fixture.invalid")}
            assertEquals("playlist",(api.exchange("/playlists") as JSONArray).getJSONObject(0).getString("id"))
            try {api.exchange("/playlists/p","PUT",JSONObject().put("expected_version",3));fail("Expected conflict")}
            catch(error:CoreApi.Failure) {assertEquals(409,error.status);assertEquals("conflict",error.message)}
            assertFalse(client.followRedirects);assertFalse(client.followSslRedirects);assertFalse(client.retryOnConnectionFailure)
        } finally {CoreApi.token=""}
    }

    @Test fun updateFeedVerifiesExactBytesAndRejectsMissingOrConflictingSignatures() = runBlocking {
        val key = KeyPairGenerator.getInstance("Ed25519").generateKeyPair()
        val encoder = Base64.getEncoder()
        val verify = PlayerUpdateSignature.verifier(encoder.encodeToString(key.public.encoded))
        val raw = "{\"notes\":[\"업데이트\"]}\n"
        val signed = encoder.encodeToString(Signature.getInstance("Ed25519").run {
            initSign(key.private)
            update(raw.toByteArray(Charsets.UTF_8))
            sign()
        })
        val header = "X-Music-Core-Update-Signature"
        var requestCount = 0
        var content = raw
        var signatures = listOf(signed)
        val client = CoreHttp.defaultClient().newBuilder().addInterceptor { chain ->
            val request = chain.request()
            requestCount++
            assertEquals("/api/player-updates/player-update.json", request.url.encodedPath)
            assertEquals("Bearer fixture-token", request.header("Authorization"))
            reply(request, body=content).newBuilder().apply { signatures.forEach { addHeader(header, it) } }.build()
        }.build()
        val http = CoreHttp(client)
        assertTrue(http.playerUpdateFeed("https://fixture.invalid", "fixture-token", verify).getBoolean("installable"))
        for ((body, headers) in listOf(
            raw.trimEnd() to listOf(signed), raw to emptyList(), raw to listOf(signed, signed),
            (raw+" ".repeat(16384)) to listOf(signed),
        )) {
            content = body
            signatures = headers
            assertTrue(runCatching { http.playerUpdateFeed("https://fixture.invalid", "fixture-token", verify) }.isFailure)
        }
        assertEquals(5, requestCount)
    }

    @Test fun unsignedLegacyUpdateFeedCanOnlyBeDisplayedAfterMissingPrivateFeed() = runBlocking {
        val paths = mutableListOf<String>()
        val client = CoreHttp.defaultClient().newBuilder().addInterceptor { chain ->
            val request = chain.request()
            paths.add(request.url.encodedPath)
            if (paths.size == 1) reply(request, 404) else reply(request, body="{\"installable\":true,\"version\":\"0.5.1\"}")
        }.build()
        val result = CoreHttp(client).playerUpdateFeed("https://fixture.invalid", "") { _, _ ->
            fail("Legacy feed must not be treated as an installer source")
        }
        assertEquals("0.5.1", result.getString("version"))
        assertFalse(result.getBoolean("installable"))
        assertEquals(listOf("/api/player-updates/player-update.json", "/assets/player-update.json"), paths)
    }

    @Test fun staleAccountStatusCannotRewriteTheStoredUser()=runBlocking {
        val context=RuntimeEnvironment.getApplication();CoreApi.token="old-token"
        val client=CoreHttp.defaultClient().newBuilder().addInterceptor {chain->CoreApi.token="new-token";reply(chain.request(),body="{\"user_id\":\"old_user\"}")}.build()
        val api=CoreApi(context,CoreHttp(client)).apply {configure("https://fixture.invalid");userId="new_user"}
        try {api.exchange("/status");fail("Expected cancellation")}
        catch(_:CancellationException) {assertEquals("new_user",api.userId)}
        finally {CoreApi.token=""}
    }

    @Test fun controllerCancellationOnlyTargetsTheMatchingReadAndCleansItsRegistry()=runBlocking {
        val scope=CoroutineScope(SupervisorJob()+Dispatchers.Unconfined);val calls=ControllerCalls(scope)
        val gate=CompletableDeferred<Unit>();val finished=mutableListOf<String>()
        for((id,path,method) in listOf(Triple("read","/catalog/query","POST"),Triple("preview","/browse/artists/a/split-preview?offset=20","POST"),Triple("rules","/libraries/a/artist-rules/preview?offset=20","POST"),Triple("write","/browse/artists/a/split","POST"),Triple("other","/status","GET"))) {
            calls.start(id,path,method) {gate.await();finished.add(id)}
        }
        assertEquals(5,calls.size);calls.cancel("read");calls.cancel("preview");calls.cancel("rules");calls.cancel("write");calls.cancel("missing")
        assertEquals(2,calls.size);gate.complete(Unit)
        assertEquals(listOf("write","other"),finished);assertEquals(0,calls.size)
        calls.start("closing","/status","GET") {awaitCancellation()};scope.cancel();assertEquals(0,calls.size)
    }
}
