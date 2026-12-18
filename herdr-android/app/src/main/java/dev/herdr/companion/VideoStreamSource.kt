package dev.herdr.companion

import android.media.MediaDataSource
import org.json.JSONObject
import java.io.IOException
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException

/**
 * Random-access authenticated chunk stream backed by workspace_file_download.
 * Never opens a local HTTP port or writes an unencrypted full copy to disk.
 */
class VideoStreamSource(
    val path: String,
    val size: Long,
    val revision: String,
    val mediaType: String,
    private val valid: () -> Boolean,
    private val fetchChunk: (JSONObject, (JSONObject?, String?) -> Unit) -> Unit,
    private val dispatch: (() -> Unit) -> Unit = { it() },
    private val chunkSize: Int = DEFAULT_CHUNK_SIZE,
    private val maxCachedChunks: Int = DEFAULT_MAX_CACHED_CHUNKS,
    private val timeoutMs: Long = DEFAULT_TIMEOUT_MS
) {
    private val lock = Any()
    private var closed = false
    private val cache = object : LinkedHashMap<Long, ByteArray>(maxCachedChunks + 1, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<Long, ByteArray>?): Boolean =
            size > maxCachedChunks
    }
    private val inflight = HashMap<Long, CompletableFuture<ByteArray>>()

    init {
        require(path.isNotBlank()) { "video path required" }
        require(size > 0L) { "video size must be positive" }
        require(REVISION_REGEX.matches(revision)) { "invalid download_revision" }
        require(chunkSize in 1..DEFAULT_CHUNK_SIZE) { "invalid chunkSize" }
        require(maxCachedChunks >= 1) { "invalid maxCachedChunks" }
    }

    val isClosed: Boolean get() = synchronized(lock) { closed }

    @Throws(IOException::class)
    fun readAt(position: Long, buffer: ByteArray, offset: Int, count: Int): Int {
        if (isClosed) return -1
        if (position < 0L || position >= size) return -1
        if (count <= 0) return 0
        require(offset >= 0 && offset + count <= buffer.size) { "invalid destination buffer bounds" }

        val chunkOffset = (position / chunkSize) * chunkSize
        val inner = (position - chunkOffset).toInt()
        val chunk = getChunk(chunkOffset)
        if (inner >= chunk.size) throw IOException("Truncated video chunk at offset $chunkOffset")
        val n = minOf(count, chunk.size - inner)
        System.arraycopy(chunk, inner, buffer, offset, n)
        return n
    }

    @Throws(IOException::class)
    private fun getChunk(chunkOffset: Long): ByteArray {
        val future: CompletableFuture<ByteArray>
        val cached: ByteArray?
        synchronized(lock) {
            if (closed) throw IOException("Video stream closed")
            cached = cache[chunkOffset]
            if (cached != null) {
                prefetchLocked(chunkOffset + chunkSize)
                return cached
            }
            future = inflight[chunkOffset] ?: startFetchLocked(chunkOffset)
        }
        val bytes = try {
            future.get(timeoutMs, TimeUnit.MILLISECONDS)
        } catch (e: TimeoutException) {
            throw IOException("Timed out reading video chunk at $chunkOffset", e)
        } catch (e: InterruptedException) {
            Thread.currentThread().interrupt()
            throw IOException("Interrupted reading video chunk", e)
        } catch (e: Exception) {
            val cause = e.cause ?: e
            throw if (cause is IOException) cause else IOException(cause.message ?: "Video chunk failed", cause)
        }
        synchronized(lock) {
            if (!closed) prefetchLocked(chunkOffset + chunkSize)
        }
        return bytes
    }

    private fun prefetchLocked(nextOffset: Long) {
        if (closed || nextOffset < 0L || nextOffset >= size) return
        if (cache.containsKey(nextOffset) || inflight.containsKey(nextOffset)) return
        if (inflight.size >= MAX_INFLIGHT) return
        startFetchLocked(nextOffset)
    }

    private fun startFetchLocked(chunkOffset: Long): CompletableFuture<ByteArray> {
        val future = CompletableFuture<ByteArray>()
        inflight[chunkOffset] = future
        val payload = JSONObject()
            .put("path", path)
            .put("expected_revision", revision)
        if (chunkOffset > 0L) {
            payload.put("cursor", chunkOffset.toString())
        }
        dispatch {
            if (isClosed || !valid()) {
                finishFetch(chunkOffset, future, null, IOException("Video stream cancelled"))
                return@dispatch
            }
            try {
                fetchChunk(payload) { data, error ->
                    if (isClosed) {
                        finishFetch(chunkOffset, future, null, IOException("Video stream closed"))
                        return@fetchChunk
                    }
                    if (error != null || data == null) {
                        finishFetch(chunkOffset, future, null, IOException(error ?: "Missing video chunk"))
                        return@fetchChunk
                    }
                    val parsed = runCatching { validateAndDecodeChunk(chunkOffset, data) }
                    if (parsed.isSuccess) {
                        finishFetch(chunkOffset, future, parsed.getOrThrow(), null)
                    } else {
                        finishFetch(chunkOffset, future, null, IOException("Invalid or modified video chunk", parsed.exceptionOrNull()))
                    }
                }
            } catch (e: Exception) {
                finishFetch(chunkOffset, future, null, IOException("Failed to request video chunk", e))
            }
        }
        return future
    }

    private fun finishFetch(chunkOffset: Long, future: CompletableFuture<ByteArray>, bytes: ByteArray?, err: IOException?) {
        synchronized(lock) {
            if (inflight[chunkOffset] === future) {
                inflight.remove(chunkOffset)
            }
            if (bytes != null && !closed) {
                cache[chunkOffset] = bytes
            }
        }
        if (bytes != null) {
            future.complete(bytes)
        } else {
            future.completeExceptionally(err ?: IOException("Video chunk unavailable"))
        }
    }

    private fun validateAndDecodeChunk(chunkOffset: Long, data: JSONObject): ByteArray {
        require(!data.optBoolean("metadata_only"))
        require(data.optString("path") == path)
        require(data.optString("download_revision") == revision)
        require(data.optLong("size", -1L) == size)
        require(data.optLong("offset", -1L) == chunkOffset)
        val encoded = data.getString("data")
        require(encoded.length <= MAX_ENCODED_CHUNK_CHARS)
        val bytes = Base64.getDecoder().decode(encoded)
        val expected = minOf(chunkSize.toLong(), size - chunkOffset).toInt()
        require(bytes.size == expected)
        val hash = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
        require(hash == data.getString("chunk_sha256"))
        val end = chunkOffset + bytes.size
        val nextCursor = data.optString("next_cursor")
        require(if (end == size) nextCursor.isEmpty() else bytes.isNotEmpty() && nextCursor == end.toString())
        return bytes
    }

    fun close() {
        val pending: List<CompletableFuture<ByteArray>>
        synchronized(lock) {
            if (closed) return
            closed = true
            pending = inflight.values.toList()
            inflight.clear()
            cache.clear()
        }
        val err = IOException("Video stream closed")
        pending.forEach { it.completeExceptionally(err) }
    }

    fun toMediaDataSource(): MediaDataSource = object : MediaDataSource() {
        override fun getSize(): Long = this@VideoStreamSource.size

        override fun readAt(position: Long, buffer: ByteArray, offset: Int, size: Int): Int {
            return try {
                this@VideoStreamSource.readAt(position, buffer, offset, size)
            } catch (_: Exception) {
                -1
            }
        }

        override fun close() {
            // MediaPlayer.release() closes its MediaDataSource handle; VideoPreviewView
            // owns VideoStreamSource.close() so users can still retry playback on error.
        }
    }

    companion object {
        const val DEFAULT_CHUNK_SIZE = 512 * 1024
        const val DEFAULT_MAX_CACHED_CHUNKS = 16 // 8 MiB bounded LRU cache
        const val MAX_ENCODED_CHUNK_CHARS = 720 * 1024
        const val DEFAULT_TIMEOUT_MS = 30_000L
        private const val MAX_INFLIGHT = 3
        private val REVISION_REGEX = Regex("[0-9a-f]{64}")

        fun canStream(data: JSONObject): Boolean {
            if (data.optString("kind") != "video") return false
            if (!data.optBoolean("preview_available", true)) return false
            val size = data.optLong("size", 0L)
            val rev = data.optString("download_revision")
            return size > 0L && REVISION_REGEX.matches(rev)
        }
    }
}
