package dev.herdr.companion

import android.app.Dialog
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.text.Spanned
import android.text.TextUtils
import android.text.method.LinkMovementMethod
import android.text.style.ClickableSpan
import android.view.Gravity
import android.view.MotionEvent
import android.view.View
import android.view.ViewConfiguration
import android.view.ViewGroup
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import android.widget.Toast
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import io.noties.markwon.Markwon
import kotlin.math.abs
import kotlin.math.roundToInt

/**
 * Horizontal scroll container that disambiguates horizontal table/code swipes from an enclosing
 * vertical ScrollView so diagonal gestures stay smooth instead of fighting the transcript.
 */
internal class TableHorizontalScrollView(context: Context) : HorizontalScrollView(context) {
    private val touchSlop = ViewConfiguration.get(context).scaledTouchSlop
    private var startX = 0f
    private var startY = 0f
    var onHorizontalScroll: ((Int) -> Unit)? = null

    override fun dispatchTouchEvent(ev: MotionEvent): Boolean {
        when (ev.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                startX = ev.x
                startY = ev.y
            }
            MotionEvent.ACTION_MOVE -> {
                val dx = ev.x - startX
                val dy = ev.y - startY
                if (abs(dx) > touchSlop && abs(dx) > abs(dy) * 1.15f) {
                    val direction = if (dx < 0) 1 else -1
                    parent?.requestDisallowInterceptTouchEvent(canScrollHorizontally(direction))
                } else if (abs(dy) > touchSlop && abs(dy) > abs(dx) * 1.25f) {
                    parent?.requestDisallowInterceptTouchEvent(false)
                }
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                parent?.requestDisallowInterceptTouchEvent(false)
            }
        }
        return super.dispatchTouchEvent(ev)
    }

    override fun onScrollChanged(l: Int, t: Int, oldl: Int, oldt: Int) {
        super.onScrollChanged(l, t, oldl, oldt)
        onHorizontalScroll?.invoke(l)
    }
}

internal class SyncedVerticalScrollView(context: Context) : ScrollView(context) {
    var onVerticalScroll: ((Int) -> Unit)? = null

    override fun onScrollChanged(l: Int, t: Int, oldl: Int, oldt: Int) {
        super.onScrollChanged(l, t, oldl, oldt)
        onVerticalScroll?.invoke(t)
    }
}

/**
 * Rotates its single child 90 degrees in-place inside a full-screen Dialog so landscape table
 * viewing never recreates the host Activity or drops active Relay streams.
 */
internal class RotatableViewport(context: Context) : FrameLayout(context) {
    init {
        clipChildren = false
    }

    var rotated: Boolean = false
        set(value) {
            if (field == value) return
            field = value
            requestLayout()
            invalidate()
        }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        if (!rotated || childCount == 0) {
            super.onMeasure(widthMeasureSpec, heightMeasureSpec)
            return
        }
        val w = MeasureSpec.getSize(widthMeasureSpec)
        val h = MeasureSpec.getSize(heightMeasureSpec)
        val contentW = (w - paddingLeft - paddingRight).coerceAtLeast(0)
        val contentH = (h - paddingTop - paddingBottom).coerceAtLeast(0)
        val child = getChildAt(0)
        child.measure(
            MeasureSpec.makeMeasureSpec(contentH, MeasureSpec.EXACTLY),
            MeasureSpec.makeMeasureSpec(contentW, MeasureSpec.EXACTLY),
        )
        setMeasuredDimension(w, h)
    }

    override fun onLayout(changed: Boolean, left: Int, top: Int, right: Int, bottom: Int) {
        if (!rotated || childCount == 0) {
            for (i in 0 until childCount) {
                getChildAt(i).apply {
                    rotation = 0f
                    translationX = 0f
                    translationY = 0f
                    pivotX = width / 2f
                    pivotY = height / 2f
                }
            }
            super.onLayout(changed, left, top, right, bottom)
            return
        }
        val w = right - left
        val h = bottom - top
        val contentW = (w - paddingLeft - paddingRight).coerceAtLeast(0)
        val contentH = (h - paddingTop - paddingBottom).coerceAtLeast(0)
        val child = getChildAt(0)
        val centerX = paddingLeft + contentW / 2f
        val centerY = paddingTop + contentH / 2f
        val childLeft = (centerX - contentH / 2f).roundToInt()
        val childTop = (centerY - contentW / 2f).roundToInt()
        child.layout(childLeft, childTop, childLeft + contentH, childTop + contentW)
        child.pivotX = contentH / 2f
        child.pivotY = contentW / 2f
        child.translationX = centerX - (childLeft + contentH / 2f)
        child.translationY = centerY - (childTop + contentW / 2f)
        child.rotation = 90f
    }
}

internal object PocketTableStyle {
    private val inlineSyntax = Regex("""[*_`\[\\~$<]|:codex-file-citation\{""")

    fun withAlpha(color: Int, factor: Float): Int {
        val alpha = ((Color.alpha(color) * factor).roundToInt()).coerceIn(0, 255)
        return (color and 0x00ffffff) or (alpha shl 24)
    }

    fun blend(base: Int, overlay: Int, ratio: Float): Int {
        val t = ratio.coerceIn(0f, 1f)
        val inv = 1f - t
        val r = (Color.red(base) * inv + Color.red(overlay) * t).roundToInt().coerceIn(0, 255)
        val g = (Color.green(base) * inv + Color.green(overlay) * t).roundToInt().coerceIn(0, 255)
        val b = (Color.blue(base) * inv + Color.blue(overlay) * t).roundToInt().coerceIn(0, 255)
        return Color.rgb(r, g, b)
    }

    fun cardBorder(): Int = withAlpha(AgentStyle.border, 0.65f)
    fun gridDivider(): Int = withAlpha(AgentStyle.border, 0.36f)
    fun frozenDivider(): Int = withAlpha(AgentStyle.border, 0.80f)
    fun zebraRow(): Int = blend(AgentStyle.panel, AgentStyle.raised, 0.45f)

    fun bindCellText(
        context: Context,
        view: TextView,
        raw: String,
        markwon: Markwon,
        allowSelection: Boolean,
        emptyPlaceholder: String = "",
    ) {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) {
            view.text = emptyPlaceholder
            if (emptyPlaceholder.isNotEmpty()) view.setTextColor(AgentStyle.muted)
            view.movementMethod = null
            if (allowSelection) view.setTextIsSelectable(true)
            return
        }
        view.setLinkTextColor(AgentStyle.accent)
        if (!inlineSyntax.containsMatchIn(trimmed)) {
            view.text = trimmed
            view.movementMethod = null
        } else {
            markwon.setMarkdown(view, trimmed)
            val spanned = view.text as? Spanned
            val hasLinks = spanned != null && spanned.getSpans(0, spanned.length, ClickableSpan::class.java).isNotEmpty()
            view.movementMethod = if (hasLinks) LinkMovementMethod.getInstance() else null
            view.linksClickable = hasLinks
        }
        if (allowSelection) {
            view.setTextIsSelectable(true)
        } else {
            view.setOnLongClickListener {
                val plain = view.text?.toString()?.trim().orEmpty()
                if (plain.isNotEmpty()) {
                    copyText(context, "表格单元格", plain, "已复制单元格内容")
                }
                true
            }
        }
    }

    fun copyText(context: Context, label: String, value: String, toast: String) {
        val manager = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
        manager.setPrimaryClip(ClipData.newPlainText(label, value))
        Toast.makeText(context, toast, Toast.LENGTH_SHORT).show()
    }

    fun alignmentGravity(alignment: TableAlignment): Int = when (alignment) {
        TableAlignment.CENTER -> Gravity.CENTER
        TableAlignment.RIGHT -> Gravity.END or Gravity.CENTER_VERTICAL
        TableAlignment.LEFT -> Gravity.START or Gravity.CENTER_VERTICAL
    }

    fun createCellView(
        context: Context,
        raw: String,
        alignment: TableAlignment,
        header: Boolean,
        textSizeSp: Float,
        markwon: Markwon,
    ): TextView {
        val padH = AgentStyle.dp(context, 10)
        val padV = AgentStyle.dp(context, if (header) 9 else 8)
        return TextView(context).apply {
            textSize = textSizeSp
            setTextColor(AgentStyle.ink)
            typeface = if (header) AgentStyle.medium else android.graphics.Typeface.DEFAULT
            fontFeatureSettings = "tnum"
            setLineSpacing(0f, 1.18f)
            gravity = alignmentGravity(alignment)
            setPadding(padH, padV, padH, padV)
            bindCellText(context, this, raw, markwon, allowSelection = false)
        }
    }

    fun buildGridMetrics(
        context: Context,
        table: MarkdownBlock.Table,
        availableWidthPx: Int,
        textSizeSp: Float,
        markwon: Markwon,
    ): MeasuredTableGrid {
        val colCount = table.headers.size
        val rowCount = 1 + table.rows.size
        val cells = Array(rowCount) { rowIndex ->
            Array(colCount) { colIndex ->
                val raw = if (rowIndex == 0) table.headers[colIndex] else table.rows[rowIndex - 1].getOrElse(colIndex) { "" }
                val alignment = table.alignments.getOrElse(colIndex) { TableAlignment.LEFT }
                createCellView(context, raw, alignment, header = rowIndex == 0, textSizeSp = textSizeSp, markwon = markwon)
            }
        }
        val extraBufferPx = AgentStyle.dp(context, 4)
        val unspec = View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED)
        val naturalWidths = List(colCount) { colIndex ->
            var widest = 0
            for (rowIndex in 0 until rowCount) {
                val cell = cells[rowIndex][colIndex]
                cell.measure(unspec, unspec)
                if (cell.measuredWidth > widest) widest = cell.measuredWidth
            }
            widest + extraBufferPx
        }
        val minColPx = AgentStyle.dp(context, 48)
        val maxColPx = minOf(AgentStyle.dp(context, 240), (availableWidthPx * 0.68f).toInt().coerceAtLeast(minColPx))
        val maxFrozenPx = minOf(AgentStyle.dp(context, 148), (availableWidthPx * 0.42f).toInt().coerceAtLeast(minColPx))
        val plan = PocketMarkdownBlocks.planColumnWidths(
            naturalWidthsPx = naturalWidths,
            availableWidthPx = availableWidthPx,
            minColumnPx = minColPx,
            maxColumnPx = maxColPx,
            maxFrozenColumnPx = maxFrozenPx,
        )
        val minHeaderHeight = AgentStyle.dp(context, 38)
        val minBodyHeight = AgentStyle.dp(context, 34)
        val rowHeights = IntArray(rowCount) { rowIndex ->
            var tallest = if (rowIndex == 0) minHeaderHeight else minBodyHeight
            for (colIndex in 0 until colCount) {
                val cell = cells[rowIndex][colIndex]
                cell.measure(View.MeasureSpec.makeMeasureSpec(plan.widthsPx[colIndex], View.MeasureSpec.EXACTLY), unspec)
                if (cell.measuredHeight > tallest) tallest = cell.measuredHeight
            }
            tallest
        }
        return MeasuredTableGrid(cells, plan, rowHeights)
    }

    fun horizontalDivider(context: Context, color: Int = gridDivider(), heightPx: Int = 1): View = View(context).apply {
        setBackgroundColor(color)
        layoutParams = LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, heightPx)
    }

    fun verticalDivider(context: Context, color: Int = gridDivider(), widthPx: Int = 1): View = View(context).apply {
        setBackgroundColor(color)
        layoutParams = LinearLayout.LayoutParams(widthPx, ViewGroup.LayoutParams.MATCH_PARENT)
    }

    fun buildCardList(
        context: Context,
        table: MarkdownBlock.Table,
        textSizeSp: Float,
        markwon: Markwon,
    ): LinearLayout {
        val list = LinearLayout(context).apply {
            orientation = LinearLayout.VERTICAL
            val pad = AgentStyle.dp(context, 10)
            setPadding(pad, pad, pad, pad)
        }
        val rowCount = table.rows.size
        if (rowCount == 0) {
            list.addView(TextView(context).apply {
                text = table.headers.joinToString(" · ")
                textSize = textSizeSp
                setTextColor(AgentStyle.muted)
                setTextIsSelectable(true)
            })
            return list
        }
        val cardRadius = 10
        val borderColor = withAlpha(AgentStyle.border, 0.55f)
        for ((rowIndex, row) in table.rows.withIndex()) {
            val card = LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                background = AgentStyle.shape(context, AgentStyle.panel, cardRadius, borderColor)
            }
            // Card title strip: row index badge + column 0 value.
            val titleStrip = LinearLayout(context).apply {
                orientation = LinearLayout.HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
                setBackgroundColor(AgentStyle.raised)
                setPadding(AgentStyle.dp(context, 10), AgentStyle.dp(context, 8), AgentStyle.dp(context, 10), AgentStyle.dp(context, 8))
            }
            val indexBadge = TextView(context).apply {
                text = "#${rowIndex + 1}"
                textSize = 11f
                typeface = AgentStyle.medium
                fontFeatureSettings = "tnum"
                setTextColor(AgentStyle.muted)
                setPadding(0, 0, AgentStyle.dp(context, 8), 0)
            }
            titleStrip.addView(indexBadge)
            val titleHeader = table.headers.firstOrNull().orEmpty().trim()
            val primaryValue = TextView(context).apply {
                textSize = (textSizeSp + 1f).coerceAtMost(22f)
                typeface = AgentStyle.medium
                setTextColor(AgentStyle.ink)
                fontFeatureSettings = "tnum"
                setLineSpacing(0f, 1.18f)
                bindCellText(context, this, row.firstOrNull().orEmpty(), markwon, allowSelection = true, emptyPlaceholder = "—")
            }
            titleStrip.addView(primaryValue, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
            if (titleHeader.isNotEmpty()) {
                val primaryKey = TextView(context).apply {
                    text = titleHeader
                    textSize = 11f
                    setTextColor(AgentStyle.muted)
                    maxLines = 1
                    ellipsize = TextUtils.TruncateAt.END
                    setPadding(AgentStyle.dp(context, 8), 0, 0, 0)
                }
                titleStrip.addView(primaryKey)
            }
            card.addView(titleStrip, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))

            // Remaining columns as clean key-value rows.
            for (colIndex in 1 until table.headers.size) {
                card.addView(horizontalDivider(context, gridDivider()))
                val fieldRow = LinearLayout(context).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.TOP
                    setPadding(AgentStyle.dp(context, 10), AgentStyle.dp(context, 7), AgentStyle.dp(context, 10), AgentStyle.dp(context, 7))
                }
                val keyView = TextView(context).apply {
                    textSize = (textSizeSp - 1f).coerceAtLeast(11f)
                    setTextColor(AgentStyle.muted)
                    setLineSpacing(0f, 1.15f)
                    setPadding(0, 0, AgentStyle.dp(context, 10), 0)
                    bindCellText(context, this, table.headers[colIndex], markwon, allowSelection = false)
                }
                val valueView = TextView(context).apply {
                    textSize = textSizeSp
                    setTextColor(AgentStyle.ink)
                    fontFeatureSettings = "tnum"
                    setLineSpacing(0f, 1.18f)
                    bindCellText(context, this, row.getOrElse(colIndex) { "" }, markwon, allowSelection = true, emptyPlaceholder = "—")
                }
                fieldRow.addView(keyView, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 0.34f))
                fieldRow.addView(valueView, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 0.66f))
                card.addView(fieldRow, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
            }

            list.addView(card, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT).apply {
                if (rowIndex > 0) topMargin = AgentStyle.dp(context, 8)
            })
        }
        return list
    }

    fun compactAction(
        context: Context,
        icon: String,
        labelText: String,
        description: String,
        active: Boolean = false,
        action: () -> Unit,
    ): LinearLayout {
        val fg = if (active) AgentStyle.accent else AgentStyle.ink
        val bg = if (active) AgentStyle.selected else Color.TRANSPARENT
        return LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            contentDescription = description
            tooltipText = description
            background = AgentStyle.ripple(context, bg, 8)
            minimumHeight = AgentStyle.dp(context, 36)
            setPadding(AgentStyle.dp(context, 8), AgentStyle.dp(context, 4), AgentStyle.dp(context, 8), AgentStyle.dp(context, 4))
            addView(
                ImageView(context).apply {
                    setImageDrawable(AgentIcon(icon, fg))
                    importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
                },
                LinearLayout.LayoutParams(AgentStyle.dp(context, 15), AgentStyle.dp(context, 15)).apply {
                    marginEnd = AgentStyle.dp(context, 4)
                },
            )
            addView(TextView(context).apply {
                text = labelText
                textSize = 12f
                typeface = AgentStyle.medium
                setTextColor(fg)
            })
            AgentStyle.actionSemantics(this)
            setOnClickListener { action() }
        }
    }

    fun shadowOverlay(context: Context, orientation: GradientDrawable.Orientation, startColor: Int, endColor: Int): View = View(context).apply {
        background = GradientDrawable(orientation, intArrayOf(startColor, endColor))
        isClickable = false
        isFocusable = false
        importantForAccessibility = View.IMPORTANT_FOR_ACCESSIBILITY_NO
    }
}

internal class MeasuredTableGrid(
    val cells: Array<Array<TextView>>,
    val plan: PocketMarkdownBlocks.ColumnPlan,
    val rowHeights: IntArray,
)

/**
 * Adaptive native Markdown table card for mobile screens:
 * - Auto-measures content column widths (short columns stay single-line; long remarks wrap cleanly).
 * - Freezes column 0 on the left when wide tables overflow the viewport.
 * - Lets users toggle Row-as-Card view or open a full-screen 2D sticky-header viewer.
 */
internal class PocketTableView(
    context: Context,
    private val table: MarkdownBlock.Table,
    private val markwon: Markwon,
    private val textSizeSp: Float = 13f,
) : LinearLayout(context) {
    var cardMode: Boolean = false
        private set
    var lastColumnPlan: PocketMarkdownBlocks.ColumnPlan? = null
        private set

    private val metaLabel = TextView(context).apply {
        textSize = 11.5f
        setTextColor(AgentStyle.muted)
        maxLines = 1
        ellipsize = TextUtils.TruncateAt.END
    }
    private val toolbarActions = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
    }
    private val contentHost = FrameLayout(context)
    private var builtForWidthPx: Int = -1
    private var activeFullscreen: FullscreenTableDialog? = null

    init {
        orientation = VERTICAL
        clipToOutline = true
        background = AgentStyle.shape(context, AgentStyle.panel, 12, PocketTableStyle.cardBorder())

        val toolbar = LinearLayout(context).apply {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(AgentStyle.raised)
            setPadding(AgentStyle.dp(context, 10), AgentStyle.dp(context, 3), AgentStyle.dp(context, 6), AgentStyle.dp(context, 3))
            addView(metaLabel, LayoutParams(0, LayoutParams.WRAP_CONTENT, 1f))
            addView(toolbarActions, LayoutParams(LayoutParams.WRAP_CONTENT, LayoutParams.WRAP_CONTENT))
        }
        addView(toolbar, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT))
        addView(PocketTableStyle.horizontalDivider(context, PocketTableStyle.cardBorder()))
        addView(contentHost, LayoutParams(LayoutParams.MATCH_PARENT, LayoutParams.WRAP_CONTENT))

        refreshToolbar()
        val initialWidth = (context.resources.displayMetrics.widthPixels - AgentStyle.dp(context, 44)).coerceAtLeast(AgentStyle.dp(context, 240))
        rebuildContent(initialWidth)
    }

    override fun onSizeChanged(w: Int, h: Int, oldw: Int, oldh: Int) {
        super.onSizeChanged(w, h, oldw, oldh)
        if (w > 0 && abs(w - builtForWidthPx) >= AgentStyle.dp(context, 4)) {
            if (isInLayout) {
                post { if (width > 0 && abs(width - builtForWidthPx) >= AgentStyle.dp(context, 4)) rebuildContent(width) }
            } else {
                rebuildContent(w)
            }
        }
    }

    override fun onDetachedFromWindow() {
        super.onDetachedFromWindow()
        activeFullscreen?.dismiss()
        activeFullscreen = null
    }

    fun toggleCardMode() {
        cardMode = !cardMode
        refreshToolbar()
        val width = if (builtForWidthPx > 0) builtForWidthPx else (context.resources.displayMetrics.widthPixels - AgentStyle.dp(context, 44))
        rebuildContent(width)
    }

    fun openFullscreen() {
        activeFullscreen?.dismiss()
        val dialog = FullscreenTableDialog(context, table, markwon, textSizeSp, initialCardMode = cardMode)
        activeFullscreen = dialog
        dialog.setOnDismissListener { if (activeFullscreen === dialog) activeFullscreen = null }
        dialog.show()
    }

    private fun refreshToolbar() {
        val cols = table.headers.size
        val rows = table.rows.size
        val overflowHint = if (!cardMode && lastColumnPlan?.overflows == true) " · 左右滑动" else ""
        metaLabel.text = "$cols 列 · $rows 行$overflowHint"
        toolbarActions.removeAllViews()
        toolbarActions.addView(
            PocketTableStyle.compactAction(
                context = context,
                icon = if (cardMode) "table" else "cards",
                labelText = if (cardMode) "表格" else "卡片",
                description = "切换表格与卡片视图",
                active = cardMode,
            ) { toggleCardMode() },
        )
        toolbarActions.addView(
            PocketTableStyle.compactAction(
                context = context,
                icon = "expand",
                labelText = "全屏",
                description = "全屏查看表格",
            ) { openFullscreen() },
        )
    }

    private fun rebuildContent(availableWidthPx: Int) {
        builtForWidthPx = availableWidthPx
        contentHost.removeAllViews()
        if (cardMode) {
            contentHost.addView(
                PocketTableStyle.buildCardList(context, table, textSizeSp, markwon),
                FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT),
            )
            refreshToolbar()
            return
        }

        val grid = PocketTableStyle.buildGridMetrics(context, table, availableWidthPx, textSizeSp, markwon)
        lastColumnPlan = grid.plan
        refreshToolbar()

        if (!grid.plan.freezeFirstColumn) {
            val tableView = buildPlainGrid(grid, startCol = 0)
            if (grid.plan.overflows) {
                val scroller = TableHorizontalScrollView(context).apply {
                    isHorizontalScrollBarEnabled = true
                    overScrollMode = View.OVER_SCROLL_IF_CONTENT_SCROLLS
                    addView(tableView, FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT))
                }
                contentHost.addView(scroller, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
                attachRightFadeHint(scroller)
            } else {
                contentHost.addView(tableView, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
            }
            return
        }

        // Wide table: pin column 0 on the left and scroll columns 1..N-1 horizontally on the right.
        val split = LinearLayout(context).apply { orientation = HORIZONTAL }
        val frozenColumn = buildFrozenColumn(grid)
        val divider = PocketTableStyle.verticalDivider(context, PocketTableStyle.frozenDivider(), widthPx = AgentStyle.dp(context, 1).coerceAtLeast(1))
        val rightContainer = FrameLayout(context)
        val scrollableGrid = buildPlainGrid(grid, startCol = 1)
        val scroller = TableHorizontalScrollView(context).apply {
            isHorizontalScrollBarEnabled = true
            overScrollMode = View.OVER_SCROLL_IF_CONTENT_SCROLLS
            addView(scrollableGrid, FrameLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT))
        }
        val leftShadow = PocketTableStyle.shadowOverlay(
            context,
            GradientDrawable.Orientation.LEFT_RIGHT,
            PocketTableStyle.withAlpha(AgentStyle.ink, 0.11f),
            Color.TRANSPARENT,
        ).apply { alpha = 0f }
        val rightFade = PocketTableStyle.shadowOverlay(
            context,
            GradientDrawable.Orientation.LEFT_RIGHT,
            Color.TRANSPARENT,
            PocketTableStyle.withAlpha(AgentStyle.panel, 0.88f),
        )

        rightContainer.addView(scroller, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
        rightContainer.addView(leftShadow, FrameLayout.LayoutParams(AgentStyle.dp(context, 8), ViewGroup.LayoutParams.MATCH_PARENT, Gravity.START))
        rightContainer.addView(rightFade, FrameLayout.LayoutParams(AgentStyle.dp(context, 16), ViewGroup.LayoutParams.MATCH_PARENT, Gravity.END))

        fun updateHints(scrollX: Int) {
            leftShadow.alpha = if (scrollX > 0) 1f else 0f
            rightFade.alpha = if (scroller.canScrollHorizontally(1)) 1f else 0f
        }
        scroller.onHorizontalScroll = ::updateHints
        scroller.post { updateHints(scroller.scrollX) }

        split.addView(frozenColumn, LayoutParams(grid.plan.widthsPx[0], LayoutParams.WRAP_CONTENT))
        split.addView(divider)
        split.addView(rightContainer, LayoutParams(0, LayoutParams.WRAP_CONTENT, 1f))
        contentHost.addView(split, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
    }

    private fun attachRightFadeHint(scroller: TableHorizontalScrollView) {
        val rightFade = PocketTableStyle.shadowOverlay(
            context,
            GradientDrawable.Orientation.LEFT_RIGHT,
            Color.TRANSPARENT,
            PocketTableStyle.withAlpha(AgentStyle.panel, 0.88f),
        )
        contentHost.addView(rightFade, FrameLayout.LayoutParams(AgentStyle.dp(context, 16), ViewGroup.LayoutParams.MATCH_PARENT, Gravity.END))
        scroller.onHorizontalScroll = { rightFade.alpha = if (scroller.canScrollHorizontally(1)) 1f else 0f }
        scroller.post { rightFade.alpha = if (scroller.canScrollHorizontally(1)) 1f else 0f }
    }

    private fun buildFrozenColumn(grid: MeasuredTableGrid): LinearLayout {
        val col = LinearLayout(context).apply { orientation = VERTICAL }
        val widthPx = grid.plan.widthsPx[0]
        for (rowIndex in grid.cells.indices) {
            if (rowIndex > 0) {
                col.addView(PocketTableStyle.horizontalDivider(context, if (rowIndex == 1) PocketTableStyle.cardBorder() else PocketTableStyle.gridDivider()))
            }
            val bg = when {
                rowIndex == 0 -> AgentStyle.raised
                rowIndex % 2 == 0 -> PocketTableStyle.zebraRow()
                else -> AgentStyle.panel
            }
            val cell = grid.cells[rowIndex][0]
            cell.setBackgroundColor(bg)
            col.addView(cell, LayoutParams(widthPx, grid.rowHeights[rowIndex]))
        }
        return col
    }

    private fun buildPlainGrid(grid: MeasuredTableGrid, startCol: Int): LinearLayout {
        val body = LinearLayout(context).apply { orientation = VERTICAL }
        val colCount = grid.plan.widthsPx.size
        for (rowIndex in grid.cells.indices) {
            if (rowIndex > 0) {
                body.addView(PocketTableStyle.horizontalDivider(context, if (rowIndex == 1) PocketTableStyle.cardBorder() else PocketTableStyle.gridDivider()))
            }
            val bg = when {
                rowIndex == 0 -> AgentStyle.raised
                rowIndex % 2 == 0 -> PocketTableStyle.zebraRow()
                else -> AgentStyle.panel
            }
            val rowView = LinearLayout(context).apply {
                orientation = HORIZONTAL
                setBackgroundColor(bg)
            }
            for (colIndex in startCol until colCount) {
                if (colIndex > startCol) {
                    rowView.addView(PocketTableStyle.verticalDivider(context))
                }
                val cell = grid.cells[rowIndex][colIndex]
                rowView.addView(cell, LayoutParams(grid.plan.widthsPx[colIndex], grid.rowHeights[rowIndex]))
            }
            body.addView(rowView, LayoutParams(LayoutParams.WRAP_CONTENT, grid.rowHeights[rowIndex]))
        }
        return body
    }
}

/**
 * Full-screen table viewer featuring sticky top header, frozen column 0, synchronized 2D scroll,
 * card-mode toggle, and in-dialog 90-degree landscape rotation.
 */
internal class FullscreenTableDialog(
    context: Context,
    private val table: MarkdownBlock.Table,
    private val markwon: Markwon,
    private val textSizeSp: Float,
    initialCardMode: Boolean = false,
) : Dialog(context, PocketAppearance.current.style) {
    var cardMode: Boolean = initialCardMode
        private set
    var landscape: Boolean = false
        private set

    private val viewport = RotatableViewport(context).apply {
        setBackgroundColor(AgentStyle.background)
    }
    private val shell = LinearLayout(context).apply {
        orientation = LinearLayout.VERTICAL
        setBackgroundColor(AgentStyle.background)
    }
    private val actionsBar = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
    }
    private val bodyHost = FrameLayout(context)
    private var lastLayoutWidth = -1

    init {
        val headerBar = LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setBackgroundColor(AgentStyle.panel)
            setPadding(AgentStyle.dp(context, 14), AgentStyle.dp(context, 4), AgentStyle.dp(context, 4), AgentStyle.dp(context, 4))
            val titleStack = LinearLayout(context).apply {
                orientation = LinearLayout.VERTICAL
                addView(TextView(context).apply {
                    text = "表格查看"
                    textSize = 16f
                    typeface = AgentStyle.medium
                    setTextColor(AgentStyle.ink)
                    maxLines = 1
                })
                addView(TextView(context).apply {
                    text = "${table.headers.size} 列 · ${table.rows.size} 行"
                    textSize = 12f
                    setTextColor(AgentStyle.muted)
                    maxLines = 1
                })
            }
            addView(titleStack, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
            addView(actionsBar, LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT))
            addView(
                AgentStyle.iconButton(context, "close", "关闭全屏表格") { dismiss() },
                LinearLayout.LayoutParams(AgentStyle.dp(context, 48), AgentStyle.dp(context, 48)),
            )
        }
        shell.addView(headerBar, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT))
        shell.addView(PocketTableStyle.horizontalDivider(context, PocketTableStyle.cardBorder()))
        shell.addView(bodyHost, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))

        viewport.addView(shell, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
        setContentView(viewport)

        ViewCompat.setOnApplyWindowInsetsListener(viewport) { view, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout())
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom)
            insets
        }
        bodyHost.addOnLayoutChangeListener { _, left, _, right, _, _, _, _, _ ->
            val w = right - left
            if (w > 0 && abs(w - lastLayoutWidth) >= AgentStyle.dp(context, 4)) {
                bodyHost.post {
                    if (isShowing && bodyHost.width > 0 && abs(bodyHost.width - lastLayoutWidth) >= AgentStyle.dp(context, 4)) {
                        renderBody(bodyHost.width)
                    }
                }
            }
        }
        refreshActions()
    }

    override fun show() {
        super.show()
        window?.let {
            WindowCompat.setDecorFitsSystemWindows(it, false)
            it.setLayout(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
            it.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN)
            @Suppress("DEPRECATION")
            it.statusBarColor = Color.TRANSPARENT
            @Suppress("DEPRECATION")
            it.navigationBarColor = Color.TRANSPARENT
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.P) {
                it.attributes = it.attributes.apply {
                    layoutInDisplayCutoutMode = if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.R) {
                        WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_ALWAYS
                    } else {
                        WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_SHORT_EDGES
                    }
                }
            }
            WindowCompat.getInsetsController(it, it.decorView).apply {
                isAppearanceLightStatusBars = !PocketAppearance.current.dark
                isAppearanceLightNavigationBars = !PocketAppearance.current.dark
            }
        }
        ViewCompat.requestApplyInsets(viewport)
        renderBody(currentAvailableWidth())
    }

    fun toggleCardMode() {
        cardMode = !cardMode
        refreshActions()
        renderBody(currentAvailableWidth())
    }

    fun toggleLandscape() {
        landscape = !landscape
        viewport.rotated = landscape
        refreshActions()
        renderBody(currentAvailableWidth())
    }

    private fun currentAvailableWidth(): Int {
        val safeW = (viewport.width - viewport.paddingLeft - viewport.paddingRight).coerceAtLeast(0)
        val safeH = (viewport.height - viewport.paddingTop - viewport.paddingBottom).coerceAtLeast(0)
        val expected = if (landscape) safeH else safeW
        if (expected > 0) return expected
        val measured = bodyHost.width
        if (measured > 0) return measured
        val metrics = context.resources.displayMetrics
        return (if (landscape) metrics.heightPixels else metrics.widthPixels).coerceAtLeast(AgentStyle.dp(context, 280))
    }

    private fun refreshActions() {
        actionsBar.removeAllViews()
        actionsBar.addView(
            PocketTableStyle.compactAction(
                context = context,
                icon = if (cardMode) "table" else "cards",
                labelText = if (cardMode) "表格" else "卡片",
                description = "切换全屏表格与卡片视图",
                active = cardMode,
            ) { toggleCardMode() },
        )
        actionsBar.addView(
            PocketTableStyle.compactAction(
                context = context,
                icon = "rotate",
                labelText = if (landscape) "竖屏" else "横屏",
                description = "切换横屏与竖屏查看",
                active = landscape,
            ) { toggleLandscape() },
        )
        actionsBar.addView(
            PocketTableStyle.compactAction(
                context = context,
                icon = "copy",
                labelText = "复制",
                description = "复制 Markdown 表格",
            ) {
                PocketTableStyle.copyText(context, "Markdown 表格", table.rawMarkdown, "已复制 Markdown 表格")
            },
        )
    }

    private fun renderBody(availableWidthPx: Int) {
        lastLayoutWidth = availableWidthPx
        bodyHost.removeAllViews()
        if (cardMode) {
            val scroll = ScrollView(context).apply {
                addView(
                    PocketTableStyle.buildCardList(context, table, (textSizeSp + 0.5f).coerceAtMost(22f), markwon),
                    FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT),
                )
            }
            bodyHost.addView(scroll, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
            return
        }

        val grid = PocketTableStyle.buildGridMetrics(context, table, availableWidthPx, textSizeSp, markwon)
        val colCount = grid.plan.widthsPx.size
        val rowCount = grid.cells.size

        if (!grid.plan.freezeFirstColumn) {
            // Sticky top header + vertically (and optionally horizontally) scrollable body.
            val container = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL }
            val headerRow = buildRowSlice(grid, rowIndex = 0, startCol = 0, endCol = colCount, bg = AgentStyle.raised)
            val bodyRows = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL }
            for (r in 1 until rowCount) {
                if (r > 1) bodyRows.addView(PocketTableStyle.horizontalDivider(context))
                val bg = if (r % 2 == 0) PocketTableStyle.zebraRow() else AgentStyle.panel
                bodyRows.addView(buildRowSlice(grid, r, 0, colCount, bg))
            }
            val headerScroll = TableHorizontalScrollView(context).apply {
                isHorizontalScrollBarEnabled = false
                addView(headerRow)
            }
            val bodyHScroll = TableHorizontalScrollView(context).apply {
                isHorizontalScrollBarEnabled = true
                addView(bodyRows)
            }
            val bodyVScroll = SyncedVerticalScrollView(context).apply { addView(bodyHScroll) }
            var syncingX = false
            headerScroll.onHorizontalScroll = { x -> if (!syncingX) { syncingX = true; bodyHScroll.scrollTo(x, 0); syncingX = false } }
            bodyHScroll.onHorizontalScroll = { x -> if (!syncingX) { syncingX = true; headerScroll.scrollTo(x, 0); syncingX = false } }

            container.addView(headerScroll, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, grid.rowHeights[0]))
            container.addView(PocketTableStyle.horizontalDivider(context, PocketTableStyle.cardBorder()))
            container.addView(bodyVScroll, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))
            bodyHost.addView(container, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
            return
        }

        // 4-quadrant spreadsheet layout: sticky top header + frozen column 0 + synced 2D scroll.
        val frozenWidth = grid.plan.widthsPx[0]
        val headerHeight = grid.rowHeights[0]
        val dividerW = AgentStyle.dp(context, 1).coerceAtLeast(1)

        val rootGrid = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL }

        // Top band: fixed corner + horizontally synced header for columns 1..N-1.
        val topBand = LinearLayout(context).apply { orientation = LinearLayout.HORIZONTAL }
        val cornerCell = grid.cells[0][0].apply { setBackgroundColor(AgentStyle.raised) }
        val topRightHeaderRow = buildRowSlice(grid, rowIndex = 0, startCol = 1, endCol = colCount, bg = AgentStyle.raised)
        val topRightScroll = TableHorizontalScrollView(context).apply {
            isHorizontalScrollBarEnabled = false
            addView(topRightHeaderRow)
        }
        topBand.addView(cornerCell, LinearLayout.LayoutParams(frozenWidth, headerHeight))
        topBand.addView(PocketTableStyle.verticalDivider(context, PocketTableStyle.frozenDivider(), dividerW))
        topBand.addView(topRightScroll, LinearLayout.LayoutParams(0, headerHeight, 1f))

        // Bottom band: vertically synced frozen column 0 + 2D scrollable body for columns 1..N-1.
        val bottomBand = LinearLayout(context).apply { orientation = LinearLayout.HORIZONTAL }
        val frozenBodyCol = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL }
        val rightBodyRows = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL }
        for (r in 1 until rowCount) {
            val bg = if (r % 2 == 0) PocketTableStyle.zebraRow() else AgentStyle.panel
            if (r > 1) {
                frozenBodyCol.addView(PocketTableStyle.horizontalDivider(context))
                rightBodyRows.addView(PocketTableStyle.horizontalDivider(context))
            }
            val frozenCell = grid.cells[r][0].apply { setBackgroundColor(bg) }
            frozenBodyCol.addView(frozenCell, LinearLayout.LayoutParams(frozenWidth, grid.rowHeights[r]))
            rightBodyRows.addView(
                buildRowSlice(grid, r, startCol = 1, endCol = colCount, bg = bg),
                LinearLayout.LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, grid.rowHeights[r]),
            )
        }
        val leftVScroll = SyncedVerticalScrollView(context).apply {
            isVerticalScrollBarEnabled = false
            addView(frozenBodyCol)
        }
        val bodyHScroll = TableHorizontalScrollView(context).apply {
            isHorizontalScrollBarEnabled = true
            addView(rightBodyRows)
        }
        val rightVScroll = SyncedVerticalScrollView(context).apply {
            isVerticalScrollBarEnabled = true
            addView(bodyHScroll)
        }

        val leftShadow = PocketTableStyle.shadowOverlay(
            context,
            GradientDrawable.Orientation.LEFT_RIGHT,
            PocketTableStyle.withAlpha(AgentStyle.ink, 0.12f),
            Color.TRANSPARENT,
        ).apply { alpha = 0f }
        val rightFrame = FrameLayout(context).apply {
            addView(rightVScroll, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
            addView(leftShadow, FrameLayout.LayoutParams(AgentStyle.dp(context, 8), ViewGroup.LayoutParams.MATCH_PARENT, Gravity.START))
        }

        var syncingX = false
        var syncingY = false
        topRightScroll.onHorizontalScroll = { x ->
            if (!syncingX) {
                syncingX = true
                bodyHScroll.scrollTo(x, 0)
                leftShadow.alpha = if (x > 0) 1f else 0f
                syncingX = false
            }
        }
        bodyHScroll.onHorizontalScroll = { x ->
            if (!syncingX) {
                syncingX = true
                topRightScroll.scrollTo(x, 0)
                leftShadow.alpha = if (x > 0) 1f else 0f
                syncingX = false
            }
        }
        leftVScroll.onVerticalScroll = { y ->
            if (!syncingY) {
                syncingY = true
                rightVScroll.scrollTo(0, y)
                syncingY = false
            }
        }
        rightVScroll.onVerticalScroll = { y ->
            if (!syncingY) {
                syncingY = true
                leftVScroll.scrollTo(0, y)
                syncingY = false
            }
        }

        bottomBand.addView(leftVScroll, LinearLayout.LayoutParams(frozenWidth, ViewGroup.LayoutParams.MATCH_PARENT))
        bottomBand.addView(PocketTableStyle.verticalDivider(context, PocketTableStyle.frozenDivider(), dividerW))
        bottomBand.addView(rightFrame, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.MATCH_PARENT, 1f))

        rootGrid.addView(topBand, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, headerHeight))
        rootGrid.addView(PocketTableStyle.horizontalDivider(context, PocketTableStyle.cardBorder()))
        rootGrid.addView(bottomBand, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))
        bodyHost.addView(rootGrid, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
    }

    private fun buildRowSlice(grid: MeasuredTableGrid, rowIndex: Int, startCol: Int, endCol: Int, bg: Int): LinearLayout {
        val rowView = LinearLayout(context).apply {
            orientation = LinearLayout.HORIZONTAL
            setBackgroundColor(bg)
        }
        for (c in startCol until endCol) {
            if (c > startCol) rowView.addView(PocketTableStyle.verticalDivider(context))
            rowView.addView(grid.cells[rowIndex][c], LinearLayout.LayoutParams(grid.plan.widthsPx[c], grid.rowHeights[rowIndex]))
        }
        return rowView
    }
}
