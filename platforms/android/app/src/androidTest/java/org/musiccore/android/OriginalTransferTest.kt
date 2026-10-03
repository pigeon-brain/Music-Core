package org.musiccore.android

import android.os.Bundle
import android.os.SystemClock
import android.util.Base64
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.net.HttpURLConnection
import java.net.URI
import java.security.MessageDigest

@RunWith(AndroidJUnit4::class)
class OriginalTransferTest {
    @Test fun originalBytesMatchIndependentSourceHashes() {
        val encoded = InstrumentationRegistry.getArguments().getString("sample_spec")
        assumeTrue("Pass independent source hash samples with -e sample_spec", !encoded.isNullOrBlank())
        val samples = JSONArray(String(Base64.decode(encoded, Base64.DEFAULT), Charsets.UTF_8))
        val api = CoreApi(InstrumentationRegistry.getInstrumentation().targetContext)
        val report = JSONArray()
        for (i in 0 until samples.length()) {
            val sample = samples.getJSONObject(i)
            val id = java.util.UUID.fromString(sample.getString("asset_id"))
            val connection = URI(api.base + "/api/assets/$id/stream").toURL().openConnection() as HttpURLConnection
            connection.connectTimeout = 10000; connection.readTimeout = 10000; connection.instanceFollowRedirects = false
            if (CoreApi.token.isNotBlank()) connection.setRequestProperty("Authorization", "Bearer ${CoreApi.token}")
            try {
                val started = SystemClock.elapsedRealtime()
                assertEquals(200, connection.responseCode)
                val firstByte = SystemClock.elapsedRealtime() - started
                val digest = MessageDigest.getInstance("SHA-256")
                var size = 0L
                connection.inputStream.use { input ->
                    val buffer = ByteArray(65536)
                    while (true) { val count = input.read(buffer); if (count < 0) break; digest.update(buffer, 0, count); size += count }
                }
                val hash = digest.digest().joinToString("") { "%02x".format(it.toInt() and 255) }
                assertEquals(sample.getLong("bytes"), size)
                assertEquals(sample.getString("sha256"), hash)
                report.put(JSONObject().put("codec", sample.getString("codec")).put("bytes",size).put("source_hash_matches",true)
                    .put("first_byte_ms",firstByte).put("elapsed_ms",SystemClock.elapsedRealtime()-started))
            } finally { connection.disconnect() }
        }
        InstrumentationRegistry.getInstrumentation().sendStatus(0, Bundle().apply { putString("original_transfer", report.toString()) })
    }
}
