package org.musiccore.android

import okhttp3.ResponseBody
import java.io.ByteArrayOutputStream

/** Preserve the wire-byte limit without making a second complete response byte array. */
internal object BoundedJsonResponse {
    const val LIMIT = 16L * 1024 * 1024

    fun text(body: ResponseBody, limit: Long = LIMIT): String = body.use {
        require(limit in 1..Int.MAX_VALUE.toLong())
        require(it.contentLength() <= limit) { "서버 응답이 너무 큽니다." }
        val output = ByteArrayOutputStream()
        val buffer = ByteArray(8192)
        var size = 0L
        it.byteStream().use { source ->
            while (true) {
                // Read at most one byte beyond the limit, including chunked/misreported bodies.
                val count = source.read(buffer, 0, minOf(buffer.size.toLong(), limit - size + 1).toInt())
                if (count == -1) break
                size += count
                require(size <= limit) { "서버 응답이 너무 큽니다." }
                output.write(buffer, 0, count)
            }
        }
        // Decode the owned backing bytes directly; toByteArray() would copy up to 16 MiB.
        output.toString(Charsets.UTF_8.name())
    }
}
