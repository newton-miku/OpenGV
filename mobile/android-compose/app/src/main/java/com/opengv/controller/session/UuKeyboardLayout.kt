package com.opengv.controller.session

/**
 * UU 远控键盘的布局数据。
 *
 * 数值全部取自 _uu-decode/jadx/resources/assets/keyboard/remote_keyboard_{main,symbol,fn}_win.json：
 * keyRowList[].topMargin / height、keyItemList[] 的 keyCode / displayName / startMargin / width /
 * endMargin / style / shiftDisplayName / shiftRequired，以及 fn 的 sideColumn。
 * keyCode 是 Android KeyEvent 码（与 UU 资源一致）；发给被控电脑的是 [UuVk] 映射出的 Windows VK。
 * 尺寸是 JSON 里的权重单位，实际 dp 由 [UuStandard] 换算（见 [UuLayout.designWidth] / [UuLayout.designHeight]）。
 * UU 的横屏 / 平板 / 全键盘 / 终端键盘资源没有移植，这里只做竖屏手机面板的三套布局。
 */

internal enum class UuKeyStyle { NORMAL, FUNCTIONAL, DISABLED }

internal data class UuKey(
    val code: Int,
    val label: String,
    val width: Float = 1f,
    val startMargin: Float = 1f,
    val endMargin: Float = 0f,
    val style: UuKeyStyle = UuKeyStyle.NORMAL,
    val shiftLabel: String? = null,
    val shiftRequired: Boolean = false,
)

internal data class UuRow(val topMargin: Float, val height: Float, val keys: List<UuKey>)

internal data class UuSideItem(
    val code: Int,
    val label: String,
    val weight: Float,
    val isGap: Boolean = false,
)

internal data class UuSideColumn(
    val fromRow: Int,
    val modelWeight: Float,
    val gapWeight: Float,
    val widthWeight: Float,
    val items: List<UuSideItem>,
)

internal enum class UuPanel { MAIN, SYMBOL, FN }

internal data class UuLayout(
    val panel: UuPanel,
    val rows: List<UuRow>,
    val side: UuSideColumn? = null,
)

/** UU 的 standardParam（lb/M.java）。 */
internal object UuStandard {
    const val KEY_WIDTH = 27.545f
    const val KEY_HEIGHT = 41.2f
    const val START_MARGIN = 6.0f
    const val TOP_MARGIN = 8.0f

    /** 键宽权重 / 间距权重 = 27.545 / 6.0 = 4.5908（B5/AbstractC1341b.s）。 */
    val WIDTH_RATIO = KEY_WIDTH / START_MARGIN
}

/** 一行的总权重（键宽 * 4.5908 + 全部间距），对应 UU 里 unitW 的分母。 */
internal fun UuRow.units(): Float {
    var w = 0f
    var m = 0f
    for (k in keys) {
        w += k.width
        m += k.startMargin + k.endMargin
    }
    return UuStandard.WIDTH_RATIO * w + m
}

/** 设计宽度（dp）：main/symbol 每行 60.5 单位 * 6 = 363dp；fn = 317.6 + 6 + 40 = 363.6dp。 */
internal fun UuLayout.designWidth(): Float {
    val s = side
    if (s != null) return s.modelWeight + s.gapWeight + s.widthWeight
    var max = 0f
    for (r in rows) max = maxOf(max, r.units())
    return max * UuStandard.START_MARGIN
}

/** 设计高度（dp）：8 + Σ(topMargin * 8 + height * 41.2)，三套布局都是 252dp。 */
internal fun UuLayout.designHeight(): Float {
    var h = UuStandard.TOP_MARGIN
    for (r in rows) h += r.topMargin * UuStandard.TOP_MARGIN + r.height * UuStandard.KEY_HEIGHT
    return h
}

/** UU 渲染器 e0.b 的文案覆盖：-3 显示「更多」、-2 显示「符号」、-1 是收起图标。 */
internal fun UuKey.displayLabel(shiftOn: Boolean): String = when (code) {
    UuVk.MORE -> "更多"
    UuVk.SYMBOL -> "符号"
    UuVk.HIDE -> ""
    else -> if (shiftOn && shiftLabel != null) shiftLabel!! else label
}

/** UU 键盘里的功能键码 + Android keyCode → Windows VK 映射。 */
internal object UuVk {
    const val HIDE = -1
    const val SYMBOL = -2
    const val MORE = -3

    const val SHIFT = 59
    const val CTRL = 113
    const val ALT = 57
    const val WIN = 117
    const val RSHIFT = 60
    const val RCTRL = 114
    const val RALT = 58
    const val RWIN = 118
    const val CAPS = 115
    const val SPACE = 62
    const val ENTER = 66
    const val BACKSPACE = 67
    const val NUMPAD_ENTER = 160

    fun isModifier(code: Int): Boolean =
        code == SHIFT || code == CTRL || code == ALT || code == WIN ||
            code == RSHIFT || code == RCTRL || code == RALT || code == RWIN

    /** Android keyCode → Windows VK；没有映射的返回 -1（不发送）。 */
    fun vk(code: Int): Int = when (code) {
        in 29..54 -> 'A'.code + (code - 29)
        in 7..16 -> '0'.code + (code - 7)
        55 -> 0xBC // ,
        56 -> 0xBE // .
        68 -> 0xC0 // `
        69 -> 0xBD // -
        70 -> 0xBB // =
        71 -> 0xDB // [
        72 -> 0xDD // ]
        73 -> 0xDC // \
        74 -> 0xBA // ;
        75 -> 0xDE // '
        76 -> 0xBF // /
        SPACE -> 0x20
        ENTER -> 0x0D
        NUMPAD_ENTER -> 0x0D
        BACKSPACE -> 0x08
        111 -> 0x1B // Esc
        61 -> 0x09 // Tab
        CAPS -> 0x14 // CapsLock
        112 -> 0x2E // Delete
        19 -> 0x26 // Up
        20 -> 0x28 // Down
        21 -> 0x25 // Left
        22 -> 0x27 // Right
        in 131..142 -> 0x70 + (code - 131) // F1..F12
        120 -> 0x2C // PrtSc
        116 -> 0x91 // ScrollLock
        121 -> 0x13 // Pause
        143 -> 0x90 // NumLock
        124 -> 0x2D // Insert
        122 -> 0x24 // Home
        92 -> 0x21 // PgUp
        123 -> 0x23 // End
        93 -> 0x22 // PgDn
        in 144..153 -> 0x60 + (code - 144) // 小键盘 0..9
        154 -> 0x6F // 小键盘 /
        155 -> 0x6A // 小键盘 *
        156 -> 0x6D // 小键盘 -
        157 -> 0x6B // 小键盘 +
        158 -> 0x6E // 小键盘 .
        else -> -1
    }
}

private fun k(
    code: Int,
    label: String,
    width: Float = 1f,
    start: Float = 1f,
    style: UuKeyStyle = UuKeyStyle.NORMAL,
    shift: String? = null,
    shiftRequired: Boolean = false,
    end: Float = 0f,
) = UuKey(code, label, width, start, end, style, shift, shiftRequired)

private fun dead(start: Float = 1f, width: Float = 1f) =
    UuKey(0, "", width, start, 0f, UuKeyStyle.DISABLED)

/** remote_keyboard_main_win.json：Esc/数字、Tab/字母、Caps/字母、Shift/符号/字母/⌫、Ctrl/Win/Alt/Space/更多/收起/⏎。 */
private val MAIN = UuLayout(
    panel = UuPanel.MAIN,
    rows = listOf(
        UuRow(0.75f, 1f, listOf(
            k(111, "Esc", start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(8, "1", shift = "!"),
            k(9, "2", shift = "@"),
            k(10, "3", shift = "#"),
            k(11, "4", shift = "$"),
            k(12, "5", shift = "%"),
            k(13, "6", shift = "^"),
            k(14, "7", shift = "&"),
            k(15, "8", shift = "*"),
            k(16, "9", shift = "("),
            k(7, "0", shift = ")"),
        )),
        UuRow(1f, 1f, listOf(
            k(61, "Tab", start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(45, "q", shift = "Q"),
            k(51, "w", shift = "W"),
            k(33, "e", shift = "E"),
            k(46, "r", shift = "R"),
            k(48, "t", shift = "T"),
            k(53, "y", shift = "Y"),
            k(49, "u", shift = "U"),
            k(37, "i", shift = "I"),
            k(43, "o", shift = "O"),
            k(44, "p", shift = "P"),
        )),
        UuRow(1f, 1f, listOf(
            k(115, "Caps", width = 1.609f, start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(29, "a", shift = "A"),
            k(47, "s", shift = "S"),
            k(32, "d", shift = "D"),
            k(34, "f", shift = "F"),
            k(35, "g", shift = "G"),
            k(36, "h", shift = "H"),
            k(38, "j", shift = "J"),
            k(39, "k", shift = "K"),
            k(40, "l", shift = "L", end = 2.794f),
        )),
        UuRow(1f, 1f, listOf(
            k(59, "Shift", width = 1.609f, start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(-2, "Symbol", style = UuKeyStyle.FUNCTIONAL),
            k(54, "z", shift = "Z"),
            k(52, "x", shift = "X"),
            k(31, "c", shift = "C"),
            k(50, "v", shift = "V"),
            k(30, "b", shift = "B"),
            k(42, "n", shift = "N"),
            k(41, "m", shift = "M"),
            k(67, "⌫", width = 1.609f, style = UuKeyStyle.FUNCTIONAL),
        )),
        UuRow(1f, 1f, listOf(
            k(113, "Ctrl", width = 1.1f, start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(117, "Win", width = 1.1f, style = UuKeyStyle.FUNCTIONAL),
            k(57, "Alt", width = 1.1f, style = UuKeyStyle.FUNCTIONAL),
            k(62, "Space", width = 4.4592f),
            k(-3, "Fn", width = 1.1f, style = UuKeyStyle.FUNCTIONAL),
            k(-1, "", width = 1.1f, style = UuKeyStyle.FUNCTIONAL),
            k(66, "⏎", width = 1.9126f, style = UuKeyStyle.FUNCTIONAL),
        )),
    ),
)

/** remote_keyboard_symbol_win.json：shiftRequired 的键按下时强制带 Shift。 */
private val SYMBOL = UuLayout(
    panel = UuPanel.SYMBOL,
    rows = listOf(
        UuRow(0.75f, 1f, listOf(
            k(68, "`", start = 0f),
            k(8, "!", shiftRequired = true),
            k(9, "@", shiftRequired = true),
            k(10, "#", shiftRequired = true),
            k(11, "$", shiftRequired = true),
            k(12, "%", shiftRequired = true),
            k(13, "^", shiftRequired = true),
            k(14, "&", shiftRequired = true),
            k(15, "*", shiftRequired = true),
            k(16, "(", shiftRequired = true),
            k(7, ")", shiftRequired = true),
        )),
        UuRow(1f, 1f, listOf(
            k(68, "~", start = 0f, shiftRequired = true),
            k(69, "-"),
            k(69, "_", shiftRequired = true),
            k(70, "="),
            k(70, "+", shiftRequired = true),
            k(71, "["),
            k(72, "]"),
            k(71, "{", shiftRequired = true),
            k(72, "}", shiftRequired = true),
            k(73, "\\"),
            k(73, "|", shiftRequired = true),
        )),
        UuRow(1f, 1f, listOf(
            k(115, "Caps", width = 1.609f, start = 0f, style = UuKeyStyle.FUNCTIONAL),
            dead(), dead(), dead(), dead(), dead(),
            k(74, ";"),
            k(74, ":", shiftRequired = true),
            k(75, "'"),
            k(75, "\"", shiftRequired = true, end = 2.794f),
        )),
        UuRow(1f, 1f, listOf(
            k(59, "Shift", width = 1.609f, start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(-2, "Symbol", style = UuKeyStyle.FUNCTIONAL),
            dead(),
            k(55, "<", shiftRequired = true),
            k(56, ">", shiftRequired = true),
            k(55, ","),
            k(56, "."),
            k(76, "/"),
            k(76, "?", shiftRequired = true),
            k(67, "⌫", width = 1.609f, style = UuKeyStyle.FUNCTIONAL),
        )),
        UuRow(1f, 1f, listOf(
            k(113, "Ctrl", width = 1.1f, start = 0f, style = UuKeyStyle.FUNCTIONAL),
            k(117, "Win", width = 1.1f, style = UuKeyStyle.FUNCTIONAL),
            k(57, "Alt", width = 1.1f, style = UuKeyStyle.FUNCTIONAL),
            k(62, "Space", width = 4.4592f),
            dead(width = 1.1f),
            dead(width = 1.1f),
            k(66, "⏎", width = 1.9126f, style = UuKeyStyle.FUNCTIONAL),
        )),
    ),
)

/** remote_keyboard_fn.json：F1..F12 + 编辑区 + 小键盘，第 2..6 行右侧带 -/+ /⏎ 侧栏。 */
private val FN = UuLayout(
    panel = UuPanel.FN,
    rows = listOf(
        UuRow(0.75f, 0.9709f, (131..142).mapIndexed { i, code ->
            k(code, "F${i + 1}", width = 0.8985f, start = if (i == 0) 0f else 1f)
        }),
        UuRow(1.5f, 0.7476f, listOf(
            k(120, "PrtSc", width = 1.9787f, start = 0f),
            k(116, "Scrl", width = 1.9787f),
            k(121, "Pause", width = 1.9787f),
            k(143, "Num", width = 1.4298f, start = 2f),
            k(154, "/", width = 1.4298f),
            k(155, "*", width = 1.4298f),
        )),
        UuRow(1f, 0.7476f, listOf(
            k(124, "Ins", width = 1.9787f, start = 0f),
            k(122, "Home", width = 1.9787f),
            k(92, "PgUP", width = 1.9787f),
            k(151, "7", width = 1.4298f, start = 2f),
            k(152, "8", width = 1.4298f),
            k(153, "9", width = 1.4298f),
        )),
        UuRow(1f, 0.7476f, listOf(
            k(112, "Del", width = 1.9787f, start = 0f),
            k(123, "End", width = 1.9787f),
            k(93, "PgDn", width = 1.9787f),
            k(148, "4", width = 1.4298f, start = 2f),
            k(149, "5", width = 1.4298f),
            k(150, "6", width = 1.4298f),
        )),
        UuRow(1f, 0.7476f, listOf(
            dead(width = 1.9787f, start = 0f),
            k(19, "↑", width = 1.9787f),
            dead(width = 1.9787f),
            k(145, "1", width = 1.4298f, start = 2f),
            k(146, "2", width = 1.4298f),
            k(147, "3", width = 1.4298f),
        )),
        UuRow(1f, 0.7476f, listOf(
            k(21, "←", width = 1.9787f, start = 0f),
            k(20, "↓", width = 1.9787f),
            k(22, "→", width = 1.9787f),
            k(158, ".", width = 1.4298f, start = 2f),
            k(144, "0", width = 1.4298f),
            k(-3, "Fn", width = 1.4298f, style = UuKeyStyle.FUNCTIONAL),
        )),
    ),
    side = UuSideColumn(
        fromRow = 1,
        modelWeight = 317.6f,
        gapWeight = 6.0f,
        widthWeight = 40.0f,
        items = listOf(
            UuSideItem(156, "-", 70f),
            UuSideItem(0, "", 8f, isGap = true),
            UuSideItem(157, "+", 69f),
            UuSideItem(0, "", 8f, isGap = true),
            UuSideItem(160, "⏎", 30.8f),
        ),
    ),
)

internal fun uuLayout(panel: UuPanel): UuLayout = when (panel) {
    UuPanel.MAIN -> MAIN
    UuPanel.SYMBOL -> SYMBOL
    UuPanel.FN -> FN
}
