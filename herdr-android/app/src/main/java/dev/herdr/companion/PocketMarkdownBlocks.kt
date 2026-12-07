package dev.herdr.companion

import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.ext.gfm.tables.TableCell
import org.commonmark.ext.gfm.tables.TableHead
import org.commonmark.ext.gfm.tables.TableRow
import org.commonmark.ext.gfm.tables.TablesExtension
import org.commonmark.node.Node
import org.commonmark.parser.Parser

internal enum class TableAlignment { LEFT, CENTER, RIGHT }

internal sealed class MarkdownBlock {
    data class Markdown(val text: String) : MarkdownBlock()
    data class Code(val language: String, val content: String) : MarkdownBlock()
    data class Table(
        val headers: List<String>,
        val rows: List<List<String>>,
        val alignments: List<TableAlignment>,
        val rawMarkdown: String,
    ) : MarkdownBlock()
}

/**
 * Splits a Markdown document into prose segments, top-level GFM tables, and top-level fenced
 * code blocks so Android can render tables and code with native horizontal scrolling while
 * leaving prose, links, Codex citations, and math to Markwon.
 */
internal object PocketMarkdownBlocks {
    private val tableParser: Parser = Parser.builder()
        .extensions(listOf(TablesExtension.create()))
        .build()

    private val tableDelimiterCell = Regex("""^\s*:?-{1,}:?\s*$""")
    private val headingStart = Regex("""^\s{0,3}#{1,6}(?:\s|$)""")
    private val thematicBreak = Regex("""^\s{0,3}(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:_\s*){3,})$""")
    private val listStart = Regex("""^\s{0,3}(?:[-*+]\s+|\d{1,9}[.)]\s+)""")

    fun parse(markdown: String): List<MarkdownBlock> {
        if (markdown.isEmpty()) return emptyList()
        val normalized = markdown.replace("\r\n", "\n").replace('\r', '\n')
        val lines = normalized.split('\n')
        val blocks = mutableListOf<MarkdownBlock>()
        val prose = mutableListOf<String>()

        fun flushProse() {
            if (prose.isEmpty()) return
            val chunk = prose.joinToString("\n").trim('\n')
            prose.clear()
            if (chunk.isNotBlank()) blocks += MarkdownBlock.Markdown(chunk)
        }

        var i = 0
        while (i < lines.size) {
            val line = lines[i]

            // 1. Preserve top-level display math blocks (\[ ... \] or $$ ... $$) as prose
            // so pipes or backticks inside formulas are never split as tables/code.
            val mathOpener = matchDisplayMathOpener(line)
            if (mathOpener != null) {
                val closer = if (mathOpener == "\\[") "\\]" else mathOpener
                prose += line
                i++
                while (i < lines.size) {
                    val mathLine = lines[i]
                    prose += mathLine
                    i++
                    if (isDisplayMathCloser(mathLine, closer)) break
                }
                continue
            }

            // 2. Top-level fenced code blocks (``` or ~~~ with up to 3 leading spaces).
            val fence = matchFenceOpener(line)
            if (fence != null) {
                flushProse()
                val codeLines = mutableListOf<String>()
                i++
                while (i < lines.size) {
                    val bodyLine = lines[i]
                    if (isFenceCloser(bodyLine, fence.markerChar, fence.length)) {
                        i++
                        break
                    }
                    codeLines += bodyLine
                    i++
                }
                blocks += MarkdownBlock.Code(
                    language = fence.language,
                    content = codeLines.joinToString("\n"),
                )
                continue
            }

            // 3. Top-level GFM tables: header row + delimiter row + optional body rows.
            if (i + 1 < lines.size && isPotentialTableStart(line, lines[i + 1])) {
                val start = i
                var end = i + 2
                while (end < lines.size && isTableBodyContinuation(lines[end])) {
                    end++
                }
                val slice = lines.subList(start, end)
                val parsedTable = parseTableSlice(slice)
                if (parsedTable != null) {
                    flushProse()
                    blocks += parsedTable
                    i = end
                    continue
                }
            }

            prose += line
            i++
        }
        flushProse()

        // Fast-path guarantee: if there are no tables or code blocks, preserve the original
        // string verbatim so Markwon sees identical input to single-TextView rendering.
        if (blocks.size == 1 && blocks[0] is MarkdownBlock.Markdown) {
            return listOf(MarkdownBlock.Markdown(markdown))
        }
        return blocks
    }

    private data class FenceOpener(val markerChar: Char, val length: Int, val language: String)

    private fun leadingSpaces(line: String): Int {
        var count = 0
        while (count < line.length && line[count] == ' ') count++
        return count
    }

    private fun matchDisplayMathOpener(line: String): String? {
        val indent = leadingSpaces(line)
        if (indent >= 4) return null
        val trimmed = line.substring(indent).trimEnd()
        return if (trimmed == "\\[" || trimmed == "\$\$") trimmed else null
    }

    private fun isDisplayMathCloser(line: String, closer: String): Boolean {
        val indent = leadingSpaces(line)
        return indent < 4 && line.substring(indent).trimEnd() == closer
    }

    private fun matchFenceOpener(line: String): FenceOpener? {
        val indent = leadingSpaces(line)
        if (indent >= 4 || indent >= line.length) return null
        val ch = line[indent]
        if (ch != '`' && ch != '~') return null
        var cursor = indent
        while (cursor < line.length && line[cursor] == ch) cursor++
        val length = cursor - indent
        if (length < 3) return null
        val info = line.substring(cursor).trim()
        // CommonMark: backtick info strings must not contain backticks.
        if (ch == '`' && info.contains('`')) return null
        val language = info.split(Regex("\\s+"), limit = 2).firstOrNull().orEmpty()
        return FenceOpener(ch, length, language)
    }

    private fun isFenceCloser(line: String, markerChar: Char, openLength: Int): Boolean {
        val indent = leadingSpaces(line)
        if (indent >= 4 || indent >= line.length) return false
        var cursor = indent
        while (cursor < line.length && line[cursor] == markerChar) cursor++
        val length = cursor - indent
        if (length < openLength) return false
        return line.substring(cursor).isBlank()
    }

    private fun isPotentialTableStart(headerLine: String, delimiterLine: String): Boolean {
        if (leadingSpaces(headerLine) >= 4 || leadingSpaces(delimiterLine) >= 4) return false
        val h = headerLine.trim()
        val d = delimiterLine.trim()
        if (h.isEmpty() || d.isEmpty()) return false
        if (h.startsWith(">") || d.startsWith(">")) return false
        if (!h.contains('|') || !d.contains('|')) return false
        val headerCells = splitTableRow(h)
        val delimCells = splitTableRow(d)
        if (headerCells.isEmpty() || headerCells.size != delimCells.size) return false
        return delimCells.all { tableDelimiterCell.matches(it) }
    }

    private fun isTableBodyContinuation(line: String): Boolean {
        if (line.isBlank()) return false
        if (leadingSpaces(line) >= 4) return false
        val trimmed = line.trimStart()
        if (trimmed.startsWith(">")) return false
        if (matchFenceOpener(line) != null) return false
        if (matchDisplayMathOpener(line) != null) return false
        if (headingStart.containsMatchIn(line)) return false
        if (thematicBreak.matches(line)) return false
        if (listStart.containsMatchIn(line)) return false
        return line.contains('|')
    }

    private fun parseTableSlice(lines: List<String>): MarkdownBlock.Table? {
        val raw = lines.joinToString("\n")
        val doc = tableParser.parse(raw)
        val tableNode = findSingleTopLevelTable(doc) ?: return null
        val alignments = extractAlignments(tableNode)
        val headerCells = splitTableRow(lines[0].trim()).map(::unescapeCellPipes)
        val columnCount = headerCells.size
        if (columnCount == 0) return null

        val normalizedAlignments = List(columnCount) { index ->
            alignments.getOrElse(index) { parseAlignmentFromDelimiter(splitTableRow(lines[1].trim()).getOrElse(index) { "---" }) }
        }
        val rows = lines.drop(2).map { rowLine ->
            val rawCells = splitTableRow(rowLine.trim()).map(::unescapeCellPipes)
            List(columnCount) { index -> rawCells.getOrElse(index) { "" } }
        }
        return MarkdownBlock.Table(
            headers = headerCells,
            rows = rows,
            alignments = normalizedAlignments,
            rawMarkdown = raw,
        )
    }

    private fun findSingleTopLevelTable(doc: Node): TableBlock? {
        val first = doc.firstChild ?: return null
        return if (first is TableBlock && first.next == null) first else null
    }

    private fun extractAlignments(table: TableBlock): List<TableAlignment> {
        val head = table.firstChild as? TableHead ?: return emptyList()
        val row = head.firstChild as? TableRow ?: return emptyList()
        val result = mutableListOf<TableAlignment>()
        var cell = row.firstChild
        while (cell != null) {
            if (cell is TableCell) {
                result += when (cell.alignment) {
                    TableCell.Alignment.CENTER -> TableAlignment.CENTER
                    TableCell.Alignment.RIGHT -> TableAlignment.RIGHT
                    else -> TableAlignment.LEFT
                }
            }
            cell = cell.next
        }
        return result
    }

    private fun parseAlignmentFromDelimiter(cell: String): TableAlignment {
        val trimmed = cell.trim()
        val left = trimmed.startsWith(':')
        val right = trimmed.endsWith(':')
        return when {
            left && right -> TableAlignment.CENTER
            right -> TableAlignment.RIGHT
            else -> TableAlignment.LEFT
        }
    }

    /**
     * Splits a GFM table row into raw cell Markdown strings, respecting escaped pipes (`\|`)
     * per GFM section 4.10.
     */
    internal fun splitTableRow(row: String): List<String> {
        var trimmed = row.trim()
        if (trimmed.isEmpty()) return emptyList()
        if (trimmed.startsWith('|')) trimmed = trimmed.substring(1)
        if (trimmed.endsWith('|') && !isEscaped(trimmed, trimmed.length - 1)) {
            trimmed = trimmed.substring(0, trimmed.length - 1)
        }
        val cells = mutableListOf<String>()
        val current = StringBuilder()
        var index = 0
        while (index < trimmed.length) {
            val ch = trimmed[index]
            if (ch == '\\' && index + 1 < trimmed.length) {
                val next = trimmed[index + 1]
                if (next == '|') {
                    current.append("\\|")
                    index += 2
                    continue
                }
                if (next == '\\') {
                    current.append("\\\\")
                    index += 2
                    continue
                }
            }
            if (ch == '|') {
                cells += current.toString().trim()
                current.setLength(0)
            } else {
                current.append(ch)
            }
            index++
        }
        cells += current.toString().trim()
        return cells
    }

    private fun isEscaped(text: String, position: Int): Boolean {
        var slashes = 0
        var cursor = position - 1
        while (cursor >= 0 && text[cursor] == '\\') {
            slashes++
            cursor--
        }
        return slashes % 2 == 1
    }

    private fun unescapeCellPipes(cell: String): String {
        if (!cell.contains("\\|")) return cell
        val out = StringBuilder(cell.length)
        var i = 0
        while (i < cell.length) {
            val ch = cell[i]
            if (ch == '\\' && i + 1 < cell.length) {
                val next = cell[i + 1]
                if (next == '|') {
                    out.append('|')
                    i += 2
                    continue
                }
                if (next == '\\') {
                    out.append("\\\\")
                    i += 2
                    continue
                }
            }
            out.append(ch)
            i++
        }
        return out.toString()
    }

    /**
     * Computes balanced pixel widths for each column based on measured single-line text widths.
     *
     * - Short columns remain single-line.
     * - Wide remark columns cap at [maxColumnPx] so they wrap cleanly instead of creating an
     *   endless horizontal strip.
     * - When the table overflows [availableWidthPx] and has at least 3 columns, column 0 is
     *   frozen on the left and capped at [maxFrozenColumnPx] so the remaining scrollable columns
     *   always retain comfortable viewport space.
     * - When the table fits within [availableWidthPx], no horizontal scrolling or column freeze
     *   is needed; compact tables gently expand to fill the card width.
     */
    internal data class ColumnPlan(
        val widthsPx: List<Int>,
        val totalWidthPx: Int,
        val overflows: Boolean,
        val freezeFirstColumn: Boolean,
    )

    internal fun planColumnWidths(
        naturalWidthsPx: List<Int>,
        availableWidthPx: Int,
        minColumnPx: Int,
        maxColumnPx: Int,
        maxFrozenColumnPx: Int,
    ): ColumnPlan {
        if (naturalWidthsPx.isEmpty()) return ColumnPlan(emptyList(), 0, false, false)
        val safeAvailable = availableWidthPx.coerceAtLeast(minColumnPx)
        val initial = naturalWidthsPx.map { it.coerceIn(minColumnPx, maxColumnPx) }.toMutableList()
        val naturalTotal = initial.sum()

        if (naturalTotal <= safeAvailable) {
            // Narrow table fits cleanly: distribute spare room softly so small tables fill the card.
            if (initial.size <= 5 && naturalTotal < safeAvailable) {
                val extra = safeAvailable - naturalTotal
                val sum = naturalTotal.coerceAtLeast(1)
                var distributed = 0
                for (c in initial.indices) {
                    val share = if (c == initial.lastIndex) extra - distributed else (extra.toLong() * initial[c] / sum).toInt()
                    initial[c] += share
                    distributed += share
                }
            }
            return ColumnPlan(
                widthsPx = initial,
                totalWidthPx = initial.sum(),
                overflows = false,
                freezeFirstColumn = false,
            )
        }

        // Wide table overflows viewport: freeze column 0 when >= 3 columns and keep it compact.
        val shouldFreeze = initial.size >= 3 && maxFrozenColumnPx >= minColumnPx && (safeAvailable - maxFrozenColumnPx) >= minColumnPx * 2
        if (shouldFreeze) {
            initial[0] = initial[0].coerceIn(minColumnPx, maxFrozenColumnPx)
            if (initial.sum() <= safeAvailable) {
                return ColumnPlan(
                    widthsPx = initial,
                    totalWidthPx = initial.sum(),
                    overflows = false,
                    freezeFirstColumn = false,
                )
            }
        }
        return ColumnPlan(
            widthsPx = initial,
            totalWidthPx = initial.sum(),
            overflows = true,
            freezeFirstColumn = shouldFreeze,
        )
    }
}
