package dev.herdr.companion

import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import java.util.Base64

class AttachmentUploadHelperTest {
    @Test fun multiFileBatchUsesMonotonicSequenceAcrossFiles() {
        val files = listOf(
            PreparedAttachment("photo1.jpg", "image/jpeg", "12345".toByteArray()),
            PreparedAttachment("photo2.png", "image/png", "abcdefg".toByteArray()),
            PreparedAttachment("photo3.webp", "image/webp", "XYZ".toByteArray())
        )
        var expectedFile = 0
        var expectedSeq = 0
        val received = Array(files.size) { java.io.ByteArrayOutputStream() }
        val seenPairs = mutableListOf<Pair<Int, Int>>()

        var confirmed: List<JSONObject>? = null
        var failure: String? = null
        var cancelId = "unset"

        AttachmentUploadHelper.uploadBatch(
            files = files,
            stillValid = { true },
            send = { type, payload, _, callback ->
                when (type) {
                    "upload_begin" -> {
                        assertEquals(3, payload.getJSONArray("files").length())
                        callback(JSONObject().put("upload_id", "up-multi").put("chunk_bytes", 4), null)
                    }
                    "upload_chunk" -> {
                        val fileIdx = payload.getInt("file_index")
                        val seq = payload.getInt("sequence")
                        seenPairs += fileIdx to seq
                        if (fileIdx != expectedFile || seq != expectedSeq) {
                            callback(null, "attachment_upload_state_unknown")
                            return@uploadBatch
                        }
                        val bytes = Base64.getDecoder().decode(payload.getString("data"))
                        assertEquals(AttachmentUploadHelper.sha256(bytes), payload.getString("sha256"))
                        received[fileIdx].write(bytes)
                        expectedSeq++
                        if (received[fileIdx].size() == files[fileIdx].bytes.size) {
                            expectedFile++
                        }
                        callback(
                            JSONObject()
                                .put("file_index", fileIdx)
                                .put("next_sequence", expectedSeq)
                                .put("received_bytes", received[fileIdx].size()),
                            null
                        )
                    }
                    "upload_finish" -> {
                        assertEquals(files.size, expectedFile)
                        val hashes = payload.getJSONArray("files")
                        assertEquals(files.size, hashes.length())
                        val refs = JSONArray()
                        for (i in files.indices) {
                            assertArrayEquals(files[i].bytes, received[i].toByteArray())
                            assertEquals(AttachmentUploadHelper.sha256(files[i].bytes), hashes.getJSONObject(i).getString("sha256"))
                            refs.put(
                                JSONObject()
                                    .put("ref", "${i + 1}".repeat(32))
                                    .put("name", files[i].name)
                                    .put("media_type", files[i].mediaType)
                                    .put("bytes", files[i].bytes.size)
                                    .put("sha256", AttachmentUploadHelper.sha256(files[i].bytes))
                            )
                        }
                        callback(JSONObject().put("attachments", refs), null)
                    }
                    else -> fail("Unexpected request type $type")
                }
            },
            onUploadStarted = { assertEquals("up-multi", it) },
            onProgress = { _, _, _, _, _ -> },
            onDone = { list, err, cancel ->
                confirmed = list
                failure = err
                cancelId = cancel
            }
        )

        assertNull(failure)
        assertEquals("", cancelId)
        assertNotNull(confirmed)
        assertEquals(3, confirmed!!.size)
        assertEquals(listOf(0 to 0, 0 to 1, 1 to 2, 1 to 3, 2 to 4), seenPairs)
    }

    @Test fun failureReturnsUploadIdForCancellationAndFriendlyError() {
        val files = listOf(
            PreparedAttachment("a.jpg", "image/jpeg", "1234".toByteArray()),
            PreparedAttachment("b.jpg", "image/jpeg", "5678".toByteArray())
        )
        var failure: String? = null
        var cancelId = ""
        AttachmentUploadHelper.uploadBatch(
            files = files,
            stillValid = { true },
            send = { type, payload, _, callback ->
                when (type) {
                    "upload_begin" -> callback(JSONObject().put("upload_id", "up-fail").put("chunk_bytes", 4), null)
                    "upload_chunk" -> {
                        if (payload.getInt("file_index") == 0) {
                            callback(JSONObject().put("file_index", 0).put("next_sequence", 1).put("received_bytes", 4), null)
                        } else {
                            callback(null, "attachment_upload_state_unknown")
                        }
                    }
                    else -> fail("Unexpected $type")
                }
            },
            onUploadStarted = {},
            onProgress = { _, _, _, _, _ -> },
            onDone = { list, err, cancel ->
                assertNull(list)
                failure = err
                cancelId = cancel
            }
        )
        assertEquals("up-fail", cancelId)
        assertEquals("附件上传中断或校验未通过，请重新添加附件", failure)
    }

    @Test fun sanitizesLongChineseNamesMissingExtensionsAndMimeTypes() {
        val longChinese = "屏幕截图保存文件名".repeat(12) + ".jpg"
        val sanitized = AttachmentUploadHelper.sanitizeName(longChinese, "image/jpeg")
        assertTrue(sanitized.toByteArray(Charsets.UTF_8).size <= AttachmentUploadHelper.MAX_NAME_BYTES)
        assertTrue(sanitized.endsWith(".jpg"))

        assertEquals("1000012345.jpg", AttachmentUploadHelper.sanitizeName("1000012345", "image/jpeg"))
        assertEquals("1000012345.png", AttachmentUploadHelper.sanitizeName("1000012345", "image/png"))
        assertEquals("attachment.jpg", AttachmentUploadHelper.sanitizeName(null, "image/jpg"))
        assertEquals("image/jpeg", AttachmentUploadHelper.normalizeMediaType("IMAGE/JPG; charset=binary"))
        assertEquals("application/octet-stream", AttachmentUploadHelper.normalizeMediaType(null))
        val cleaned = AttachmentUploadHelper.sanitizeName("../a/b\nc.png", "image/png")
        assertFalse(cleaned.contains('/'))
        assertFalse(cleaned.contains('\n'))
    }
}
