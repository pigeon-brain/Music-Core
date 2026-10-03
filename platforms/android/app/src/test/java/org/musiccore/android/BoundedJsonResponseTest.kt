package org.musiccore.android

import okhttp3.MediaType
import okhttp3.ResponseBody
import okio.Buffer
import okio.BufferedSource
import okio.Source
import okio.Timeout
import okio.buffer
import org.junit.Assert.*
import org.junit.Test

class BoundedJsonResponseTest {
    private class Body(private val data: ByteArray, private val declared: Long = -1, private val failAt: Int? = null) : ResponseBody() {
        var closed = false
        var readBytes = 0
        private val input = object : Source {
            override fun timeout() = Timeout.NONE
            override fun close() { closed = true }
            override fun read(sink: Buffer, byteCount: Long): Long {
                if (readBytes == failAt) throw java.io.IOException("fixture read failure")
                if (readBytes == data.size) return -1
                // One-byte chunks exercise split UTF-8 sequences and the exact overflow boundary.
                sink.writeByte(data[readBytes++].toInt())
                return 1
            }
        }.buffer()
        override fun contentType(): MediaType? = null
        override fun contentLength() = declared
        override fun source(): BufferedSource = input
    }

    @Test fun utf8AndExactWireBoundaryRemainIntactAndCloseResponse() {
        val text="{\"title\":\"음악 🎵\"}"
        val bytes=text.toByteArray(Charsets.UTF_8)
        for(length in listOf(-1L, bytes.size.toLong())) {
            val body=Body(bytes,length)
            assertEquals(text,BoundedJsonResponse.text(body,bytes.size.toLong()))
            assertTrue(body.closed)
            assertEquals(bytes.size,body.readBytes)
        }
        assertEquals(16L*1024*1024,BoundedJsonResponse.LIMIT)
    }

    @Test fun unknownAndMisreportedLengthsRejectAfterOnlyOneOverflowByte() {
        for(length in listOf(-1L, 1L)) {
            val body=Body(ByteArray(100),length)
            assertThrows(IllegalArgumentException::class.java) {BoundedJsonResponse.text(body,8)}
            assertEquals(9,body.readBytes)
            assertTrue(body.closed)
        }
    }

    @Test fun knownOversizeRejectsBeforeBodyReadAndCloses() {
        val body=Body(ByteArray(100),100)
        assertThrows(IllegalArgumentException::class.java) {BoundedJsonResponse.text(body,8)}
        assertEquals(0,body.readBytes)
        assertTrue(body.closed)
    }

    @Test fun interruptedResponseDoesNotReturnPartialJsonAndCloses() {
        val body=Body("{\"title\":\"incomplete\"}".toByteArray(),failAt=5)
        assertThrows(java.io.IOException::class.java) {BoundedJsonResponse.text(body)}
        assertEquals(5,body.readBytes)
        assertTrue(body.closed)
    }
}
