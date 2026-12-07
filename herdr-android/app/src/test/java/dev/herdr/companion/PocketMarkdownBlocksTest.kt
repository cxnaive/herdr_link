package dev.herdr.companion

import org.junit.Assert.*
import org.junit.Test

class PocketMarkdownBlocksTest {
    @Test fun plainProsePreservesOriginalTextInSingleBlock() {
        val text = "# 摘要\n\n普通段落与 **加粗**，以及 :codex-file-citation{path=\"/work/a.md\" purpose=\"output\"}\n"
        val blocks = PocketMarkdownBlocks.parse(text)
        assertEquals(1, blocks.size)
        assertEquals(MarkdownBlock.Markdown(text), blocks[0])
    }

    @Test fun splitsWideTwelveColumnTableAndAlignmentsCleanly() {
        val md = """
            最新批次汇总如下：

            | 批次 | 日期 | 条数 | 时长 | 帧数 | 体积 | 设备 | 相机 | 标定 | RGB | IMU | 备注 |
            | :--- | :---: | ---: | ---: | ---: | ---: | :--- | :--- | :---: | :---: | :---: | :--- |
            | `20261128_02` | 11-28 | 5 | 0.33h | 214 | 117.08 GiB | `AZLCA61006N` | `EGO_1127` | 5/5 | 5/5 | 5/5 | 原厂KB10/原厂IMU/复用27_02(1.88px) |
            | `20261129_01` | 11-29 | 8 | 0.62h | 412 | 204.50 GiB | `AZLCA61006N` | `EGO_1127` | 8/8 | 8/8 | 8/8 | 室外常服采集 |

            以上数据已完成校验。
        """.trimIndent()

        val blocks = PocketMarkdownBlocks.parse(md)
        assertEquals(3, blocks.size)
        assertTrue(blocks[0] is MarkdownBlock.Markdown)
        val table = blocks[1] as MarkdownBlock.Table
        assertEquals(12, table.headers.size)
        assertEquals("批次", table.headers[0])
        assertEquals("备注", table.headers[11])
        assertEquals(2, table.rows.size)
        assertEquals("`20261128_02`", table.rows[0][0])
        assertEquals("原厂KB10/原厂IMU/复用27_02(1.88px)", table.rows[0][11])
        assertEquals(TableAlignment.LEFT, table.alignments[0])
        assertEquals(TableAlignment.CENTER, table.alignments[1])
        assertEquals(TableAlignment.RIGHT, table.alignments[2])
        assertTrue(blocks[2] is MarkdownBlock.Markdown)
    }

    @Test fun preservesPipesInsideFencedCodeAndDisplayMathBlocks() {
        val md = """
            ```bash
            | not | a | table |
            | --- | --- | --- |
            cat file.txt | grep "ok"
            ```

            $$
            \begin{array}{|c|c|}
            a & b \\
            \end{array}
            $$

            | 列 A | 列 B |
            | --- | --- |
            | 值 `1` | 值 `2` |
        """.trimIndent()

        val blocks = PocketMarkdownBlocks.parse(md)
        assertEquals(3, blocks.size)
        val code = blocks[0] as MarkdownBlock.Code
        assertEquals("bash", code.language)
        assertTrue(code.content.contains("cat file.txt | grep"))
        assertTrue(blocks[1] is MarkdownBlock.Markdown)
        assertTrue((blocks[1] as MarkdownBlock.Markdown).text.contains("\\begin{array}"))
        val table = blocks[2] as MarkdownBlock.Table
        assertEquals(listOf("列 A", "列 B"), table.headers)
        assertEquals(listOf(listOf("值 `1`", "值 `2`")), table.rows)
    }

    @Test fun handlesEscapedPipesOuterlessTablesAndUnevenRows() {
        val md = """
            命令 | 说明
            --- | ---:
            a \| b | 保留转义管道
            | only-first |
            one | two | extra-dropped
        """.trimIndent()

        val blocks = PocketMarkdownBlocks.parse(md)
        assertEquals(1, blocks.size)
        val table = blocks[0] as MarkdownBlock.Table
        assertEquals(listOf("命令", "说明"), table.headers)
        assertEquals(listOf(TableAlignment.LEFT, TableAlignment.RIGHT), table.alignments)
        assertEquals(listOf("a | b", "保留转义管道"), table.rows[0])
        assertEquals(listOf("only-first", ""), table.rows[1])
        assertEquals(listOf("one", "two"), table.rows[2])
    }

    @Test fun handlesUnclosedStreamingCodeFenceWithoutDroppingText() {
        val md = "前置说明\n\n```python\ndef evaluate(x):\n    return x * 2"
        val blocks = PocketMarkdownBlocks.parse(md)
        assertEquals(2, blocks.size)
        assertEquals(MarkdownBlock.Markdown("前置说明"), blocks[0])
        val code = blocks[1] as MarkdownBlock.Code
        assertEquals("python", code.language)
        assertEquals("def evaluate(x):\n    return x * 2", code.content)
    }

    @Test fun columnWidthPlannerDistinguishesNarrowAndWideTables() {
        // Narrow 2-column table stretches softly without overflow or freeze.
        val narrow = PocketMarkdownBlocks.planColumnWidths(
            naturalWidthsPx = listOf(120, 100),
            availableWidthPx = 680,
            minColumnPx = 96,
            maxColumnPx = 460,
            maxFrozenColumnPx = 280,
        )
        assertFalse(narrow.overflows)
        assertFalse(narrow.freezeFirstColumn)
        assertEquals(680, narrow.totalWidthPx)

        // Wide 12-column table freezes column 0 and caps long remark column.
        val wide = PocketMarkdownBlocks.planColumnWidths(
            naturalWidthsPx = listOf(220, 120, 80, 110, 90, 180, 210, 160, 85, 85, 85, 720),
            availableWidthPx = 680,
            minColumnPx = 96,
            maxColumnPx = 460,
            maxFrozenColumnPx = 280,
        )
        assertTrue(wide.overflows)
        assertTrue(wide.freezeFirstColumn)
        assertTrue(wide.widthsPx[0] <= 280)
        assertEquals(460, wide.widthsPx[11])
        assertTrue(wide.widthsPx.all { it >= 96 })
        assertTrue(wide.totalWidthPx > 680)

        // If capping column 0 brings a 3-column table within viewport, avoid unnecessary overflow.
        val cappedFit = PocketMarkdownBlocks.planColumnWidths(
            naturalWidthsPx = listOf(400, 160, 160),
            availableWidthPx = 640,
            minColumnPx = 96,
            maxColumnPx = 460,
            maxFrozenColumnPx = 260,
        )
        assertFalse(cappedFit.overflows)
        assertFalse(cappedFit.freezeFirstColumn)
        assertTrue(cappedFit.totalWidthPx <= 640)
    }
}
