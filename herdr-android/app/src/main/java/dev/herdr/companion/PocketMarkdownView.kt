package dev.herdr.companion

import android.content.Context
import android.graphics.Typeface
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import io.noties.markwon.Markwon
import io.noties.markwon.ext.tables.TableAwareMovementMethod

/**
 * Horizontally scrollable native fenced code block with language badge and one-tap copy.
 */
internal class PocketCodeBlockView(
    context: Context,
    private val block: MarkdownBlock.Code,
    textSizeSp: Float = 13f,
) : LinearLayout(context) {
    init {
        orientation = VERTICAL
        clipToOutline = true
        background = AgentStyle.shape(context, AgentStyle.panel, 10, PocketTableStyle.cardBorder())

        val header = LinearLayout(context).apply {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(AgentStyle.raised)
            setPadding(AgentStyle.dp(context, 10), AgentStyle.dp(context, 2), AgentStyle.dp(context, 6), AgentStyle.dp(context, 2))
            addView(
                TextView(context).apply {
                    text = block.language.ifBlank { "代码" }
                    textSize = 11.5f
                    typeface = AgentStyle.medium
                    setTextColor(AgentStyle.muted)
                    maxLines = 1
                },
                LayoutParams(0, LayoutParams.WRAP_CONTENT, 1f),
            )
            addView(
                PocketTableStyle.compactAction(
                    context = context,
                    icon = "copy",
                    labelText = "复制",
                    description = "复制代码块",
                ) {
                    PocketTableStyle.copyText(context, block.language.ifBlank { "代码" }, block.content, "已复制代码")
                },
            )
        }
        addView(header, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT))
        addView(PocketTableStyle.horizontalDivider(context, PocketTableStyle.cardBorder()))

        val codeView = TextView(context).apply {
            text = block.content
            typeface = Typeface.MONOSPACE
            textSize = textSizeSp
            setTextColor(AgentStyle.ink)
            setLineSpacing(0f, 1.24f)
            setTextIsSelectable(true)
            setHorizontallyScrolling(true)
            val pad = AgentStyle.dp(context, 12)
            setPadding(pad, pad, pad, pad)
        }
        val scroller = TableHorizontalScrollView(context).apply {
            isHorizontalScrollBarEnabled = true
            overScrollMode = View.OVER_SCROLL_IF_CONTENT_SCROLLS
            addView(codeView, FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT))
        }
        addView(scroller, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT))
    }
}

/**
 * Shared Markdown block renderer used by Conversation, DocumentReviewer, and Workspace preview.
 * Keeps ordinary prose in Markwon TextViews while upgrading tables and fenced code blocks to
 * native horizontally scrollable components.
 */
internal object PocketMarkdownView {
    fun renderInto(
        container: LinearLayout,
        markdown: String,
        markwon: Markwon,
        textSizeSp: Float,
        lineSpacingMultiplier: Float = 1.22f,
    ): List<TextView> {
        val context = container.context
        val blocks = PocketMarkdownBlocks.parse(markdown)
        val textViews = mutableListOf<TextView>()
        val compactSizeSp = (textSizeSp - 3f).coerceIn(11f, 22f)

        for ((index, block) in blocks.withIndex()) {
            val topGap = if (index == 0) 0 else AgentStyle.dp(context, 8)
            when (block) {
                is MarkdownBlock.Markdown -> {
                    val tv = TextView(context).apply {
                        textSize = textSizeSp
                        setTextColor(AgentStyle.ink)
                        setLinkTextColor(AgentStyle.accent)
                        setTextIsSelectable(true)
                        setLineSpacing(0f, lineSpacingMultiplier)
                    }
                    markwon.setMarkdown(tv, block.text)
                    tv.movementMethod = TableAwareMovementMethod.create()
                    container.addView(
                        tv,
                        LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                            topMargin = topGap
                        },
                    )
                    textViews += tv
                }
                is MarkdownBlock.Table -> {
                    val tableView = PocketTableView(context, block, markwon, textSizeSp = compactSizeSp)
                    container.addView(
                        tableView,
                        LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                            topMargin = topGap
                            bottomMargin = AgentStyle.dp(context, 2)
                        },
                    )
                }
                is MarkdownBlock.Code -> {
                    val codeView = PocketCodeBlockView(context, block, textSizeSp = compactSizeSp)
                    container.addView(
                        codeView,
                        LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                            topMargin = topGap
                            bottomMargin = AgentStyle.dp(context, 2)
                        },
                    )
                }
            }
        }
        return textViews
    }

    /** Computes the vertical scroll offset inside [container] for a Markdown heading anchor. */
    fun findAnchorScrollY(container: LinearLayout, rawMarkdown: String, anchor: String): Int {
        val heading = rawMarkdown.lineSequence()
            .filter { it.startsWith('#') }
            .map { it.trimStart('#').trim().trimEnd('#').trim() }
            .firstOrNull {
                it.lowercase().replace(Regex("[^\\p{L}\\p{N} _-]"), "").replace(' ', '-') == anchor.lowercase()
            } ?: return 0
        for (i in 0 until container.childCount) {
            val child = container.getChildAt(i) as? TextView ?: continue
            val offset = child.text.indexOf(heading)
            if (offset >= 0) {
                val layout = child.layout ?: continue
                val line = layout.getLineForOffset(offset).coerceIn(0, layout.lineCount - 1)
                return (child.top + layout.getLineTop(line)).coerceAtLeast(0)
            }
        }
        return 0
    }
}
