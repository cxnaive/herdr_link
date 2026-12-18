package dev.herdr.companion

import android.app.Activity
import android.os.Looper
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.SeekBar
import android.widget.TextView
import org.json.JSONObject
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowDialog

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [28], qualifiers = "w400dp-h850dp-xhdpi")
class VideoPreviewReviewerUiTest {
    private fun views(view: View): List<View> =
        listOf(view) + if (view is ViewGroup) (0 until view.childCount).flatMap { views(view.getChildAt(it)) } else emptyList()

    @Test fun reviewerMountsStreamingVideoPlayerAndCleansUpOnClose() {
        val controller = Robolectric.buildActivity(Activity::class.java).setup()
        val activity = controller.get()
        val revision = "d".repeat(64)
        val reviewer = DocumentReviewer(
            context = activity,
            cwd = "/work/project",
            current = { true },
            download = { _, _ -> },
            unrestricted = false,
            downloadChunk = { _, callback -> callback(null, "test-stop") }
        ) { path, done ->
            done(
                JSONObject()
                    .put("path", path)
                    .put("kind", "video")
                    .put("media_type", "video/mp4")
                    .put("size", 18L * 1024 * 1024)
                    .put("read_only", true)
                    .put("metadata_only", true)
                    .put("preview_available", true)
                    .put("download_revision", revision)
                    .put("data", ""),
                null
            )
        }
        try {
            reviewer.openLink("/work/project/outputs/demo.mp4")
            shadowOf(Looper.getMainLooper()).idle()
            assertTrue(reviewer.isOpen)
            val root = ShadowDialog.getLatestDialog().window!!.decorView
            val all = views(root)
            val player = all.filterIsInstance<VideoPreviewView>().firstOrNull()
            assertNotNull("VideoPreviewView should mount for video/mp4", player)
            assertFalse(player!!.isClosed)
            assertTrue(all.filterIsInstance<SeekBar>().isNotEmpty())
            val buttonTexts = all.filterIsInstance<Button>().map { it.text.toString() }
            assertTrue(buttonTexts.contains("播放"))
            assertTrue(buttonTexts.contains("-10s"))
            assertTrue(buttonTexts.contains("+10s"))
            assertTrue(buttonTexts.contains("静音"))
            assertTrue(buttonTexts.contains("下载原文件"))
            assertEquals("01:05", VideoPreviewView.formatTime(65_000))
            assertEquals("1:01:05", VideoPreviewView.formatTime(3_665_000))

            reviewer.close()
            shadowOf(Looper.getMainLooper()).idle()
            assertTrue("VideoPreviewView must close when reviewer closes", player.isClosed)
        } finally {
            reviewer.close()
            controller.pause().stop().destroy()
        }
    }

    @Test fun reviewerFallsBackCleanlyWhenChunkStreamingUnavailable() {
        val controller = Robolectric.buildActivity(Activity::class.java).setup()
        val activity = controller.get()
        val reviewer = DocumentReviewer(
            context = activity,
            cwd = "/work/project",
            current = { true },
            download = { _, _ -> }
        ) { path, done ->
            done(
                JSONObject()
                    .put("path", path)
                    .put("kind", "video")
                    .put("media_type", "video/mp4")
                    .put("size", 2L * 1024 * 1024)
                    .put("preview_available", true)
                    .put("download_revision", "e".repeat(64)),
                null
            )
        }
        try {
            reviewer.openLink("/work/project/outputs/demo.mp4")
            shadowOf(Looper.getMainLooper()).idle()
            val root = ShadowDialog.getLatestDialog().window!!.decorView
            val texts = views(root).filterIsInstance<TextView>().map { it.text.toString() }
            assertTrue(texts.any { it.contains("下载或分享原文件") })
        } finally {
            reviewer.close()
            controller.pause().stop().destroy()
        }
    }
}
