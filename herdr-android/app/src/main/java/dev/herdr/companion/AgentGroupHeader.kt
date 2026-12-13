package dev.herdr.companion

import android.content.Context
import android.graphics.Color
import android.graphics.Typeface
import android.os.Bundle
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.TextUtils
import android.text.style.ForegroundColorSpan
import android.text.style.RelativeSizeSpan
import android.text.style.StyleSpan
import android.view.Gravity
import android.view.View
import android.view.accessibility.AccessibilityNodeInfo
import android.widget.Button
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView

internal class AgentGroupHeader(
    context: Context,
    val groupKey: String,
    title: String,
    summary: String,
    val expanded: Boolean,
    computer: Boolean,
    path: String? = null,
    runningCount: Int = 0,
    waitingCount: Int = 0,
    action: (AgentGroupHeader) -> Unit,
) : LinearLayout(context) {
    init {
        tag = groupKey
        orientation = HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        minimumHeight = AgentStyle.dp(context, if (computer) 60 else 52)
        setPadding(AgentStyle.dp(context, if (computer) 14 else 6), AgentStyle.dp(context, 10), AgentStyle.dp(context, 10), AgentStyle.dp(context, 10))
        background = if (computer) AgentStyle.ripple(context, AgentStyle.panel, 14, AgentStyle.border) else AgentStyle.ripple(context, Color.TRANSPARENT, 10)
        isFocusable = true
        val badgeDescription = buildList {
            if (!computer && runningCount > 0) add("运行中 $runningCount")
            if (!computer && waitingCount > 0) add("待处理 $waitingCount")
        }.joinToString(" · ")
        contentDescription = "${if (computer) "电脑" else "工作空间"}：$title，${if (expanded) "已展开" else "已折叠"}，$summary" +
            (if (badgeDescription.isNotBlank()) "，$badgeDescription" else "") +
            path?.let { "，$it" }.orEmpty()
        val chevronColor = when {
            computer -> AgentStyle.accent
            runningCount > 0 -> AgentStyle.accent
            waitingCount > 0 -> AgentStyle.warning
            else -> AgentStyle.muted
        }
        addView(ImageView(context).apply {
            setImageDrawable(AgentIcon(if (expanded) "down" else "chevron", chevronColor))
            importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
        }, LayoutParams(AgentStyle.dp(context, 16), AgentStyle.dp(context, 16)).apply { marginEnd = AgentStyle.dp(context, 8) })
        val text = LinearLayout(context).apply { orientation = VERTICAL; importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS }
        fun label(value: CharSequence, size: Float, color: Int, lines: Int = 2) = TextView(context).apply {
            this.text = value; textSize = size; setTextColor(color); maxLines = lines
            ellipsize = if (lines == 1) TextUtils.TruncateAt.MIDDLE else TextUtils.TruncateAt.END
        }
        text.addView(label(title, if (computer) 17f else 15f, AgentStyle.ink).apply { typeface = AgentStyle.medium })
        if (!computer && (runningCount > 0 || waitingCount > 0)) {
            val badges = LinearLayout(context).apply {
                orientation = HORIZONTAL
                gravity = Gravity.CENTER_VERTICAL
                setPadding(0, AgentStyle.dp(context, 4), 0, AgentStyle.dp(context, 2))
            }
            if (runningCount > 0) badges.addView(activityPill(context, "运行中", runningCount, AgentStyle.accent), LayoutParams(-2, -2).apply { marginEnd = AgentStyle.dp(context, 6) })
            if (waitingCount > 0) badges.addView(activityPill(context, "待处理", waitingCount, AgentStyle.warning), LayoutParams(-2, -2))
            text.addView(badges)
        }
        text.addView(label(styleActivitySummary(summary), 12f, AgentStyle.muted, if (computer) 3 else 1).apply { setPadding(0, AgentStyle.dp(context, 2), 0, 0) })
        if (!path.isNullOrBlank()) text.addView(label(path, 11f, AgentStyle.muted, 1))
        addView(text, LayoutParams(0, -2, 1f))
        setOnClickListener { action(this) }
        accessibilityDelegate = object : AccessibilityDelegate() {
            override fun onInitializeAccessibilityNodeInfo(host: View, info: AccessibilityNodeInfo) {
                super.onInitializeAccessibilityNodeInfo(host, info)
                info.className = Button::class.java.name
                info.isHeading = true
                info.addAction(if (expanded) AccessibilityNodeInfo.AccessibilityAction.ACTION_COLLAPSE else AccessibilityNodeInfo.AccessibilityAction.ACTION_EXPAND)
            }
            override fun performAccessibilityAction(host: View, action: Int, args: Bundle?): Boolean {
                val toggle = if (expanded) AccessibilityNodeInfo.ACTION_COLLAPSE else AccessibilityNodeInfo.ACTION_EXPAND
                return if (action == toggle) host.performClick() else super.performAccessibilityAction(host, action, args)
            }
        }
    }

    companion object {
        private val runningPattern = Regex("""运行中 (\d+)""")
        private val waitingPattern = Regex("""待处理 (\d+)""")

        private fun tint(base: Int, accent: Int, alpha: Float): Int {
            val inv = 1f - alpha
            val r = (Color.red(base) * inv + Color.red(accent) * alpha).toInt().coerceIn(0, 255)
            val g = (Color.green(base) * inv + Color.green(accent) * alpha).toInt().coerceIn(0, 255)
            val b = (Color.blue(base) * inv + Color.blue(accent) * alpha).toInt().coerceIn(0, 255)
            return Color.rgb(r, g, b)
        }

        private fun activityPill(context: Context, prefix: String, count: Int, color: Int): LinearLayout = LinearLayout(context).apply {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            background = AgentStyle.shape(context, tint(AgentStyle.background, color, 0.14f), 99, tint(AgentStyle.background, color, 0.34f))
            setPadding(AgentStyle.dp(context, 7), AgentStyle.dp(context, 2), AgentStyle.dp(context, 8), AgentStyle.dp(context, 2))
            addView(ImageView(context).apply {
                setImageDrawable(AgentIcon("dot", color))
                importantForAccessibility = IMPORTANT_FOR_ACCESSIBILITY_NO
            }, LayoutParams(AgentStyle.dp(context, 7), AgentStyle.dp(context, 7)).apply { marginEnd = AgentStyle.dp(context, 4) })
            val span = SpannableStringBuilder("$prefix $count").apply {
                val numStart = prefix.length + 1
                setSpan(StyleSpan(Typeface.BOLD), numStart, length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                setSpan(RelativeSizeSpan(1.08f), numStart, length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
            }
            addView(TextView(context).apply {
                text = span
                textSize = 11f
                typeface = AgentStyle.medium
                setTextColor(color)
                maxLines = 1
            })
        }

        internal fun styleActivitySummary(summary: String): CharSequence {
            val sb = SpannableStringBuilder(summary)
            fun highlight(pattern: Regex, color: Int) {
                for (match in pattern.findAll(summary)) {
                    val count = match.groupValues[1].toIntOrNull() ?: 0
                    if (count <= 0) continue
                    val fullStart = match.range.first
                    val fullEnd = match.range.last + 1
                    val numRange = match.groups[1]!!.range
                    sb.setSpan(ForegroundColorSpan(color), fullStart, fullEnd, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                    sb.setSpan(StyleSpan(Typeface.BOLD), numRange.first, numRange.last + 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                    sb.setSpan(RelativeSizeSpan(1.15f), numRange.first, numRange.last + 1, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                }
            }
            highlight(runningPattern, AgentStyle.accent)
            highlight(waitingPattern, AgentStyle.warning)
            return sb
        }
    }
}
