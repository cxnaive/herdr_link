package dev.herdr.companion

import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import java.io.IOException
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

class VideoStreamSourceTest {
    private val revision = "a".repeat(64)

    private fun chunkResponse(path: String, data: ByteArray, offset: Int, chunkSize: Int): JSONObject {
        val end = minOf(offset + chunkSize, data.size)
        val slice = data.copyOfRange(offset, end)
        val sha = MessageDigest.getInstance("SHA-256").digest(slice).joinToString("") { "%02x".format(it) }
        return JSONObject()
            .put("path", path)
            .put("kind", "video")
            .put("media_type", "video/mp4")
            .put("size", data.size.toLong())
            .put("read_only", true)
            .put("metadata_only", false)
            .put("download_revision", revision)
            .put("offset", offset.toLong())
            .put("data", Base64.getEncoder().encodeToString(slice))
            .put("chunk_sha256", sha)
            .put("next_cursor", if (end < data.size) end.toString() else "")
    }

    @Test fun tailSeekReadsOnlyTailChunkAndCachesSubsequentReads() {
        val chunkSize = 1024
        val data = ByteArray(chunkSize * 4 + 200) { ((it * 13 + 7) and 0xff).toByte() }
        "MOOV_TAIL_BOX".toByteArray().copyInto(data, data.size - 13)
        val requestedOffsets = mutableListOf<Long>()

        val source = VideoStreamSource(
            path = "recordings/demo.mp4",
            size = data.size.toLong(),
            revision = revision,
            mediaType = "video/mp4",
            valid = { true },
            fetchChunk = { payload, callback ->
                val cursor = payload.optString("cursor")
                val off = if (cursor.isEmpty()) 0 else cursor.toInt()
                synchronized(requestedOffsets) { requestedOffsets += off.toLong() }
                callback(chunkResponse("recordings/demo.mp4", data, off, chunkSize), null)
            },
            chunkSize = chunkSize,
            maxCachedChunks = 4
        )
        try {
            // Tail probe reads ONLY chunk at offset 4096 (skipping chunks 0..3).
            val tailBuf = ByteArray(64)
            val tailStart = data.size - 64L
            val n = source.readAt(tailStart, tailBuf, 0, tailBuf.size)
            assertEquals(64, n)
            assertArrayEquals(data.copyOfRange(data.size - 64, data.size), tailBuf)
            assertEquals(listOf(4096L), requestedOffsets)

            // Re-reading tail hits LRU cache with zero extra RPCs.
            val again = ByteArray(13)
            assertEquals(13, source.readAt(data.size - 13L, again, 0, 13))
            assertEquals("MOOV_TAIL_BOX", String(again))
            assertEquals(listOf(4096L), requestedOffsets)

            // Reading across chunk 0 -> chunk 1 returns exact bytes.
            val firstPart = ByteArray(128)
            assertEquals(64, source.readAt(chunkSize - 64L, firstPart, 0, 128))
            assertArrayEquals(data.copyOfRange(chunkSize - 64, chunkSize), firstPart.copyOfRange(0, 64))
            assertEquals(64, source.readAt(chunkSize.toLong(), firstPart, 64, 64))
            assertArrayEquals(data.copyOfRange(chunkSize - 64, chunkSize + 64), firstPart)

            // EOF returns -1.
            assertEquals(-1, source.readAt(data.size.toLong(), firstPart, 0, 16))
        } finally {
            source.close()
        }
    }

    @Test fun rejectsTamperedChunkHashOrRevision() {
        val data = ByteArray(512) { it.toByte() }
        for (tamper in listOf<(JSONObject) -> Unit>(
            { it.put("chunk_sha256", "0".repeat(64)) },
            { it.put("download_revision", "b".repeat(64)) },
            { it.put("offset", 1L) },
            { it.put("path", "other.mp4") }
        )) {
            val source = VideoStreamSource(
                path = "clip.mp4",
                size = data.size.toLong(),
                revision = revision,
                mediaType = "video/mp4",
                valid = { true },
                fetchChunk = { _, callback -> callback(chunkResponse("clip.mp4", data, 0, 512).apply(tamper), null) },
                chunkSize = 512
            )
            try {
                assertThrows(IOException::class.java) {
                    source.readAt(0L, ByteArray(16), 0, 16)
                }
            } finally {
                source.close()
            }
        }
    }

    @Test fun closeImmediatelyUnblocksWaitingReader() {
        val started = CountDownLatch(1)
        val source = VideoStreamSource(
            path = "slow.mp4",
            size = 1024L,
            revision = revision,
            mediaType = "video/mp4",
            valid = { true },
            fetchChunk = { _, _ -> started.countDown() },
            chunkSize = 512,
            timeoutMs = 15_000L
        )
        val failure = AtomicReference<Throwable>()
        val done = CountDownLatch(1)
        val worker = Thread {
            try {
                source.readAt(0L, ByteArray(32), 0, 32)
            } catch (t: Throwable) {
                failure.set(t)
            } finally {
                done.countDown()
            }
        }
        worker.start()
        assertTrue(started.await(2, TimeUnit.SECONDS))
        source.close()
        assertTrue(done.await(2, TimeUnit.SECONDS))
        assertTrue(failure.get() is IOException)
    }

    @Test fun previewReturnsVideoMetadataWithoutCallingReadDocument() {
        val calledTypes = mutableListOf<String>()
        var result: JSONObject? = null
        DocumentTransfer.preview(
            path = "runs/demo.mp4",
            valid = { true },
            request = { type, _, callback ->
                calledTypes += type
                callback(
                    JSONObject()
                        .put("path", "runs/demo.mp4")
                        .put("kind", "video")
                        .put("media_type", "video/mp4")
                        .put("size", 24L * 1024 * 1024)
                        .put("read_only", true)
                        .put("metadata_only", true)
                        .put("preview_available", true)
                        .put("download_revision", revision)
                        .put("data", ""),
                    null
                )
            }
        ) { data, error ->
            assertNull(error)
            result = data
        }
        assertEquals(listOf("workspace_file_download"), calledTypes)
        assertNotNull(result)
        assertEquals("video", result!!.optString("kind"))
        assertTrue(VideoStreamSource.canStream(result!!))
        assertEquals("video", ReviewReference("runs/demo.mp4").kind)
        assertEquals("video", ReviewReference("runs/clip.webm").kind)
        assertEquals("video", ReviewReference("runs/capture.mov").kind)
    }
}
