package dev.herdr.companion

import android.app.Activity
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas
import android.os.Looper
import android.text.Spanned
import android.text.style.ClickableSpan
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.TextView
import io.noties.markwon.AbstractMarkwonPlugin
import io.noties.markwon.Markwon
import io.noties.markwon.MarkwonConfiguration
import io.noties.markwon.ext.strikethrough.StrikethroughPlugin
import io.noties.markwon.ext.tables.TablePlugin
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import org.robolectric.shadows.ShadowDialog
import java.io.File

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35], qualifiers = "w360dp-h800dp-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class PocketTableUiTest {
    private val wideTableMarkdown = """
        已完成 12 列真机批次质量核对：

        | 批次 | 日期 | 条数 | 时长 | 帧数 | 体积 | 设备 | 相机 | 标定 | RGB | IMU | 备注 |
        | :--- | :---: | ---: | ---: | ---: | ---: | :--- | :--- | :---: | :---: | :---: | :--- |
        | `20261128_02` | 11-28 | 5 | 0.33h | 214 | 117.08 GiB | `AZLCA61006N` | `EGO_1127` | 5/5 | 5/5 | 5/5 | 原厂KB10/原厂IMU/复用27_02(1.88px) |
        | `20261129_01` | 11-29 | 8 | 0.62h | 412 | 204.50 GiB | `AZLCA61006N` | `EGO_1127` | 8/8 | 8/8 | 8/8 | [详细报告](docs/batch-29.md) |

        ```python
        def summarize_batch(batch_id: str, total_gib: float, cameras: list[str]) -> str:
            return f"{batch_id}: {total_gib:.2f} GiB across {', '.join(cameras)}"
        ```
    """.trimIndent()

    private fun descendants(root: View): List<View> =
        listOf(root) + if (root is ViewGroup) (0 until root.childCount).flatMap { descendants(root.getChildAt(it)) } else emptyList()

    private fun buildMarkwon(context: Context, onLink: (String) -> Unit = {}): Markwon =
        Markwon.builder(context)
            .usePlugin(PocketMarkdown(context))
            .usePlugin(CodexFileCitations.plugin())
            .usePlugin(PocketMath(context))
            .usePlugin(TablePlugin.create(context))
            .usePlugin(StrikethroughPlugin.create())
            .usePlugin(object : AbstractMarkwonPlugin() {
                override fun configureConfiguration(builder: MarkwonConfiguration.Builder) {
                    builder.linkResolver { _, link -> onLink(link) }
                }
            })
            .build()

    private fun renderSnapshot(view: View, width: Int, height: Int, name: String) {
        repeat(2) {
            shadowOf(Looper.getMainLooper()).idle()
            view.measure(
                View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
                View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.AT_MOST),
            )
            view.layout(0, 0, width, view.measuredHeight.coerceAtMost(height).coerceAtLeast(1))
        }
        val bitmap = Bitmap.createBitmap(width, view.height.coerceAtLeast(1), Bitmap.Config.ARGB_8888)
        bitmap.eraseColor(AgentStyle.background)
        view.draw(Canvas(bitmap))
        val dir = File("build/reports/ui-tables").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
        bitmap.recycle()
    }

    @Test fun wideTableFreezesFirstColumnSupportsCardModeFullscreenAndLinks() {
        val controller = Robolectric.buildActivity(Activity::class.java).setup()
        val activity = controller.get()
        val previousTheme = PocketAppearance.current
        try {
            PocketAppearance.save(activity, PocketTheme.PAPER)
            val clickedLinks = mutableListOf<String>()
            val container = LinearLayout(activity).apply {
                orientation = LinearLayout.VERTICAL
                setBackgroundColor(AgentStyle.background)
                setPadding(AgentStyle.dp(activity, 16), AgentStyle.dp(activity, 16), AgentStyle.dp(activity, 16), AgentStyle.dp(activity, 16))
            }
            activity.setContentView(container)
            PocketMarkdownView.renderInto(container, wideTableMarkdown, buildMarkwon(activity) { clickedLinks += it }, textSizeSp = 16f)
            renderSnapshot(container, 720, 1600, "paper-wide-table")

            val tableView = descendants(container).filterIsInstance<PocketTableView>().single()
            val plan = tableView.lastColumnPlan!!
            assertTrue("12-column table must overflow horizontally on a 360dp phone", plan.overflows)
            assertTrue("12-column table must freeze column 0", plan.freezeFirstColumn)
            assertTrue("No column may be squeezed narrower than 48dp", plan.widthsPx.all { it >= AgentStyle.dp(activity, 48) })
            assertTrue("Long remark column must stay bounded so it wraps cleanly", plan.widthsPx[11] <= AgentStyle.dp(activity, 240))
            assertTrue("Wide table must use TableHorizontalScrollView", descendants(tableView).any { it is TableHorizontalScrollView })

            // Inline link inside a table cell remains clickable.
            val linkCell = descendants(tableView).filterIsInstance<TextView>().first { it.text.contains("详细报告") }
            val spans = (linkCell.text as Spanned).getSpans(0, linkCell.text.length, ClickableSpan::class.java)
            assertEquals(1, spans.size)
            spans[0].onClick(linkCell)
            assertEquals(listOf("docs/batch-29.md"), clickedLinks)

            // Toggle inline Row-as-Card view.
            descendants(tableView).first { it.contentDescription == "切换表格与卡片视图" }.performClick()
            assertTrue(tableView.cardMode)
            renderSnapshot(container, 720, 1600, "paper-card-mode")
            assertTrue(descendants(tableView).filterIsInstance<TextView>().any { it.text == "#1" })
            assertTrue(descendants(tableView).filterIsInstance<TextView>().any { it.text.contains("20261128_02") })

            // Toggle back to table mode.
            descendants(tableView).first { it.contentDescription == "切换表格与卡片视图" }.performClick()
            assertFalse(tableView.cardMode)

            // Open full-screen table viewer, toggle landscape rotation, card mode, and copy.
            descendants(tableView).first { it.contentDescription == "全屏查看表格" }.performClick()
            val dialog = ShadowDialog.getLatestDialog() as FullscreenTableDialog
            assertTrue(dialog.isShowing)
            val dialogRoot = dialog.window!!.decorView
            renderSnapshot(dialogRoot, 720, 1600, "paper-fullscreen-table")

            descendants(dialogRoot).first { it.contentDescription == "切换横屏与竖屏查看" }.performClick()
            assertTrue(dialog.landscape)
            val rotatable = descendants(dialogRoot).filterIsInstance<RotatableViewport>().single()
            assertTrue(rotatable.rotated)
            renderSnapshot(dialogRoot, 720, 1600, "paper-fullscreen-landscape")

            descendants(dialogRoot).first { it.contentDescription == "切换全屏表格与卡片视图" }.performClick()
            assertTrue(dialog.cardMode)

            descendants(dialogRoot).first { it.contentDescription == "复制 Markdown 表格" }.performClick()
            val clipboard = activity.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
            assertTrue(clipboard.primaryClip!!.getItemAt(0).text.toString().contains("| 批次 | 日期 |"))

            // Fenced code block renders with horizontal scrolling and one-tap copy.
            val codeView = descendants(container).filterIsInstance<PocketCodeBlockView>().single()
            assertTrue(descendants(codeView).any { it is TableHorizontalScrollView })
            descendants(codeView).first { it.contentDescription == "复制代码块" }.performClick()
            assertTrue(clipboard.primaryClip!!.getItemAt(0).text.toString().contains("def summarize_batch"))

            // Detaching the inline table automatically cleans up any active full-screen dialog.
            container.removeAllViews()
            shadowOf(Looper.getMainLooper()).idle()
            assertFalse(dialog.isShowing)
        } finally {
            PocketAppearance.save(activity, previousTheme)
            controller.pause().stop().destroy()
        }
    }

    @Test fun narrowTableFitsWithoutOverflowOrFrozenSplit() {
        val controller = Robolectric.buildActivity(Activity::class.java).setup()
        val activity = controller.get()
        try {
            val container = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL }
            activity.setContentView(container)
            val narrowMd = "| 方法 | 得分 |\n| --- | ---: |\n| VLA | 92.4 |\n| Baseline | 88.1 |"
            PocketMarkdownView.renderInto(container, narrowMd, buildMarkwon(activity), textSizeSp = 16f)
            renderSnapshot(container, 720, 800, "mint-narrow-table")

            val tableView = descendants(container).filterIsInstance<PocketTableView>().single()
            val plan = tableView.lastColumnPlan!!
            assertFalse("2-column narrow table should not overflow", plan.overflows)
            assertFalse("2-column narrow table should not freeze column 0", plan.freezeFirstColumn)
            assertTrue("2-column narrow table should not wrap in HorizontalScrollView", descendants(tableView).none { it is TableHorizontalScrollView })
        } finally {
            controller.pause().stop().destroy()
        }
    }
}
