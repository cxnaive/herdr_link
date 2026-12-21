package dev.herdr.companion

import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import java.util.Base64
import java.util.Locale

data class PreparedAttachment(val name: String, val mediaType: String, val bytes: ByteArray)

/**
 * Pure, testable attachment upload helpers and multi-file batch uploader.
 * Relay requires one session-wide monotonic sequence (0, 1, 2, ...) across every file in a batch.
 */
object AttachmentUploadHelper {
    const val MAX_FILES = 8
    const val MAX_FILE_BYTES = 20 * 1024 * 1024
    const val MAX_BATCH_BYTES = 50 * 1024 * 1024
    const val MAX_NAME_BYTES = 128
    const val UPLOAD_REQUEST_TIMEOUT_MS = 45_000L
    private val REF_REGEX = Regex("^[a-zA-Z0-9_-]{32}$")

    private val canonicalExtensions = mapOf(
        "image/jpeg" to ".jpg",
        "image/png" to ".png",
        "image/webp" to ".webp",
        "image/gif" to ".gif",
        "image/heic" to ".heic",
        "image/heif" to ".heif",
        "application/pdf" to ".pdf",
        "text/plain" to ".txt",
        "text/markdown" to ".md",
        "text/csv" to ".csv",
        "application/json" to ".json",
        "video/mp4" to ".mp4",
        "video/webm" to ".webm",
        "video/quicktime" to ".mov"
    )

    fun normalizeMediaType(raw: String?): String {
        val base = raw?.substringBefore(';')?.trim()?.lowercase(Locale.ROOT).orEmpty()
        return when {
            base.isEmpty() -> "application/octet-stream"
            base == "image/jpg" -> "image/jpeg"
            else -> base
        }
    }

    fun sanitizeName(raw: String?, mediaType: String? = null): String {
        val cleaned = buildString {
            for (ch in raw.orEmpty().trim()) {
                append(if (ch.code < 32 || ch.code == 127 || ch == '/' || ch == '\\') '_' else ch)
            }
        }.trim()
        var name = if (cleaned.isEmpty() || cleaned == "." || cleaned == "..") "attachment" else cleaned
        val dot = name.lastIndexOf('.')
        val hasExtension = dot > 0 && dot < name.length - 1
        if (!hasExtension) {
            canonicalExtensions[normalizeMediaType(mediaType)]?.let { ext -> name += ext }
        }
        val bytes = name.toByteArray(Charsets.UTF_8)
        if (bytes.size <= MAX_NAME_BYTES) return name

        val extStart = name.lastIndexOf('.')
        val ext = if (extStart > 0 && extStart < name.length - 1) {
            val candidate = name.substring(extStart)
            if (candidate.toByteArray(Charsets.UTF_8).size <= 32) candidate else ""
        } else ""
        val stem = if (ext.isNotEmpty()) name.substring(0, extStart) else name
        val budget = (MAX_NAME_BYTES - ext.toByteArray(Charsets.UTF_8).size).coerceAtLeast(1)
        val truncated = truncateUtf8(stem, budget).trim().let {
            if (it.isEmpty() || it == "." || it == "..") "attachment" else it
        }
        val result = truncated + ext
        return if (result.toByteArray(Charsets.UTF_8).size <= MAX_NAME_BYTES) result
        else truncateUtf8(result, MAX_NAME_BYTES)
    }

    private fun truncateUtf8(value: String, maxBytes: Int): String {
        val out = StringBuilder()
        var used = 0
        var i = 0
        while (i < value.length) {
            val cp = value.codePointAt(i)
            val chars = Character.toChars(cp)
            val charBytes = String(chars).toByteArray(Charsets.UTF_8).size
            if (used + charBytes > maxBytes) break
            out.append(chars)
            used += charBytes
            i += Character.charCount(cp)
        }
        return out.toString()
    }

    fun errorMessage(raw: String): String {
        val code = raw.trim()
        return when (code) {
            "attachment_unknown_mime" -> "当前 Relay 不支持此类附件，请更新电脑端 Relay 后重试"
            "attachment_file_too_large" -> "附件超过电脑端允许的单文件大小（最大 20 MiB）"
            "attachment_batch_too_large" -> "附件总大小超过电脑端限制（最大 50 MiB）"
            "attachment_batch_limit" -> "附件数量超过电脑端限制（最多 8 个）"
            "attachment_invalid_name" -> "附件名称无效，请重命名后重试"
            "attachment_upload_expired" -> "上传已过期，请重新添加附件"
            "attachment_upload_busy" -> "电脑端正在处理其他上传，请稍后重试"
            "attachment_upload_state_unknown" -> "附件上传中断或校验未通过，请重新添加附件"
            "attachment_upload_unavailable" -> "电脑端的附件上传暂不可用"
            "attachment_upload_failed" -> "附件未能保存到电脑端，请检查 Relay 状态后重试"
            else -> raw
        }
    }

    fun sha256(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    /**
     * Executes upload_begin -> upload_chunk (monotonic sequence across all files) -> upload_finish.
     * Calls onDone(attachments, error, activeUploadIdToCancel).
     */
    fun uploadBatch(
        files: List<PreparedAttachment>,
        stillValid: () -> Boolean,
        send: (type: String, payload: JSONObject, timeoutMs: Long, callback: (JSONObject?, String?) -> Unit) -> Unit,
        onUploadStarted: (String) -> Unit,
        onProgress: (name: String, fileIndex: Int, totalFiles: Int, sentBytes: Long, totalBytes: Long) -> Unit,
        onDone: (attachments: List<JSONObject>?, error: String?, uploadIdToCancel: String) -> Unit
    ) {
        if (files.isEmpty()) {
            onDone(emptyList(), null, "")
            return
        }
        val totalBytes = files.sumOf { it.bytes.size.toLong() }.coerceAtLeast(1L)
        val descriptors = JSONArray(files.map {
            JSONObject().put("name", it.name).put("media_type", it.mediaType).put("bytes", it.bytes.size)
        })
        send("upload_begin", JSONObject().put("files", descriptors), UPLOAD_REQUEST_TIMEOUT_MS) begin@{ begin, error ->
            if (!stillValid()) {
                onDone(null, "Agent 已切换，上传已取消", begin?.optString("upload_id").orEmpty())
                return@begin
            }
            if (error != null || begin == null) {
                onDone(null, errorMessage(error ?: "上传失败"), "")
                return@begin
            }
            val uploadId = begin.optString("upload_id")
            if (uploadId.isBlank()) {
                onDone(null, "未收到上传凭据", "")
                return@begin
            }
            onUploadStarted(uploadId)
            val chunkSize = begin.optInt("chunk_bytes", 262144).coerceIn(1, 262144)
            val hashes = JSONArray()
            val expectedDigests = files.map { sha256(it.bytes) }
            expectedDigests.forEachIndexed { i, digest ->
                hashes.put(JSONObject().put("file_index", i).put("sha256", digest))
            }

            var sentBytes = 0L
            // Monotonic across the entire batch (0, 1, 2, ...), matching Relay's upload.Manager.
            var sequence = 0

            fun nextFile(index: Int) {
                if (!stillValid()) {
                    onDone(null, "Agent 已切换，上传已取消", uploadId)
                    return
                }
                if (index == files.size) {
                    send(
                        "upload_finish",
                        JSONObject().put("upload_id", uploadId).put("files", hashes),
                        UPLOAD_REQUEST_TIMEOUT_MS
                    ) finish@{ result, finishErr ->
                        if (!stillValid()) {
                            onDone(null, "Agent 已切换，上传已取消", uploadId)
                            return@finish
                        }
                        if (finishErr != null || result == null) {
                            onDone(null, errorMessage(finishErr ?: "上传确认失败"), uploadId)
                            return@finish
                        }
                        val refs = result.optJSONArray("attachments")
                        if (refs == null || refs.length() != files.size) {
                            onDone(null, "附件确认数量不一致", uploadId)
                            return@finish
                        }
                        val confirmed = ArrayList<JSONObject>(files.size)
                        for (i in 0 until refs.length()) {
                            val ref = JSONObject(refs.getJSONObject(i).toString())
                            val file = files[i]
                            val refId = ref.optString("ref")
                            val returnedSha = ref.optString("sha256")
                            if (!REF_REGEX.matches(refId) ||
                                (returnedSha.isNotEmpty() && !returnedSha.equals(expectedDigests[i], ignoreCase = true)) ||
                                (ref.has("bytes") && ref.optLong("bytes", -1L) != file.bytes.size.toLong())
                            ) {
                                onDone(null, "附件 ${file.name} 校验失败", uploadId)
                                return@finish
                            }
                            if (ref.optString("name").isBlank()) ref.put("name", file.name)
                            ref.put("bytes", file.bytes.size)
                            confirmed += ref
                        }
                        onDone(confirmed, null, "")
                    }
                    return
                }

                val file = files[index]
                fun sendChunk(offset: Int) {
                    if (!stillValid()) {
                        onDone(null, "Agent 已切换，上传已取消", uploadId)
                        return
                    }
                    if (offset >= file.bytes.size) {
                        nextFile(index + 1)
                        return
                    }
                    val end = minOf(offset + chunkSize, file.bytes.size)
                    val part = file.bytes.copyOfRange(offset, end)
                    val seq = sequence
                    onProgress(file.name, index, files.size, sentBytes, totalBytes)
                    val payload = JSONObject()
                        .put("upload_id", uploadId)
                        .put("file_index", index)
                        .put("sequence", seq)
                        .put("data", Base64.getEncoder().encodeToString(part))
                        .put("sha256", sha256(part))
                    send("upload_chunk", payload, UPLOAD_REQUEST_TIMEOUT_MS) chunk@{ result, chunkErr ->
                        if (!stillValid()) {
                            onDone(null, "Agent 已切换，上传已取消", uploadId)
                            return@chunk
                        }
                        if (chunkErr != null || result == null) {
                            onDone(null, errorMessage(chunkErr ?: "上传分块失败"), uploadId)
                            return@chunk
                        }
                        val nextSeq = result.optInt("next_sequence", -1)
                        val ackFileIndex = if (result.has("file_index")) result.optInt("file_index", -1) else index
                        if (nextSeq != seq + 1 || ackFileIndex != index) {
                            onDone(null, "上传块确认异常", uploadId)
                            return@chunk
                        }
                        sequence = nextSeq
                        sentBytes += part.size
                        onProgress(file.name, index, files.size, sentBytes, totalBytes)
                        sendChunk(end)
                    }
                }
                sendChunk(0)
            }
            nextFile(0)
        }
    }
}
